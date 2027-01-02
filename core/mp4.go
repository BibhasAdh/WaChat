package main

import (
	"encoding/binary"
	"errors"
)

// The webview records MP4 in the streaming form: a header without a length, then many fragments. Phones want the
// ordinary form, with one index of everything at the front. flatMP4 rewrites one into the other. The video and audio
// themselves are copied as they are.

var errMP4 = errors.New("unreadable MP4")

var be = binary.BigEndian

type box struct {
	kind string
	at   int    // where it starts in the file (only for the outermost boxes)
	all  []byte // with its header
	body []byte
}

func readBoxes(b []byte) (out []box, err error) {
	for at := 0; at < len(b); {
		if len(b)-at < 8 {
			return nil, errMP4
		}
		size, head := uint64(be.Uint32(b[at:])), 8
		if size == 1 && len(b)-at >= 16 {
			size, head = be.Uint64(b[at+8:]), 16
		} else if size == 0 { // up to the end
			size = uint64(len(b) - at)
		}
		if size < uint64(head) || size > uint64(len(b)-at) {
			return nil, errMP4
		}
		all := b[at : at+int(size)]
		out = append(out, box{string(b[at+4 : at+8]), at, all, all[head:]})
		at += int(size)
	}
	return out, nil
}

func find(list []box, kind string) []byte {
	for _, x := range list {
		if x.kind == kind {
			return x.body
		}
	}
	return nil
}

func makeBox(kind string, parts ...[]byte) []byte {
	out := make([]byte, 8)
	copy(out[4:], kind)
	for _, p := range parts {
		out = append(out, p...)
	}
	be.PutUint32(out, uint32(len(out)))
	return out
}

func u32s(v ...uint32) []byte {
	out := make([]byte, 0, 4*len(v))
	for _, x := range v {
		out = be.AppendUint32(out, x)
	}
	return out
}

type sample struct {
	size, dur uint32
	shift     int32 // from decoding to showing time
	sync      bool
}

type chunk struct { // samples of one track that lie together in the file
	data    []byte
	samples int
}

type flatTrack struct {
	id                                    uint32
	trak                                  []box
	defaultDur, defaultSize, defaultFlags uint32
	samples                               []sample
	chunks                                []chunk
	start, now                            uint64 // when its first sample plays, and when the next one would
}

// at says when the next fragment plays. A pause before it is added to the sample before.
func (t *flatTrack) at(when uint64) {
	if len(t.samples) == 0 {
		t.start, t.now = when, when
		return
	}
	last := &t.samples[len(t.samples)-1]
	if dur := int64(last.dur) + int64(when-t.now); dur > 0 && dur < 1<<31 {
		last.dur, t.now = uint32(dur), when
	}
}

// fields reads big-endian numbers one after the other and remembers running out of them.
type fields struct {
	b   []byte
	bad bool
}

func (f *fields) u32() uint32 {
	if len(f.b) < 4 {
		f.bad = true
		return 0
	}
	v := be.Uint32(f.b)
	f.b = f.b[4:]
	return v
}

func (f *fields) if32(on bool, otherwise uint32) uint32 {
	if on {
		return f.u32()
	}
	return otherwise
}

const notSync = 0x10000 // sample flag

