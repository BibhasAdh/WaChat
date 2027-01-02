package main

import (
	"context"
	"encoding/base64"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

// What we send as one-time must be recognised as one-time by our own receiving side.
func TestOnceRoundTrip(t *testing.T) {
	msg := wrapOnce(&waE2E.Message{ImageMessage: &waE2E.ImageMessage{Mimetype: proto.String("image/jpeg"), Caption: proto.String("psst")}})
	v := (&events.Message{RawMessage: msg}).UnwrapRaw()
	if !v.IsViewOnce || !v.Message.GetImageMessage().GetViewOnce() {
		t.Fatal("not one-time")
	}
	if m, ok := rowFromEvent(v); !ok || m.Kind != "viewonce" || m.Text != "" || len(m.raw) != 0 {
		t.Errorf("row: %+v", m)
	}
	user, group, channel := types.NewJID("1", types.DefaultUserServer), types.NewJID("1", types.GroupServer), types.NewJID("1", types.NewsletterServer)
	if onceAllowed(user, "image") != nil || onceAllowed(group, "video") != nil || onceAllowed(user, "document") == nil || onceAllowed(channel, "image") == nil || onceAllowed(types.StatusBroadcastJID, "image") == nil {
		t.Error("one-time allowed in the wrong places")
	}
}

func TestLocationMessage(t *testing.T) {
	m, err := locationMessage(27.7, 85.3, " Home ", "Kathmandu")
	if err != nil {
		t.Fatal(err)
	}
	if kind, text, meta, _, raw := extract(m); kind != "location" || text != "Home" || meta.Lat != 27.7 || meta.Addr != "Kathmandu" || len(raw) == 0 {
		t.Errorf("read back: %s %q %+v", kind, text, meta)
	}
	for _, bad := range [][2]float64{{91, 0}, {0, 181}, {0, 0}, {math.NaN(), 1}} {
		if _, err := locationMessage(bad[0], bad[1], "", ""); err == nil {
			t.Errorf("accepted %v", bad)
		}
	}
	list, err := readPlaces(strings.NewReader(`[{"name":"Patan","lat":"27.67","lon":"85.32","display_name":"Patan, Lalitpur, Nepal"},{"name":"","lat":"1","lon":"2","display_name":"12, Main St, X"},{"lat":"x","lon":"2"}]`))
	if err != nil || len(list) != 2 || list[0] != (place{"Patan", "Lalitpur, Nepal", 27.67, 85.32}) || list[1].Name != "12" {
		t.Errorf("places: %+v %v", list, err)
	}
}

func TestContactMessage(t *testing.T) {
	people := []person{{"Ram; Thapa, Jr\nEND:VCARD", "9779800000000"}, {"Sita", "9779811111111"}}
	kind, text, meta, _, _ := extract(contactMessage(people[:1]))
	if kind != "contact" || len(meta.Cards) != 1 || meta.Cards[0].Phones[0].WA != "9779800000000" || meta.Cards[0].Name != "Ram; Thapa, Jr END:VCARD" {
		t.Errorf("one: %s %q %+v", kind, text, meta.Cards)
	}
	if _, _, meta, _, _ = extract(contactMessage(people)); len(meta.Cards) != 2 || meta.Cards[1].Phones[0].Number != "+9779811111111" {
		t.Errorf("two: %+v", meta.Cards)
	}
}

func TestVideoNoteChecks(t *testing.T) {
	b64 := base64.StdEncoding.EncodeToString
	mp4 := b64([]byte("\x00\x00\x00\x18ftypisom...."))
	if _, thumb, err := videoNote(mp4, b64([]byte("not a picture")), 5); err != nil || thumb != nil {
		t.Errorf("good note: %v, thumb %v", err, thumb)
	}
	for _, bad := range []struct {
		data string
		secs int
	}{{b64([]byte("\x1aE\xdf\xa3 webm file here")), 5}, {mp4, 0}, {mp4, 90}, {"***", 5}} {
		if _, _, err := videoNote(bad.data, "", bad.secs); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
}

func TestExport(t *testing.T) {
	openTestDB(t)
	mediaDir = t.TempDir()
	const chat = "1@g.us"
	_, _ = db.Exec(`INSERT INTO chats(jid,name) VALUES(?,?)`, chat, "Friends <b>")
	put(t, msgRow{ID: "1", Chat: chat, Sender: "11:2@s.whatsapp.net", PushName: "Maya", TS: 1_800_000_000, Kind: "text", Text: `<script>alert(1)</script> https://a.example/?x=1&y="2`})
	put(t, msgRow{ID: "2", Chat: chat, FromMe: true, TS: 1_800_000_100, Kind: "image", Text: "look", Media: &mediaMeta{Mime: "image/jpeg"}})
	put(t, msgRow{ID: "3", Chat: chat, Sender: "12@s.whatsapp.net", TS: 1_800_090_000, Kind: "document", Media: &mediaMeta{Name: "a.pdf"}})
	_ = os.WriteFile(cachePath(chat, "2", "image", mediaMeta{Mime: "image/jpeg"}), []byte("jpg"), 0o600)
	dir, ctx := t.TempDir(), context.Background()

	page := filepath.Join(dir, "My chat #1.html")
	res, err := exportChat(ctx, chat, page, "html")
	if err != nil || res != (exportResult{3, 1, 1}) {
		t.Fatalf("html: %+v %v", res, err)
	}
	b, _ := os.ReadFile(page)
	got := string(b)
	for _, want := range []string{"<title>Friends &lt;b&gt;</title>", "&lt;script&gt;", `href="https://a.example/?x=1&amp;y="`, `src="My%20chat%20%231_files/`, "[file: a.pdf]", "max-width:78%;", ">look<", "+12<"} {
		if !strings.Contains(got, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	if strings.Contains(got, "<script") || strings.Count(got, "<h2>") != 2 {
		t.Error("page is unsafe, or its days are wrong")
	}
	if files, _ := os.ReadDir(filepath.Join(dir, "My chat #1_files")); len(files) != 1 {
		t.Errorf("%d files copied, want 1", len(files))
	}

	text := filepath.Join(dir, "c.txt")
	if res, err = exportChat(ctx, chat, text, "txt"); err != nil || res.Messages != 3 || res.Files != 0 {
		t.Fatalf("txt: %+v %v", res, err)
	}
	if b, _ = os.ReadFile(text); !strings.Contains(string(b), "Maya: <script>") || strings.Count(string(b), "\n") != 4 {
		t.Errorf("text:\n%s", b)
	}
	for _, bad := range []string{"c.txt", filepath.Join(dir, "c.exe")} {
		if _, err := exportChat(ctx, chat, bad, "txt"); err == nil {
			t.Errorf("exported to %s", bad)
		}
	}
	if _, err := exportChat(ctx, "none@g.us", filepath.Join(dir, "n.txt"), "txt"); err == nil || fileExists(filepath.Join(dir, "n.txt")) {
		t.Error("made a file for an empty chat")
	}
}

func TestExportHasTranscripts(t *testing.T) {
	openTestDB(t)
	mediaDir = t.TempDir()
	const chat = "1@s.whatsapp.net"
	put(t, msgRow{ID: "V", Chat: chat, Sender: chat, TS: 1_800_000_000, Kind: "audio", Media: &mediaMeta{Dur: 3}})
	putTranscript(chat, "V", "see you at six")
	out := filepath.Join(t.TempDir(), "c.txt")
	if _, err := exportChat(context.Background(), chat, out, "txt"); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(out); !strings.Contains(string(b), "see you at six") {
		t.Errorf("no transcript in:\n%s", b)
	}
}

func TestDeletedChatIsNotMarked(t *testing.T) {
	openTestDB(t)
	const chat = "1@s.whatsapp.net"
	put(t, msgRow{ID: "A", Chat: chat, Sender: chat, TS: 1, Kind: "text", Text: "a"})
	putFlag(chat, flagUnread, 1)
	deleteChatLocal(chat)
	put(t, msgRow{ID: "B", Chat: chat, Sender: chat, TS: 2, Kind: "text", Text: "b"})
	if listChats()[0]["marked"].(bool) {
		t.Error("a deleted chat came back marked as unread")
	}
}
