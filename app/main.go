// Backseat puts Twitch chatters on your ETS2 coach.
package main

import (
	"context"
	"embed"
	"encoding/json"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

//go:embed web
var webFiles embed.FS

// Must match APP_PORT and PLUGIN_PORT in plugin.cpp.
const (
	appPort    = 47471
	pluginPort = 47472
)

// App ties the ride, chat, game and web pages together.
type App struct {
	mu           sync.Mutex
	cfg          *Config
	ride         *Ride
	twitch       *Twitch
	twitchStatus string
	stopChat     context.CancelFunc
	stopPractice chan struct{}
	setup        *Setup
	host         string
}

const version = "1.0"

var channelName = regexp.MustCompile(`^[a-z0-9_]{3,25}$`)

func main() {
	port := flag.Int("port", 4747, "port for the control panel and overlay")
	irc := flag.String("irc", "irc.chat.twitch.tv:6697", "chat server (for tests)")
	conf := flag.String("config", "", "config file (default: your user config folder)")
	quiet := flag.Bool("no-browser", false, "don't open the control panel")
	game := flag.Int("game", 0, "started by the plugin: the game's process, to close along with it")
	modOnly := flag.String("make-mod", "", "only build the mod from this game folder, into the current folder")
	flag.Parse()

	if *modOnly != "" {
		files, err := makeMod(*modOnly, func(float64) {})
		if err == nil {
			err = writeMod(modName, files, func(float64) {})
		}
		fmt.Println(modName, err)
		return
	}

	fatal := func(text string) {
		if *game == 0 {
			complain(text)
		}
		os.Exit(1)
	}
	host := fmt.Sprintf("127.0.0.1:%d", *port)
	url := "http://" + host + "/"
	ln, err := net.Listen("tcp4", host)
	if err != nil {
		if *game == 0 && alreadyRunning(url) {
			openBrowser(url)
			return
		}
		fatal("Another program is using port " + fmt.Sprint(*port) + ", so Backseat can't start.")
	}
	toGame, err := net.Dial("udp4", fmt.Sprintf("127.0.0.1:%d", pluginPort))
	if err != nil {
		fatal(err.Error())
	}
	fromGame, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: appPort})
	if err != nil {
		fatal("Backseat can't listen to the game: " + err.Error())
	}

	a := &App{cfg: loadConfig(*conf), twitchStatus: "off", host: host, setup: newSetup()}
	if !isGame(a.cfg.Game) {
		a.cfg.Game = findGame()
	}
	a.ride = newRide(a.cfg, func(s string) {
		if a.stopPractice == nil { // a practice ride never touches the real game
			toGame.Write([]byte(s))
		}
	})
	a.twitch = &Twitch{
		addr:   *irc,
		onMsg:  func(m ChatMsg) { a.mu.Lock(); a.ride.chat(time.Now(), m); a.mu.Unlock() },
		onBan:  func(id string) { a.mu.Lock(); a.ride.leave(id); a.mu.Unlock() },
		status: func(s string) { a.mu.Lock(); a.twitchStatus = s; a.mu.Unlock() },
	}
	if a.cfg.Channel != "" {
		a.joinChannel(a.cfg.Channel)
	}
	go a.readGame(fromGame)
	go a.loop()

	if *game != 0 {
		go func() { // we came with the game, so we go with it
			if p, err := os.FindProcess(*game); err == nil {
				p.Wait()
			}
			os.Exit(0)
		}()
	} else if !*quiet {
		openBrowser(url)
	}
	fatal(http.Serve(ln, a.routes()).Error())
}

// alreadyRunning tells our own panel from some other program on the port.
func alreadyRunning(url string) bool {
	c := http.Client{Timeout: 2 * time.Second}
	r, err := c.Get(url + "web/dot.svg")
	if err != nil {
		return false
	}
	r.Body.Close()
	return r.StatusCode == http.StatusOK
}

func (a *App) readGame(c *net.UDPConn) {
	buf := make([]byte, 4096)
	for {
		n, err := c.Read(buf)
		if err != nil {
			continue // Windows reports unrelated ICMP errors here
		}
		var m GameMsg
		if json.Unmarshal(buf[:n], &m) != nil {
			continue
		}
		a.mu.Lock()
		if a.stopPractice == nil { // practice ride has the wheel
			a.ride.gameMsg(time.Now(), m)
		}
		a.mu.Unlock()
	}
}

