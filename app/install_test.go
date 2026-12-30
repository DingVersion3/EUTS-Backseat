package main

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"testing"
)

// The mod and the plugin must agree on which index count belongs to which seat.
func TestSeatNumbersMatchPlugin(t *testing.T) {
	b, err := os.ReadFile("../plugin/npc.h")
	if err != nil {
		t.Skip(err)
	}
	inPlugin := map[int]int{}
	for _, g := range regexp.MustCompile(`\{(\d+), (\d+)\}`).FindAllStringSubmatch(string(b), -1) {
		id, _ := strconv.Atoi(g[1])
		inPlugin[id], _ = strconv.Atoi(g[2])
	}
	n := 0
	for seat, ids := range npcIDs {
		for _, id := range ids {
			n++
			if got, ok := inPlugin[int(id)]; !ok || got != seat {
				t.Errorf("%d is seat %d here but %d in npc.h", id, seat, got)
			}
		}
	}
	if n != len(inPlugin) {
		t.Errorf("%d parts here, %d in npc.h", n, len(inPlugin))
	}
}

func TestFindsGameInAnyLibrary(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	steam := filepath.Join(home, ".steam", "steam", "steamapps")
	lib := filepath.Join(home, "games")
	want := filepath.Join(lib, "steamapps", "common", gameFolder)
	os.MkdirAll(steam, 0o755)
	os.WriteFile(filepath.Join(steam, "libraryfolders.vdf"), []byte("\"0\" { \"path\"\t\t\""+lib+"\" }"), 0o644)
	if got := findGame(); got != "" {
		t.Fatalf("found %q before it exists", got)
	}
	os.MkdirAll(filepath.Join(want, "bin", "win_x64"), 0o755)
	os.WriteFile(filepath.Join(want, "bin", "win_x64", "eurotrucks2.exe"), nil, 0o644)
	if got := findGame(); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestPassengerRowsShareOneCrowd(t *testing.T) {
	group := func(row string) string {
		return "mover_model_group : mover.bus.pass." + row + "\r\n{\r\n\tdesc_tags[]: bus\r\n\tdesc_tags[]: seat\r\n\r\n\tanim_tags[]: bus\r\n}\r\n"
	}
	out := oneCrowd([]byte(group("medium") + group("low")))
	if n := bytes.Count(out, []byte("desc_tags[]: seat\n\tdesc_tags[]: high\n")); n != 2 {
		t.Fatalf("changed %d rows:\n%s", n, out)
	}
}
