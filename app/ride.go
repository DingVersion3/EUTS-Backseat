package main

import (
	"math"
	"math/rand"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	seatCount   = 48
	idleLimit   = 25 * time.Minute // seat is freed after this much silence
	voteLife    = 3 * time.Minute  // a safe/unsafe vote fades after this
	pollTime    = 20 * time.Second
	warnTime    = 3 * time.Second  // gap between the result and the prank
	minPrankMps = 4.0              // no pranks while parked or crawling
	screamGap   = 4 * time.Second  // between any two screams
	screamEach  = 20 * time.Second // before the same viewer can scream again
	screamFace  = 3 * time.Second
)

// Rider is one chatter in a seat.
type Rider struct {
	ID     string
	Name   string
	Color  string
	Seat   int // 0-47, -1 while waiting
	Vote   int // 1 safe, -1 unsafe, 0 none
	Voted  time.Time
	Spoke  time.Time
	Km     float64
	Scream time.Time // last !scream
}

// ChatMsg is one chat line, from Twitch or the test box.
type ChatMsg struct {
	UserID, Name, Color, Text string
	Mod                       bool // moderator or broadcaster
}

// GameMsg is one packet from the plugin.
type GameMsg struct {
	T       string  `json:"t"`
	Coach   bool    `json:"coach"` // really a coach, not a truck test
	Bus     bool    `json:"bus"`
	Job     bool    `json:"job"`
	Paused  bool    `json:"paused"`
	Speed   float64 `json:"speed"`
	Limit   float64 `json:"limit"`
	AX      float64 `json:"ax"`
	AY      float64 `json:"ay"`
	AZ      float64 `json:"az"`
	Odo     float64 `json:"odo"`
	Wear    float64 `json:"wear"`
	Cruise  bool    `json:"cruise"`
	Sat     float64 `json:"sat"`
	From    string  `json:"from"`
	To      string  `json:"to"`
	ID      string  `json:"id"`
	Offence string  `json:"offence"`
}

// Poll is a running prank vote.
type Poll struct {
	Options []*Prank
	Votes   map[string]int // rider id -> option index
	Ends    time.Time
}

// Ride holds all game state. Callers must hold App.mu.
type Ride struct {
	cfg    *Config
	riders map[string]*Rider
	queue  []string
	rng    *rand.Rand

	// from the game
	seen   time.Time
	game   GameMsg
	bus    bool
	from   string
	to     string
	lastAt time.Time

	drive     float64 // 0-100, how well the driver is actually driving
	mood      float64 // 0-100, what the coach feels: votes plus driving
	lastJolt  time.Time
	lastCrash time.Time
	wearSeen  bool

	poll     *Poll
	nextPoll time.Time
	pending  *Prank // won the vote, about to happen
	fireAt   time.Time

	sign      string
	signUntil time.Time

	lastScream time.Time

	out func(string) // sends to the plugin
}

func newRide(cfg *Config, out func(string)) *Ride {
	return &Ride{
		cfg: cfg, riders: map[string]*Rider{}, out: out,
		rng:   rand.New(rand.NewSource(time.Now().UnixNano())),
		drive: 80, mood: 80,
	}
}

func (r *Ride) say(now time.Time, text string, d time.Duration) {
	r.sign, r.signUntil = strings.ToUpper(text), now.Add(d)
}

// ---- chat ----

func (r *Ride) chat(now time.Time, m ChatMsg) {
	text := strings.ToLower(strings.TrimSpace(m.Text))
	word, rest, _ := strings.Cut(text, " ")
	rest = strings.TrimSpace(rest)
	if rider := r.riders[m.UserID]; rider != nil {
		rider.Spoke = now
		rider.Name = m.Name
	}

	if m.Mod {
		switch word {
		case "!kick":
			r.kickName(strings.TrimPrefix(rest, "@"))
			return
		case "!pranks":
			if rest == "on" || rest == "off" {
				r.setPranks(rest == "on")
			}
			return
		case "!screams":
			if rest == "on" || rest == "off" {
				r.cfg.ScreamOn = rest == "on"
			}
			return
		}
	}

	if !r.bus {
		return // bus mode only
	}
	switch word {
	case "!board", "!ride":
		r.board(now, m)
	case "!leave":
		r.leave(m.UserID)
	case "!satisfied", "!happy", "!safe":
		r.vote(now, m, 1)
	case "!unsatisfied", "!unhappy", "!unsafe":
		r.vote(now, m, -1)
	case "!scream":
		r.scream(now, m.UserID)
	default:
		if r.poll != nil && r.seated(m.UserID) {
			if n, err := strconv.Atoi(strings.TrimPrefix(text, "!")); err == nil && n >= 1 && n <= len(r.poll.Options) {
				r.poll.Votes[m.UserID] = n - 1
			}
		}
	}
}

