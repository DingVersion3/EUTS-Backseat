package main

import (
	"bufio"
	"context"
	"crypto/tls"
	"fmt"
	"math/rand"
	"net"
	"strings"
	"time"
)

// Twitch reads chat anonymously. No login, no token, and it can't send anything.
type Twitch struct {
	addr   string // host:port; "plain:host:port" skips TLS (tests)
	onMsg  func(ChatMsg)
	onBan  func(userID string)
	status func(string)
}

// run keeps the connection up until ctx is cancelled.
func (t *Twitch) run(ctx context.Context, channel string) {
	wait := time.Second
	for ctx.Err() == nil {
		t.status("connecting")
		started := time.Now()
		err := t.session(ctx, channel)
		if ctx.Err() != nil {
			return
		}
		if time.Since(started) > time.Minute {
			wait = time.Second
		}
		t.status(fmt.Sprintf("lost: %v", err))
		select {
		case <-ctx.Done():
		case <-time.After(wait):
		}
		wait = min(wait*2, 30*time.Second)
	}
}

func (t *Twitch) session(ctx context.Context, channel string) error {
	d := &net.Dialer{Timeout: 10 * time.Second}
	var conn net.Conn
	var err error
	if plain, ok := strings.CutPrefix(t.addr, "plain:"); ok {
		conn, err = d.DialContext(ctx, "tcp", plain)
	} else {
		conn, err = (&tls.Dialer{NetDialer: d}).DialContext(ctx, "tcp", t.addr)
	}
	if err != nil {
		return err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()

	fmt.Fprintf(conn, "CAP REQ :twitch.tv/tags twitch.tv/commands\r\nNICK justinfan%d\r\nJOIN #%s\r\n", 10000+rand.Intn(80000), channel)
	in := bufio.NewScanner(conn)
	in.Buffer(make([]byte, 0, 16*1024), 64*1024)
	for {
		// Twitch pings about every 5 minutes, so longer silence means a dead line.
		conn.SetReadDeadline(time.Now().Add(7 * time.Minute))
		if !in.Scan() {
			if in.Err() != nil {
				return in.Err()
			}
			return fmt.Errorf("connection closed")
		}
		tags, cmd, args := parseIRC(in.Text())
		switch cmd {
		case "PING":
			fmt.Fprintf(conn, "PONG :%s\r\n", last(args))
		case "ROOMSTATE":
			t.status("connected") // only sent for a channel that exists
		case "RECONNECT":
			return fmt.Errorf("Twitch asked us to reconnect")
		case "CLEARCHAT":
			if id := tags["target-user-id"]; id != "" {
				t.onBan(id) // banned or timed out
			}
		case "PRIVMSG":
			if tags["user-id"] == "" || len(args) < 2 {
				continue
			}
			badges := "," + tags["badges"]
			t.onMsg(ChatMsg{
				UserID: tags["user-id"], Name: tags["display-name"], Color: tags["color"], Text: args[1],
				Mod: strings.Contains(badges, ",broadcaster/") || strings.Contains(badges, ",moderator/"),
			})
		}
	}
}

// parseIRC splits "@tags :prefix CMD arg arg :last arg".
func parseIRC(line string) (tags map[string]string, cmd string, args []string) {
	tags = map[string]string{}
	if strings.HasPrefix(line, "@") {
		var raw string
		raw, line, _ = strings.Cut(line[1:], " ")
		for _, kv := range strings.Split(raw, ";") {
			k, v, _ := strings.Cut(kv, "=")
			tags[k] = v
		}
	}
	if strings.HasPrefix(line, ":") {
		_, line, _ = strings.Cut(line, " ")
	}
	head, tail, hasTail := strings.Cut(line, " :")
	f := strings.Fields(head)
	if len(f) == 0 {
		return tags, "", nil
	}
	args = f[1:]
	if hasTail {
		args = append(args, tail)
	}
	return tags, f[0], args
}

func last(a []string) string {
	if len(a) == 0 {
		return ""
	}
	return a[len(a)-1]
}
