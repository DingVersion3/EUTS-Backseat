package main

import (
	_ "embed"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
)

// One-click setup: puts the plugin, the mod and this app where the game expects them.

//go:embed plugin.bin
var pluginDLL []byte

const (
	gameFolder = "Euro Truck Simulator 2"
	modName    = "backseat.scs"
	oldTestMod = "backseat_npc_test" // the unpacked mod from before there was an installer
)

// waitingPage goes into OBS. It shows the overlay as soon as the app is up, so it
// doesn't matter whether OBS or the game starts first.
const waitingPage = `<!doctype html>
<meta charset="utf-8">
<title>Backseat overlay</title>
<script>
const app = 'http://127.0.0.1:4747';
function look() {
  const dot = new Image();
  dot.onload = () => location.replace(app + '/overlay');
  dot.onerror = () => setTimeout(look, 2000);
  dot.src = app + '/web/dot.svg?' + Date.now();
}
look();
</script>
`

type Setup struct {
	mu     sync.Mutex
	home   string  // where the app keeps its own files
	docs   string  // the user's Documents folder
	busy   bool    // installing right now
	done   float64 // 0 to 1
	failed string
}

// SetupView is what the panel shows.
type SetupView struct {
	State string  `json:"state"` // nogame, nodlc, new, old, busy, ready
	Game  string  `json:"game"`
	Done  float64 `json:"done"`
	Error string  `json:"error"`
}

func newSetup() *Setup {
	return &Setup{home: appHome(), docs: documentsFolder()}
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

func isGame(dir string) bool {
	return dir != "" && exists(filepath.Join(dir, "bin", "win_x64", "eurotrucks2.exe"))
}

var libraryPath = regexp.MustCompile(`"path"\s+"([^"]+)"`)

// findGame looks through every Steam library.
func findGame() string {
	for _, steam := range steamFolders() {
		libs := []string{steam}
		if b, err := os.ReadFile(filepath.Join(steam, "steamapps", "libraryfolders.vdf")); err == nil {
			for _, g := range libraryPath.FindAllStringSubmatch(string(b), -1) {
				libs = append(libs, strings.ReplaceAll(g[1], `\\`, `\`))
			}
		}
		for _, l := range libs {
			if d := filepath.Join(l, "steamapps", "common", gameFolder); isGame(d) {
				return d
			}
		}
	}
	return ""
}

// stamp changes when the game updates the files the mod is made from.
func stamp(game string) string {
	s := version
	for _, f := range []string{"dlc_bus.scs", "def.scs"} {
		if i, err := os.Stat(filepath.Join(game, f)); err == nil {
			s += fmt.Sprintf(" %d-%d", i.Size(), i.ModTime().Unix())
		}
	}
	return s
}

func (s *Setup) pluginPath(game string) string {
	return filepath.Join(game, "bin", "win_x64", "plugins", "backseat.dll")
}
func (s *Setup) modPath() string {
	return filepath.Join(s.docs, gameFolder, "mod", modName)
}
func (s *Setup) overlayPath() string { return filepath.Join(s.home, "Backseat overlay.html") }

func (s *Setup) view(cfg *Config) SetupView {
	s.mu.Lock()
	defer s.mu.Unlock()
	v := SetupView{Game: cfg.Game, Done: s.done, Error: s.failed}
	switch {
	case s.busy:
		v.State = "busy"
	case !isGame(cfg.Game):
		v.State = "nogame"
	case !exists(filepath.Join(cfg.Game, "dlc_bus.scs")):
		v.State = "nodlc"
	case !exists(s.pluginPath(cfg.Game)) || !exists(s.modPath()):
		v.State = "new"
	case cfg.Installed != stamp(cfg.Game):
		v.State = "old"
	default:
		v.State = "ready"
	}
	return v
}

var errGameOpen = errors.New("ETS2 is open. Close it, then try again.")

// install does everything. It returns what to remember as installed.
func (s *Setup) install(game string) (string, error) {
	if gameIsOpen(game) {
		return "", errGameOpen
	}
	progress := func(from, to float64) func(float64) {
		return func(p float64) { s.mu.Lock(); s.done = from + (to-from)*p; s.mu.Unlock() }
	}
	mark := stamp(game)
	files, err := makeMod(game, progress(0, .6))
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(s.modPath()), 0o755); err != nil {
		return "", err
	}
	if err := writeMod(s.modPath(), files, progress(.6, .97)); err != nil {
		return "", fmt.Errorf("couldn't write the mod: %w", err)
	}
	_ = os.RemoveAll(filepath.Join(filepath.Dir(s.modPath()), oldTestMod))

	plugin := s.pluginPath(game)
	if err := os.MkdirAll(filepath.Dir(plugin), 0o755); err != nil {
		return "", err
	}
	if err := os.WriteFile(plugin, pluginDLL, 0o644); err != nil {
		return "", fmt.Errorf("couldn't add the plugin: %w", err)
	}
	if err := os.MkdirAll(s.home, 0o755); err != nil {
		return "", err
	}
	if err := os.WriteFile(s.overlayPath(), []byte(waitingPage), 0o644); err != nil {
		return "", err
	}
	if err := s.keepApp(); err != nil {
		return "", fmt.Errorf("couldn't copy the app: %w", err)
	}
	return mark, nil
}

func (s *Setup) appPath() string { return filepath.Join(s.home, "backseat.exe") }

// keepApp copies this program to a fixed place, where the plugin starts it with the game.
func (s *Setup) keepApp() error {
	me, err := os.Executable()
	if err != nil {
		return err
	}
	if a, err := os.Stat(me); err == nil {
		if b, err := os.Stat(s.appPath()); err == nil && os.SameFile(a, b) {
			return nil
		}
	}
	in, err := os.Open(me)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := s.appPath() + ".new"
	out, err := os.Create(tmp)
	if err != nil {
		return err
	}
	if _, err = io.Copy(out, in); err == nil {
		err = out.Close()
	} else {
		out.Close()
	}
	if err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, s.appPath())
}

// uninstall takes out what install put in. The settings stay.
func (s *Setup) uninstall(game string) error {
	if gameIsOpen(game) {
		return errGameOpen
	}
	for _, p := range []string{s.pluginPath(game), s.modPath(), s.overlayPath()} {
		if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	_ = os.Remove(s.appPath()) // fails if this is the copy that's running, which is harmless
	return nil
}

// startSetup runs install in the background; the panel follows along.
func (a *App) startSetup() {
	a.mu.Lock()
	game := a.cfg.Game
	a.mu.Unlock()
	a.setup.mu.Lock() // never while waiting for a.mu, view locks them the other way round
	defer a.setup.mu.Unlock()
	if a.setup.busy {
		return
	}
	a.setup.busy, a.setup.done, a.setup.failed = true, 0, ""
	go func() {
		mark, err := a.setup.install(game)
		a.mu.Lock()
		if err == nil {
			a.cfg.Installed = mark
			err = a.cfg.save()
		}
		a.mu.Unlock()
		a.setup.mu.Lock()
		a.setup.busy = false
		if err != nil {
			a.setup.failed = err.Error()
		}
		a.setup.mu.Unlock()
	}()
}
