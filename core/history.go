package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

// Loading older messages on demand. We ask the phone (the only place the old history lives) for the
// messages before the oldest one we have cached; it answers with an ON_DEMAND history sync.

const olderBatch = 50

// The phone may answer under the other address of the same person (their @lid instead of their phone
// number, or the reverse). We remember which chat each request was for and file the answer there.
var olderPending sync.Map // person key -> chat JID string we asked about

func personKey(ctx context.Context, j types.JID) string {
	if j.Server == types.HiddenUserServer && wa != nil && wa.Store != nil {
		if pn, err := wa.Store.LIDs.GetPNForLID(ctx, j); err == nil && !pn.IsEmpty() {
			return pn.User
		}
	}
	return j.User
}

func requestOlder(ctx context.Context, chat string) error {
	jid, err := types.ParseJID(chat)
	if err != nil {
		return err
	}
	if jid.Server == types.NewsletterServer { // posts come from the servers, not from the phone
		added, err := olderPosts(jid, fetchFrom(ctx, jid))
		if err == nil {
			emit(map[string]any{"type": "history", "chat": chat, "added": added})
		}
		return err
	}
	var id string
	var fromMe bool
	var ts int64
	if db.QueryRow(`SELECT id,from_me,ts FROM messages WHERE chat=? ORDER BY ts ASC, rowid ASC LIMIT 1`, chat).Scan(&id, &fromMe, &ts) != nil {
		// A chat we have nothing cached for: anchor at "now" so the phone sends its newest messages.
		var b [8]byte
		_, _ = rand.Read(b[:])
		id, fromMe, ts = strings.ToUpper(hex.EncodeToString(b[:])), false, time.Now().Unix()
	}
	// The phone may know this person's chat under either address, so ask about both.
	targets := []types.JID{jid}
	switch jid.Server {
	case types.DefaultUserServer:
		if lid, err := wa.Store.LIDs.GetLIDForPN(ctx, jid); err == nil && !lid.IsEmpty() {
			targets = append(targets, lid)
		}
	case types.HiddenUserServer:
		if pn, err := wa.Store.LIDs.GetPNForLID(ctx, jid); err == nil && !pn.IsEmpty() {
			targets = append(targets, pn)
		}
	}
	olderPending.Store(personKey(ctx, jid), chat)
	var sendErr error
	for _, t := range targets {
		info := &types.MessageInfo{
			MessageSource: types.MessageSource{Chat: t, IsFromMe: fromMe, IsGroup: t.Server == types.GroupServer},
			ID:            id, Timestamp: time.Unix(ts, 0),
		}
		resp, e := wa.SendPeerMessage(ctx, wa.BuildHistorySyncRequest(info, olderBatch))
		fmt.Fprintf(os.Stderr, "history: asked phone for %d messages before %s (ts %d, fromMe %v) in %s -> id=%s err=%v\n", olderBatch, id, ts, fromMe, t, resp.ID, e)
		if e != nil {
			err = e
		}
	}
	return sendErr
}

func handleHistory(v *events.HistorySync) {
	if v.Data == nil {
		fmt.Fprintln(os.Stderr, "history: sync event without data")
		return
	}
	nm := 0
	for _, c := range v.Data.GetConversations() {
		nm += len(c.GetMessages())
	}
	fmt.Fprintf(os.Stderr, "history: sync event type=%v conversations=%d messages=%d\n", v.Data.GetSyncType(), len(v.Data.GetConversations()), nm)
	if v.Data.GetSyncType() != waHistorySync.HistorySync_ON_DEMAND {
		return // the automatic first-link sync is not used: it would mark everything unread
	}
	for _, conv := range v.Data.GetConversations() {
		jid, err := types.ParseJID(conv.GetID())
		if err != nil {
			continue
		}
		target := canonJID(context.Background(), jid).String()
		if t, ok := olderPending.Load(personKey(context.Background(), jid)); ok && jid.Server != types.GroupServer {
			target = t.(string)
		}
		added := 0
		for _, hm := range conv.GetMessages() {
			ev, err := wa.ParseWebMessage(jid, hm.GetMessage())
			if err != nil {
				continue
			}
			if _, ok := takeMotion(context.Background(), ev, target); ok {
				continue
			}
			if handlePin(ev, target) {
				continue
			}
			m, ok := rowFromEvent(ev)
			if !ok {
				continue
			}
			m.Chat, m.Starred = target, hm.GetMessage().GetStarred()
			if isNew, err := saveMessageAs(m, false); err == nil && isNew {
				added++
			}
		}
		fmt.Fprintf(os.Stderr, "history: %s (filed under %s) got %d messages, stored %d new\n", jid, target, len(conv.GetMessages()), added)
		olderPending.Delete(personKey(context.Background(), jid))
		emit(map[string]any{"type": "history", "chat": target, "added": added})
	}
}