func flatMP4(file []byte) ([]byte, error) {
	top, err := readBoxes(file)
	if err != nil {
		return nil, err
	}
	if find(top, "moof") == nil {
		return file, nil // is in the ordinary form already
	}
	moov, err := readBoxes(find(top, "moov"))
	if err != nil {
		return nil, err
	}
	var tracks []*flatTrack
	for _, x := range moov {
		if x.kind != "trak" {
			continue
		}
		parts, err := readBoxes(x.body)
		if err != nil {
			return nil, err
		}
		at, head := 12, find(parts, "tkhd")
		if len(head) > 0 && head[0] == 1 {
			at = 20
		}
		if len(head) < at+4 {
			return nil, errMP4
		}
		tracks = append(tracks, &flatTrack{id: be.Uint32(head[at:]), trak: parts})
	}
	track := func(id uint32) *flatTrack {
		for _, t := range tracks {
			if t.id == id {
				return t
			}
		}
		return nil
	}
	if extends, err := readBoxes(find(moov, "mvex")); err == nil {
		for _, x := range extends {
			if f := (fields{b: x.body}); x.kind == "trex" {
				f.u32()
				if t := track(f.u32()); t != nil {
					f.u32()
					t.defaultDur, t.defaultSize, t.defaultFlags = f.u32(), f.u32(), f.u32()
				}
			}
		}
	}
	var order []*flatTrack // whose turn it is, chunk by chunk
	for _, x := range top {
		if x.kind != "moof" {
			continue
		}
		parts, err := readBoxes(x.body)
		if err != nil {
			return nil, err
		}
		for _, traf := range parts {
			if traf.kind != "traf" {
				continue
			}
			runs, err := readBoxes(traf.body)
			if err != nil {
				return nil, err
			}
			h := fields{b: find(runs, "tfhd")}
			flags := h.u32()
			t := track(h.u32())
			if t == nil || h.bad {
				return nil, errMP4
			}
			base := uint64(x.at)
			if flags&1 != 0 {
				base = uint64(h.u32())<<32 | uint64(h.u32())
			}
			h.if32(flags&2 != 0, 0)
			dur := h.if32(flags&8 != 0, t.defaultDur)
			size := h.if32(flags&0x10 != 0, t.defaultSize)
			def := h.if32(flags&0x20 != 0, t.defaultFlags)
			if d := (fields{b: find(runs, "tfdt")}); len(d.b) > 0 {
				when := uint64(0)
				if d.u32()>>24 == 1 {
					when = uint64(d.u32()) << 32
				}
				if when |= uint64(d.u32()); !d.bad {
					t.at(when)
				}
			}
			at := base // where the next run without an offset of its own starts
			for _, run := range runs {
				if run.kind != "trun" {
					continue
				}
				r := fields{b: run.body}
				rf := r.u32()
				n := r.u32()
				if rf&1 != 0 {
					at = base + uint64(int64(int32(r.u32())))
				}
				first := r.if32(rf&4 != 0, def)
				if h.bad || r.bad || n > uint32(len(file)) {
					return nil, errMP4
				}
				start := at
				for i := uint32(0); i < n; i++ {
					s := sample{dur: r.if32(rf&0x100 != 0, dur), size: r.if32(rf&0x200 != 0, size)}
					other := def
					if i == 0 {
						other = first
					}
					s.sync = r.if32(rf&0x400 != 0, other)&notSync == 0
					s.shift = int32(r.if32(rf&0x800 != 0, 0))
					if r.bad {
						return nil, errMP4
					}
					t.samples = append(t.samples, s)
					t.now += uint64(s.dur)
					at += uint64(s.size)
				}
				if start > at || at > uint64(len(file)) {
					return nil, errMP4
				}
				if n > 0 {
					t.chunks = append(t.chunks, chunk{file[start:at], int(n)})
					order = append(order, t)
				}
			}
		}
	}

	var media []byte
	where := map[*flatTrack][]uint32{} // where the chunks of a track start, within the media
	next := map[*flatTrack]int{}
	for _, t := range order {
		where[t] = append(where[t], uint32(len(media)))
		media = append(media, t.chunks[next[t]].data...)
		next[t]++
	}
	start := makeBox("ftyp", find(top, "ftyp"))
	head, err := flatHeader(moov, tracks, where, 0)
	if err != nil {
		return nil, err
	}
	if head, err = flatHeader(moov, tracks, where, uint32(len(start)+len(head)+8)); err != nil { // now that its length is known
		return nil, err
	}
	return append(append(start, head...), makeBox("mdat", media)...), nil
}

// withDuration copies an mvhd, tkhd or mdhd box and puts the length in.
func withDuration(body []byte, track bool, length uint64) ([]byte, error) {
	out := append([]byte(nil), body...)
	at := 16 // version 0 has 4-byte times
	if track {
		at = 20
	}
	if len(out) > 0 && out[0] == 1 {
		if at = 24; track {
			at = 28
		}
		if len(out) < at+8 {
			return nil, errMP4
		}
		be.PutUint64(out[at:], length)
		return out, nil
	}
	if len(out) < at+4 {
		return nil, errMP4
	}
	be.PutUint32(out[at:], uint32(length))
	return out, nil
}

func timescale(body []byte) uint64 {
	at := 12
	if len(body) > 0 && body[0] == 1 {
		at = 20
	}
	if len(body) < at+4 {
		return 0
	}
	return uint64(be.Uint32(body[at:]))
}

