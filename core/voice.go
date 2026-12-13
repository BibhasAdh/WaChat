package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"math/bits"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

// Voice messages. The webview records Opus inside a WebM container (all Chromium offers), but WhatsApp
// wants Ogg Opus. The audio itself is already what WhatsApp needs, so we only repackage the Opus
// packets from WebM into Ogg: no decoding, no re-encoding, no quality loss.

const (
	idSegment     = 0x18538067
	idCluster     = 0x1F43B675
	idBlockGroup  = 0xA0
	idTracks      = 0x1654AE6B
	idTrackEntry  = 0xAE
	idSimpleBlock = 0xA3
	idBlock       = 0xA1
	idCodecPriv   = 0x63A2

	maxVoiceBytes = 12 << 20
	voiceMime     = "audio/ogg; codecs=opus"
)

// readID reads an EBML element id (the length marker bits are part of an id).
func readID(b []byte, pos int) (id uint32, n int, ok bool) {
	if pos >= len(b) {
		return 0, 0, false
	}
	n = bits.LeadingZeros8(b[pos]) + 1
	if n > 4 || pos+n > len(b) {
		return 0, 0, false
	}
	for i := 0; i < n; i++ {
		id = id<<8 | uint32(b[pos+i])
	}
	return id, n, true
}

// readSize reads an EBML data size. unknown is set for the "all ones" live-stream marker.
func readSize(b []byte, pos int) (size uint64, n int, unknown, ok bool) {
	if pos >= len(b) {
		return 0, 0, false, false
	}
	n = bits.LeadingZeros8(b[pos]) + 1
	if n > 8 || pos+n > len(b) {
		return 0, 0, false, false
	}
	mask := uint64(0xFF) >> n
	size = uint64(b[pos]) & mask
	unknown = size == mask
	for i := 1; i < n; i++ {
		size = size<<8 | uint64(b[pos+i])
		if b[pos+i] != 0xFF {
			unknown = false
		}
	}
	return size, n, unknown, true
}

// blockFrame returns the frame inside a Matroska (Simple)Block.
func blockFrame(b []byte) ([]byte, error) {
	if len(b) < 4 {
		return nil, errors.New("short block")
	}
	n := bits.LeadingZeros8(b[0]) + 1 // track number is a variable-length integer
	hdr := n + 3                      // + 2 bytes timecode + 1 byte flags
	if n > 8 || len(b) < hdr {
		return nil, errors.New("short block")
	}
	if (b[n+2]>>1)&3 != 0 {
		return nil, errors.New("laced audio blocks are not supported")
	}
	return b[hdr:], nil
}

// extractOpus walks a WebM file and returns the OpusHead (from CodecPrivate, if present) and the
// Opus packets in order. Containers MediaRecorder writes use "unknown size" for the Segment and
// Clusters, so those are entered rather than skipped. A file cut off in the middle yields the
// packets read so far.
func extractOpus(b []byte) (head []byte, packets [][]byte, err error) {
	pos := 0
	for pos < len(b) {
		id, n, ok := readID(b, pos)
		if !ok {
			break
		}
		size, m, unknown, ok := readSize(b, pos+n)
		if !ok {
			break
		}
		pos += n + m
		switch id {
		case idSegment, idCluster, idBlockGroup, idTracks, idTrackEntry:
			continue // containers: their children follow immediately
		}
		if unknown {
			return nil, nil, fmt.Errorf("unsupported unknown-size element 0x%X", id)
		}
		if size > uint64(len(b)-pos) {
			break // truncated
		}
		body := b[pos : pos+int(size)]
		pos += int(size)
		switch id {
		case idCodecPriv:
			if len(body) >= 19 && bytes.HasPrefix(body, []byte("OpusHead")) {
				head = append([]byte(nil), body...)
			}
		case idSimpleBlock, idBlock:
			frame, err := blockFrame(body)
			if err != nil {
				return nil, nil, err
			}
			if len(frame) > 0 {
				packets = append(packets, frame)
			}
		}
	}
	if len(packets) == 0 {
		return nil, nil, errors.New("no audio found in recording")
	}
	return head, packets, nil
}

// opusSamples is the duration of an Opus packet in 48 kHz samples, read from its table-of-contents byte.
func opusSamples(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, errors.New("empty opus packet")
	}
	cfg := int(p[0] >> 3)
	var frame int
	switch {
	case cfg < 12: // SILK: 10, 20, 40, 60 ms
		frame = [4]int{480, 960, 1920, 2880}[cfg%4]
	case cfg < 16: // hybrid: 10, 20 ms
		frame = [2]int{480, 960}[cfg%2]
	default: // CELT: 2.5, 5, 10, 20 ms
		frame = [4]int{120, 240, 480, 960}[cfg%4]
	}
	frames := 1
	switch p[0] & 3 {
	case 1, 2:
		frames = 2
	case 3:
		if len(p) < 2 {
			return 0, errors.New("truncated opus packet")
		}
		frames = int(p[1] & 0x3F)
		if frames == 0 {
			return 0, errors.New("bad opus frame count")
		}
	}
	if n := frame * frames; n <= 5760 { // an Opus packet never exceeds 120 ms
		return n, nil
	}
	return 0, errors.New("opus packet too long")
}

