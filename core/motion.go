package main

import (
	"context"
	"errors"
	"strings"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

// Live photos ("motion photos"). WhatsApp sends the still as an ordinary image, and the clip as a second message that
// names the image it belongs to. The clip never becomes a message of its own here: it is kept in the motion table,
// under the image's id. It can arrive before the image does.

// motionClip returns the clip of a live photo and the id of its image, if that is what m is.
func motionClip(m *waE2E.Message) (clip *waE2E.VideoMessage, parent string) {
	inner := m
	if w := m.GetAssociatedChildMessage().GetMessage(); w != nil {
		inner = w
	}
	clip = inner.GetVideoMessage()
	if clip == nil || clip.GetViewOnce() {
		return nil, ""
	}
	for _, x := range []*waE2E.Message{inner, m} { // the link is on the clip or on its envelope
		a := x.GetMessageContextInfo().GetMessageAssociation()
		if id := a.GetParentMessageKey().GetID(); id != "" && (a.GetAssociationType() == waE2E.MessageAssociation_MOTION_PHOTO ||
			clip.GetContextInfo().GetPairedMediaType() == waE2E.ContextInfo_MOTION_PHOTO_CHILD) {
			return clip, id
		}
	}
	return nil, ""
}

// motionOwner says who sent a message, whichever of their two addresses it came from.
func motionOwner(ctx context.Context, sender string, fromMe bool) string {
	if fromMe {
		return "me"
	}
	j, err := types.ParseJID(sender)
	if err != nil {
		return sender
	}
	return personKey(ctx, j.ToNonAD())
}

// takeMotion stores the clip in v, if it is one. id is the image it belongs to.
func takeMotion(ctx context.Context, v *events.Message, chat string) (id string, ok bool) {
	clip, id := motionClip(v.Message)
	if clip == nil {
		return "", false
	}
	if v.IsViewOnce { // one-time photos stay on the phone, and so do their clips
		return id, true
	}
	raw, err := proto.Marshal(clip)
	if err == nil {
		_, _ = db.Exec(`INSERT OR IGNORE INTO motion(chat,id,owner,raw) VALUES(?,?,?,?)`, chat, id, motionOwner(ctx, v.Info.Sender.String(), v.Info.IsFromMe), raw)
	}
	return id, true
}

// attachMotion marks the images that have a clip. A clip only counts if it came from whoever sent the image, so nobody
// in a group can put a video behind somebody else's photo.
func attachMotion(ctx context.Context, chat string, ms []msgRow) {
	at := map[string]int{}
	args := []any{chat}
	for i, m := range ms {
		if m.Kind == "image" {
			at[m.ID] = i
			args = append(args, m.ID)
		}
	}
	if len(at) == 0 {
		return
	}
	rows, err := db.Query(`SELECT id,owner FROM motion WHERE chat=? AND id IN (?`+strings.Repeat(",?", len(args)-2)+`)`, args...)
	if err != nil {
		return
	}
	defer rows.Close()
	for rows.Next() {
		var id, owner string
		if rows.Scan(&id, &owner) == nil {
			m := &ms[at[id]]
			m.Motion = owner == motionOwner(ctx, m.Sender, m.FromMe)
		}
	}
}

// storedMotion returns the clip of a stored live photo.
func storedMotion(ctx context.Context, chat, id string) ([]byte, error) {
	none := errors.New("that is not a live photo")
	var kind, sender, owner string
	var fromMe bool
	var raw []byte
	if db.QueryRow(`SELECT m.kind,m.sender,m.from_me,c.owner,c.raw FROM messages m JOIN motion c ON c.chat=m.chat AND c.id=m.id WHERE m.chat=? AND m.id=?`, chat, id).
		Scan(&kind, &sender, &fromMe, &owner, &raw) != nil {
		return nil, none
	}
	if kind != "image" || owner != motionOwner(ctx, sender, fromMe) {
		return nil, none
	}
	return raw, nil
}

// ensureMotion is ensureMedia for the clip of a live photo.
func ensureMotion(ctx context.Context, chat, id string) (string, error) {
	raw, err := storedMotion(ctx, chat, id)
	if err != nil {
		return "", err
	}
	key := id + "|motion"
	return fetchMedia(ctx, chat+"|"+key, cachePath(chat, key, "video", mediaMeta{Mime: "video/mp4"}), "video", raw)
}
