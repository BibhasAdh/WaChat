package main

import (
	"context"
	"errors"
	"time"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

// Messages pinned inside a chat. A pin is a message about another message, holds for everybody in the chat and runs
// out after a while. Taking one away leaves a row with until=0, so that an older pin arriving late cannot undo it.

const (
	maxPinnedMsgs = 3 // the phone shows no more
	defaultPin    = 7 * 24 * 3600
)

// pinTimes are the durations WhatsApp offers, in seconds.
var pinTimes = map[int]bool{24 * 3600: true, defaultPin: true, 30 * 24 * 3600: true}

func putPin(chat, id string, ts, until int64) bool {
	res, err := db.Exec(`INSERT INTO pins(chat,id,ts,until) VALUES(?,?,?,?)
ON CONFLICT(chat,id) DO UPDATE SET ts=excluded.ts, until=excluded.until WHERE excluded.ts>=ts`, chat, id, ts, until)
	if err != nil {
		return false
	}
	n, _ := res.RowsAffected()
	return n > 0
}

// handlePin takes in a pin or unpin. It reports whether the message was one.
func handlePin(v *events.Message, chat string) bool {
	p := v.Message.GetPinInChatMessage()
	if p == nil {
		return false
	}
	id, ts, until := p.GetKey().GetID(), v.Info.Timestamp.Unix(), int64(0)
	if id == "" {
		return true
	}
	if p.GetType() == waE2E.PinInChatMessage_PIN_FOR_ALL {
		long := int64(v.Message.GetMessageContextInfo().GetMessageAddOnDurationInSecs())
		if long <= 0 {
			long = defaultPin
		}
		until = ts + long
	}
	if putPin(chat, id, ts, until) {
		emit(map[string]any{"type": "pins", "chat": chat})
	}
	return true
}

// pinnedMessages lists what is pinned in a chat now, last pinned first.
func pinnedMessages(ctx context.Context, chat string, now time.Time) []msgRow {
	out := queryMessages(`JOIN (SELECT id pid,ts pts FROM pins WHERE chat=?1 AND until>?2) ON pid=id WHERE chat=?1 ORDER BY pts DESC LIMIT ?3`, chat, now.Unix(), maxPinnedMsgs)
	for i := range out {
		fillMentionNames(ctx, &out[i])
	}
	return out
}

// pinMessage pins a message for everybody in the chat for so many seconds; 0 takes the pin away.
func pinMessage(ctx context.Context, chat, id string, seconds int) error {
	jid, err := types.ParseJID(chat)
	if err != nil || jid.Server == types.NewsletterServer || jid.Server == types.BroadcastServer {
		return errors.New("messages of this chat cannot be pinned")
	}
	if seconds != 0 && !pinTimes[seconds] {
		return errors.New("bad duration")
	}
	_, _, sender, fromMe, _, err := getQuoted(chat, id)
	if err != nil {
		return errors.New("that message is not stored here")
	}
	var from types.JID // empty: our own
	if !fromMe {
		if from, err = types.ParseJID(sender); err != nil {
			return err
		}
	}
	kind := waE2E.PinInChatMessage_UNPIN_FOR_ALL
	msg := &waE2E.Message{MessageContextInfo: &waE2E.MessageContextInfo{}}
	if seconds > 0 {
		kind = waE2E.PinInChatMessage_PIN_FOR_ALL
		msg.MessageContextInfo.MessageAddOnDurationInSecs = proto.Uint32(uint32(seconds))
	}
	msg.PinInChatMessage = &waE2E.PinInChatMessage{Key: wa.BuildMessageKey(jid, from, id), Type: kind.Enum(), SenderTimestampMS: proto.Int64(time.Now().UnixMilli())}
	resp, err := sendMsg(ctx, jid, msg)
	if err != nil {
		return err
	}
	ts, until := resp.Timestamp.Unix(), int64(0)
	if seconds > 0 {
		until = ts + int64(seconds)
	}
	putPin(chat, id, ts, until)
	emit(map[string]any{"type": "pins", "chat": chat})
	return nil
}
