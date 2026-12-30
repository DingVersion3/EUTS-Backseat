package main

import (
	"bytes"
	"fmt"
	"math"
	"strings"
)

// The bits of the game's model formats we need: PMG (meshes), PMD (materials)
// and PMA (animations). Anything unexpected panics; buildMod turns that into an error.

type vec [3]float64
type mat3 [3]vec

func (m mat3) mul(v vec) vec {
	return vec{m[0][0]*v[0] + m[0][1]*v[1] + m[0][2]*v[2], m[1][0]*v[0] + m[1][1]*v[1] + m[1][2]*v[2], m[2][0]*v[0] + m[2][1]*v[1] + m[2][2]*v[2]}
}
func (m mat3) transpose() (t mat3) {
	for i := range 3 {
		for j := range 3 {
			t[i][j] = m[j][i]
		}
	}
	return
}
func (a vec) add(b vec) vec { return vec{a[0] + b[0], a[1] + b[1], a[2] + b[2]} }
func (a vec) sub(b vec) vec { return vec{a[0] - b[0], a[1] - b[1], a[2] - b[2]} }
func (a vec) length() float64 {
	return math.Sqrt(a[0]*a[0] + a[1]*a[1] + a[2]*a[2])
}
func (a vec) unit() vec {
	l := math.Max(a.length(), 1e-6)
	return vec{a[0] / l, a[1] / l, a[2] / l}
}

func quatMat(q [4]float64) mat3 {
	w, x, y, z := q[0], q[1], q[2], q[3]
	n := math.Sqrt(w*w + x*x + y*y + z*z)
	w, x, y, z = w/n, x/n, y/n, z/n
	return mat3{{1 - 2*(y*y+z*z), 2 * (x*y - z*w), 2 * (x*z + y*w)},
		{2 * (x*y + z*w), 1 - 2*(x*x+z*z), 2 * (y*z - x*w)},
		{2 * (x*z - y*w), 2 * (y*z + x*w), 1 - 2*(x*x+y*y)}}
}

func i32(b []byte, o int) int       { return int(int32(le.Uint32(b[o:]))) }
func f32at(b []byte, o int) float64 { return float64(math.Float32frombits(le.Uint32(b[o:]))) }
func put32(b []byte, o, v int)      { le.PutUint32(b[o:], uint32(int32(v))) }
func putF(b []byte, o int, v float64) {
	le.PutUint32(b[o:], math.Float32bits(float32(v)))
}
func vecAt(b []byte, o int) vec { return vec{f32at(b, o), f32at(b, o+4), f32at(b, o+8)} }

func token(v uint64) string {
	const letters = "?0123456789abcdefghijklmnopqrstuvwxyz_"
	s := ""
	for ; v > 0; v /= 38 {
		s += string(letters[v%38])
	}
	return s
}

func must(ok bool, format string, args ...any) {
	if !ok {
		panic(fmt.Errorf(format, args...))
	}
}

// ---- meshes ----

const pieceSize = 100

type piece [25]int32

func pieceAt(b []byte, o int) (p piece) {
	for i := range p {
		p[i] = int32(le.Uint32(b[o+4*i:]))
	}
	return
}
func (p piece) put(b []byte, o int) {
	for i, v := range p {
		le.PutUint32(b[o+4*i:], uint32(v))
	}
}

type mesh struct {
	b                             []byte
	pieces, parts, bones, markers int
	partsAt, markersAt, piecesAt  int
	vertsAt, vertsLen, indexAt    int
	indexLen                      int
}

func readMesh(b []byte) mesh {
	must(len(b) > 112 && b[0] == 0x15 && string(b[1:4]) == "gmP", "unknown model version")
	return mesh{b: b, pieces: i32(b, 4), parts: i32(b, 8), bones: i32(b, 12), markers: i32(b, 20),
		partsAt: i32(b, 76), markersAt: i32(b, 80), piecesAt: i32(b, 84), vertsAt: i32(b, 96), vertsLen: i32(b, 100), indexAt: i32(b, 104), indexLen: i32(b, 108)}
}

type marker struct {
	name string
	pos  vec
	rot  [4]float64
}

func (m mesh) markerList() []marker {
	if m.markers == 0 {
		return nil
	}
	step := (m.piecesAt - m.markersAt) / m.markers
	var r []marker
	for i := range m.markers {
		o := m.markersAt + i*step
		r = append(r, marker{token(le.Uint64(m.b[o:])), vecAt(m.b, o+8), [4]float64{f32at(m.b, o+24), f32at(m.b, o+28), f32at(m.b, o+32), f32at(m.b, o+36)}})
	}
	return r
}

func (m mesh) marker(name string) marker {
	for _, k := range m.markerList() {
		if k.name == name {
			return k
		}
	}
	panic(fmt.Errorf("marker %s is missing", name))
}

