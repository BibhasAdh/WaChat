package main

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/appstate"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waSyncAction"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

func put(t *testing.T, m msgRow) {
	t.Helper()
	if _, err := saveMessage(m); err != nil {
		t.Fatal(err)
	}
}

func TestStarsSync(t *testing.T) {
	openTestDB(t)
	ctx := context.Background()
	const chat = "1@g.us"
	put(t, msgRow{ID: "A", Chat: chat, Sender: "11:3@s.whatsapp.net", TS: 1, Kind: "text", Text: "a"})
	put(t, msgRow{ID: "B", Chat: chat, FromMe: true, TS: 2, Kind: "text", Text: "b"})
	at := time.Now()
	if err := starMessages(chat, []string{"A", "B", "GONE"}, true, at); err != nil {
		t.Fatal(err)
	}
	if got := starredMessages(ctx, "", 10); len(got) != 2 || got[0].ID != "B" || !got[0].Starred {
		t.Fatalf("starred: %+v", got)
	}
	if got := starredMessages(ctx, "other@g.us", 10); len(got) != 0 {
		t.Error("stars of another chat listed")
	}

	if flushStars(ctx, func(context.Context, appstate.PatchInfo) error { return whatsmeow.ErrNotConnected }) == nil {
		t.Error("a failure was swallowed")
	}
	var sent []appstate.PatchInfo
	send := func(_ context.Context, p appstate.PatchInfo) error { sent = append(sent, p); return nil }
	_ = flushStars(ctx, send)
	_ = flushStars(ctx, send) // nothing left
	if len(sent) != 1 || len(sent[0].Mutations) != 2 {
		t.Fatalf("patches: %+v", sent)
	}
	for _, m := range sent[0].Mutations {
		want := "star " + chat + " A 0 11@s.whatsapp.net"
		if m.Index[2] == "B" {
			want = "star " + chat + " B 1 0"
		}
		if got := strings.Join(m.Index, " "); got != want {
			t.Errorf("index %q, want %q", got, want)
		}
	}

	group, _ := types.ParseJID(chat)
	phone := func(id string, on bool, when time.Time) {
		handlePhoneStar(ctx, &events.Star{ChatJID: group, MessageID: id, Timestamp: when, Action: &waSyncAction.StarAction{Starred: proto.Bool(on)}})
	}
	phone("A", false, at.Add(time.Second))
	_ = starMessages(chat, []string{"B"}, false, at.Add(5*time.Second))
	phone("B", true, at.Add(time.Second)) // older than our change
	if got := starredMessages(ctx, chat, 10); len(got) != 0 {
		t.Errorf("still starred: %+v", got)
	}
}

