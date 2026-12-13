package main

import (
	"bytes"
	"context"
	"io"
	"os"
	"sync/atomic"
	"time"

	"go.mau.fi/whatsmeow"
)

// Upload progress. whatsmeow encrypts into a temp file and then streams that file to WhatsApp's media
// server, so counting the bytes read back from the temp file tells us how much has been sent.

type progressKey struct{}

// withProgress makes uploads started under ctx report {"type":"upload","id":reqID,"sent":..,"total":..}.
func withProgress(ctx context.Context, reqID int) context.Context {
	return context.WithValue(ctx, progressKey{}, reqID)
}

type progFile struct {
	*os.File
	id    int
	total int64
	read  atomic.Int64
	last  atomic.Int64 // unix ms of the last event
}

func (p *progFile) Seek(off int64, whence int) (int64, error) {
	if whence == io.SeekStart && off == 0 {
		p.read.Store(0) // (re)starting a pass over the file
	}
	return p.File.Seek(off, whence)
}

func (p *progFile) Read(b []byte) (int, error) {
	n, err := p.File.Read(b)
	if n > 0 {
		sent := p.read.Add(int64(n))
		if p.total == 0 {
			if st, e := p.File.Stat(); e == nil {
				p.total = st.Size()
			}
		}
		now := time.Now().UnixMilli()
		if last := p.last.Load(); now-last >= 80 || sent >= p.total {
			if p.last.CompareAndSwap(last, now) {
				emit(map[string]any{"type": "upload", "id": p.id, "sent": min(sent, p.total), "total": p.total})
			}
		}
	}
	return n, err
}

// uploadWithProgress is wa.Upload, but reports progress when ctx carries a request id.
func uploadWithProgress(ctx context.Context, data []byte, mt whatsmeow.MediaType, reqID int) (whatsmeow.UploadResponse, error) {
	f, err := os.CreateTemp("", "wachat-upload-*")
	if err != nil {
		return wa.Upload(ctx, data, mt)
	}
	defer func() { f.Close(); os.Remove(f.Name()) }()
	pf := &progFile{File: f, id: reqID}
	emit(map[string]any{"type": "upload", "id": reqID, "sent": 0, "total": len(data)})
	return wa.UploadReader(ctx, bytes.NewReader(data), pf, mt)
}