// blankMesh keeps the skeleton, parts and materials but leaves nothing to see.
func blankMesh(b []byte) []byte {
	m := readMesh(b)
	head := bytes.Clone(b[:m.vertsAt])
	var verts, index []byte
	list := make([]piece, m.pieces)
	for i := range list {
		p := pieceAt(b, m.piecesAt+pieceSize*i)
		shift := int32(m.vertsAt+len(verts)) - p[16]
		verts = append(verts, b[p[16]:p[16]+3*p[15]]...)
		p[0], p[1] = 3, 3
		for j := 16; j < 24; j++ {
			if p[j] != -1 {
				p[j] += shift
			}
		}
		p[24] = int32(len(index))
		index = append(index, make([]byte, 6)...)
		list[i] = p
	}
	at := m.vertsAt + len(verts)
	for i, p := range list {
		p[24] += int32(at)
		p.put(head, m.piecesAt+pieceSize*i)
	}
	put32(head, 100, len(verts))
	put32(head, 104, at)
	put32(head, 108, len(index))
	return append(append(head, verts...), index...)
}

// addPieces puts extra pieces at the end of a simple one-part model.
func addPieces(b []byte, extra []piece, verts, index []byte, lo, hi vec) []byte {
	m := readMesh(b)
	must(m.parts == 1 && m.bones == 0 && m.markers == 0 && m.piecesAt == 136 && m.vertsAt == 136+pieceSize*m.pieces && m.indexAt == m.vertsAt+m.vertsLen && len(b) == m.indexAt+m.indexLen,
		"a coach model has a new layout")
	n := m.pieces + len(extra)
	grow := pieceSize * len(extra)
	vertsAt := m.vertsAt + grow
	indexAt := vertsAt + m.vertsLen + len(verts)
	out := make([]byte, 0, indexAt+m.indexLen+len(index))
	out = append(out, b[:136]...)
	out = append(out, make([]byte, pieceSize*n)...)
	for i := range m.pieces {
		p := pieceAt(b, m.piecesAt+pieceSize*i)
		for j := 16; j < 24; j++ {
			if p[j] != -1 {
				p[j] += int32(grow)
			}
		}
		p[24] += int32(indexAt - m.indexAt)
		p.put(out, 136+pieceSize*i)
	}
	for i, p := range extra {
		for j := 16; j < 24; j++ {
			if p[j] != -1 {
				p[j] += int32(vertsAt + m.vertsLen)
			}
		}
		p[24] += int32(indexAt + m.indexLen)
		p.put(out, 136+pieceSize*(m.pieces+i))
	}
	out = append(out, b[m.vertsAt:m.vertsAt+m.vertsLen]...)
	out = append(out, verts...)
	out = append(out, b[m.indexAt:]...)
	out = append(out, index...)

	oldLo, oldHi := vecAt(b, 48), vecAt(b, 60)
	for c := range 3 {
		lo[c], hi[c] = math.Min(lo[c], oldLo[c]), math.Max(hi[c], oldHi[c])
	}
	put32(out, 4, n)
	putBox(out, 32, lo, hi)
	put32(out, 120, n) // pieces in the only part
	put32(out, 88, vertsAt)
	put32(out, 96, vertsAt)
	put32(out, 100, m.vertsLen+len(verts))
	put32(out, 104, indexAt)
	put32(out, 108, m.indexLen+len(index))
	return out
}

// putBox writes centre, radius, low and high corner.
func putBox(b []byte, o int, lo, hi vec) {
	for c := range 3 {
		putF(b, o+4*c, (lo[c]+hi[c])/2)
		putF(b, o+16+4*c, lo[c])
		putF(b, o+28+4*c, hi[c])
	}
	putF(b, o+12, hi.sub(lo).length()/2)
}

// ---- materials ----

type matFile struct {
	b               []byte
	mats, looks     int
	variants, parts int
	valueSize       int
	valuesAt, table int
}

func readMats(b []byte) matFile {
	must(len(b) > 64 && i32(b, 0) == 4, "unknown material file version")
	return matFile{b: b, mats: i32(b, 4), looks: i32(b, 8), variants: i32(b, 16), parts: i32(b, 20), valueSize: i32(b, 28), valuesAt: i32(b, 48), table: i32(b, 56)}
}

func (m matFile) material(look, i int) string {
	o := i32(m.b, m.table+4*(look*m.mats+i))
	return string(m.b[o : o+bytes.IndexByte(m.b[o:], 0)])
}

func (m matFile) visible(variant, part int) bool {
	return i32(m.b, m.valuesAt+m.valueSize*variant+4*part) != 0
}

