package main

import (
	"context"
	"testing"
	"time"

	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

func linkTo(parent string, t waE2E.MessageAssociation_AssociationType) *waE2E.MessageContextInfo {
	return &waE2E.MessageContextInfo{MessageAssociation: &waE2E.MessageAssociation{AssociationType: t.Enum(), ParentMessageKey: &waCommon.MessageKey{ID: proto.String(parent)}}}
}

func clipEvent(chat, sender, parent string) *events.Message {
	c, _ := types.ParseJID(chat)
	s, _ := types.ParseJID(sender)
	return &events.Message{
		Info: types.MessageInfo{ID: "CLIP", Timestamp: time.Unix(100, 0), MessageSource: types.MessageSource{Chat: c, Sender: s, IsGroup: true}},
		Message: &waE2E.Message{AssociatedChildMessage: &waE2E.FutureProofMessage{Message: &waE2E.Message{
			VideoMessage: &waE2E.VideoMessage{Mimetype: proto.String("video/mp4")}, MessageContextInfo: linkTo(parent, waE2E.MessageAssociation_MOTION_PHOTO)}}},
	}
}

func TestMotionClipRecognised(t *testing.T) {
	video := &waE2E.VideoMessage{Mimetype: proto.String("video/mp4")}
	wrap := func(m *waE2E.Message) *waE2E.Message {
		return &waE2E.Message{AssociatedChildMessage: &waE2E.FutureProofMessage{Message: m}}
	}
	motion := linkTo("P", waE2E.MessageAssociation_MOTION_PHOTO)
	outer := wrap(&waE2E.Message{VideoMessage: video})
	outer.MessageContextInfo = motion
	for name, tc := range map[string]struct {
		msg  *waE2E.Message
		want string
	}{
		"link on the clip":     {wrap(&waE2E.Message{VideoMessage: video, MessageContextInfo: motion}), "P"},
		"link on the envelope": {outer, "P"},
		"no envelope":          {&waE2E.Message{VideoMessage: video, MessageContextInfo: motion}, "P"},
		"hd copy of a video":   {wrap(&waE2E.Message{VideoMessage: video, MessageContextInfo: linkTo("P", waE2E.MessageAssociation_HD_VIDEO_DUAL_UPLOAD)}), ""},
		"video in an album":    {&waE2E.Message{VideoMessage: video, MessageContextInfo: linkTo("P", waE2E.MessageAssociation_MEDIA_ALBUM)}, ""},
		"one-time":             {wrap(&waE2E.Message{VideoMessage: &waE2E.VideoMessage{ViewOnce: proto.Bool(true)}, MessageContextInfo: motion}), ""},
		"plain video":          {&waE2E.Message{VideoMessage: video}, ""},
		"nothing":              {nil, ""},
	} {
		if _, got := motionClip(tc.msg); got != tc.want {
			t.Errorf("%s: parent %q, want %q", name, got, tc.want)
		}
	}
}

// The clip may come before or after its image, belongs to the sender of the image only, and goes when the image goes.
func TestMotionBelongsToItsImage(t *testing.T) {
	openTestDB(t)
	ctx := context.Background()
	const chat, ann, bob = "1@g.us", "11@s.whatsapp.net", "22@s.whatsapp.net"
	isLive := func(id string) bool {
		for _, m := range listMessages(chat, 50, 0) {
			if m.ID == id {
				return m.Motion
			}
		}
		t.Fatalf("message %s is not listed", id)
		return false
	}
	save := func(id, kind string) {
		if _, err := saveMessage(msgRow{ID: id, Chat: chat, Sender: ann, TS: 100, Kind: kind}); err != nil {
			t.Fatal(err)
		}
	}
	take := func(sender, parent string) {
		if id, ok := takeMotion(ctx, clipEvent(chat, sender, parent), chat); !ok || id != parent {
			t.Fatalf("clip for %s not taken: %q %v", parent, id, ok)
		}
	}

	take(ann, "EARLY")
	save("EARLY", "image")
	save("LATE", "image")
	if isLive("LATE") {
		t.Error("live before its clip came")
	}
	take(ann, "LATE")
	save("PLAIN", "image")
	take(bob, "PLAIN")
	save("ONCE", "viewonce")
	take(ann, "ONCE")

	for id, want := range map[string]bool{"EARLY": true, "LATE": true, "PLAIN": false, "ONCE": false} {
		if got := isLive(id); got != want {
			t.Errorf("%s: live %v, want %v", id, got, want)
		}
		if raw, err := storedMotion(ctx, chat, id); (err == nil) != want || (len(raw) > 0) != want {
			t.Errorf("%s: clip available %v, want %v", id, err == nil, want)
		}
	}
	if n := len(listMessages(chat, 50, 0)); n != 4 {
		t.Errorf("%d messages listed, want 4: a clip is not a message", n)
	}

	deleteLocal(chat, "LATE")
	var n int
	if _ = db.QueryRow(`SELECT COUNT(*) FROM motion WHERE id='LATE'`).Scan(&n); n != 0 {
		t.Error("the clip outlived its image")
	}
}

func TestMotionOfOneTimePhotoNotStored(t *testing.T) {
	openTestDB(t)
	v := clipEvent("1@g.us", "11@s.whatsapp.net", "P")
	v.IsViewOnce = true
	if _, ok := takeMotion(context.Background(), v, "1@g.us"); !ok {
		t.Error("not recognised")
	}
	var n int
	if _ = db.QueryRow(`SELECT COUNT(*) FROM motion`).Scan(&n); n != 0 {
		t.Error("the clip of a one-time photo was stored")
	}
}