// scream plays the game's own passenger scream. It never touches the driving.
func (r *Ride) scream(now time.Time, id string) {
	x := r.riders[id]
	if !r.cfg.ScreamOn || x == nil || x.Seat < 0 || r.game.Paused ||
		now.Sub(r.lastScream) < screamGap || now.Sub(x.Scream) < screamEach {
		return
	}
	r.lastScream, x.Scream = now, now
	r.say(now, x.Name+" screams", 4*time.Second)
	r.out("scream")
}

func (r *Ride) seated(id string) bool {
	rider := r.riders[id]
	return rider != nil && rider.Seat >= 0
}

func (r *Ride) board(now time.Time, m ChatMsg) *Rider {
	if rider := r.riders[m.UserID]; rider != nil {
		return rider
	}
	rider := &Rider{ID: m.UserID, Name: m.Name, Color: m.Color, Seat: r.freeSeat(), Spoke: now}
	r.riders[m.UserID] = rider
	if rider.Seat < 0 {
		r.queue = append(r.queue, rider.ID)
		return rider
	}
	r.say(now, rider.Name+" boards", 4*time.Second)
	return rider
}

func (r *Ride) freeSeat() int {
	taken := [seatCount]bool{}
	for _, x := range r.riders {
		if x.Seat >= 0 {
			taken[x.Seat] = true
		}
	}
	// The mod numbers seats best view first, so early viewers sit where the
	// driver can see them.
	for i, t := range taken {
		if !t {
			return i
		}
	}
	return -1
}

func (r *Ride) leave(id string) {
	rider := r.riders[id]
	if rider == nil {
		return
	}
	delete(r.riders, id)
	if r.poll != nil {
		delete(r.poll.Votes, id)
	}
	for i, q := range r.queue {
		if q == id {
			r.queue = append(r.queue[:i], r.queue[i+1:]...)
			break
		}
	}
	// next in line gets the seat
	if rider.Seat >= 0 && len(r.queue) > 0 {
		r.riders[r.queue[0]].Seat = rider.Seat
		r.queue = r.queue[1:]
	}
}

func (r *Ride) kickName(name string) {
	for id, x := range r.riders {
		if strings.EqualFold(x.Name, name) {
			r.leave(id)
			return
		}
	}
}

func (r *Ride) vote(now time.Time, m ChatMsg, v int) {
	rider := r.board(now, m) // voting gets you a seat too
	if rider.Seat < 0 {
		return
	}
	rider.Vote, rider.Voted = v, now
}

func (r *Ride) setPranks(on bool) {
	r.cfg.PranksOn = on
	if !on {
		r.poll, r.pending = nil, nil
		r.out("release")
	}
}

// ---- game ----

func (r *Ride) gameMsg(now time.Time, m GameMsg) {
	switch m.T {
	case "bye":
		r.seen = time.Time{}
		r.setBus(now, false)
	case "job":
		if m.Job {
			r.from, r.to = m.From, m.To
		} else {
			r.from, r.to = "", ""
		}
	case "event":
		r.event(now, m)
	case "tel":
		r.telemetry(now, m)
	}
}

func (r *Ride) setBus(now time.Time, on bool) {
	if r.bus == on {
		return
	}
	r.bus = on
	r.poll, r.pending = nil, nil
	r.nextPoll = now.Add(r.cooldown(1))
	r.wearSeen = false
	if on {
		r.say(now, "Now boarding", 8*time.Second)
	}
}

func (r *Ride) hit(points float64) { r.drive = clamp(r.drive-points, 0, 100) }

