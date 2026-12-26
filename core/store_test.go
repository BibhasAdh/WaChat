package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

func openTestDB(t *testing.T) {
	t.Helper()
	if err := openDB(filepath.Join(t.TempDir(), "cache.db")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() }) // Windows cannot delete an open file
}

// A cached upload must keep the media key and hashes, or recipients cannot decrypt the media.
func TestUploadCacheKeepsMediaKey(t *testing.T) {
	openTestDB(t)
	in := whatsmeow.UploadResponse{
		URL: "https://example/u", DirectPath: "/d", Handle: "h",
		MediaKey: bytes.Repeat([]byte{1}, 32), FileEncSHA256: bytes.Repeat([]byte{2}, 32),
		FileSHA256: bytes.Repeat([]byte{3}, 32), FileLength: 12345,
	}
	putUpload("v2|k", in)
	out, ok := getUpload("v2|k")
	if !ok {
		t.Fatal("cached upload not found")
	}
	if !bytes.Equal(out.MediaKey, in.MediaKey) || !bytes.Equal(out.FileEncSHA256, in.FileEncSHA256) ||
		!bytes.Equal(out.FileSHA256, in.FileSHA256) || out.FileLength != in.FileLength || out.URL != in.URL || out.DirectPath != in.DirectPath {
		t.Fatalf("round trip lost fields: %+v", out)
	}
}

// Entries written by the buggy v1 cache (no media key) must never be reused.
func TestUploadCacheRejectsKeylessEntry(t *testing.T) {
	openTestDB(t)
	putUpload("v2|bad", whatsmeow.UploadResponse{URL: "u", DirectPath: "d"})
	if _, ok := getUpload("v2|bad"); ok {
		t.Fatal("entry without a media key was accepted")
	}
}

// A late "delivered" receipt must not downgrade a "read", and counts must be per person.
func TestReceiptsNeverDowngrade(t *testing.T) {
	openTestDB(t)
	saveReceipt("g@g.us", "m1", "a@s.whatsapp.net", "read", 100)
	saveReceipt("g@g.us", "m1", "a@s.whatsapp.net", "delivered", 200) // arrives late
	saveReceipt("g@g.us", "m1", "b@s.whatsapp.net", "delivered", 150)
	d, r := receiptCounts("g@g.us", "m1")
	if d != 2 || r != 1 {
		t.Fatalf("delivered=%d read=%d, want 2 and 1", d, r)
	}
	saveReceipt("g@g.us", "m1", "b@s.whatsapp.net", "read", 300) // upgrade
	if d, r = receiptCounts("g@g.us", "m1"); d != 2 || r != 2 {
		t.Fatalf("after upgrade delivered=%d read=%d, want 2 and 2", d, r)
	}
	for _, x := range listReceipts("g@g.us", "m1") {
		if x["user"] == "a@s.whatsapp.net" && x["ts"] != int64(100) {
			t.Fatalf("read timestamp was overwritten: %v", x)
		}
	}
}

// Message listings carry the counts so ticks render without a second query.
func TestListMessagesIncludesReceiptCounts(t *testing.T) {
	openTestDB(t)
	if _, err := saveMessage(msgRow{ID: "m1", Chat: "c@s.whatsapp.net", Sender: "me", FromMe: true, TS: 10, Kind: "text", Text: "hi"}); err != nil {
		t.Fatal(err)
	}
	saveReceipt("c@s.whatsapp.net", "m1", "c@s.whatsapp.net", "read", 20)
	msgs := listMessages("c@s.whatsapp.net", 10, 0)
	if len(msgs) != 1 || msgs[0].Delivered != 1 || msgs[0].Read != 1 {
		t.Fatalf("unexpected listing: %+v", msgs)
	}
}

// Picture URLs come from the network; only https on WhatsApp's CDN may be fetched.
func TestPictureHostAllowlist(t *testing.T) {
	ok := []string{"https://pps.whatsapp.net/v/t61/abc.jpg?x=1", "https://media.fbcdn.net/x.jpg"}
	bad := []string{"http://pps.whatsapp.net/a.jpg", "https://evil.example/a.jpg", "https://whatsapp.net.evil.example/a.jpg",
		"https://notwhatsapp.net/a.jpg", "file:///C:/Windows/win.ini", "https://127.0.0.1/a.jpg", ""}
	for _, s := range ok {
		if !pictureHost(s) {
			t.Errorf("should allow %q", s)
		}
	}
	for _, s := range bad {
		if pictureHost(s) {
			t.Errorf("should reject %q", s)
		}
	}
}

