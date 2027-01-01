package main

import (
	"bytes"
	"os"
	"testing"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

// received stores a message the way it arrives and returns it ready for forwarding.
func received(t *testing.T, id string, fromMe bool, m *waE2E.Message) msgRow {
	t.Helper()
	row, ok := rowFromEvent(&events.Message{Info: types.MessageInfo{ID: id, Timestamp: time.Now(), MessageSource: types.MessageSource{Chat: ann, Sender: ann, IsFromMe: fromMe}}, Message: m})
	if !ok {
		t.Fatal("dropped")
	}
	if _, err := saveMessage(row); err != nil {
		t.Fatal(err)
	}
	src, err := forwardSource(ann.String(), id)
	if err != nil {
		t.Fatal(err)
	}
	return src
}

func quoting(score uint32) *waE2E.ContextInfo {
	return &waE2E.ContextInfo{StanzaID: proto.String("private"), Participant: proto.String("9@lid"), QuotedMessage: &waE2E.Message{Conversation: proto.String("between us")},
		IsForwarded: proto.Bool(score > 0), ForwardingScore: proto.Uint32(score)}
}

func TestForwardingText(t *testing.T) {
	openTestDB(t)
	src := received(t, "m1", false, &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{Text: proto.String("look at this"), ContextInfo: quoting(2)}})
	msg, _, err := forwardCopy(src)
	if err != nil {
		t.Fatal(err)
	}
	ci := contextOf(msg)
	if msg.GetExtendedTextMessage().GetText() != "look at this" || !ci.GetIsForwarded() || ci.GetForwardingScore() != 3 {
		t.Fatalf("%+v", msg)
	}
	if ci.GetStanzaID() != "" || ci.GetQuotedMessage() != nil || ci.GetParticipant() != "" {
		t.Fatal("the message it replied to was passed on as well")
	}

	// what you wrote yourself is not marked, as in WhatsApp
	msg, _, err = forwardCopy(received(t, "m2", true, &waE2E.Message{Conversation: proto.String("mine")}))
	if err != nil || msg.GetExtendedTextMessage().GetText() != "mine" || contextOf(msg).GetIsForwarded() {
		t.Fatalf("%+v %v", msg, err)
	}
	// unless it came from someone else before that
	msg, _, _ = forwardCopy(received(t, "m3", true, &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{Text: proto.String("x"), ContextInfo: quoting(1)}}))
	if contextOf(msg).GetForwardingScore() != 1 {
		t.Fatalf("%+v", msg)
	}
}

func TestForwardingMedia(t *testing.T) {
	openTestDB(t)
	key := bytes.Repeat([]byte{7}, 32)
	src := received(t, "p1", false, &waE2E.Message{ImageMessage: &waE2E.ImageMessage{Caption: proto.String("sunset"), DirectPath: proto.String("/v/1"), MediaKey: key, Width: proto.Uint32(640),
		MediaKeyTimestamp: proto.Int64(time.Now().Unix()), JPEGThumbnail: []byte{1}, ContextInfo: quoting(0)}})
	msg, file, err := forwardCopy(src)
	if err != nil {
		t.Fatal(err)
	}
	im := msg.GetImageMessage()
	if im.GetCaption() != "sunset" || im.GetDirectPath() != "/v/1" || !bytes.Equal(im.GetMediaKey(), key) || im.GetWidth() != 640 || im.GetContextInfo().GetForwardingScore() != 1 || im.GetContextInfo().GetQuotedMessage() != nil {
		t.Fatalf("%+v", im)
	}
	if file == nil || needsUpload(file, src.TS) {
		t.Fatal("a fresh upload can be used again")
	}

	// a round video note travels as an ordinary video
	msg, _, err = forwardCopy(received(t, "v1", false, &waE2E.Message{PtvMessage: &waE2E.VideoMessage{DirectPath: proto.String("/v/2"), MediaKey: key}}))
	if err != nil || msg.GetVideoMessage().GetDirectPath() != "/v/2" {
		t.Fatalf("%+v %v", msg, err)
	}
	for id, m := range map[string]*waE2E.Message{
		"s": {StickerMessage: &waE2E.StickerMessage{DirectPath: proto.String("/s")}}, "a": {AudioMessage: &waE2E.AudioMessage{DirectPath: proto.String("/a")}},
		"d": {DocumentMessage: &waE2E.DocumentMessage{DirectPath: proto.String("/d"), FileName: proto.String("x.pdf")}}, "l": {LocationMessage: &waE2E.LocationMessage{Name: proto.String("Park")}},
		"c": {ContactMessage: &waE2E.ContactMessage{DisplayName: proto.String("Ram")}}, "cs": {ContactsArrayMessage: &waE2E.ContactsArrayMessage{}},
	} {
		msg, _, err := forwardCopy(received(t, id, false, m))
		if err != nil || !contextOf(msg).GetIsForwarded() {
			t.Errorf("%s: %+v %v", id, msg, err)
		}
	}
}