func (r *Ride) event(now time.Time, m GameMsg) {
	switch m.ID {
	case "bus_job.completed", "bus_job.delivered":
		text := "Arrived"
		if m.Sat >= 0 {
			text = "Arrived. " + strconv.Itoa(int(math.Round(m.Sat*100))) + "% happy"
		}
		r.say(now, text, 15*time.Second)
	case "bus_job.cancelled":
		r.say(now, "Trip cancelled", 8*time.Second)
	case "player.fined":
		switch m.Offence {
		case "crash":
			r.crash(now)
		case "red_signal":
			r.hit(20)
			r.say(now, "That was a red light", 6*time.Second)
		case "wrong_way":
			r.hit(20)
			r.say(now, "Wrong way", 6*time.Second)
		case "speeding", "speeding_camera":
			r.hit(12)
			r.say(now, "Caught speeding", 6*time.Second)
		default:
			r.hit(8)
			r.say(now, "Driver got fined", 6*time.Second)
		}
	}
}

func (r *Ride) crash(now time.Time) {
	// The fine and the damage arrive separately for the same bump.
	if now.Sub(r.lastCrash) < 4*time.Second {
		return
	}
	r.lastCrash = now
	r.hit(30)
	r.say(now, "We hit something", 6*time.Second)
}

func (r *Ride) telemetry(now time.Time, m GameMsg) {
	prev := r.game
	r.game, r.seen = m, now
	r.setBus(now, m.Bus)
	dt := now.Sub(r.lastAt).Seconds()
	r.lastAt = now
	if !m.Bus || m.Paused || dt <= 0 || dt > 2 {
		r.wearSeen = false
		return
	}

	// distance; ignore teleports and garage visits
	if d := m.Odo - prev.Odo; d > 0 && d < 1 {
		for _, x := range r.riders {
			if x.Seat >= 0 {
				x.Km += d
			}
		}
	}

	// Damage jumping up means a collision. Normal wear is far slower.
	if r.wearSeen && m.Wear-prev.Wear > 0.004 {
		r.crash(now)
	}
	r.wearSeen = true

	// The game's own passengers complain at 6 m/s2; ours notice a bit sooner.
	g := math.Hypot(m.AX, m.AZ)
	if g > 3.2 && now.Sub(r.lastJolt) > 1500*time.Millisecond {
		r.lastJolt = now
		if g > 6 {
			r.hit(14)
			r.say(now, "Hold on tight", 3*time.Second)
		} else {
			r.hit(5)
		}
	}

	speeding := m.Limit > 1 && m.Speed > m.Limit*1.08+0.8
	switch {
	case speeding:
		r.hit(0.9 * dt)
	case m.Speed > 1.5 && now.Sub(r.lastJolt) > 4*time.Second:
		r.drive = clamp(r.drive+0.7*dt, 0, 100)
	}
}

// ---- every tick ----

// votes counts current safe and unsafe votes.
func (r *Ride) votes(now time.Time) (safe, unsafe int) {
	for _, x := range r.riders {
		if x.Vote != 0 && now.Sub(x.Voted) > voteLife {
			x.Vote = 0
		}
		if x.Seat < 0 {
			continue
		}
		switch x.Vote {
		case 1:
			safe++
		case -1:
			unsafe++
		}
	}
	return
}

func (r *Ride) targetMood(now time.Time) float64 {
	safe, unsafe := r.votes(now)
	if safe+unsafe == 0 {
		return r.drive
	}
	s, u := float64(safe), float64(unsafe)
	if r.drive >= 80 {
		u /= 2 // unsafe votes count half while the driving is clean
	}
	chat := 50 + 50*(s-u)/(s+u+1)
	return 0.6*chat + 0.4*r.drive
}

// level: 0 calm, 1 uneasy, 2 scared, 3 panicking
func (r *Ride) level() int {
	switch {
	case r.mood >= 60:
		return 0
	case r.mood >= 42:
		return 1
	case r.mood >= 25:
		return 2
	}
	return 3
}

// connected: the game stops sending while paused, so allow silence then.
func (r *Ride) connected(now time.Time) bool {
	return !r.seen.IsZero() && (r.game.Paused || now.Sub(r.seen) < 5*time.Second)
}