var oggCRCTable = func() (t [256]uint32) {
	for i := range t {
		r := uint32(i) << 24
		for j := 0; j < 8; j++ {
			if r&0x80000000 != 0 {
				r = r<<1 ^ 0x04c11db7
			} else {
				r <<= 1
			}
		}
		t[i] = r
	}
	return
}()

func oggCRC(b []byte) (crc uint32) {
	for _, x := range b {
		crc = crc<<8 ^ oggCRCTable[byte(crc>>24)^x]
	}
	return
}

type oggWriter struct {
	buf    bytes.Buffer
	serial uint32
	seq    uint32
}

// page writes one Ogg page holding whole packets.
func (w *oggWriter) page(kind byte, granule int64, packets [][]byte) {
	var segs []byte
	var body bytes.Buffer
	for _, p := range packets {
		n := len(p)
		for n >= 255 {
			segs = append(segs, 255)
			n -= 255
		}
		segs = append(segs, byte(n)) // a final segment < 255 ends the packet (0 when the length is a multiple of 255)
		body.Write(p)
	}
	page := make([]byte, 27+len(segs), 27+len(segs)+body.Len())
	copy(page, "OggS")
	page[5] = kind
	binary.LittleEndian.PutUint64(page[6:], uint64(granule))
	binary.LittleEndian.PutUint32(page[14:], w.serial)
	binary.LittleEndian.PutUint32(page[18:], w.seq)
	page[26] = byte(len(segs))
	copy(page[27:], segs)
	page = append(page, body.Bytes()...)
	binary.LittleEndian.PutUint32(page[22:], oggCRC(page))
	w.buf.Write(page)
	w.seq++
}

// waveformOf makes the 64-value (0..100) bar graph WhatsApp shows for a voice note. Opus packets are
// larger when there is more sound, so packet sizes are a good loudness proxy and need no decoding.
func waveformOf(packets [][]byte) []byte {
	const bars = 64
	out := make([]byte, bars)
	if len(packets) == 0 {
		return out
	}
	sum := make([]float64, bars)
	cnt := make([]int, bars)
	for i, p := range packets {
		b := i * bars / len(packets)
		sum[b] += float64(len(p))
		cnt[b]++
	}
	avg := make([]float64, bars)
	max := 0.0
	for b := range avg {
		switch {
		case cnt[b] > 0:
			avg[b] = sum[b] / float64(cnt[b])
		case b > 0:
			avg[b] = avg[b-1] // clips shorter than 64 packets leave gaps: carry the last value
		}
		max = math.Max(max, avg[b])
	}
	if max > 0 {
		for b := range out {
			out[b] = byte(math.Round(avg[b] / max * 100))
		}
	}
	return out
}

// webmToOgg repackages a WebM/Opus recording as Ogg Opus. It returns the Ogg file, its length in whole
// seconds (at least 1) and a waveform for the chat bubble.
func webmToOgg(webm []byte) (ogg []byte, seconds int, waveform []byte, err error) {
	head, packets, err := extractOpus(webm)
	if err != nil {
		return nil, 0, nil, err
	}
	return packetsToOgg(head, packets)
}

// packetsToOgg wraps Opus packets (and their OpusHead, if known) in an Ogg stream.
func packetsToOgg(head []byte, packets [][]byte) (ogg []byte, seconds int, waveform []byte, err error) {
	if len(packets) == 0 {
		return nil, 0, nil, errors.New("no audio")
	}
	if head == nil { // no CodecPrivate: mono, standard pre-skip
		head = make([]byte, 19)
		copy(head, "OpusHead")
		head[8], head[9] = 1, 1
		binary.LittleEndian.PutUint16(head[10:], 312)
		binary.LittleEndian.PutUint32(head[12:], 48000)
	}
	w := &oggWriter{serial: 0x57614368} // "WaCh"
	w.page(0x02, 0, [][]byte{head})     // first page: stream start, OpusHead alone
	vendor := "wachat"
	tags := append([]byte("OpusTags"), 0, 0, 0, 0)
	binary.LittleEndian.PutUint32(tags[8:], uint32(len(vendor)))
	tags = append(append(tags, vendor...), 0, 0, 0, 0) // no user comments
	w.page(0, 0, [][]byte{tags})

	var pending [][]byte
	segs, total := 0, int64(0)
	flush := func(last bool) {
		if len(pending) == 0 && !last {
			return
		}
		kind := byte(0)
		if last {
			kind = 0x04 // end of stream
		}
		w.page(kind, total, pending)
		pending, segs = nil, 0
	}
	for _, p := range packets {
		n, err := opusSamples(p)
		if err != nil {
			return nil, 0, nil, err
		}
		need := len(p)/255 + 1
		if segs+need > 255 || len(pending) >= 50 { // keep pages small and within the 255-segment limit
			flush(false)
		}
		pending = append(pending, p)
		segs += need
		total += int64(n)
	}
	flush(true)

	seconds = int(math.Ceil(float64(total) / 48000))
	if seconds < 1 {
		seconds = 1
	}
	return w.buf.Bytes(), seconds, waveformOf(packets), nil
}