// addMats adds the same materials to every look.
func addMats(b []byte, extra []string) []byte {
	m := readMats(b)
	n := m.mats + len(extra)
	names := m.table + 4*n*m.looks
	out := append(bytes.Clone(b[:m.table]), make([]byte, 4*n*m.looks)...)
	for l := range m.looks {
		for i := range n {
			put32(out, m.table+4*(l*n+i), len(out))
			name := ""
			if i < m.mats {
				name = m.material(l, i)
			} else {
				name = extra[i-m.mats]
			}
			out = append(append(out, name...), 0)
		}
	}
	put32(out, 4, n)
	put32(out, 32, len(out)-names)
	put32(out, 60, names)
	return out
}

// ---- people ----

// skinPart is one posed, unskinned part of a passenger.
type skinPart struct {
	mat     string
	pos     []vec
	normal  []vec
	tangent []vec
	hand    []float64
	handAt0 bool // where the tangent keeps its sign
	rest    []byte
	index   []byte
	head    piece
}

type mat34 struct {
	r mat3
	t vec
}

func (a mat34) mul(b mat34) (c mat34) {
	for i := range 3 {
		for j := range 3 {
			c.r[i][j] = a.r[i][0]*b.r[0][j] + a.r[i][1]*b.r[1][j] + a.r[i][2]*b.r[2][j]
		}
	}
	c.t = a.r.mul(b.t).add(a.t)
	return
}

// poseBones gives one matrix per bone for a moment (0-1) in an animation.
func poseBones(m mesh, anim []byte, when float64) []mat34 {
	frames, bones, at := int(le.Uint16(anim[4:])), i32(anim, 8), i32(anim, 72)
	must(bones == m.bones && bytes.Equal(anim[12:20], m.b[24:32]), "a sitting animation no longer fits its passenger")
	frame := int(when * float64(frames-1))
	world, out := make([]mat34, bones), make([]mat34, bones)
	for i := range bones {
		o := 112 + 200*i
		parent := m.b[o+196]
		var inv mat34
		for r := range 3 {
			for c := range 3 {
				inv.r[r][c] = f32at(m.b, o+72+4*(4*r+c))
			}
			inv.t[r] = f32at(m.b, o+72+4*(4*r+3))
		}
		k := at + 56*(frame*bones+i)
		local := mat34{r: quatMat([4]float64{f32at(anim, k+16), f32at(anim, k+20), f32at(anim, k+24), f32at(anim, k+28)}), t: vecAt(anim, k+32)}
		scale := vecAt(anim, k+44)
		for r := range 3 {
			for c := range 3 {
				local.r[r][c] *= scale[c]
			}
		}
		if parent == 255 {
			world[i] = local
		} else {
			world[i] = world[parent].mul(local)
		}
		out[i] = world[i].mul(inv)
	}
	return out
}

func posePerson(pmg, pmd, anim []byte, variant, look int, when float64) []skinPart {
	m, mats := readMesh(pmg), readMats(pmd)
	bones := poseBones(m, anim, when)
	var parts []skinPart
	for p := range m.parts {
		if !mats.visible(variant, p) {
			continue
		}
		o := m.partsAt + 24*p + 8
		for k := i32(pmg, o+4); k < i32(pmg, o+4)+i32(pmg, o); k++ {
			f := pieceAt(pmg, m.piecesAt+pieceSize*k)
			n, at := int(f[1]), int(f[16])
			must(f[15] == 60 && f[17]-f[16] == 12 && f[21]-f[16] == 24 && f[22]-f[16] == 52, "a passenger model has a new layout")
			s := skinPart{mat: mats.material(look, int(f[4])), head: f, handAt0: true, index: pmg[f[24] : int(f[24])+2*int(f[0])]}
			must(strings.HasPrefix(s.mat, "/"), "a passenger material has a new path style")
			for i := range n {
				if math.Abs(math.Abs(f32at(pmg, at+60*i+24))-1) >= 1e-3 {
					s.handAt0 = false
				}
			}
			for i := range n {
				v := pmg[at+60*i:]
				var t mat34
				sum := float64(v[56]) + float64(v[57]) + float64(v[58]) + float64(v[59])
				for j := range 4 {
					w, b := float64(v[56+j])/sum, bones[0]
					if v[56+j] == 0 {
						continue
					}
					b = bones[v[52+j]]
					for r := range 3 {
						for c := range 3 {
							t.r[r][c] += w * b.r[r][c]
						}
						t.t[r] += w * b.t[r]
					}
				}
				tan, hand := vecAt(v, 24), f32at(v, 36)
				if s.handAt0 {
					tan, hand = vecAt(v, 28), f32at(v, 24)
				}
				s.pos = append(s.pos, t.r.mul(vecAt(v, 0)).add(t.t))
				s.normal = append(s.normal, t.r.mul(vecAt(v, 12)).unit())
				s.tangent = append(s.tangent, t.r.mul(tan).unit())
				s.hand = append(s.hand, hand)
				s.rest = append(s.rest, v[40:52]...)
			}
			parts = append(parts, s)
		}
	}
	return parts
}
