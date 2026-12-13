package main

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func makeWAV(samples int, rate uint32, channels uint16) []byte {
	data := make([]byte, samples*2)
	b := make([]byte, 44, 44+len(data))
	copy(b, "RIFF")
	binary.LittleEndian.PutUint32(b[4:], uint32(36+len(data)))
	copy(b[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(b[16:], 16)
	binary.LittleEndian.PutUint16(b[20:], 1)
	binary.LittleEndian.PutUint16(b[22:], channels)
	binary.LittleEndian.PutUint32(b[24:], rate)
	binary.LittleEndian.PutUint32(b[28:], rate*uint32(channels)*2)
	binary.LittleEndian.PutUint16(b[32:], channels*2)
	binary.LittleEndian.PutUint16(b[34:], 16)
	copy(b[36:], "data")
	binary.LittleEndian.PutUint32(b[40:], uint32(len(data)))
	return append(b, data...)
}

func TestCheckWAV(t *testing.T) {
	if err := checkWAV(makeWAV(16000, 16000, 1)); err != nil {
		t.Fatalf("good wav rejected: %v", err)
	}
	cases := map[string][]byte{
		"too short":  makeWAV(100, 16000, 1),
		"too long":   makeWAV(16000*340, 16000, 1),
		"wrong rate": makeWAV(16000, 44100, 1),
		"stereo":     makeWAV(16000, 16000, 2),
		"not wav":    append([]byte("hello this is not audio at all......"), make([]byte, 4000)...),
	}
	trunc := makeWAV(16000, 16000, 1)
	cases["header lies about length"] = trunc[:len(trunc)-10]
	for name, in := range cases {
		if checkWAV(in) == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestCleanTranscript(t *testing.T) {
	got := cleanTranscript(" Hello there.\r\n[BLANK_AUDIO]\n\n How are you? \n")
	if got != "Hello there. How are you?" {
		t.Errorf("got %q", got)
	}
	if cleanTranscript("[BLANK_AUDIO]\n") != "" {
		t.Error("only markers should give an empty result")
	}
	if n := len([]rune(cleanTranscript(strings.Repeat("é", 30000)))); n != maxTranscriptLen {
		t.Errorf("not capped: %d", n)
	}
}

func TestTranscriptCacheAndMissingModel(t *testing.T) {
	openTestDB(t)
	if _, ok := getTranscript("c@s.whatsapp.net", "m1"); ok {
		t.Fatal("phantom transcript")
	}
	putTranscript("c@s.whatsapp.net", "m1", "hello")
	if s, _ := transcribe(context.Background(), "c@s.whatsapp.net", "m1", ""); s != "hello" {
		t.Errorf("cache not used: %q", s)
	}
	t.Setenv("WACHAT_WHISPER", t.TempDir())
	if ok, why := whisperReady(); ok || why == "" {
		t.Error("an empty folder must report the model as missing")
	}
	_, err := transcribe(context.Background(), "c@s.whatsapp.net", "new", base64.StdEncoding.EncodeToString(makeWAV(16000, 16000, 1)))
	if err == nil || !strings.Contains(err.Error(), "not installed") {
		t.Errorf("want a clear 'not installed' error, got %v", err)
	}
	// stored on the message when listing
	msgs := []msgRow{{ID: "m1", Chat: "c@s.whatsapp.net", Kind: "audio"}}
	msgs[0].Transcript, _ = getTranscript(msgs[0].Chat, msgs[0].ID)
	if msgs[0].Transcript != "hello" {
		t.Error("transcript not attached")
	}
}

// Runs the real recogniser on a spoken clip. Skipped unless WACHAT_TEST_WAV points at a 16 kHz mono wav.
func TestTranscribeRealModel(t *testing.T) {
	wavPath := os.Getenv("WACHAT_TEST_WAV")
	if wavPath == "" {
		t.Skip("set WACHAT_TEST_WAV to run")
	}
	openTestDB(t)
	t.Setenv("WACHAT_WHISPER", filepath.Join("whisper"))
	b, err := os.ReadFile(wavPath)
	if err != nil {
		t.Fatal(err)
	}
	// Recorders add extra chunks; the app sends a canonical 44-byte header, so rebuild one around the samples.
	i := strings.Index(string(b), "data")
	if i < 0 {
		t.Fatal("no data chunk")
	}
	samples := b[i+8:]
	canon := makeWAV(len(samples)/2, 16000, 1)
	copy(canon[44:], samples)
	text, err := transcribe(context.Background(), "c@s.whatsapp.net", "real1", base64.StdEncoding.EncodeToString(canon))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.ToLower(text), "voice message") {
		t.Errorf("unexpected transcript: %q", text)
	}
	if again, _ := getTranscript("c@s.whatsapp.net", "real1"); again != text {
		t.Error("transcript was not cached")
	}
}
