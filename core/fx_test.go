package main

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"testing"
)

// Optional: feeds output captured from the browser's encoder through the real packaging code.
func TestBrowserEncodedEffects(t *testing.T) {
	in := os.Getenv("WACHAT_FX_JSON")
	if in == "" {
		t.Skip("set WACHAT_FX_JSON")
	}
	raw, err := os.ReadFile(in)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Results map[string]struct {
			B64     string  `json:"b64"`
			Seconds float64 `json:"seconds"`
		} `json:"results"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	outs := map[string]string{}
	for name, r := range doc.Results {
		data, _ := base64.StdEncoding.DecodeString(r.B64)
		head, packets, err := unpackOpus(data)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		ogg, secs, wf, err := packetsToOgg(head, packets)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		for i, p := range readOgg(t, ogg) {
			if !p.crcOK {
				t.Errorf("%s page %d bad crc", name, i)
			}
		}
		if float64(secs) < r.Seconds || float64(secs) > r.Seconds+1.01 {
			t.Errorf("%s: %d s vs %.2f s of audio", name, secs, r.Seconds)
		}
		if len(wf) != 64 {
			t.Errorf("%s: waveform %d", name, len(wf))
		}
		outs[name] = base64.StdEncoding.EncodeToString(ogg)
	}
	b, _ := json.Marshal(outs)
	if p := os.Getenv("WACHAT_FX_OUT"); p != "" {
		os.WriteFile(p, b, 0o600)
	}
}