// Cleaning up old full-size pictures must leave the current one, the preview and other chats alone.
func TestRemoveOldFullAvatars(t *testing.T) {
	avatarDir = t.TempDir()
	a, b := "a@s.whatsapp.net", "b@s.whatsapp.net"
	old, cur := fullAvatarFile(a, "1"), fullAvatarFile(a, "2")
	keep := []string{cur, avatarFile(a, "2"), fullAvatarFile(b, "1")}
	for _, p := range append([]string{old}, keep...) {
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	removeOldFullAvatars(a, cur)
	if fileExists(old) {
		t.Fatal("old full-size picture was kept")
	}
	for _, p := range keep {
		if !fileExists(p) {
			t.Fatalf("%s was removed", p)
		}
	}
}

// A new picture id must map to a new file, so the UI never serves a stale cached image.
func TestAvatarFilePerPictureID(t *testing.T) {
	avatarDir = t.TempDir()
	if avatarFile("a@s.whatsapp.net", "1") == avatarFile("a@s.whatsapp.net", "2") {
		t.Fatal("different picture ids share a path")
	}
	if avatarFile("a@s.whatsapp.net", "1") == avatarFile("b@s.whatsapp.net", "1") {
		t.Fatal("different chats share a path")
	}
}

// Tagged people must survive a save/list round trip, in order.
func TestMentionsRoundTrip(t *testing.T) {
	openTestDB(t)
	in := []string{"111@s.whatsapp.net", "222@lid"}
	if _, err := saveMessage(msgRow{ID: "m1", Chat: "g@g.us", Sender: "x", TS: 5, Kind: "text", Text: "hi @111 @222", Mentions: in}); err != nil {
		t.Fatal(err)
	}
	if _, err := saveMessage(msgRow{ID: "m2", Chat: "g@g.us", Sender: "x", TS: 6, Kind: "text", Text: "no tags"}); err != nil {
		t.Fatal(err)
	}
	got := listMessages("g@g.us", 10, 0)
	if len(got) != 2 || len(got[0].Mentions) != 2 || got[0].Mentions[0] != in[0] || got[0].Mentions[1] != in[1] || len(got[1].Mentions) != 0 {
		t.Fatalf("unexpected mentions: %+v", got)
	}
}

// Malformed tag lists from the UI must not reach WhatsApp, and device suffixes are stripped.
func TestValidMentions(t *testing.T) {
	got := validMentions([]string{"111:5@s.whatsapp.net", "", "not a jid ???", "222@lid"})
	if len(got) != 2 || got[0] != "111@s.whatsapp.net" || got[1] != "222@lid" {
		t.Fatalf("unexpected: %v", got)
	}
	many := make([]string, 80)
	for i := range many {
		many[i] = "1@s.whatsapp.net"
	}
	if n := len(validMentions(many)); n != 50 {
		t.Fatalf("cap = %d, want 50", n)
	}
}

func TestTypingEvent(t *testing.T) {
	group, _ := types.ParseJID("120363@g.us")
	alice, _ := types.ParseJID("15551110001:7@s.whatsapp.net")
	ev, ok := typingEvent(&events.ChatPresence{
		MessageSource: types.MessageSource{Chat: group, Sender: alice, IsGroup: true},
		State:         types.ChatPresenceComposing, Media: types.ChatPresenceMediaAudio,
	})
	if !ok || ev["chat"] != "120363@g.us" || ev["user"] != "15551110001@s.whatsapp.net" || ev["state"] != "composing" || ev["media"] != "audio" {
		t.Fatalf("group typing: %v ok=%v", ev, ok)
	}
	dm, _ := types.ParseJID("15551110002@s.whatsapp.net")
	ev, ok = typingEvent(&events.ChatPresence{MessageSource: types.MessageSource{Chat: dm, Sender: dm}, State: types.ChatPresencePaused})
	if !ok || ev["user"] != "15551110002@s.whatsapp.net" || ev["state"] != "paused" || ev["media"] != "" {
		t.Fatalf("dm paused: %v ok=%v", ev, ok)
	}
	if _, ok = typingEvent(&events.ChatPresence{MessageSource: types.MessageSource{Chat: dm, Sender: dm, IsFromMe: true}}); ok {
		t.Fatal("our own other devices must be ignored")
	}
}

// The remove command takes a path from the UI: it must only ever delete library stickers.
func TestRemoveStickerIsConfinedToLibrary(t *testing.T) {
	root := t.TempDir()
	stickerDir = filepath.Join(root, "stickers")
	if err := os.MkdirAll(stickerDir, 0o700); err != nil {
		t.Fatal(err)
	}
	keep := filepath.Join(root, "session.db") // a neighbour of the library that must survive
	inside := filepath.Join(stickerDir, "a.webp")
	for _, p := range []string{keep, inside, filepath.Join(stickerDir, "notes.txt")} {
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	sub := filepath.Join(stickerDir, "sub")
	_ = os.MkdirAll(sub, 0o700)
	_ = os.WriteFile(filepath.Join(sub, "b.webp"), []byte("x"), 0o600)

	for _, bad := range []string{
		keep, filepath.Join(stickerDir, "..", "session.db"), filepath.Join(stickerDir, "notes.txt"),
		filepath.Join(sub, "b.webp"), stickerDir, "", filepath.Join(stickerDir, "missing.webp"),
	} {
		if err := removeSticker(bad); err == nil {
			t.Errorf("removeSticker(%q) should have failed", bad)
		}
	}
	for _, p := range []string{keep, filepath.Join(stickerDir, "notes.txt"), filepath.Join(sub, "b.webp")} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("%s was deleted by a refused request", p)
		}
	}
	if err := removeSticker(inside); err != nil {
		t.Fatalf("removing a library sticker failed: %v", err)
	}
	if _, err := os.Stat(inside); !os.IsNotExist(err) {
		t.Fatal("sticker still on disk")
	}
}