func (a *App) loop() {
	prev, sent := time.Now(), time.Time{}
	lastNpc := ""
	for now := range time.Tick(100 * time.Millisecond) {
		a.mu.Lock()
		a.ride.tick(now, now.Sub(prev).Seconds())
		// straight away on a change, and repeated so the plugin knows we're alive
		if npc := fmt.Sprintf("npc %x 0", a.ride.npcSeats()); npc != lastNpc || now.Sub(sent) > time.Second {
			a.ride.out(npc)
			lastNpc, sent = npc, now
		}
		a.mu.Unlock()
		prev = now
	}
}

// joinChannel must be called without the lock held.
func (a *App) joinChannel(name string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.stopChat != nil {
		a.stopChat()
		a.stopChat = nil
	}
	a.cfg.Channel = name
	if name == "" {
		a.twitchStatus = "off"
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	a.stopChat = cancel
	a.twitchStatus = "connecting"
	go a.twitch.run(ctx, name)
}

// ---- web ----

func (a *App) routes() http.Handler {
	mux := http.NewServeMux()
	page := func(name string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			data, _ := webFiles.ReadFile("web/" + name)
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			w.Write(data)
		}
	}
	mux.HandleFunc("GET /{$}", page("panel.html"))
	mux.HandleFunc("GET /overlay", page("overlay.html"))
	mux.Handle("GET /web/", http.FileServerFS(webFiles))
	mux.HandleFunc("GET /state", a.stream)
	mux.HandleFunc("POST /do", a.do)

	// Only this computer's own pages may talk to us. Checking Host and Origin
	// stops other websites from pressing buttons through the browser.
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, port, _ := net.SplitHostPort(a.host)
		ok := r.Host == a.host || r.Host == "localhost:"+port
		if o := r.Header.Get("Origin"); o != "" && o != "http://"+r.Host {
			ok = false
		}
		if !ok {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

// stream pushes the whole state ten times a second.
func (a *App) stream(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	fl, ok := w.(http.Flusher)
	if !ok {
		return
	}
	t := time.NewTicker(100 * time.Millisecond)
	defer t.Stop()
	for {
		a.mu.Lock()
		data, _ := json.Marshal(a.view(time.Now()))
		a.mu.Unlock()
		if _, err := fmt.Fprintf(w, "data: %s\n\n", data); err != nil {
			return
		}
		fl.Flush()
		select {
		case <-r.Context().Done():
			return
		case <-t.C:
		}
	}
}

type obj = map[string]any

func (a *App) view(now time.Time) obj {
	r := a.ride
	riders := []obj{}
	for _, x := range r.riders {
		riders = append(riders, obj{"id": x.ID, "name": x.Name, "color": x.Color, "seat": x.Seat, "vote": x.Vote,
			"km": x.Km, "ago": now.Sub(x.Spoke).Seconds(), "scream": now.Sub(x.Scream) < screamFace})
	}
	sort.Slice(riders, func(i, j int) bool { return riders[i]["seat"].(int) < riders[j]["seat"].(int) })
	safe, unsafe := r.votes(now)
	v := obj{
		"connected": r.connected(now), "bus": r.bus, "paused": r.game.Paused, "practice": a.stopPractice != nil, "coach": r.game.Coach,
		"to": r.to, "from": r.from, "speed": r.game.Speed, "ax": r.game.AX, "az": r.game.AZ, "sat": r.game.Sat,
		"drive": r.drive, "mood": r.mood, "level": r.level(), "safe": safe, "unsafe": unsafe,
		"riders": riders, "waiting": len(r.queue), "seats": seatCount,
		"twitch": a.twitchStatus, "config": a.cfg, "pranks": pranks, "setup": a.setup.view(a.cfg),
	}
	if now.Before(r.signUntil) {
		v["sign"] = r.sign
	}
	if r.poll != nil {
		opts := []obj{}
		counts := r.poll.counts()
		for i, p := range r.poll.Options {
			opts = append(opts, obj{"name": p.Name, "votes": counts[i]})
		}
		v["poll"] = obj{"options": opts, "left": r.poll.Ends.Sub(now).Seconds(), "total": pollTime.Seconds()}
	}
	if r.pending != nil {
		v["pending"] = r.pending.Name
	}
	return v
}

func (a *App) do(w http.ResponseWriter, r *http.Request) {
	var q struct{ Action, Value, Name string }
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") ||
		json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&q) != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	fail := func(msg string) { http.Error(w, msg, http.StatusBadRequest) }
	now := time.Now()

	if q.Action == "channel" {
		name := strings.ToLower(strings.TrimSpace(q.Value))
		name = strings.TrimPrefix(name, "https://")
		name = strings.TrimPrefix(name, "www.")
		name = strings.TrimPrefix(name, "twitch.tv/")
		name = strings.Trim(name, "/@# ")
		if name != "" && !channelName.MatchString(name) {
			fail("That doesn't look like a Twitch channel name.")
			return
		}
		a.joinChannel(name)
	}

	if q.Action == "install" {
		a.startSetup()
		return
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	switch q.Action {
	case "channel":
	case "pranks":
		a.ride.setPranks(q.Value == "on")
	case "screams":
		a.cfg.ScreamOn = q.Value == "on"
	case "tryscream":
		if !a.ride.bus || a.ride.game.Paused {
			fail("Drive a coach (and unpause) to try this.")
			return
		}
		a.ride.out("scream")
		return
	case "pace":
		if q.Value != "gentle" && q.Value != "normal" && q.Value != "brutal" {
			fail("Unknown pace.")
			return
		}
		a.cfg.Pace = q.Value
	case "allow":
		if findPrank(q.Name) == nil {
			fail("Unknown prank.")
			return
		}
		a.cfg.Pranks[q.Name] = q.Value == "on"
	case "try":
		p := findPrank(q.Name)
		if p == nil {
			fail("Unknown prank.")
			return
		}
		if !a.ride.bus || a.ride.game.Paused {
			fail("Drive a coach (and unpause) to try this.")
			return
		}
		a.ride.fire(now, p)
		return
	case "kick":
		a.ride.leave(q.Value)
		return
	case "chat":
		if !a.ride.bus {
			fail("Boarding is closed until you drive a coach, or turn on a test.")
			return
		}
		a.ride.chat(now, ChatMsg{UserID: "test-" + strings.ToLower(q.Name), Name: q.Name, Color: "#1E90FF", Text: q.Value})
		return
	case "gamefolder":
		dir := strings.Trim(strings.TrimSpace(q.Value), `"`)
		if !isGame(dir) {
			fail("ETS2 isn't in that folder. In Steam, right-click ETS2, then Manage, Browse local files.")
			return
		}
		a.cfg.Game = dir
	case "uninstall":
		if err := a.setup.uninstall(a.cfg.Game); err != nil {
			fail(err.Error())
			return
		}
		a.cfg.Installed = ""
	case "showoverlay":
		showFile(a.setup.overlayPath())
		return
	case "quit":
		go func() { time.Sleep(300 * time.Millisecond); os.Exit(0) }()
		return
	case "fill": // test viewers for checking the seats
		if !a.ride.bus {
			fail("Drive a coach first.")
			return
		}
		for i := 1; i <= 20; i++ {
			id := fmt.Sprintf("fill-%d", i)
			if q.Value == "on" {
				a.ride.board(now, ChatMsg{UserID: id, Name: fmt.Sprintf("Test%d", i)})
			} else {
				a.ride.leave(id)
			}
		}
		return
	case "practice":
		if q.Value == "on" && a.stopPractice == nil {
			a.stopPractice = make(chan struct{})
			go a.practice(a.stopPractice)
		} else if q.Value != "on" && a.stopPractice != nil {
			close(a.stopPractice)
			a.stopPractice = nil
		}
		return
	default:
		fail("Unknown action.")
		return
	}
	if err := a.cfg.save(); err != nil {
		http.Error(w, "Couldn't save settings: "+err.Error(), http.StatusInternalServerError)
	}
}
