package main

// Press is one control the plugin holds for a moment.
type Press struct {
	Control string
	HoldMs  int
	Value   float64
	DelayMs int
}

// Prank is something passengers can vote for.
type Prank struct {
	ID    string  `json:"id"`
	Name  string  `json:"name"`  // shown in the poll
	Sign  string  `json:"sign"`  // shown on the LED sign while it happens
	Level int     `json:"level"` // 1 = uneasy, 2 = scared, 3 = panicking
	Risky bool    `json:"risky"` // can cause a crash, off by default
	Press []Press `json:"-"`
}

// Control names must exist in CONTROLS in plugin.cpp. Use each control once per
// prank: the plugin keeps one timer per control.
var pranks = []Prank{
	{ID: "horn", Name: "Lean on the horn", Sign: "WHO TOUCHED THE HORN", Level: 1, Press: []Press{{"horn", 1800, 1, 0}}},
	{ID: "wipers", Name: "Fiddle with the wipers", Sign: "WIPERS. NO REASON.", Level: 1, Press: []Press{{"wipers", 120, 1, 0}}},
	{ID: "radio", Name: "Change the station", Sign: "CHANGING THE STATION", Level: 1, Press: []Press{{"radionext", 120, 1, 0}}},
	{ID: "hazards", Name: "Hit the hazard lights", Sign: "HAZARDS ON", Level: 1, Press: []Press{{"flasher4way", 120, 1, 0}}},
	{ID: "flash", Name: "Flash the traffic", Sign: "FLASHING EVERYONE", Level: 1, Press: []Press{{"lighthorn", 1500, 1, 0}}},

	{ID: "shoulder", Name: "Tap the driver's shoulder", Sign: "EXCUSE ME DRIVER", Level: 2, Press: []Press{{"lookleft", 1500, 1, 0}}},
	{ID: "lights", Name: "Play with the headlights", Sign: "WHO DID THE LIGHTS", Level: 2, Press: []Press{{"light", 120, 1, 0}}},
	{ID: "drone", Name: "Watch from above", Sign: "OUT OF BODY EXPERIENCE", Level: 2, Press: []Press{{"cam3", 120, 1, 0}, {"cam1", 120, 1, 4000}}},
	{ID: "cord", Name: "Pull the stop cord", Sign: "STOP REQUESTED", Level: 2, Press: []Press{{"abackward", 900, 0.45, 0}}},

	{ID: "engine", Name: "Turn the engine off", Sign: "ENGINE OFF", Level: 3, Risky: true, Press: []Press{{"engine", 150, 1, 0}}},
	{ID: "brake", Name: "Stamp on the brake", Sign: "EMERGENCY BRAKE", Level: 3, Risky: true, Press: []Press{{"abackward", 1600, 0.9, 0}}},
	{ID: "wheel", Name: "Grab the wheel", Sign: "LET GO OF THE WHEEL", Level: 3, Risky: true, Press: []Press{{"steering", 500, 0.12, 0}}},
}

func findPrank(id string) *Prank {
	for i := range pranks {
		if pranks[i].ID == id {
			return &pranks[i]
		}
	}
	return nil
}
