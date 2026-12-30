package main

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"
)

type rig struct {
	*Ride
	now  time.Time
	sent []string
	odo  float64
}

func newRig(t *testing.T) *rig {
	g := &rig{now: time.Unix(1_800_000_000, 0), odo: 100}
	cfg := loadConfig(t.TempDir() + "/c.json")
	cfg.PranksOn = true
	g.Ride = newRide(cfg, func(s string) { g.sent = append(g.sent, s) })
	return g
}

// drive runs the ride for d, calling f to adjust each packet.
func (g *rig) run(d time.Duration, f func(*GameMsg)) {
	for end := g.now.Add(d); g.now.Before(end); {
		g.now = g.now.Add(100 * time.Millisecond)
		m := GameMsg{T: "tel", Bus: true, Job: true, Speed: 20, Limit: 25, Sat: -1}
		if f != nil {
			f(&m)
		}
		g.odo += m.Speed * 0.1 / 1000
		m.Odo = g.odo
		g.gameMsg(g.now, m)
		g.tick(g.now, 0.1)
	}
}

func (g *rig) say_(id, text string) {
	g.chat(g.now, ChatMsg{UserID: id, Name: "user" + id, Text: text})
}

func TestBusModeOnly(t *testing.T) {
	g := newRig(t)
	truck := func(m *GameMsg) { m.Bus, m.Job = false, false }
	g.run(2*time.Second, truck)
	g.say_("1", "!board")
	if len(g.riders) != 0 {
		t.Fatal("boarded while driving a truck")
	}
	g.run(time.Second, nil)
	g.say_("1", "!board")
	if !g.seated("1") {
		t.Fatal("could not board a coach")
	}
	// scared coach, then swap to a truck: nothing may fire
	g.drive = 0
	g.say_("1", "!unsafe")
	for i := 0; i < 40; i++ {
		g.say_("1", "!unsafe")
		g.run(10*time.Second, truck)
	}
	if g.poll != nil || len(g.sent) != 0 {
		t.Fatalf("truck got pranked: %v", g.sent)
	}
}

func TestSafeRideStaysQuiet(t *testing.T) {
	g := newRig(t)
	g.run(time.Second, nil)
	for i := 0; i < 5; i++ {
		g.say_(fmt.Sprint(i), "!safe")
	}
	g.run(10*time.Minute, nil)
	if len(g.sent) != 0 || g.level() != 0 {
		t.Fatalf("level %d, sent %v", g.level(), g.sent)
	}
}

func TestUnsafeVotesLeadToPrank(t *testing.T) {
	g := newRig(t)
	g.run(time.Second, nil)
	for i := 0; i < 5; i++ {
		g.say_(fmt.Sprint(i), "!unsafe")
	}
	for i := 0; g.poll == nil; i++ {
		if i > 300 {
			t.Fatal("no poll opened")
		}
		g.run(time.Second, nil)
	}
	want := g.poll.Options[1]
	for i := 0; i < 3; i++ {
		g.say_(fmt.Sprint(i), "2")
	}
	g.say_("3", "1")
	g.say_("nobody", "1") // not aboard
	if c := g.poll.counts(); c[0] != 1 || c[1] != 3 {
		t.Fatalf("counts %v", c)
	}
	g.run(pollTime+warnTime+time.Second, nil)
	if len(g.sent) != len(want.Press) || !strings.HasPrefix(g.sent[0], "press "+want.Press[0].Control+" ") {
		t.Fatalf("want %s, sent %v", want.ID, g.sent)
	}
}

func TestKillSwitchAndPause(t *testing.T) {
	g := newRig(t)
	g.run(time.Second, nil)
	g.say_("1", "!unsafe")
	g.setPranks(false)
	for i := 0; i < 20; i++ {
		g.say_("1", "!unsafe")
		g.run(30*time.Second, nil)
	}
	if len(g.sent) != 1 || g.sent[0] != "release" || g.poll != nil {
		t.Fatalf("sent %v", g.sent)
	}
	g.setPranks(true)
	for g.poll == nil {
		g.say_("1", "!unsafe")
		g.run(time.Second, nil)
	}
	left := g.poll.Ends.Sub(g.now)
	g.run(time.Minute, func(m *GameMsg) { m.Paused = true })
	if g.poll == nil || (g.poll.Ends.Sub(g.now)-left).Abs() > time.Second {
		t.Fatal("poll ran on while paused")
	}
}

func TestDrivingScore(t *testing.T) {
	g := newRig(t)
	g.run(10*time.Second, nil)
	before := g.drive
	g.run(100*time.Millisecond, func(m *GameMsg) { m.AZ = 7 })
	if before-g.drive != 14 {
		t.Fatalf("hard brake cost %v", before-g.drive)
	}
	g.drive = 90
	g.run(100*time.Millisecond, func(m *GameMsg) { m.Wear = 0.02 })
	g.event(g.now, GameMsg{ID: "player.fined", Offence: "crash"}) // same crash, not counted twice
	if g.drive != 60 {
		t.Fatalf("crash left %v", g.drive)
	}
}