// Messages cached before read receipts existed must never produce receipts for old history.
func TestMigrationMarksOldMessagesSeen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cache.db")
	old, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = old.Exec(`CREATE TABLE messages(id TEXT NOT NULL, chat TEXT NOT NULL, sender TEXT NOT NULL, push_name TEXT NOT NULL DEFAULT '',
  from_me INTEGER NOT NULL, ts INTEGER NOT NULL, kind TEXT NOT NULL, text TEXT NOT NULL DEFAULT '', PRIMARY KEY(chat, id));
INSERT INTO messages(id,chat,sender,from_me,ts,kind) VALUES('old1','c@s.whatsapp.net','c@s.whatsapp.net',0,1,'text');`)
	old.Close()
	if err != nil {
		t.Fatal(err)
	}
	if err := openDB(path); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if b := unseenBatches("c@s.whatsapp.net"); len(b) != 0 {
		t.Fatalf("old message would get a receipt: %+v", b)
	}
	if _, err := saveMessage(msgRow{ID: "new1", Chat: "c@s.whatsapp.net", Sender: "c@s.whatsapp.net", TS: 2, Kind: "text"}); err != nil {
		t.Fatal(err)
	}
	if b := unseenBatches("c@s.whatsapp.net"); len(b) != 1 || len(b[0].IDs) != 1 || b[0].IDs[0] != "new1" {
		t.Fatalf("new incoming message should be pending: %+v", b)
	}
}

// Receipts go out per sender, only for incoming messages, and only once.
func TestUnseenBatchesPerSender(t *testing.T) {
	openTestDB(t)
	g := "g@g.us"
	for _, m := range []msgRow{
		{ID: "a1", Chat: g, Sender: "alice@s.whatsapp.net", TS: 10, Kind: "text"},
		{ID: "b1", Chat: g, Sender: "bob@s.whatsapp.net", TS: 11, Kind: "text"},
		{ID: "a2", Chat: g, Sender: "alice@s.whatsapp.net", TS: 12, Kind: "text"},
		{ID: "me1", Chat: g, Sender: "me@s.whatsapp.net", FromMe: true, TS: 13, Kind: "text"},
	} {
		if _, err := saveMessage(m); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := saveMessage(msgRow{ID: "other", Chat: "x@g.us", Sender: "alice@s.whatsapp.net", TS: 14, Kind: "text"}); err != nil {
		t.Fatal(err)
	}
	b := unseenBatches(g)
	if len(b) != 2 {
		t.Fatalf("want 2 senders, got %+v", b)
	}
	if b[0].Sender != "alice@s.whatsapp.net" || len(b[0].IDs) != 2 || b[0].TS != 12 {
		t.Fatalf("alice batch wrong: %+v", b[0])
	}
	if b[1].Sender != "bob@s.whatsapp.net" || len(b[1].IDs) != 1 || b[1].TS != 11 {
		t.Fatalf("bob batch wrong: %+v", b[1])
	}
	markSeen(g, b[0].IDs) // alice's receipt went out; bob's failed (offline) and must be retried
	b = unseenBatches(g)
	if len(b) != 1 || b[0].Sender != "bob@s.whatsapp.net" {
		t.Fatalf("only bob should remain: %+v", b)
	}
	if o := unseenBatches("x@g.us"); len(o) != 1 {
		t.Fatalf("other chat must be untouched: %+v", o)
	}
}

func TestSettingsDefaultAndPersist(t *testing.T) {
	openTestDB(t)
	if getSetting("send_receipts", "1") != "1" {
		t.Fatal("receipts should default to on")
	}
	setSetting("send_receipts", "0")
	if getSetting("send_receipts", "1") != "0" {
		t.Fatal("setting not saved")
	}
	setSetting("send_receipts", "1")
	if getSetting("send_receipts", "0") != "1" {
		t.Fatal("setting not updated")
	}
}

// Pasted data comes from the webview: bad input is refused and never leaves temp files behind.
func TestSendPastedImageRejectsBadInput(t *testing.T) {
	mediaDir = t.TempDir()
	to, _ := types.ParseJID("c@s.whatsapp.net")
	text := base64.StdEncoding.EncodeToString([]byte("this is not an image"))
	big := strings.Repeat("A", maxPasteBytes*4/3+1000)
	for name, in := range map[string]string{"not base64": "!!!not-base64!!!", "text file": text, "oversized": big, "empty": ""} {
		if _, err := sendPastedImage(context.Background(), to, in, ""); err == nil {
			t.Errorf("%s: should have been rejected", name)
		}
	}
	if left, _ := os.ReadDir(mediaDir); len(left) != 0 {
		t.Fatalf("temp files left behind: %v", left)
	}
}