func TestWhatCannotBeForwarded(t *testing.T) {
	openTestDB(t)
	for name, m := range map[string]*waE2E.Message{
		"poll":          {PollCreationMessage: &waE2E.PollCreationMessage{Name: proto.String("?")}},
		"invite":        {GroupInviteMessage: &waE2E.GroupInviteMessage{GroupName: proto.String("g")}},
		"event":         {EventMessage: &waE2E.EventMessage{Name: proto.String("e")}},
		"payment":       {SendPaymentMessage: &waE2E.SendPaymentMessage{}},
		"live location": {LiveLocationMessage: &waE2E.LiveLocationMessage{}},
		"one-time":      {ImageMessage: &waE2E.ImageMessage{ViewOnce: proto.Bool(true)}},
	} {
		if msg, _, err := forwardCopy(received(t, name, false, m)); err == nil {
			t.Errorf("%s was forwarded: %+v", name, msg)
		}
	}
	if _, _, err := forwardCopy(msgRow{Kind: "viewonce"}); err == nil {
		t.Error("a one-time photo was forwarded")
	}
	if _, err := forwardSource(ann.String(), "nope"); err == nil {
		t.Error("forwarded a message that is not stored")
	}
}

// Files stay on WhatsApp's servers for a limited time, and channel media is not encrypted at all. Both need a new upload.
func TestOldFilesAreUploadedAgain(t *testing.T) {
	now, old := time.Now().Unix(), time.Now().Add(-mediaReuse-time.Hour).Unix()
	key := []byte{1}
	for name, tc := range map[string]struct {
		file *waE2E.ImageMessage
		sent int64
		want bool
	}{
		"fresh":                       {&waE2E.ImageMessage{MediaKey: key}, now, false},
		"old message":                 {&waE2E.ImageMessage{MediaKey: key}, old, true},
		"old file in a new message":   {&waE2E.ImageMessage{MediaKey: key, MediaKeyTimestamp: proto.Int64(old)}, now, true},
		"from a channel, unencrypted": {&waE2E.ImageMessage{}, now, true},
	} {
		if got := needsUpload(tc.file, tc.sent); got != tc.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

// Everything that belongs to the old, differently encrypted copy has to go, or the receiver gets a broken file.
func TestNewUploadReplacesTheOldOne(t *testing.T) {
	up := whatsmeow.UploadResponse{URL: "https://new", DirectPath: "/new", MediaKey: []byte{9}, FileEncSHA256: []byte{8}, FileSHA256: []byte{7}, FileLength: 99}
	v := &waE2E.VideoMessage{URL: proto.String("https://old"), DirectPath: proto.String("/old"), MediaKey: []byte{1}, Caption: proto.String("c"), Seconds: proto.Uint32(5), GifPlayback: proto.Bool(true),
		JPEGThumbnail: []byte{3}, StreamingSidecar: []byte{4}, ThumbnailDirectPath: proto.String("/t"), ThumbnailSHA256: []byte{5}, ThumbnailEncSHA256: []byte{6}, MediaKeyTimestamp: proto.Int64(1)}
	setUpload(v, up)
	if v.GetURL() != "https://new" || v.GetDirectPath() != "/new" || v.GetFileLength() != 99 || !bytes.Equal(v.GetMediaKey(), up.MediaKey) || !bytes.Equal(v.GetFileSHA256(), up.FileSHA256) || !bytes.Equal(v.GetFileEncSHA256(), up.FileEncSHA256) {
		t.Fatalf("%+v", v)
	}
	if v.StreamingSidecar != nil || v.ThumbnailDirectPath != nil || v.ThumbnailSHA256 != nil || v.ThumbnailEncSHA256 != nil || time.Now().Unix()-v.GetMediaKeyTimestamp() > 5 {
		t.Fatalf("left over from the old file: %+v", v)
	}
	if v.GetCaption() != "c" || v.GetSeconds() != 5 || !v.GetGifPlayback() || len(v.GetJPEGThumbnail()) != 1 {
		t.Fatalf("lost: %+v", v)
	}
	setUpload(&waE2E.ImageMessage{}, up)
	setUpload(&waE2E.AudioMessage{}, up)
	setUpload(&waE2E.DocumentMessage{}, up)
	setUpload(&waE2E.StickerMessage{}, up)
}

// The copy is stored like any message we send, with the file at hand so it need not be downloaded again.
func TestForwardedCopyIsStored(t *testing.T) {
	openTestDB(t)
	mediaDir = t.TempDir()
	src := received(t, "p1", false, &waE2E.Message{ImageMessage: &waE2E.ImageMessage{Mimetype: proto.String("image/png"), Caption: proto.String("sunset"), MediaKey: []byte{1}, JPEGThumbnail: []byte{1, 2}}})
	if err := os.WriteFile(cachePath(src.Chat, src.ID, src.Kind, *src.Media), []byte("pixels"), 0o600); err != nil {
		t.Fatal(err)
	}
	msg, file, err := forwardCopy(src)
	if err != nil {
		t.Fatal(err)
	}
	m, err := storeForward(src, msg, file, pal, whatsmeow.SendResponse{ID: "NEW", Timestamp: time.Unix(5000, 0)})
	if err != nil {
		t.Fatal(err)
	}
	got := listMessages(pal.String(), 10, 0)
	if len(got) != 1 || got[0].ID != "NEW" || !got[0].FromMe || got[0].Kind != "image" || got[0].Text != "sunset" || got[0].Forwarded != 1 || got[0].TS != 5000 || got[0].ThumbURI == "" {
		t.Fatalf("%+v", got)
	}
	if m.ThumbURI == "" || !m.IsGroup {
		t.Fatalf("the app gets an incomplete copy: %+v", m)
	}
	if b, _ := os.ReadFile(cachePath(m.Chat, m.ID, m.Kind, *m.Media)); string(b) != "pixels" {
		t.Fatal("the file was not kept")
	}
	if _, _, raw, err := getMedia(pal.String(), "NEW"); err != nil || len(raw) == 0 {
		t.Fatal("it could not be downloaded again either")
	}
	if unreadOf(pal.String()) != 0 {
		t.Fatal("our own message counts as unread")
	}
}

func TestForwardsKeepTheOrderOfAChat(t *testing.T) {
	if k, ok := ordered(command{Cmd: "forward", Chat: "a@lid", To: "b@lid"}); !ok || k != "b@lid" {
		t.Fatal("a forward must wait for earlier messages to the same chat")
	}
	if channelRefuses(command{Cmd: "forward", To: testChannel.String()}) == nil {
		t.Fatal("channels only take text typed here")
	}
}
