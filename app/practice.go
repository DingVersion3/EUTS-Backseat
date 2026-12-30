package main

import (
	"fmt"
	"math"
	"math/rand"
	"time"
)

var practiceNames = []string{"gravelpit", "MossyKettle", "tollboothtim", "Quillfeather", "nine_volt_nan", "BusStopBarb",
	"lugnutlou", "Saffron_Skies", "pothole_pete", "wobblecart", "HexnutHana", "midnightferry", "TunaMeltdown", "overpassowl",
	"KerbCrawlr", "dieselduck", "PramCaptain", "sleepylayby", "roundabout_ron", "CoachPotato", "glovebox_gwen", "tarmacterry"}

var practiceColors = []string{"#FF7F50", "#1E90FF", "#9ACD32", "#FF69B4", "#DAA520", "#8A2BE2", "#00FF7F", "#B22222", "#5F9EA0", ""}

// practice fakes a drive and a chat so the overlay can be set up without the game.
func (a *App) practice(stop <-chan struct{}) {
	a.mu.Lock()
	a.ride.gameMsg(time.Now(), GameMsg{T: "job", Job: true, From: "Copenhagen", To: "Trelleborg"})
	a.mu.Unlock()
	start := time.Now()
	odo, wear := 1000.0, 0.01
	boarded := 0
	tick := time.NewTicker(66 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-stop:
			a.mu.Lock()
			for i := range practiceNames {
				a.ride.leave(fmt.Sprintf("practice-%d", i))
			}
			a.ride.gameMsg(time.Now(), GameMsg{T: "bye"})
			a.ride.gameMsg(time.Now(), GameMsg{T: "job"})
			a.mu.Unlock()
			return
		case <-tick.C:
		}
		s := time.Since(start).Seconds()
		speed := 23 + 4*math.Sin(s/9)
		odo += speed * 0.066 / 1000
		ax, az := 1.3*math.Sin(s/3), 0.5*math.Sin(s/5)
		if int(s)%14 == 13 { // the practice driver is not very good
			az = 6.8
		}
		a.mu.Lock()
		now := time.Now()
		a.ride.gameMsg(now, GameMsg{T: "tel", Bus: true, Job: true, Speed: speed, Limit: 25, AX: ax, AZ: az, Odo: odo, Wear: wear, Sat: -1})
		if boarded < len(practiceNames) && s > float64(boarded)*0.7 {
			a.ride.chat(now, practiceMsg(boarded, "!board"))
			boarded++
		} else if rand.Intn(9) == 0 && boarded > 0 {
			lines := []string{"!unsatisfied", "!satisfied", "!satisfied", "!scream", "1", "2", "3"}
			a.ride.chat(now, practiceMsg(rand.Intn(boarded), lines[rand.Intn(len(lines))]))
		}
		a.mu.Unlock()
	}
}

func practiceMsg(i int, text string) ChatMsg {
	return ChatMsg{UserID: fmt.Sprintf("practice-%d", i), Name: practiceNames[i], Color: practiceColors[i%len(practiceColors)], Text: text}
}
