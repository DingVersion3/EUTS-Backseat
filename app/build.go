package main

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"fmt"
	"hash/crc32"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Makes the Backseat mod out of the player's own ETS2 and Coaches DLC files, so no
// game art is ever shared. It changes two things:
//   - every coach's carpet and curtain models get extra parts: one of the DLC's own
//     passengers sitting in each seat, which the plugin hides until a viewer boards
//   - the game's own coach passengers become invisible, so every seat is free

const (
	closeups = "asset/character/human/traveller/closeups/"
	coachDir = "vehicle/bus/"
	nearRow  = 10 // seats close enough to the driver to get the detailed model
	frontHas = 16 // seats 0-15 ride on the carpet, the rest on the curtains
)

type coach struct {
	code, truck    string // 121h4, man.lions_24
	inside, facing string // interior seen from inside and outside
	cabin, seats   string // seats is only there to find seats without a marker
}

var coaches = []coach{
	{"121h4", "man.lions_24", "man_lions_24/interior/model/standard_121h4_int", "man_lions_24/interior/model/standard_121h4", "man_lions_24/cabin/cab_121h4", "man_lions_24/accessory/p_seats/fabric_121h4_int"},
	{"139h6", "man.lions_24", "man_lions_24/interior/model/standard_139h6_int", "man_lions_24/interior/model/standard_139h6", "man_lions_24/cabin/cab_139h6", "man_lions_24/accessory/p_seats/fabric_139h6_int"},
	{"129h4", "scania.touring_23", "scania_touring_23/interior/model/standard_129h4_int", "scania_touring_23/interior/standard_129h4", "scania_touring_23/cabin/cab_129h4", "scania_touring_23/accessory/p_seats/seats_fabric_129h4_int"},
	{"137h6", "scania.touring_23", "scania_touring_23/interior/model/standard_137h6_int", "scania_touring_23/interior/standard_137h6", "scania_touring_23/cabin/cab_137h6", "scania_touring_23/accessory/p_seats/seats_fabric_137h6_int"},
	{"143d6", "volvo.9700_23", "volvo_9700_23/interior/model/standard_143d6_int", "volvo_9700_23/interior/model/standard_143d6", "volvo_9700_23/cabin/cab_143d6", ""},
}

// ---- who sits where ----

type person struct {
	model         string
	variant, look int
	pose          int
	when          float64
}