// sendVoice sends a recording (base64 WebM/Opus from the webview) as a WhatsApp voice message.
func sendVoice(ctx context.Context, to types.JID, b64 string) (msgRow, error) {
	if len(b64) > maxVoiceBytes*4/3+16 {
		return msgRow{}, errors.New("recording too large")
	}
	data, err := base64.StdEncoding.DecodeString(b64)
	if err != nil || len(data) > maxVoiceBytes {
		return msgRow{}, errors.New("bad recording data")
	}
	ogg, secs, wf, err := webmToOgg(data)
	if err != nil {
		return msgRow{}, err
	}
	return sendOgg(ctx, to, ogg, secs, wf)
}

// unpackOpus reads the app's "already encoded" voice format: u16 head length, the OpusHead (may be empty),
// then each Opus packet as u16 length + bytes. Used for voice notes the app has run through an effect.
func unpackOpus(data []byte) (head []byte, packets [][]byte, err error) {
	bad := errors.New("bad audio data")
	if len(data) < 2 {
		return nil, nil, bad
	}
	hl := int(binary.BigEndian.Uint16(data))
	data = data[2:]
	if hl > 255 || hl > len(data) {
		return nil, nil, bad
	}
	if hl > 0 {
		if hl < 19 || !bytes.HasPrefix(data, []byte("OpusHead")) {
			return nil, nil, bad
		}
		head = append([]byte(nil), data[:hl]...)
	}
	data = data[hl:]
	for len(data) > 0 {
		if len(data) < 2 {
			return nil, nil, bad
		}
		n := int(binary.BigEndian.Uint16(data))
		data = data[2:]
		if n == 0 || n > len(data) {
			return nil, nil, bad
		}
		if _, err := opusSamples(data[:n]); err != nil {
			return nil, nil, err
		}
		packets = append(packets, append([]byte(nil), data[:n]...))
		data = data[n:]
		if len(packets) > 30000 { // 10 minutes of 20 ms packets
			return nil, nil, errors.New("recording too long")
		}
	}
	if len(packets) == 0 {
		return nil, nil, bad
	}
	return head, packets, nil
}

// sendVoiceOpus sends a voice note the app already encoded as Opus (after applying a voice effect).
func sendVoiceOpus(ctx context.Context, to types.JID, b64 string) (msgRow, error) {
	if len(b64) > maxVoiceBytes*4/3+16 {
		return msgRow{}, errors.New("recording too large")
	}
	data, err := base64.StdEncoding.DecodeString(b64)
	if err != nil || len(data) > maxVoiceBytes {
		return msgRow{}, errors.New("bad recording data")
	}
	head, packets, err := unpackOpus(data)
	if err != nil {
		return msgRow{}, err
	}
	ogg, secs, wf, err := packetsToOgg(head, packets)
	if err != nil {
		return msgRow{}, err
	}
	return sendOgg(ctx, to, ogg, secs, wf)
}

func sendOgg(ctx context.Context, to types.JID, ogg []byte, secs int, wf []byte) (msgRow, error) {
	up, err := uploadCached(ctx, ogg, whatsmeow.MediaAudio)
	if err != nil {
		return msgRow{}, err
	}
	mt := voiceMime
	am := &waE2E.AudioMessage{URL: &up.URL, DirectPath: &up.DirectPath, MediaKey: up.MediaKey, Mimetype: &mt,
		FileEncSHA256: up.FileEncSHA256, FileSHA256: up.FileSHA256, FileLength: &up.FileLength,
		Seconds: proto.Uint32(uint32(secs)), PTT: proto.Bool(true), Waveform: wf}
	return finishSend(ctx, to, &waE2E.Message{AudioMessage: am}, am, "audio", "",
		mediaMeta{Mime: mt, Dur: secs, Size: up.FileLength}, ogg, "")
}
