package main

import (
	"context"
	"strings"

	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

// Reading on another device. When you read a chat on the phone, WhatsApp tells us which messages you saw. Reading a
// message means having read everything before it, so the newest of them is how far you got.

// readUpTo marks a chat's incoming messages up to ts as read. They need no read receipt from us any more: the other
// device sent it. It returns the unread count that is left and whether it changed.
func readUpTo(chat string, ts int64) (left int, changed bool) {
	_, _ = db.Exec(`UPDATE messages SET seen=1 WHERE chat=? AND from_me=0 AND seen=0 AND ts<=?`, chat, ts)
	// Only messages still waiting to be seen can be unread, and reading elsewhere can never add to the count.
	res, err := db.Exec(`UPDATE chats SET unread=n FROM (SELECT COUNT(*) n FROM messages WHERE chat=?1 AND from_me=0 AND seen=0)
WHERE jid=?1 AND unread>n`, chat)
	if err != nil {
		return 0, false
	}
	n, _ := res.RowsAffected()
	_ = db.QueryRow(`SELECT unread FROM chats WHERE jid=?`, chat).Scan(&left)
	return left, n > 0
}

func readElsewhere(chat string, ts int64) {
	if chat == statusChat || ts <= 0 {
		return
	}
	if left, changed := readUpTo(chat, ts); changed {
		emit(map[string]any{"type": "chat_read", "chat": chat, "unread": left})
	}
}

// handleOwnReceipt takes in a receipt that one of our other devices sent.
func handleOwnReceipt(ctx context.Context, v *events.Receipt) {
	if (v.Type != types.ReceiptTypeRead && v.Type != types.ReceiptTypeReadSelf) || len(v.MessageIDs) == 0 {
		return
	}
	chat := canonJID(ctx, v.Chat).String()
	args := []any{chat}
	for _, id := range v.MessageIDs {
		args = append(args, id)
	}
	var newest int64 // stays 0 if none of the messages is stored here
	_ = db.QueryRow(`SELECT COALESCE(MAX(ts),0) FROM messages WHERE chat=? AND from_me=0 AND id IN (?`+strings.Repeat(",?", len(v.MessageIDs)-1)+`)`, args...).Scan(&newest)
	readElsewhere(chat, newest)
}

// handleMarkRead applies "mark as read" and "mark as unread" from the phone's chat list. The second is only a reminder: the
// messages stay read.
func handleMarkRead(ctx context.Context, v *events.MarkChatAsRead) {
	read := v.Action.GetRead()
	handlePhoneFlag(ctx, v.JID, flagUnread, onOff(!read, 1), v.Timestamp)
	if !read {
		return
	}
	upTo := v.Action.GetMessageRange().GetLastMessageTimestamp()
	if upTo <= 0 {
		upTo = v.Timestamp.Unix()
	}
	readElsewhere(canonJID(ctx, v.JID).String(), upTo)
}