// One person per seat: model, face, outfit, sitting animation, moment in it.
var cast = [seatCount]person{
	{"m_casual_02", 2, 1, 1, 0.3062},
	{"f_casual_06", 4, 0, 3, 0.7988},
	{"m_casual_05", 1, 0, 4, 0.6268},
	{"f_casual_09", 3, 1, 5, 0.7211},
	{"m_casual_08", 0, 0, 6, 0.3093},
	{"f_casual_10", 3, 2, 1, 0.4838},
	{"f_casual_11", 3, 0, 3, 0.7201},
	{"m_casual_02", 3, 3, 4, 0.0810},
	{"f_casual_06", 1, 0, 5, 0.6006},
	{"m_casual_05", 2, 0, 6, 0.9236},
	{"f_casual_09", 2, 1, 1, 0.0318},
	{"m_casual_08", 5, 0, 2, 0.7406},
	{"f_casual_10", 0, 2, 4, 0.3438},
	{"f_casual_11", 0, 1, 5, 0.2502},
	{"m_casual_02", 1, 4, 6, 0.6510},
	{"f_casual_06", 0, 0, 1, 0.1456},
	{"m_casual_05", 4, 2, 2, 0.9791},
	{"f_casual_09", 0, 1, 4, 0.6383},
	{"m_casual_08", 4, 0, 5, 0.8017},
	{"f_casual_10", 4, 1, 6, 0.3342},
	{"f_casual_11", 1, 1, 1, 0.2071},
	{"m_casual_02", 7, 2, 2, 0.9813},
	{"f_casual_06", 2, 0, 4, 0.5640},
	{"m_casual_05", 5, 1, 5, 0.1328},
	{"f_casual_09", 4, 0, 6, 0.8965},
	{"m_casual_08", 9, 0, 1, 0.4138},
	{"f_casual_10", 3, 1, 3, 0.1688},
	{"f_casual_11", 4, 1, 4, 0.3730},
	{"m_casual_02", 5, 3, 5, 0.0588},
	{"f_casual_06", 3, 0, 6, 0.4206},
	{"m_casual_05", 6, 2, 1, 0.1412},
	{"f_casual_09", 2, 0, 3, 0.9220},
	{"m_casual_08", 8, 0, 4, 0.6204},
	{"f_casual_10", 2, 0, 5, 0.1693},
	{"f_casual_11", 0, 0, 6, 0.5222},
	{"m_casual_02", 5, 1, 1, 0.9601},
	{"f_casual_06", 4, 0, 3, 0.6888},
	{"m_casual_05", 0, 1, 4, 0.3177},
	{"f_casual_09", 1, 1, 5, 0.2740},
	{"m_casual_08", 7, 0, 6, 0.4701},
	{"f_casual_10", 1, 0, 1, 0.9019},
	{"f_casual_11", 3, 1, 3, 0.1126},
	{"m_casual_02", 8, 2, 4, 0.8221},
	{"f_casual_06", 1, 0, 5, 0.5318},
	{"m_casual_05", 7, 0, 6, 0.1794},
	{"f_casual_09", 1, 0, 1, 0.9371},
	{"m_casual_08", 6, 0, 2, 0.8678},
	{"f_casual_10", 0, 0, 4, 0.1801},
}

type seat struct {
	pos vec
	rot [4]float64
}

type seatPlan struct{ inside, outside []seat }

var seatMarker = regexp.MustCompile(`^pass_(\d+)`)

// planSeats reads the seat markers, seats closest to the driver first.
func planSeats(in, out, seats *mesh) seatPlan {
	type spot struct {
		key    int
		s      seat
		inView bool
	}
	numbered := func(m *mesh) (order []int, byNum map[int]seat) {
		byNum = map[int]seat{}
		for _, k := range m.markerList() {
			g := seatMarker.FindStringSubmatch(k.name)
			if g == nil {
				continue
			}
			n, _ := strconv.Atoi(g[1])
			if _, seen := byNum[n]; !seen {
				order = append(order, n)
			}
			byNum[n] = seat{k.pos, k.rot}
		}
		return
	}
	inOrder, inside := numbered(in)
	outOrder, outside := numbered(out)
	var shift vec // from outside to inside coordinates
	found := false
	for _, n := range inOrder {
		if o, ok := outside[n]; ok {
			shift, found = inside[n].pos.sub(o.pos), true
			break
		}
	}
	must(found, "a coach has no seat markers")
	var spots []spot
	for _, n := range outOrder {
		_, ok := inside[n]
		spots = append(spots, spot{n, outside[n], ok})
	}

	// Some seats have no marker but the seat beside them does. Check the seat model.
	var cloud []vec
	if seats != nil {
		at := in.marker("p_seats").pos
		for i := range seats.pieces {
			p := pieceAt(seats.b, seats.piecesAt+pieceSize*i)
			for k := range int(p[1]) {
				cloud = append(cloud, vecAt(seats.b, int(p[16])+k*int(p[15])).add(at))
			}
		}
	}
	columns := []float64{-1.233, -.772, .174, .635, -.95, -.5, .47, .95, -.92, -.45, .45, .92}
	for _, s := range spots[:len(spots):len(spots)] {
	beside:
		for _, dx := range []float64{.461, -.461} {
			p := s.s.pos
			c := vec{p[0] + dx, p[1], p[2]}
			fits := false
			for _, x := range columns {
				fits = fits || math.Abs(c[0]-x) < .12
			}
			if !fits || (p[0] < -.3) != (c[0] < -.3) && math.Abs(p[0]) < .9 && math.Abs(c[0]) < .9 {
				continue
			}
			for _, o := range spots {
				if d := c.sub(o.s.pos); math.Abs(d[0]) < .3 && math.Abs(d[1]) < .5 && math.Abs(d[2]) < .4 {
					continue beside
				}
			}
			w, hits := c.add(shift), 0
			for _, a := range cloud {
				if d := a.sub(w); math.Abs(d[0]) < .15 && .3 < d[1] && d[1] < .6 && -.25 < d[2] && d[2] < .3 {
					hits++
				}
			}
			if hits >= 8 {
				spots = append(spots, spot{s: seat{c, s.s.rot}})
			}
		}
	}
	sort.SliceStable(spots, func(i, j int) bool {
		if spots[i].inView != spots[j].inView {
			return spots[i].inView
		}
		return spots[i].s.pos[2] < spots[j].s.pos[2]
	})
	var plan seatPlan
	for i, s := range spots {
		if i == seatCount {
			break
		}
		plan.outside = append(plan.outside, s.s)
		plan.inside = append(plan.inside, seat{s.s.pos.add(shift), s.s.rot})
	}
	return plan
}