func TestScheduled(t *testing.T) {
	openTestDB(t)
	now := time.Unix(1_900_000_000, 0)
	add := func(text string, in time.Duration) error {
		return scheduleMessage(scheduled{Chat: "1@s.whatsapp.net", Text: text, At: now.Add(in).Unix(), msgID: "ID-" + text}, now)
	}
	for _, bad := range []error{add("past", -time.Second), add(" ", time.Hour), add("far", 400*24*time.Hour),
		scheduleMessage(scheduled{Chat: "1@newsletter", Text: "x", At: now.Unix() + 60}, now)} {
		if bad == nil {
			t.Error("accepted a message that cannot be scheduled")
		}
	}
	for text, in := range map[string]time.Duration{"soon": time.Minute, "later": time.Hour, "refused": 2 * time.Minute} {
		if err := add(text, in); err != nil {
			t.Fatal(err)
		}
	}
	var sent []string
	var fail error
	run := func(at time.Time) {
		runDue(at, func(s scheduled) error {
			if fail != nil {
				return fail
			}
			if s.Text == "refused" {
				return errors.New("no")
			}
			sent = append(sent, s.msgID)
			return nil
		})
	}
	run(now.Add(30 * time.Second))
	fail = whatsmeow.ErrNotConnected
	run(now.Add(3 * time.Minute)) // no connection: try again
	if len(sent) != 0 || len(listScheduled()) != 3 {
		t.Fatalf("sent %v, waiting %v", sent, listScheduled())
	}
	fail = nil
	run(now.Add(4 * time.Minute))
	run(now.Add(5 * time.Minute))
	if len(sent) != 1 || sent[0] != "ID-soon" {
		t.Fatalf("sent %v", sent)
	}
	run(now.Add(time.Hour + scheduleGrace + time.Minute)) // the computer was asleep
	left := map[string]scheduled{}
	for _, s := range listScheduled() {
		left[s.Text] = s
	}
	if len(sent) != 1 || left["later"].Problem != missedNote || left["refused"].Problem != "no" {
		t.Fatalf("sent %v, left %+v", sent, left)
	}
	late := now.Add(2 * time.Hour)
	if err := sendScheduledNow(left["later"].ID, late); err != nil {
		t.Fatal(err)
	}
	run(late)
	if len(sent) != 2 || cancelScheduled(left["refused"].ID) != nil || cancelScheduled(left["refused"].ID) == nil || len(listScheduled()) != 0 {
		t.Errorf("sent %v, left %+v", sent, listScheduled())
	}
}

func TestLinkPreview(t *testing.T) {
	var pic bytes.Buffer
	_ = png.Encode(&pic, image.NewRGBA(image.Rect(0, 0, 800, 400)))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/page":
			w.Header().Set("Content-Type", "text/html; charset=iso-8859-1")
			_, _ = w.Write([]byte("<html><head><title>Plain</title><meta property='og:title' content='Caf\xe9 &amp; bar'><meta name=description content='  a\n b '><meta property='og:image' content='/pic.png'></head>"))
		case "/pic.png":
			_, _ = w.Write(pic.Bytes())
		case "/file":
			w.Header().Set("Content-Type", "application/zip")
		}
	}))
	defer srv.Close()
	ctx, link := context.Background(), srv.URL+"/page"
	if _, err := previewFor(ctx, link); err == nil {
		t.Fatal("opened an address on this computer")
	}
	previewLocal = true
	defer func() { previewLocal = false }()
	p, err := previewFor(ctx, link)
	if err != nil {
		t.Fatal(err)
	}
	if p.Title != "Caf\u00e9 & bar" || p.Desc != "a b" {
		t.Errorf("preview: %+v", p)
	}
	if cfg, _, err := image.DecodeConfig(bytes.NewReader(p.thumb)); err != nil || cfg.Width != previewSide || cfg.Height != previewSide/2 {
		t.Errorf("picture: %+v %v", cfg, err)
	}
	for _, bad := range []string{srv.URL + "/file", srv.URL + "/none", "file:///C:/x", "javascript:alert(1)"} {
		if _, err := previewFor(ctx, bad); err == nil {
			t.Errorf("made a preview of %s", bad)
		}
	}

	// what is sent is what is shown, and survives forwarding
	openTestDB(t)
	text := "look: " + link
	msg := addPreview(&waE2E.Message{Conversation: proto.String(text)}, text, p)
	kind, got, meta, thumb, _ := extract(msg)
	if kind != "text" || got != text || meta == nil || meta.Preview.URL != link || meta.Preview.Title != p.Title || len(thumb) == 0 {
		t.Fatalf("read back: %s %q %+v", kind, got, meta)
	}
	put(t, msgRow{ID: "L", Chat: "1@s.whatsapp.net", TS: 1, Kind: kind, Text: got, Media: meta, thumb: thumb})
	src, _ := forwardSource("1@s.whatsapp.net", "L")
	fwd, _, err := forwardCopy(src)
	if err != nil || fwd.GetExtendedTextMessage().GetTitle() != p.Title || len(fwd.GetExtendedTextMessage().GetJPEGThumbnail()) == 0 {
		t.Errorf("forwarded without its preview: %v", err)
	}
	if m := addPreview(&waE2E.Message{Conversation: proto.String("hi")}, "hi", p); m.GetConversation() != "hi" {
		t.Error("preview added to a text without the link")
	}
}

