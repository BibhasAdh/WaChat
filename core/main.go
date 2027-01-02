package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"

	_ "modernc.org/sqlite"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/store/sqlstore"
	waLog "go.mau.fi/whatsmeow/util/log"
	"rsc.io/qr"
)

// Protocol: newline-delimited JSON. Commands arrive on stdin, events leave on stdout.
// Logs go to stderr so stdout stays a clean event stream.

var wa *whatsmeow.Client

var (
	outMu sync.Mutex
	out   = json.NewEncoder(os.Stdout)
)

func emit(v any) {
	outMu.Lock()
	defer outMu.Unlock()
	_ = out.Encode(v)
}

type command struct {
	ID        int      `json:"id"`
	Cmd       string   `json:"cmd"`
	URL       string   `json:"url"`
	To        string   `json:"to"`
	Text      string   `json:"text"`
	Chat      string   `json:"chat"`
	Limit     int      `json:"limit"`
	Before    int64    `json:"before"`
	MsgID     string   `json:"msg_id"`
	Path      string   `json:"path"`
	ReplyID   string   `json:"reply_id"`
	Mentions  []string `json:"mentions"`
	Available bool     `json:"available"`
	State     string   `json:"state"`
	Key       string   `json:"key"`
	Value     bool     `json:"value"`
	Data      string   `json:"data"`
	Action    string   `json:"action"`
	JIDs      []string `json:"jids"`
	Seconds   int      `json:"seconds"`
	Query     string   `json:"query"`
	Options   []string `json:"options"`
	IDs       []string `json:"ids"`    // several messages at once
	Offset    int      `json:"offset"` // gallery: how many to skip
	At        int64    `json:"at"`     // when to send, in unix seconds
	Ref       int64    `json:"ref"`    // number of a scheduled message
	Lat       float64  `json:"lat"`
	Lng       float64  `json:"lng"`
	Thumb     string   `json:"thumb"` // base64 JPEG
}

func main() {
	dataDir := os.Getenv("WACHAT_DATA")
	if dataDir == "" {
		base, _ := os.UserConfigDir()
		dataDir = filepath.Join(base, "wachat")
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		fmt.Fprintln(os.Stderr, "mkdir:", err)
		os.Exit(1)
	}

	ctx := context.Background()
	dbLog := waLog.Stdout("db", "WARN", false)
	dsn := "file:" + filepath.ToSlash(filepath.Join(dataDir, "session.db")) + "?_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)"
	container, err := sqlstore.New(ctx, "sqlite", dsn, dbLog)
	if err != nil {
		fmt.Fprintln(os.Stderr, "store:", err)
		os.Exit(1)
	}
	device, err := container.GetFirstDevice(ctx)
	if err != nil {
		fmt.Fprintln(os.Stderr, "device:", err)
		os.Exit(1)
	}

	if err := openDB(filepath.Join(dataDir, "cache.db")); err != nil {
		fmt.Fprintln(os.Stderr, "cache:", err)
		os.Exit(1)
	}

	if err := initMediaDirs(dataDir); err != nil {
		fmt.Fprintln(os.Stderr, "media dirs:", err)
		os.Exit(1)
	}

	client := whatsmeow.NewClient(device, waLog.Stdout("wa", "WARN", false))
	wa = client
	client.AddEventHandler(func(evt any) { handleEvent(ctx, evt) })

	mergeTwinChats(ctx) // one chat per person: fold phone-number chats into their @lid twins
	takePhoneFlags(ctx) // so the first chat list already has what is muted, pinned and archived on the phone

	// Tell the UI right away so it can render from the local cache while we connect.
	paired := client.Store.ID != nil
	emit(map[string]any{"type": "ready", "paired": paired, "self": selfUsers(), "name": selfName()})

	if !paired {
		qrChan, _ := client.GetQRChannel(ctx)
		go func() {
			for item := range qrChan {
				if item.Event == "code" {
					png := qrDataURI(item.Code)
					lastQR.Store(png) // so a page that loaded late can still be given the current code
					emit(map[string]any{"type": "qr", "code": item.Code, "png": png})
				} else {
					emit(map[string]any{"type": "qr_status", "event": item.Event})
				}
			}
		}()
	}
	go func() {
		if err := client.Connect(); err != nil {
			emit(map[string]any{"type": "error", "error": "connect: " + err.Error()})
		}
	}()

	go scheduler(ctx)

	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 1<<20), 1<<24)
	for sc.Scan() {
		var c command
		if err := json.Unmarshal(bytes.TrimPrefix(sc.Bytes(), []byte("\xef\xbb\xbf")), &c); err != nil {
			emit(map[string]any{"type": "error", "error": "bad command: " + err.Error()})
			continue
		}
		dispatch(ctx, c)
	}
	client.Disconnect()
}

// qrDataURI renders the pairing code as a PNG data URI so the UI needs no QR library.
func qrDataURI(code string) string {
	c, err := qr.Encode(code, qr.L)
	if err != nil {
		return ""
	}
	c.Scale = 6
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(c.PNG())
}

// lastQR is the most recent pairing code (a PNG data URI), replayed to a UI that missed it.
var lastQR atomic.Value
