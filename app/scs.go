package main

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"fmt"
	"io"
	"math/bits"
	"os"
	"strings"
)

// Reads the game's own .scs archives (HashFS version 2).

var le = binary.LittleEndian

const (
	k0 = 0xc3a5c85c97cb3127
	k1 = 0xb492b66fbe98f273
	k2 = 0x9ae16a3b2f90404f
	k3 = 0xc949d7c7509e6557
)

func ror(v uint64, n int) uint64 { return bits.RotateLeft64(v, -n) }
func shiftMix(v uint64) uint64   { return v ^ v>>47 }
func hash16(u, v uint64) uint64 {
	const m = 0x9ddfea08eb382d69
	a := shiftMix((u ^ v) * m)
	return shiftMix((v^a)*m) * m
}

// cityHash is CityHash64, which the archives use for file names.
func cityHash(s []byte) uint64 {
	n := len(s)
	f64 := func(i int) uint64 { return le.Uint64(s[i:]) }
	f32 := func(i int) uint64 { return uint64(le.Uint32(s[i:])) }
	switch {
	case n == 0:
		return k2
	case n < 4:
		y := uint64(s[0]) + uint64(s[n>>1])<<8
		z := uint64(n) + uint64(s[n-1])<<2
		return shiftMix(y*k2^z*k3) * k2
	case n <= 8:
		return hash16(uint64(n)+f32(0)<<3, f32(n-4))
	case n <= 16:
		a, b := f64(0), f64(n-8)
		return hash16(a, ror(b+uint64(n), n)) ^ b
	case n <= 32:
		a, b, c, d := f64(0)*k1, f64(8), f64(n-8)*k2, f64(n-16)*k0
		return hash16(ror(a-b, 43)+ror(c, 30)+d, a+ror(b^k3, 20)-c+uint64(n))
	case n <= 64:
		z := f64(24)
		a := f64(0) + (uint64(n)+f64(n-16))*k0
		b, c := ror(a+z, 52), ror(a, 37)
		a += f64(8)
		c += ror(a, 7)
		a += f64(16)
		vf, vs := a+z, b+ror(a, 31)+c
		a = f64(16) + f64(n-32)
		z = f64(n - 8)
		b, c = ror(a+z, 52), ror(a, 37)
		a += f64(n - 24)
		c += ror(a, 7)
		a += f64(n - 16)
		wf, ws := a+z, b+ror(a, 31)+c
		r := shiftMix((vf+ws)*k2 + (wf+vs)*k0)
		return shiftMix(r*k0+vs) * k2
	}
	weak := func(i int, a, b uint64) (uint64, uint64) {
		w, x, y, z := f64(i), f64(i+8), f64(i+16), f64(i+24)
		a += w
		b = ror(b+a+z, 21)
		c := a
		a += x + y
		b += ror(a, 44)
		return a + z, b + c
	}
	x := f64(n - 40)
	y := f64(n-16) + f64(n-56)
	z := hash16(f64(n-48)+uint64(n), f64(n-24))
	v0, v1 := weak(n-64, uint64(n), z)
	w0, w1 := weak(n-32, y+k1, x)
	x = x*k1 + f64(0)
	for i, rem := 0, (n-1)&^63; rem != 0; i, rem = i+64, rem-64 {
		x = ror(x+y+v0+f64(i+8), 37) * k1
		y = ror(y+v1+f64(i+48), 42) * k1
		x ^= w1
		y += v0 + f64(i+40)
		z = ror(z+w0, 33) * k1
		v0, v1 = weak(i, v1*k1, x+w0)
		w0, w1 = weak(i+32, z+w1, y+f64(i+16))
		z, x = x, z
	}
	return hash16(hash16(v0, w0)+shiftMix(y)*k1+z, hash16(v1, w1)+x)
}

type scsEntry struct {
	offset int64
	size   int
	packed bool
	dir    bool
}

type Archive struct {
	f       *os.File
	entries map[uint64]scsEntry
}

func openArchive(path string) (*Archive, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	a := &Archive{f: f, entries: map[uint64]scsEntry{}}
	if err := a.index(); err != nil {
		f.Close()
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return a, nil
}

func (a *Archive) Close() { a.f.Close() }

func (a *Archive) at(off int64, n int) ([]byte, error) {
	if n < 0 || n > 1<<30 {
		return nil, fmt.Errorf("bad size")
	}
	b := make([]byte, n)
	_, err := a.f.ReadAt(b, off)
	return b, err
}

func unpack(b []byte) ([]byte, error) {
	r, err := zlib.NewReader(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	return io.ReadAll(r)
}

func (a *Archive) index() error {
	h, err := a.at(0, 0x34)
	if err != nil {
		return err
	}
	if string(h[:4]) != "SCS#" || h[4] != 2 || string(h[8:12]) != "CITY" {
		return fmt.Errorf("unknown archive type")
	}
	count := int(le.Uint32(h[12:]))
	raw, err := a.at(int64(le.Uint64(h[28:])), int(le.Uint32(h[16:])))
	if err != nil {
		return err
	}
	table, err := unpack(raw)
	if err != nil {
		return err
	}
	if raw, err = a.at(int64(le.Uint64(h[36:])), int(le.Uint32(h[24:]))); err != nil {
		return err
	}
	meta, err := unpack(raw)
	if err != nil {
		return err
	}
	if len(table) < count*16 {
		return fmt.Errorf("short index")
	}
	for i := 0; i < count; i++ {
		e := table[i*16:]
		first, parts, flags := int(le.Uint32(e[8:])), int(le.Uint16(e[12:])), le.Uint16(e[14:])
		for k := 0; k < parts; k++ {
			p := le.Uint32(meta[(first+k)*4:])
			if p>>24&0x80 == 0 {
				continue
			}
			m := meta[p&0xffffff*4:]
			size := le.Uint32(m)
			a.entries[le.Uint64(e)] = scsEntry{int64(le.Uint32(m[12:])) * 16, int(size & 0xfffffff), size>>28 == 1, flags&1 == 1}
			break
		}
	}
	return nil
}

func (a *Archive) find(path string) (scsEntry, bool) {
	e, ok := a.entries[cityHash([]byte(strings.ToLower(strings.Trim(path, "/"))))]
	return e, ok
}

func (a *Archive) Has(path string) bool { _, ok := a.find(path); return ok }

func (a *Archive) Read(path string) ([]byte, error) {
	e, ok := a.find(path)
	if !ok {
		return nil, fmt.Errorf("%s is not in the game files", path)
	}
	b, err := a.at(e.offset, e.size)
	if err == nil && e.packed {
		b, err = unpack(b)
	}
	return b, err
}

// List gives the names in a folder. Subfolders start with a slash.
func (a *Archive) List(path string) []string {
	e, ok := a.find(path)
	if !ok || !e.dir {
		return nil
	}
	b, err := a.Read(path)
	if err != nil || len(b) < 4 {
		return nil
	}
	n := int(le.Uint32(b))
	var names []string
	for i, at := 0, 4+n; i < n; i++ {
		l := int(b[4+i])
		names = append(names, string(b[at:at+l]))
		at += l
	}
	return names
}
