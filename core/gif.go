package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"go.mau.fi/whatsmeow/types"
)

const maxGifBytes = 24 << 20

// gifHostOK accepts only https links on Giphy's own servers, so the app never fetches arbitrary URLs.
func gifHostOK(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" {
		return false
	}
	h := strings.ToLower(u.Hostname())
	return h == "giphy.com" || strings.HasSuffix(h, ".giphy.com")
}

// sendGif downloads an MP4 from Giphy and sends it as a looping GIF.
func sendGif(ctx context.Context, to types.JID, link string) (msgRow, error) {
	if !gifHostOK(link) {
		return msgRow{}, fmt.Errorf("not a Giphy link")
	}
	cctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, http.MethodGet, link, nil)
	if err != nil {
		return msgRow{}, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return msgRow{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return msgRow{}, fmt.Errorf("download failed: %s", resp.Status)
	}
	f, err := os.CreateTemp("", "wachat-gif-*.mp4")
	if err != nil {
		return msgRow{}, err
	}
	path := f.Name()
	defer os.Remove(path)
	n, err := io.Copy(f, io.LimitReader(resp.Body, maxGifBytes+1))
	f.Close()
	if err != nil {
		return msgRow{}, err
	}
	if n > maxGifBytes {
		return msgRow{}, fmt.Errorf("that GIF is too large")
	}
	return sendFileEx(ctx, to, filepath.ToSlash(path), "", true)
}