// ---- building ----

type seated struct {
	seat  seat
	parts []skinPart // already carrying their seat's index counts
}

const vertexSize = 52

// seatPeople adds people to a coach part that hangs on the given marker.
func seatPeople(pmg, pmd []byte, at marker, people []seated) ([]byte, []byte) {
	turn := quatMat(at.rot).transpose()
	var pieces []piece
	var verts, index []byte
	var mats []string
	matAt := map[string]int{}
	base := readMats(pmd).mats
	lo, hi := vec{1e9, 1e9, 1e9}, vec{-1e9, -1e9, -1e9}
	for _, who := range people {
		rot := quatMat(who.seat.rot)
		for _, s := range who.parts {
			if _, ok := matAt[s.mat]; !ok {
				matAt[s.mat] = base + len(mats)
				mats = append(mats, s.mat)
			}
			p := s.head
			o, n := len(verts), len(s.pos)
			verts = append(verts, make([]byte, n*vertexSize)...)
			l, h := vec{1e9, 1e9, 1e9}, vec{-1e9, -1e9, -1e9}
			for i := range n {
				v := verts[o+i*vertexSize:]
				pos := turn.mul(rot.mul(s.pos[i]).add(who.seat.pos).sub(at.pos))
				nor, tan := turn.mul(rot.mul(s.normal[i])), turn.mul(rot.mul(s.tangent[i]))
				tanAt, handAt := 24, 36
				if s.handAt0 {
					tanAt, handAt = 28, 24
				}
				for c := range 3 {
					putF(v, 4*c, pos[c])
					putF(v, 12+4*c, nor[c])
					putF(v, tanAt+4*c, tan[c])
					l[c], h[c] = math.Min(l[c], pos[c]), math.Max(h[c], pos[c])
				}
				putF(v, handAt, s.hand[i])
				copy(v[40:52], s.rest[12*i:])
			}
			box := make([]byte, 40)
			putBox(box, 0, l, h)
			for i := range 10 {
				p[5+i] = int32(le.Uint32(box[4*i:]))
			}
			a := int32(o)
			p[4] = int32(matAt[s.mat])
			p[15] = vertexSize
			p[16], p[17], p[18], p[19], p[20], p[21], p[22], p[23] = a, a+12, a+44, a+40, -1, a+24, -1, -1
			p[24] = int32(len(index))
			index = append(index, s.index...)
			index = append(index, make([]byte, 2*int(p[0])-len(s.index))...) // empty triangles
			pieces = append(pieces, p)
			for c := range 3 {
				lo[c], hi[c] = math.Min(lo[c], l[c]), math.Max(hi[c], h[c])
			}
		}
	}
	return addPieces(pmg, pieces, verts, index, lo, hi), addMats(pmd, mats)
}

