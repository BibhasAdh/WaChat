package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"go.mau.fi/whatsmeow/appstate"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

// Starred messages. Like mute, pin and archive (chatflags.go) they are shared with the phone: a star counts here at once
// and waits in star_sync until WhatsApp has taken it.

const maxSelected = 100 // messages that can be starred in one go

// putStar stores a star and reports whether that changed anything.
func putStar(chat, id string, on bool) bool {
	res, err := db.Exec(`UPDATE messages SET starred=?3 WHERE chat=?1 AND id=?2 AND starred<>?3`, chat, id, on)
	if err != nil {
		return false
	}
	n, _ := res.RowsAffected()
	return n > 0
}

func emitStar(chat, id string, on bool) {
	emit(map[string]any{"type": "starred", "chat": chat, "id": id, "value": on})
}

// starMessages stars messages of one chat, or takes their stars away.
func starMessages(chat string, ids []string, on bool, at time.Time) error {
	jid, err := types.ParseJID(chat)
	if err != nil || len(ids) == 0 || len(ids) > maxSelected || chat == statusChat || jid.Server == types.NewsletterServer {
		return errors.New("these messages cannot be starred")
	}
	for _, id := range ids {
		if putStar(chat, id, on) {
			_, _ = db.Exec(`INSERT OR REPLACE INTO star_sync(chat,id,value,ts) VALUES(?,?,?,?)`, chat, id, on, at.UnixMilli())
			emitStar(chat, id, on)
		}
	}
	return nil
}

// starPatch is a star in WhatsApp's own terms. The sender only matters for what others wrote in a group.
func starPatch(target types.JID, sender, id string, fromMe, on bool) appstate.PatchInfo {
	from := target
	if j, err := types.ParseJID(sender); err == nil && !fromMe && target.Server == types.GroupServer {
		from = j.ToNonAD()
	}
	return appstate.BuildStar(target, from, id, fromMe, on)
}

type waitingStar struct {
	chat, id, sender string
	fromMe, on       bool
	ts               int64
}

// flushStars sends the waiting stars; the ones set in one go travel together. What does not get through stays for the
// next connection.
func flushStars(ctx context.Context, send func(context.Context, appstate.PatchInfo) error) error {
	flagMu.Lock() // shares WhatsApp's settings store with the chat flags, where every change builds on the one before it
	defer flagMu.Unlock()
	_, _ = db.Exec(`DELETE FROM star_sync WHERE ts<?`, time.Now().Add(-flagSyncAge).UnixMilli())
	rows, err := db.Query(`SELECT s.chat,s.id,s.value,s.ts,m.sender,m.from_me FROM star_sync s JOIN messages m ON m.chat=s.chat AND m.id=s.id ORDER BY s.ts,s.chat`)
	if err != nil {
		return err
	}
	var all []waitingStar
	for rows.Next() {
		var w waitingStar
		if rows.Scan(&w.chat, &w.id, &w.on, &w.ts, &w.sender, &w.fromMe) == nil {
			all = append(all, w)
		}
	}
	rows.Close()
	for len(all) > 0 {
		n := 1
		for n < len(all) && all[n].ts == all[0].ts && all[n].chat == all[0].chat {
			n++
		}
		batch := all[:n]
		all = all[n:]
		jid, err := types.ParseJID(batch[0].chat)
		if err != nil {
			continue
		}
		var patch appstate.PatchInfo
		for i, w := range batch {
			p := starPatch(canonJID(ctx, jid), w.sender, w.id, w.fromMe, w.on)
			if i == 0 {
				patch = p
			} else {
				patch.Mutations = append(patch.Mutations, p.Mutations...)
			}
		}
		patch.Timestamp = time.UnixMilli(batch[0].ts)
		if err := send(ctx, patch); err != nil {
			return err
		}
		for _, w := range batch { // (not if it was changed again while this was under way)
			_, _ = db.Exec(`DELETE FROM star_sync WHERE chat=? AND id=? AND ts=?`, w.chat, w.id, w.ts)
		}
	}
	return nil
}

func pushStars(ctx context.Context) {
	if wa == nil || wa.Store == nil || wa.Store.ID == nil {
		return
	}
	if err := flushStars(ctx, wa.SendAppState); err != nil {
		fmt.Fprintln(os.Stderr, "sync stars:", err)
	}
}

// handlePhoneStar applies a star set on the phone. Ours come back this way too.
func handlePhoneStar(ctx context.Context, v *events.Star) {
	chat, on := canonJID(ctx, v.ChatJID).String(), v.Action.GetStarred()
	var ours int64
	if db.QueryRow(`SELECT ts FROM star_sync WHERE chat=? AND id=?`, chat, v.MessageID).Scan(&ours) == nil {
		if ours > v.Timestamp.UnixMilli() {
			return // we changed it after that
		}
		_, _ = db.Exec(`DELETE FROM star_sync WHERE chat=? AND id=?`, chat, v.MessageID)
	}
	if putStar(chat, v.MessageID, on) {
		emitStar(chat, v.MessageID, on)
	}
}