func TestFullCoachQueues(t *testing.T) {
	g := newRig(t)
	g.run(time.Second, nil)
	for i := 0; i < seatCount+2; i++ {
		g.say_(fmt.Sprint(i), "!board")
	}
	if g.seatedCount() != seatCount || len(g.queue) != 2 {
		t.Fatal(g.seatedCount(), g.queue)
	}
	g.say_("0", "!leave")
	if !g.seated("48") || g.seated("49") || len(g.queue) != 1 {
		t.Fatal("queue did not move up in order")
	}
}

func TestModCommands(t *testing.T) {
	g := newRig(t)
	g.run(time.Second, nil)
	g.say_("1", "!board")
	g.say_("2", "!kick user1")
	g.say_("2", "!pranks off")
	if !g.seated("1") || !g.cfg.PranksOn {
		t.Fatal("viewer used a mod command")
	}
	g.chat(g.now, ChatMsg{UserID: "9", Name: "mod", Text: "!kick @User1", Mod: true})
	if g.seated("1") {
		t.Fatal("mod could not kick")
	}
}

func TestTwitchSession(t *testing.T) {
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	defer ln.Close()
	pong := make(chan string, 1)
	go func() {
		c, _ := ln.Accept()
		in := bufio.NewScanner(c)
		for in.Scan() {
			switch {
			case strings.HasPrefix(in.Text(), "JOIN"):
				fmt.Fprint(c, "@room-id=1 :tmi.twitch.tv ROOMSTATE #ding\r\n",
					"@badges=moderator/1;color=#FF0000;display-name=Moss;user-id=77 :moss!moss@moss.tmi.twitch.tv PRIVMSG #ding :!kick a :) b\r\n",
					"@target-user-id=88 :tmi.twitch.tv CLEARCHAT #ding :troll\r\n",
					"PING :tmi.twitch.tv\r\n")
			case strings.HasPrefix(in.Text(), "PONG"):
				pong <- in.Text()
			}
		}
	}()
	msgs, bans := make(chan ChatMsg, 1), make(chan string, 1)
	tw := &Twitch{addr: "plain:" + ln.Addr().String(), onMsg: func(m ChatMsg) { msgs <- m }, onBan: func(s string) { bans <- s }, status: func(string) {}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go tw.run(ctx, "ding")
	want := ChatMsg{UserID: "77", Name: "Moss", Color: "#FF0000", Text: "!kick a :) b", Mod: true}
	if m := <-msgs; m != want {
		t.Fatalf("%+v", m)
	}
	if b := <-bans; b != "88" {
		t.Fatal(b)
	}
	if p := <-pong; p != "PONG :tmi.twitch.tv" {
		t.Fatal(p)
	}
}

func TestNpcSeats(t *testing.T) {
	g := newRig(t)
	g.run(time.Second, nil) // truck test: bus on, not a coach
	if g.npcSeats() != 0 {
		t.Fatal("NPC with nobody aboard")
	}
	g.say_("1", "!board")
	if g.npcSeats() != 1 {
		t.Fatalf("truck: %x", g.npcSeats())
	}
	g.run(time.Second, func(m *GameMsg) { m.Coach = true })
	if g.npcSeats() != 1<<g.riders["1"].Seat {
		t.Fatalf("coach: %x, seat %d", g.npcSeats(), g.riders["1"].Seat)
	}
	g.say_("1", "!leave")
	if g.npcSeats() != 0 {
		t.Fatal("NPC stayed after !leave")
	}
}

func TestScream(t *testing.T) {
	g := newRig(t)
	g.run(time.Second, nil)
	g.say_("1", "!scream") // not aboard
	g.say_("1", "!board")
	g.say_("2", "!board")
	if len(g.sent) != 0 {
		t.Fatal("screamed from outside the coach")
	}
	g.say_("1", "!scream")
	g.say_("2", "!scream") // too soon after 1
	g.run(5*time.Second, nil)
	g.say_("1", "!scream") // 1 has to wait longer
	g.say_("2", "!scream")
	if len(g.sent) != 2 {
		t.Fatalf("sent %v", g.sent)
	}
	g.cfg.ScreamOn = false
	g.run(time.Minute, nil)
	g.say_("1", "!scream")
	if len(g.sent) != 2 {
		t.Fatal("screamed while turned off")
	}
}

func TestRatingWords(t *testing.T) {
	g := newRig(t)
	g.run(time.Second, nil)
	for i, w := range []string{"!satisfied", "!happy", "!safe", "!unsatisfied", "!unhappy", "!unsafe"} {
		g.say_(fmt.Sprint(i), w)
	}
	if s, u := g.votes(g.now); s != 3 || u != 3 {
		t.Fatal(s, u)
	}
}

func TestPranksStartOff(t *testing.T) {
	if c := loadConfig(t.TempDir() + "/none.json"); c.PranksOn || !c.ScreamOn {
		t.Fatalf("%+v", c)
	}
}