// numberParts gives a seat's parts their index counts, smallest to smallest.
func numberParts(seat int, sets ...[]skinPart) {
	var all []*skinPart
	for _, s := range sets {
		for i := range s {
			all = append(all, &s[i])
		}
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].head[0] < all[j].head[0] })
	ids := npcIDs[seat]
	must(len(ids) == len(all), "the DLC's passengers have changed")
	for i, p := range all {
		must(p.head[0] <= ids[i], "the DLC's passengers have changed")
		p.head[0] = ids[i]
	}
}

type modFile struct {
	path string
	data []byte
}

// makeMod builds every file of the mod. step reports progress from 0 to 1.
func makeMod(game string, step func(float64)) (files []modFile, err error) {
	defer func() {
		if r := recover(); r != nil {
			files, err = nil, fmt.Errorf("this version of ETS2 changed something Backseat needs (%v)", r)
		}
	}()
	dlc, err := openArchive(filepath.Join(game, "dlc_bus.scs"))
	if err != nil {
		return nil, err
	}
	defer dlc.Close()
	def, err := openArchive(filepath.Join(game, "def.scs"))
	if err != nil {
		return nil, err
	}
	defer def.Close()
	read := func(p string) []byte {
		b, err := dlc.Read(p)
		must(err == nil, "%v", err)
		return b
	}
	load := func(p string) *mesh { m := readMesh(read(coachDir + p + ".pmg")); return &m }
	add := func(p string, b []byte) { files = append(files, modFile{p, b}) }

	// everyone, posed
	near, far := make([][]skinPart, seatCount), make([][]skinPart, seatCount)
	for i, c := range cast {
		sex := "man/m"
		if c.model[0] == 'f' {
			sex = "woman/f"
		}
		anim := fmt.Sprintf("asset/animation/%s_bus_sitting_%02d", sex, c.pose)
		pose := func(model, anim string) []skinPart {
			return posePerson(read(closeups+model+".pmg"), read(closeups+model+".pmd"), read(anim+".pma"), c.variant, c.look, c.when)
		}
		far[i] = pose(c.model+"_mov_lod1", anim+"_l1")
		if i < nearRow {
			near[i] = pose(c.model+"_mov", anim)
		}
		numberParts(i, near[i], far[i])
		step(.3 * float64(i+1) / seatCount)
	}

	for n, c := range coaches {
		var seats *mesh
		if c.seats != "" {
			seats = load(c.seats)
		}
		inside, cabin := load(c.inside), load(c.cabin)
		plan := planSeats(inside, load(c.facing), seats)
		must(len(plan.inside) > 30, "a coach lost its seats")
		// seat markers and slot markers live in different models outside, so go through the seats' own slot
		toCabin := cabin.marker("p_seats").pos.sub(inside.marker("p_seats").pos)
		for _, half := range []struct {
			slot        string
			first, last int
		}{{"carpet", 0, frontHas}, {"curtains", frontHas, seatCount}} {
			in, out := slotModels(dlc, c, half.slot)
			var ins, outs []seated
			for i := half.first; i < half.last && i < len(plan.inside); i++ {
				look := far[i]
				if near[i] != nil {
					look = near[i]
				}
				ins = append(ins, seated{plan.inside[i], look})
				outs = append(outs, seated{seat{plan.inside[i].pos.add(toCabin), plan.inside[i].rot}, far[i]})
			}
			for _, m := range in {
				g, d := seatPeople(read(m+".pmg"), read(m+".pmd"), inside.marker(half.slot), ins)
				add(m+".pmg", g)
				add(m+".pmd", d)
			}
			for _, m := range out {
				g, d := seatPeople(read(m+".pmg"), read(m+".pmd"), cabin.marker(half.slot), outs)
				add(m+".pmg", g)
				add(m+".pmd", d)
			}
		}
		step(.3 + .3*float64(n+1)/float64(len(coaches)))
	}

	// the game's own coach passengers, and what they hold
	blanked := 0
	for _, dir := range []string{closeups, "asset/character/props/"} {
		for _, f := range dlc.List(dir) {
			if strings.HasSuffix(f, ".pmg") && !strings.Contains(f, "umbrella") {
				add(dir+f, blankMesh(read(dir+f)))
				blanked++
			}
		}
	}
	must(blanked >= 14, "the DLC's passengers have moved")

	economy, err := def.Read("def/bus_economy_data.sii")
	if err != nil {
		return nil, err
	}
	add("def/bus_economy_data.sii", oneCrowd(economy))
	add("manifest.sii", []byte("SiiNunit\n{\nmod_package : .package_name\n{\n\tpackage_version: \""+version+"\"\n\tdisplay_name: \"Backseat\"\n\tauthor: \"Ding\"\n\tcategory[]: \"other\"\n\tdescription_file: \"description.txt\"\n}\n}\n"))
	add("description.txt", []byte("Seats Twitch viewers in your coach. Made on this PC by the Backseat app.\n"))
	return files, nil
}

