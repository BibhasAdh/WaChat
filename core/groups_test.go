package main

import (
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.mau.fi/whatsmeow"
)

func TestGroupValidation(t *testing.T) {
	if n, err := validGroupName("  Family \n"); err != nil || n != "Family" {
		t.Errorf("trim: %q %v", n, err)
	}
	if _, err := validGroupName("   "); err == nil {
		t.Error("blank name accepted")
	}
	if _, err := validGroupName(strings.Repeat("é", 26)); err == nil {
		t.Error("26-character name accepted")
	}
	if _, err := validGroupName(strings.Repeat("é", 25)); err != nil {
		t.Error("25 multibyte characters should fit (limit counts characters, not bytes)")
	}
	if _, err := validGroupTopic(strings.Repeat("a", 2049)); err == nil {
		t.Error("over-long description accepted")
	}
	if _, ok := participantAction("ban"); ok {
		t.Error("unknown action accepted")
	}
	if _, ok := participantAction("promote"); !ok {
		t.Error("promote rejected")
	}
	if _, err := parseParticipants([]string{"garbage", "x@g.us"}, whatsmeow.ParticipantChangeAdd); err == nil {
		t.Error("invalid people accepted")
	}
	p, err := parseParticipants([]string{"15551230001@s.whatsapp.net"}, whatsmeow.ParticipantChangeAdd)
	if err != nil || len(p) != 1 {
		t.Errorf("valid person: %v %v", p, err)
	}
	if _, ok := disappearingDurations[12345]; ok {
		t.Error("arbitrary disappearing duration accepted")
	}
}

func TestPhoneNumbers(t *testing.T) {
	if d := digitsOnly("+1 (555) 010-0100"); d != "15550100100" || !validPhone(d) {
		t.Errorf("got %q", d)
	}
	for _, bad := range []string{"", "12345", "0123456789", "1234567890123456"} {
		if validPhone(digitsOnly(bad)) {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestSquareJPEG(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, w, h int) string {
		img := image.NewNRGBA(image.Rect(0, 0, w, h)) // transparent
		for x := 0; x < w; x++ {
			img.Set(x, 0, color.NRGBA{255, 0, 0, 255})
		}
		p := filepath.Join(dir, name)
		f, _ := os.Create(p)
		png.Encode(f, img)
		f.Close()
		return p
	}
	b, err := squareJPEG(write("wide.png", 400, 200))
	if err != nil {
		t.Fatal(err)
	}
	cfg, format, err := image.DecodeConfig(strings.NewReader(string(b)))
	if err != nil || format != "jpeg" || cfg.Width != 640 || cfg.Height != 640 {
		t.Errorf("want 640x640 jpeg, got %v %v %v", cfg, format, err)
	}
	if _, err := squareJPEG(write("tiny.png", 50, 50)); err == nil {
		t.Error("tiny picture accepted")
	}
	txt := filepath.Join(dir, "x.png")
	os.WriteFile(txt, []byte("not an image"), 0o600)
	if _, err := squareJPEG(txt); err == nil {
		t.Error("non-image accepted")
	}
	if _, err := squareJPEG(dir); err == nil {
		t.Error("directory accepted")
	}
}
