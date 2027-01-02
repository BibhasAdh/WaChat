package main

import (
	"bytes"
	"os"
	"testing"
)

// fragmented builds a small recording in the streaming form: two tracks, two fragments.
func fragmented() []byte {
	head := func(kind string, n, scaleAt int, scale uint32) []byte { // mvhd and mdhd
		b := make([]byte, n)
		be.PutUint32(b[scaleAt:], scale)
		return makeBox(kind, b)
	}
	trak := func(id, scale uint32) []byte {
		tk := make([]byte, 84)
		be.PutUint32(tk[12:], id)
		stbl := makeBox("stbl", makeBox("stsd", []byte("codec")), makeBox("stts", u32s(0, 0)), makeBox("stco", u32s(0, 0)))
		return makeBox("trak", makeBox("tkhd", tk), makeBox("mdia", head("mdhd", 24, 12, scale), makeBox("hdlr", []byte("h")), makeBox("minf", makeBox("dinf", []byte("d")), stbl)))
	}
	moov := makeBox("moov", head("mvhd", 100, 12, 1000), trak(1, 3000), trak(2, 8000),
		makeBox("mvex", makeBox("trex", u32s(0, 1, 1, 100, 0, notSync)), makeBox("trex", u32s(0, 2, 1, 1024, 4, 0))))
	frag := func(video [2]string, audio string) []byte {
		build := func(off1, off2 uint32) []byte {
			return makeBox("moof", makeBox("mfhd", u32s(0, 1)),
				// video: sizes and shifts given, first sample is a key frame; audio: everything by default
				makeBox("traf", makeBox("tfhd", u32s(0x20000, 1)), makeBox("trun", u32s(0x1000A05, 2, off1, 0, uint32(len(video[0])), 50, uint32(len(video[1])), 0xFFFFFFCE))),
				makeBox("traf", makeBox("tfhd", u32s(0x20000, 2)), makeBox("trun", u32s(1, uint32(len(audio)/4), off2))))
		}
		n := uint32(len(build(0, 0)) + 8)
		return append(build(n, n+uint32(len(video[0]+video[1]))), makeBox("mdat", []byte(video[0]+video[1]+audio))...)
	}
	out := append(makeBox("ftyp", []byte("isom")), moov...)
	out = append(out, frag([2]string{"KEY-1", "delta1"}, "aaaabbbb")...)
	return append(out, frag([2]string{"KEY-number-2", "d2"}, "cccc")...)
}

func TestFlatMP4(t *testing.T) {
	out, err := flatMP4(fragmented())
	if err != nil {
		t.Fatal(err)
	}
	top, err := readBoxes(out)
	if err != nil || len(top) != 3 || top[0].kind != "ftyp" || top[1].kind != "moov" || top[2].kind != "mdat" {
		t.Fatalf("layout: %+v %v", top, err)
	}
	moov, _ := readBoxes(top[1].body)
	if find(moov, "mvex") != nil || be.Uint32(find(moov, "mvhd")[16:]) != 384 { // the audio is longer: 3 x 1024 at 8000 a second
		t.Errorf("movie length %d", be.Uint32(find(moov, "mvhd")[16:]))
	}
	n := 0
	for _, want := range []struct {
		samples []string
		length  uint32
		keys    []uint32
		shifts  bool
	}{{[]string{"KEY-1", "delta1", "KEY-number-2", "d2"}, 400, []uint32{1, 3}, true}, {[]string{"aaaa", "bbbb", "cccc"}, 3072, nil, false}} {
		for n++; moov[n].kind != "trak"; n++ {
		}
		trak, _ := readBoxes(moov[n].body)
		mdia, _ := readBoxes(find(trak, "mdia"))
		minf, _ := readBoxes(find(mdia, "minf"))
		stbl, _ := readBoxes(find(minf, "stbl"))
		if got := be.Uint32(find(mdia, "mdhd")[16:]); got != want.length || string(find(stbl, "stsd")) != "codec" || find(minf, "dinf") == nil {
			t.Errorf("track %d: length %d, want %d", n, got, want.length)
		}
		// follow the index like a player does
		sizes, places, groups := find(stbl, "stsz")[12:], find(stbl, "stco")[8:], find(stbl, "stsc")[8:]
		var got []string
		s, per := 0, uint32(0)
		for c := 0; c*4 < len(places); c++ {
			for g := 0; g*12 < len(groups); g++ {
				if be.Uint32(groups[g*12:]) <= uint32(c+1) {
					per = be.Uint32(groups[g*12+4:])
				}
			}
			at := be.Uint32(places[c*4:])
			for i := uint32(0); i < per; i++ {
				size := be.Uint32(sizes[s*4:])
				got = append(got, string(out[at:at+size]))
				at += size
				s++
			}
		}
		if len(got) != len(want.samples) {
			t.Fatalf("track %d: samples %q", n, got)
		}
		for i := range got {
			if got[i] != want.samples[i] {
				t.Errorf("track %d, sample %d: %q, want %q", n, i, got[i], want.samples[i])
			}
		}
		if stss := find(stbl, "stss"); (stss != nil) != (want.keys != nil) || (stss != nil && !bytes.Equal(stss[8:], u32s(want.keys...))) {
			t.Errorf("track %d: key frames %v", n, stss)
		}
		if (find(stbl, "ctts") != nil) != want.shifts {
			t.Errorf("track %d: shifts wrong", n)
		}
	}
	if again, err := flatMP4(out); err != nil || !bytes.Equal(again, out) {
		t.Error("an ordinary file was changed")
	}
}