// slotModels finds the inside and outside models a coach can have in a slot.
func slotModels(dlc *Archive, c coach, slot string) (in, out []string) {
	dir := "def/vehicle/bus/" + c.truck + "/accessory/" + slot + "/"
	line := regexp.MustCompile(`(interior|exterior)_model\s*:\s*"/([^"]+)\.pmd"`)
	seen := map[string]bool{}
	for _, f := range dlc.List(dir) {
		text, err := dlc.Read(dir + f)
		must(err == nil, "%v", err)
		for _, g := range line.FindAllStringSubmatch(string(text), -1) {
			if !strings.Contains(g[2], c.code) || seen[g[1]+g[2]] {
				continue
			}
			seen[g[1]+g[2]] = true
			if g[1] == "interior" {
				in = append(in, g[2])
			} else {
				out = append(out, g[2])
			}
		}
	}
	must(len(in) > 0 && len(out) > 0, "no %s for %s", slot, c.code)
	return
}

// oneCrowd makes the middle and back rows use the front rows' (blanked) people.
func oneCrowd(b []byte) []byte {
	text := strings.ReplaceAll(string(b), "\r\n", "\n")
	for _, row := range []string{"medium", "low"} {
		group := regexp.MustCompile(`(mover_model_group\s*:\s*mover\.bus\.pass\.` + row + `\s*\{[^}]*?desc_tags\[\]:[ \t]*seat[ \t]*\n)`)
		must(len(group.FindAllString(text, -1)) == 1, "the passenger list has a new layout")
		text = group.ReplaceAllString(text, "${1}\tdesc_tags[]: high\n")
	}
	return []byte(text)
}

// writeMod packs the files the way the game likes its .scs mods: a plain zip.
func writeMod(path string, files []modFile, step func(float64)) error {
	tmp := path + ".tmp"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	defer os.Remove(tmp)
	defer f.Close()
	z := zip.NewWriter(f)
	dirs := map[string]bool{}
	raw := func(name string, method uint16, data, packed []byte) error {
		h := &zip.FileHeader{Name: name, Method: method, CRC32: crc32.ChecksumIEEE(data), CompressedSize64: uint64(len(packed)), UncompressedSize64: uint64(len(data))}
		w, err := z.CreateRaw(h) // sizes up front, the game's reader is a simple one
		if err == nil {
			_, err = w.Write(packed)
		}
		return err
	}
	for i, m := range files {
		for j, ch := range m.path {
			if ch == '/' && !dirs[m.path[:j+1]] {
				dirs[m.path[:j+1]] = true
				if err := raw(m.path[:j+1], zip.Store, nil, nil); err != nil {
					return err
				}
			}
		}
		var buf bytes.Buffer
		w, _ := flate.NewWriter(&buf, flate.DefaultCompression)
		w.Write(m.data)
		w.Close()
		if err := raw(m.path, zip.Deflate, m.data, buf.Bytes()); err != nil {
			return err
		}
		step(float64(i+1) / float64(len(files)))
	}
	if err := z.Close(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