func flatHeader(moov []box, tracks []*flatTrack, where map[*flatTrack][]uint32, base uint32) ([]byte, error) {
	movie := find(moov, "mvhd")
	scale := timescale(movie)
	var longest uint64
	var traks []byte
	begins := func(t *flatTrack) uint64 { // in the time of the whole movie
		mdia, _ := readBoxes(find(t.trak, "mdia"))
		if own := timescale(find(mdia, "mdhd")); own > 0 {
			return t.start * scale / own
		}
		return 0
	}
	zero := uint64(1<<64 - 1) // when the first track starts
	for _, t := range tracks {
		if len(t.samples) > 0 {
			zero = min(zero, begins(t))
		}
	}
	for _, t := range tracks {
		if len(t.samples) == 0 {
			continue
		}
		mdia, err := readBoxes(find(t.trak, "mdia"))
		if err != nil {
			return nil, err
		}
		minf, err := readBoxes(find(mdia, "minf"))
		if err != nil {
			return nil, err
		}
		stbl, err := readBoxes(find(minf, "stbl"))
		if err != nil {
			return nil, err
		}
		var length uint64
		for _, s := range t.samples {
			length += uint64(s.dur)
		}
		own := timescale(find(mdia, "mdhd"))
		if own == 0 || scale == 0 || find(stbl, "stsd") == nil {
			return nil, errMP4
		}
		inMovie := length * scale / own
		var edit []byte
		if late := begins(t) - zero; late > 0 { // play nothing at first, then the track
			edit = makeBox("edts", makeBox("elst", u32s(0, 2, uint32(late), 0xFFFFFFFF, 1<<16, uint32(inMovie), 0, 1<<16)))
			inMovie += late
		}
		longest = max(longest, inMovie)

		index := makeBox("stbl", append([][]byte{makeBox("stsd", find(stbl, "stsd"))}, sampleTables(t, where[t], base)...)...)
		media, err := rebuild(minf, map[string][]byte{"stbl": index})
		if err != nil {
			return nil, err
		}
		mdhd, err := withDuration(find(mdia, "mdhd"), false, length)
		if err != nil {
			return nil, err
		}
		tkhd, err := withDuration(find(t.trak, "tkhd"), true, inMovie)
		if err != nil {
			return nil, err
		}
		inner, _ := rebuild(mdia, map[string][]byte{"mdhd": makeBox("mdhd", mdhd), "minf": makeBox("minf", media)})
		outer, _ := rebuild(t.trak, map[string][]byte{"tkhd": append(makeBox("tkhd", tkhd), edit...), "mdia": makeBox("mdia", inner), "edts": nil})
		traks = append(traks, makeBox("trak", outer)...)
	}
	if traks == nil {
		return nil, errors.New("the recording is empty")
	}
	mvhd, err := withDuration(movie, false, longest)
	if err != nil {
		return nil, err
	}
	return makeBox("moov", makeBox("mvhd", mvhd), traks), nil
}

// rebuild puts boxes together again, with some of them replaced (nil: left out).
func rebuild(list []box, with map[string][]byte) ([]byte, error) {
	var out []byte
	for _, x := range list {
		if b, ok := with[x.kind]; ok {
			out = append(out, b...)
		} else {
			out = append(out, x.all...)
		}
	}
	return out, nil
}

// sampleTables is the index of a track: how long every sample lasts, when it is shown, how large it is and where it is.
func sampleTables(t *flatTrack, where []uint32, base uint32) [][]byte {
	var times, shifts, sizes, keys, groups, places []uint32
	moved, nTimes, nShifts, nGroups := false, uint32(0), uint32(0), uint32(0)
	for i, s := range t.samples {
		if i > 0 && s.dur == t.samples[i-1].dur {
			times[len(times)-2]++
		} else {
			times = append(times, 1, s.dur)
			nTimes++
		}
		if i > 0 && s.shift == t.samples[i-1].shift {
			shifts[len(shifts)-2]++
		} else {
			shifts = append(shifts, 1, uint32(s.shift))
			nShifts++
		}
		moved = moved || s.shift != 0
		sizes = append(sizes, s.size)
		if s.sync {
			keys = append(keys, uint32(i+1))
		}
	}
	for i, c := range t.chunks {
		if i == 0 || c.samples != t.chunks[i-1].samples {
			groups = append(groups, uint32(i+1), uint32(c.samples), 1)
			nGroups++
		}
		places = append(places, base+where[i])
	}
	out := [][]byte{makeBox("stts", u32s(0, nTimes), u32s(times...))}
	if moved {
		out = append(out, makeBox("ctts", u32s(1<<24, nShifts), u32s(shifts...))) // version 1: may be negative
	}
	if len(keys) < len(t.samples) {
		out = append(out, makeBox("stss", u32s(0, uint32(len(keys))), u32s(keys...)))
	}
	return append(out, makeBox("stsc", u32s(0, nGroups), u32s(groups...)), makeBox("stsz", u32s(0, 0, uint32(len(sizes))), u32s(sizes...)),
		makeBox("stco", u32s(0, uint32(len(places))), u32s(places...)))
}