// Broken files must give an error, never a crash.
func TestFlatMP4Broken(t *testing.T) {
	file := fragmented()
	for n := range file {
		_, _ = flatMP4(file[:n])
		bad := bytes.Clone(file)
		bad[n] ^= 0xFF
		_, _ = flatMP4(bad)
	}
}

// With MP4_IN and MP4_OUT set, a real recording is converted, to look at it in a player.
func TestFlatMP4File(t *testing.T) {
	in := os.Getenv("MP4_IN")
	if in == "" {
		t.Skip("no file given")
	}
	b, err := os.ReadFile(in)
	if err != nil {
		t.Fatal(err)
	}
	if b, err = flatMP4(b); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(os.Getenv("MP4_OUT"), b, 0o600); err != nil {
		t.Fatal(err)
	}
}

// Time that passes between fragments, or before the first sound, must not be lost: picture and sound would drift apart.
func TestFlatMP4KeepsTime(t *testing.T) {
	head := func(kind string, n int, scale uint32) []byte {
		b := make([]byte, n)
		be.PutUint32(b[12:], scale)
		return makeBox(kind, b)
	}
	trak := func(id uint32) []byte {
		tk := make([]byte, 84)
		be.PutUint32(tk[12:], id)
		return makeBox("trak", makeBox("tkhd", tk), makeBox("mdia", head("mdhd", 24, 1000), makeBox("minf", makeBox("stbl", makeBox("stsd", []byte("c"))))))
	}
	file := append(makeBox("ftyp", []byte("isom")), makeBox("moov", head("mvhd", 100, 1000), trak(1), trak(2))...)
	for _, f := range []struct{ id, at, dur uint32 }{{1, 0, 100}, {2, 40, 100}, {1, 250, 100}} { // track 1 pauses, track 2 starts late
		traf := makeBox("traf", makeBox("tfhd", u32s(0x20000, f.id)), makeBox("tfdt", u32s(0, f.at)), makeBox("trun", u32s(0x300, 1, f.dur, 0)))
		file = append(file, makeBox("moof", traf)...)
	}
	out, err := flatMP4(file)
	if err != nil {
		t.Fatal(err)
	}
	top, _ := readBoxes(out)
	moov, _ := readBoxes(find(top, "moov"))
	first, _ := readBoxes(moov[1].body)
	second, _ := readBoxes(moov[2].body)
	if got := be.Uint32(find(first, "tkhd")[20:]); got != 350 {
		t.Errorf("track 1 lasts %d, want 350", got)
	}
	edts, _ := readBoxes(find(second, "edts"))
	if elst := find(edts, "elst"); !bytes.Equal(elst, u32s(0, 2, 40, 0xFFFFFFFF, 1<<16, 100, 0, 1<<16)) {
		t.Errorf("track 2 does not start late: %v", elst)
	}
	if got := be.Uint32(find(second, "tkhd")[20:]); got != 140 {
		t.Errorf("track 2 lasts %d, want 140", got)
	}
}
