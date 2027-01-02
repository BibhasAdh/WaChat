package main

import (
	"context"
	"math"

	"go.mau.fi/whatsmeow/types"
)

// One person can be reachable under two addresses: their phone number (@s.whatsapp.net) and WhatsApp's
// hidden id (@lid). Messages from the phone arrive under the @lid one, so a chat started from a phone
// number would otherwise become a second, out-of-date copy of the same conversation. We keep one chat per
// person, under the @lid address whenever it is known.

// canonJID maps a person's phone-number address to their @lid address when we know it.
func canonJID(ctx context.Context, j types.JID) types.JID {
	if j.Server != types.DefaultUserServer || wa == nil || wa.Store == nil || wa.Store.LIDs == nil {
		return j
	}
	if lid, err := wa.Store.LIDs.GetLIDForPN(ctx, j.ToNonAD()); err == nil && !lid.IsEmpty() {
		return lid.ToNonAD()
	}
	return j
}

func canonString(ctx context.Context, s string) string {
	j, err := types.ParseJID(s)
	if err != nil {
		return s
	}
	return canonJID(ctx, j).String()
}

// refreshChatPreview points the chat-list entry at the newest message that is really in the chat.
func refreshChatPreview(chat string) {
	last := listMessages(chat, 1, math.MaxInt64)
	if len(last) == 0 {
		_, _ = db.Exec(`UPDATE chats SET last_text='' WHERE jid=?`, chat)
		return
	}
	_, _ = db.Exec(`UPDATE chats SET last_text=?, last_ts=? WHERE jid=?`, preview(last[0]), last[0].TS, chat)
}

// mergeTwinChats folds every phone-number chat into its @lid twin. Returns the chats that disappeared.
func mergeTwinChats(ctx context.Context) []string {
	return mergeChatsWith(func(s string) string { return canonString(ctx, s) })
}

func mergeChatsWith(canon func(string) string) []string {
	rows, err := db.Query(`SELECT jid FROM chats WHERE jid LIKE '%@s.whatsapp.net'`)
	if err != nil {
		return nil
	}
	var pns []string
	for rows.Next() {
		var s string
		if rows.Scan(&s) == nil {
			pns = append(pns, s)
		}
	}
	rows.Close()
	var merged []string
	for _, pn := range pns {
		target := canon(pn)
		if target == pn {
			continue
		}
		tx, err := db.Begin()
		if err != nil {
			continue
		}
		for _, q := range []string{
			`UPDATE OR IGNORE messages SET chat=? WHERE chat=?`,
			`DELETE FROM messages WHERE chat=?2`,
			`UPDATE OR IGNORE receipts SET chat=? WHERE chat=?`,
			`DELETE FROM receipts WHERE chat=?2`,
			`UPDATE OR IGNORE transcripts SET chat=? WHERE chat=?`,
			`DELETE FROM transcripts WHERE chat=?2`,
			`UPDATE OR IGNORE motion SET chat=? WHERE chat=?`,
			`DELETE FROM motion WHERE chat=?2`,
			`UPDATE OR REPLACE star_sync SET chat=? WHERE chat=?`,
			`UPDATE scheduled SET chat=? WHERE chat=?`,
			`UPDATE OR IGNORE pins SET chat=? WHERE chat=?`,
			`DELETE FROM pins WHERE chat=?2`,
			`UPDATE OR REPLACE flag_sync SET chat=? WHERE chat=?`,
		} {
			_, _ = tx.Exec(q, target, pn)
		}
		_, _ = tx.Exec(`INSERT OR IGNORE INTO chats(jid,name,last_text,last_ts,unread) VALUES(?,'','',0,0)`, target)
		_, _ = tx.Exec(`UPDATE chats SET
  name = CASE WHEN chats.name='' THEN old.name ELSE chats.name END,
  unread = chats.unread + old.unread,
  archived = MAX(chats.archived, old.archived), pinned = MAX(chats.pinned, old.pinned), marked = MAX(chats.marked, old.marked),
  muted_until = CASE WHEN chats.muted_until=0 THEN old.muted_until ELSE chats.muted_until END
  FROM (SELECT * FROM chats WHERE jid=?2) old WHERE chats.jid=?1`, target, pn)
		_, _ = tx.Exec(`DELETE FROM chats WHERE jid=?`, pn)
		if tx.Commit() != nil {
			continue
		}
		refreshChatPreview(target)
		merged = append(merged, pn)
	}
	return merged
}
