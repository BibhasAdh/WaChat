package main

import (
	"bytes"
	"encoding/binary"
	"testing"
)

// ---- helpers that build a WebM the way MediaRecorder does (unknown-size Segment and Clusters) ----

func ebmlID(id uint32) []byte {
	switch {
	case id > 0xFFFFFF:
		return []byte{byte(id >> 24), byte(id >> 16), byte(id >> 8), byte(id)}
	case id > 0xFFFF:
		return []byte{byte(id >> 16), byte(id >> 8), byte(id)}
	case id > 0xFF:
		return []byte{byte(id >> 8), byte(id)}
	}
	return []byte{byte(id)}
}

var unknownSize = []byte{0x01, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}

func ebmlEl(id uint32, body []byte) []byte {
	size := make([]byte, 8)
	binary.BigEndian.PutUint64(size, uint64(len(body)))
	size[0] = 0x01 // 8-byte size field
	return append(append(ebmlID(id), size...), body...)
}

func simpleBlock(tc int16, frame []byte, flags byte) []byte {
	b := []byte{0x81, byte(tc >> 8), byte(tc), flags} // track 1
	return ebmlEl(idSimpleBlock, append(b, frame...))
}

func opusHead() []byte {
	h := make([]byte, 19)
	copy(h, "OpusHead")
	h[8], h[9] = 1, 1
	binary.LittleEndian.PutUint16(h[10:], 312)
	binary.LittleEndian.PutUint32(h[12:], 48000)
	return h
}

// pkt makes a fake Opus packet: a real table-of-contents byte followed by n-1 filler bytes.
func pkt(toc byte, n int, seed byte) []byte {
	p := make([]byte, n)
	p[0] = toc
	for i := 1; i < n; i++ {
		p[i] = byte(i) ^ seed
	}
	return p
}

const (
	tocCELT20 = 19 << 3 // CELT, 20 ms, one frame
	tocHybrid = 15 << 3 // hybrid, 20 ms, one frame
)

func buildWebm(head []byte, packets [][]byte) []byte {
	var cluster []byte
	cluster = append(cluster, ebmlEl(0xE7, []byte{0})...) // cluster timecode
	for i, p := range packets {
		cluster = append(cluster, simpleBlock(int16(i*20), p, 0x80)...)
	}
	var out []byte
	out = append(out, ebmlEl(0x1A45DFA3, ebmlEl(0x4282, []byte("webm")))...) // EBML header
	out = append(out, ebmlID(idSegment)...)
	out = append(out, unknownSize...)
	out = append(out, ebmlEl(0x1549A966, ebmlEl(0x2AD7B1, []byte{0x0F, 0x42, 0x40}))...) // Info
	entry := ebmlEl(0xD7, []byte{1})
	entry = append(entry, ebmlEl(0x83, []byte{2})...)
	if head != nil {
		entry = append(entry, ebmlEl(idCodecPriv, head)...)
	}
	out = append(out, ebmlEl(idTracks, ebmlEl(idTrackEntry, entry))...)
	out = append(out, ebmlID(idCluster)...)
	out = append(out, unknownSize...)
	return append(out, cluster...)
}

// ---- an independent Ogg reader, so the writer is not checked against itself ----

// refCRC is the Ogg CRC-32 straight from its definition (poly 0x04C11DB7, MSB first, init 0, no final xor).
func refCRC(b []byte) (crc uint32) {
	for _, x := range b {
		crc ^= uint32(x) << 24
		for i := 0; i < 8; i++ {
			if crc&0x80000000 != 0 {
				crc = crc<<1 ^ 0x04c11db7
			} else {
				crc <<= 1
			}
		}
	}
	return
}

type oggPage struct {
	kind    byte
	granule int64
	serial  uint32
	seq     uint32
	crcOK   bool
	nseg    int
	packets [][]byte
}

func readOgg(t *testing.T, b []byte) []oggPage {
	t.Helper()
	var pages []oggPage
	for pos := 0; pos < len(b); {
		if len(b)-pos < 27 || string(b[pos:pos+4]) != "OggS" {
			t.Fatalf("no capture pattern at %d", pos)
		}
		nseg := int(b[pos+26])
		segs := b[pos+27 : pos+27+nseg]
		bodyLen := 0
		for _, s := range segs {
			bodyLen += int(s)
		}
		end := pos + 27 + nseg + bodyLen
		raw := append([]byte(nil), b[pos:end]...)
		stored := binary.LittleEndian.Uint32(raw[22:])
		binary.LittleEndian.PutUint32(raw[22:], 0)
		pg := oggPage{kind: b[pos+5], granule: int64(binary.LittleEndian.Uint64(b[pos+6:])), serial: binary.LittleEndian.Uint32(b[pos+14:]),
			seq: binary.LittleEndian.Uint32(b[pos+18:]), crcOK: refCRC(raw) == stored, nseg: nseg}
		body := b[pos+27+nseg : end]
		var cur []byte
		off := 0
		for _, s := range segs {
			cur = append(cur, body[off:off+int(s)]...)
			off += int(s)
			if s < 255 {
				pg.packets = append(pg.packets, cur)
				cur = nil
			}
		}
		if cur != nil {
			t.Fatalf("page %d ends mid-packet", len(pages))
		}
		pages = append(pages, pg)
		pos = end
	}
	return pages
}