func (r *Ride) cooldown(level int) time.Duration {
	secs := map[int]float64{1: 80, 2: 55, 3: 35}[level]
	return time.Duration(secs * r.cfg.pace() * float64(time.Second))
}

func (r *Ride) tick(now time.Time, dt float64) {
	if r.bus && !r.connected(now) {
		r.setBus(now, false)
	}
	for id, x := range r.riders {
		if now.Sub(x.Spoke) > idleLimit {
			r.leave(id)
		}
	}
	if !r.bus || r.game.Paused {
		if r.poll != nil {
			r.poll.Ends = r.poll.Ends.Add(time.Duration(dt * float64(time.Second)))
		}
		return
	}

	// mood follows the target in a few seconds
	r.mood += (r.targetMood(now) - r.mood) * math.Min(1, dt/6)

	if r.pending != nil && now.After(r.fireAt) {
		p := r.pending
		r.pending = nil
		r.nextPoll = now.Add(r.cooldown(max(1, r.level())))
		r.fire(now, p)
	}
	if r.poll != nil && now.After(r.poll.Ends) {
		r.closePoll(now)
	}
	if r.poll == nil && r.pending == nil && r.cfg.PranksOn && r.level() > 0 &&
		now.After(r.nextPoll) && r.game.Speed > minPrankMps && r.seatedCount() > 0 {
		r.openPoll(now)
	}
}

// npcSeats is one bit per occupied seat. A truck only has the one next to the driver.
func (r *Ride) npcSeats() (bits uint64) {
	if !r.bus {
		return 0
	}
	for _, x := range r.riders {
		if x.Seat >= 0 {
			if !r.game.Coach {
				return 1
			}
			bits |= 1 << x.Seat
		}
	}
	return bits
}

func (r *Ride) seatedCount() (n int) {
	for _, x := range r.riders {
		if x.Seat >= 0 {
			n++
		}
	}
	return
}

func (r *Ride) openPoll(now time.Time) {
	pool := []*Prank{}
	for i := range pranks {
		if pranks[i].Level <= r.level() && r.cfg.Pranks[pranks[i].ID] {
			pool = append(pool, &pranks[i])
		}
	}
	if len(pool) == 0 {
		return
	}
	r.rng.Shuffle(len(pool), func(i, j int) { pool[i], pool[j] = pool[j], pool[i] })
	// nastiest first, so the worse the mood the worse the options
	sort.SliceStable(pool, func(i, j int) bool { return pool[i].Level > pool[j].Level })
	n := min(3, len(pool))
	opts := pool[:n]
	if n == 3 && len(pool) > 3 {
		opts = []*Prank{pool[0], pool[1], pool[2+r.rng.Intn(len(pool)-2)]}
	}
	r.poll = &Poll{Options: opts, Votes: map[string]int{}, Ends: now.Add(pollTime)}
}

func (r *Ride) closePoll(now time.Time) {
	counts := r.poll.counts()
	best := []int{}
	top := 0
	for i, c := range counts {
		if c > top {
			top, best = c, []int{i}
		} else if c == top && c > 0 {
			best = append(best, i)
		}
	}
	opts := r.poll.Options
	r.poll = nil
	if top == 0 {
		r.nextPoll = now.Add(r.cooldown(max(1, r.level())))
		return
	}
	r.pending = opts[best[r.rng.Intn(len(best))]]
	r.fireAt = now.Add(warnTime)
}

func (p *Poll) counts() []int {
	c := make([]int, len(p.Options))
	for _, v := range p.Votes {
		c[v]++
	}
	return c
}

func (r *Ride) fire(now time.Time, p *Prank) {
	r.say(now, p.Sign, 5*time.Second)
	for _, x := range p.Press {
		v := x.Value
		if x.Control == "steering" && r.rng.Intn(2) == 0 {
			v = -v
		}
		r.out("press " + x.Control + " " + strconv.Itoa(x.HoldMs) + " " +
			strconv.FormatFloat(v, 'f', 3, 64) + " " + strconv.Itoa(x.DelayMs))
	}
}

func clamp(v, lo, hi float64) float64 { return math.Max(lo, math.Min(hi, v)) }
