package main

import (
	"testing"
	"time"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

func TestViewOnceKeepsOnlyAPlaceholder(t *testing.T) {
	jid := types.NewJID("111", types.DefaultUserServer)
	img := &waE2E.ImageMessage{Mimetype: proto.String("image/jpeg"), JPEGThumbnail: []byte{1, 2, 3}, Caption: proto.String("secret"),
		DirectPath: proto.String("/x"), MediaKey: []byte{9}}
	ev := &events.Message{Info: types.MessageInfo{ID: "A1", MessageSource: types.MessageSource{Chat: jid, Sender: jid}}, Message: &waE2E.Message{ImageMessage: img}, IsViewOnce: true}
	m, ok := rowFromEvent(ev)
	if !ok {
		t.Fatal("message dropped")
	}
	if m.Kind != "viewonce" || m.Text != "" || m.thumb != nil || m.raw != nil {
		t.Fatalf("view-once leaked content: kind=%q text=%q thumb=%v raw=%v", m.Kind, m.Text, m.thumb, m.raw)
	}
	if got := preview(m); got != "[one-time photo]" {
		t.Fatalf("preview = %q", got)
	}
	// an ordinary photo is untouched
	ev.IsViewOnce = false
	if m, _ := rowFromEvent(ev); m.Kind != "image" || m.raw == nil {
		t.Fatalf("normal image changed: %q", m.Kind)
	}
}

func TestUnavailableOneTimeNoticeBecomesAPlaceholder(t *testing.T) {
	openTestDB(t)
	jid := types.NewJID("222", types.DefaultUserServer)
	ev := &events.UndecryptableMessage{Info: types.MessageInfo{ID: "U1", Timestamp: time.Now(), MessageSource: types.MessageSource{Chat: jid, Sender: jid}},
		IsUnavailable: true, UnavailableType: events.UnavailableTypeViewOnce}
	m := oneTimeRow(ev)
	if m.Kind != "viewonce" || m.Chat != jid.String() {
		t.Fatalf("bad row: %+v", m)
	}
	if isNew, err := saveMessage(m); err != nil || !isNew {
		t.Fatalf("not stored: new=%v err=%v", isNew, err)
	}
	if got := preview(m); got != "[one-time photo or video]" {
		t.Fatalf("preview = %q", got)
	}
}