func TestWebmToOggRoundTrip(t *testing.T) {
	in := [][]byte{
		pkt(tocCELT20, 40, 1),
		pkt(tocCELT20, 300, 2),  // longer than 255: needs lacing across segments
		pkt(tocCELT20|1, 90, 3), // code 1: two 20 ms frames
		pkt(tocHybrid, 255, 4),  // exactly 255 bytes: needs a terminating zero segment
		pkt(tocCELT20|3, 70, 5), // code 3: frame count in the second byte (set below)
	}
	in[4][1] = 3 // three frames of 20 ms
	head := opusHead()
	ogg, secs, wf, err := webmToOgg(buildWebm(head, in))
	if err != nil {
		t.Fatal(err)
	}
	pages := readOgg(t, ogg)

	if pages[0].kind != 0x02 || len(pages[0].packets) != 1 || !bytes.Equal(pages[0].packets[0], head) {
		t.Fatalf("first page must be the BOS page carrying OpusHead: %+v", pages[0])
	}
	if len(pages[1].packets) != 1 || !bytes.HasPrefix(pages[1].packets[0], []byte("OpusTags")) {
		t.Fatalf("second page must carry OpusTags")
	}
	var got [][]byte
	for i, p := range pages {
		if !p.crcOK {
			t.Errorf("page %d: bad CRC", i)
		}
		if p.seq != uint32(i) || p.serial != pages[0].serial {
			t.Errorf("page %d: seq/serial wrong (%d, %x)", i, p.seq, p.serial)
		}
		if i >= 2 {
			got = append(got, p.packets...)
		}
	}
	if len(got) != len(in) {
		t.Fatalf("got %d audio packets, want %d", len(got), len(in))
	}
	for i := range in {
		if !bytes.Equal(got[i], in[i]) {
			t.Errorf("packet %d changed (len %d vs %d)", i, len(got[i]), len(in[i]))
		}
	}
	last := pages[len(pages)-1]
	if last.kind&0x04 == 0 {
		t.Error("last page must have the end-of-stream flag")
	}
	want := int64(960 + 960 + 1920 + 960 + 2880) // see the packet table-of-contents bytes above
	if last.granule != want {
		t.Errorf("final granule position = %d, want %d", last.granule, want)
	}
	if secs != 1 { // 0.14 s rounds up to the minimum of 1
		t.Errorf("seconds = %d, want 1", secs)
	}
	if len(wf) != 64 {
		t.Errorf("waveform has %d bars, want 64", len(wf))
	}
}

func TestWebmToOggLongRecordingSplitsPages(t *testing.T) {
	var in [][]byte
	for i := 0; i < 500; i++ { // 10 seconds of 20 ms packets with varying loudness
		in = append(in, pkt(tocCELT20, 20+(i%37)*5, byte(i)))
	}
	ogg, secs, wf, err := webmToOgg(buildWebm(opusHead(), in))
	if err != nil {
		t.Fatal(err)
	}
	pages := readOgg(t, ogg)
	if len(pages) < 10 {
		t.Fatalf("expected many pages, got %d", len(pages))
	}
	var count int
	var prev int64
	for i, p := range pages {
		if !p.crcOK || p.nseg > 255 {
			t.Errorf("page %d invalid (crc=%v segments=%d)", i, p.crcOK, p.nseg)
		}
		if p.granule < prev {
			t.Errorf("page %d: granule went backwards", i)
		}
		prev = p.granule
		if i >= 2 {
			count += len(p.packets)
		}
	}
	if count != 500 || prev != 500*960 {
		t.Fatalf("packets=%d granule=%d, want 500 and %d", count, prev, 500*960)
	}
	if secs != 10 {
		t.Errorf("seconds = %d, want 10", secs)
	}
	max := byte(0)
	for _, v := range wf {
		if v > 100 {
			t.Fatalf("waveform value %d out of range", v)
		}
		if v > max {
			max = v
		}
	}
	if max != 100 {
		t.Errorf("loudest bar should be scaled to 100, got %d", max)
	}
}

func TestWebmWithoutCodecPrivateGetsDefaultHead(t *testing.T) {
	ogg, _, _, err := webmToOgg(buildWebm(nil, [][]byte{pkt(tocCELT20, 30, 9)}))
	if err != nil {
		t.Fatal(err)
	}
	h := readOgg(t, ogg)[0].packets[0]
	if len(h) != 19 || string(h[:8]) != "OpusHead" || h[9] != 1 || binary.LittleEndian.Uint32(h[12:]) != 48000 {
		t.Fatalf("bad default OpusHead: %x", h)
	}
}