func TestPreviewMayNotMislead(t *testing.T) {
	for _, tc := range []struct{ text, matched, want string }{
		{"see www.example.com", "www.example.com", "https://www.example.com"},
		{"see https://good.example", "https://evil.example", ""},
		{"see javascript:x", "javascript:x", ""},
	} {
		meta, _ := textExtras(&waE2E.ExtendedTextMessage{Text: &tc.text, MatchedText: &tc.matched, Title: proto.String("T")})
		got := ""
		if meta != nil && meta.Preview != nil {
			got = meta.Preview.URL
		}
		if got != tc.want {
			t.Errorf("%q: %q, want %q", tc.matched, got, tc.want)
		}
	}
}

func TestPublicAddr(t *testing.T) {
	for addr, ok := range map[string]bool{"93.184.216.34:443": true, "127.0.0.1:80": false, "192.168.1.1:80": false, "169.254.1.1:80": false,
		"100.64.0.1:80": false, "[::1]:80": false, "[::ffff:10.0.0.1]:80": false, "[fd00::1]:80": false, "0.0.0.0:80": false} {
		if (publicAddr("tcp", addr, nil) == nil) != ok {
			t.Errorf("%s: want allowed %v", addr, ok)
		}
	}
}

func TestStories(t *testing.T) {
	msg, err := storyMessage(" hello ", "#1a2b3c")
	if err != nil {
		t.Fatal(err)
	}
	if kind, text, meta, _, _ := extract(msg); kind != "text" || text != "hello" || meta.Bg != "#1a2b3c" {
		t.Errorf("story: %s %q %+v", kind, text, meta)
	}
	if _, err := storyMessage("x", "red;"); err == nil {
		t.Error("bad colour accepted")
	}
	story := msgRow{ID: "S", Chat: statusChat, Sender: "11:4@s.whatsapp.net", Kind: "text", Text: "my day"}
	m, quote, to, err := storyReply(story, "nice")
	if err != nil || to.String() != "11@s.whatsapp.net" || !quote.Story {
		t.Fatalf("reply: %v %v %+v", err, to, quote)
	}
	if r := replyOf(m); r == nil || !r.Story || r.ID != "S" || r.Sender != "11@s.whatsapp.net" || r.Text != "my day" {
		t.Errorf("read back: %+v", r)
	}
}

func TestGallery(t *testing.T) {
	openTestDB(t)
	const chat = "1@s.whatsapp.net"
	for i, m := range []msgRow{{ID: "img", Kind: "image"}, {ID: "vid", Kind: "video", Media: &mediaMeta{Dur: 3}}, {ID: "note", Kind: "video", Media: &mediaMeta{Note: true}},
		{ID: "doc", Kind: "document"}, {ID: "url", Kind: "text", Text: "https://a.example"}, {ID: "txt", Kind: "text", Text: "hi"}} {
		m.Chat, m.TS = chat, int64(i+1)
		put(t, m)
	}
	ids := func(sort string, offset int) string {
		list, err := galleryPage(context.Background(), chat, sort, offset, 10)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, m := range list {
			out = append(out, m.ID)
		}
		return strings.Join(out, " ")
	}
	for sort, want := range map[string]string{"media": "vid img", "files": "doc", "links": "url"} {
		if got := ids(sort, 0); got != want {
			t.Errorf("%s: %q, want %q", sort, got, want)
		}
	}
	if got := ids("media", 1); got != "img" {
		t.Errorf("second page: %q", got)
	}
	if _, err := galleryPage(context.Background(), chat, "x' OR 1", 0, 1); err == nil {
		t.Error("unknown sort accepted")
	}
}