func TestWebmToOggRejectsBadInput(t *testing.T) {
	good := buildWebm(opusHead(), [][]byte{pkt(tocCELT20, 40, 1), pkt(tocCELT20, 50, 2)})
	for name, in := range map[string][]byte{
		"empty":             nil,
		"text":              []byte("this is not a webm file at all"),
		"no data":           buildWebm(opusHead(), nil),
		"empty opus packet": buildWebm(opusHead(), [][]byte{pkt(tocCELT20, 30, 1)})[:0],
	} {
		if _, _, _, err := webmToOgg(in); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
	// A recording cut off mid-block keeps what was complete instead of failing.
	cut := good[:len(good)-10]
	ogg, _, _, err := webmToOgg(cut)
	if err != nil {
		t.Fatalf("truncated file should still convert its complete packets: %v", err)
	}
	if n := len(readOgg(t, ogg)[2].packets); n != 1 {
		t.Errorf("want the 1 complete packet, got %d", n)
	}
	// Laced blocks (several frames per block) are refused rather than mangled.
	laced := buildWebm(opusHead(), nil)
	laced = append(laced, simpleBlock(0, pkt(tocCELT20, 30, 1), 0x82)...)
	if _, _, _, err := webmToOgg(laced); err == nil {
		t.Error("laced block should be rejected")
	}
	// A packet claiming an impossible length is refused.
	bad := pkt(tocCELT20|3, 20, 1)
	bad[1] = 0 // frame count 0
	if _, _, _, err := webmToOgg(buildWebm(opusHead(), [][]byte{bad})); err == nil {
		t.Error("zero-frame packet should be rejected")
	}
}

func TestOpusSamples(t *testing.T) {
	for _, c := range []struct {
		toc  []byte
		want int
	}{
		{[]byte{0 << 3}, 480},        // SILK 10 ms
		{[]byte{3 << 3}, 2880},       // SILK 60 ms
		{[]byte{12 << 3}, 480},       // hybrid 10 ms
		{[]byte{16 << 3}, 120},       // CELT 2.5 ms
		{[]byte{19 << 3}, 960},       // CELT 20 ms
		{[]byte{19<<3 | 1}, 1920},    // two frames
		{[]byte{19<<3 | 2}, 1920},    // two frames, different sizes
		{[]byte{19<<3 | 3, 6}, 5760}, // six frames: exactly the 120 ms maximum
	} {
		if got, err := opusSamples(c.toc); err != nil || got != c.want {
			t.Errorf("toc %x: got %d, %v; want %d", c.toc, got, err, c.want)
		}
	}
	if _, err := opusSamples([]byte{3<<3 | 3, 40}); err == nil { // 40 x 60 ms: far beyond 120 ms
		t.Error("over-long packet should fail")
	}
	if _, err := opusSamples(nil); err == nil {
		t.Error("empty packet should fail")
	}
}

func packUnit(head []byte, packets [][]byte) []byte {
	b := binary.BigEndian.AppendUint16(nil, uint16(len(head)))
	b = append(b, head...)
	for _, p := range packets {
		b = binary.BigEndian.AppendUint16(b, uint16(len(p)))
		b = append(b, p...)
	}
	return b
}

func TestUnpackOpusRoundTripToOgg(t *testing.T) {
	in := [][]byte{pkt(tocCELT20, 40, 1), pkt(tocCELT20, 300, 2), pkt(tocHybrid, 60, 3)}
	head, packets, err := unpackOpus(packUnit(opusHead(), in))
	if err != nil || len(packets) != 3 || !bytes.Equal(head, opusHead()) {
		t.Fatalf("unpack: %v %d", err, len(packets))
	}
	ogg, secs, _, err := packetsToOgg(head, packets)
	if err != nil || secs != 1 {
		t.Fatalf("ogg: %v secs=%d", err, secs)
	}
	var got [][]byte
	for i, p := range readOgg(t, ogg) {
		if !p.crcOK {
			t.Errorf("page %d bad crc", i)
		}
		if i >= 2 {
			got = append(got, p.packets...)
		}
	}
	for i := range in {
		if !bytes.Equal(got[i], in[i]) {
			t.Errorf("packet %d changed", i)
		}
	}
	// no head supplied: the default is used
	if _, _, err := unpackOpus(packUnit(nil, in)); err != nil {
		t.Errorf("empty head must be allowed: %v", err)
	}
}

func TestUnpackOpusRejectsGarbage(t *testing.T) {
	good := pkt(tocCELT20, 40, 1)
	for name, in := range map[string][]byte{
		"empty":             nil,
		"one byte":          {0},
		"head too long":     {0x01, 0x00},
		"head not OpusHead": packUnit(bytes.Repeat([]byte{7}, 19), [][]byte{good}),
		"no packets":        packUnit(opusHead(), nil),
		"zero-length pkt":   append(packUnit(opusHead(), nil), 0, 0),
		"length past end":   append(packUnit(opusHead(), nil), 0xFF, 0xFF, 1, 2, 3),
		"truncated length":  append(packUnit(opusHead(), [][]byte{good}), 9),
		"bad opus packet":   packUnit(opusHead(), [][]byte{{tocCELT20 | 3, 0}}),
	} {
		if _, _, err := unpackOpus(in); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
