package main

import (
	"context"
	"errors"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
)

// Deleting messages. "For me" only removes our local copy; "for everyone" first asks WhatsApp to revoke
// the message (only possible for our own messages, and only for a limited time after sending).

// deleteLocal removes a message and everything hanging off it, then fixes the chat-list preview.
func deleteLocal(chat, id string) {
	for _, q := range []string{
		`DELETE FROM messages WHERE chat=? AND id=?`,
		`DELETE FROM receipts WHERE chat=? AND msg_id=?`,
		`DELETE FROM transcripts WHERE chat=? AND id=?`,
		`DELETE FROM motion WHERE chat=? AND id=?`,
		`DELETE FROM star_sync WHERE chat=? AND id=?`,
		`DELETE FROM pins WHERE chat=? AND id=?`,
	} {
		_, _ = db.Exec(q, chat, id)
	}
	refreshChatPreview(chat)
	emit(map[string]any{"type": "deleted", "chat": chat, "id": id})
}

func deleteMessage(ctx context.Context, chat, id string, everyone bool) error {
	jid, err := types.ParseJID(chat)
	if err != nil || id == "" || len(id) > 64 {
		return errors.New("bad message")
	}
	if everyone {
		var fromMe bool
		if db.QueryRow(`SELECT from_me FROM messages WHERE chat=? AND id=?`, chat, id).Scan(&fromMe) != nil {
			return errors.New("message not found")
		}
		if !fromMe {
			return errors.New("you can only delete your own messages for everyone")
		}
		if _, err := wa.RevokeMessage(ctx, jid, id); err != nil {
			return err
		}
	}
	deleteLocal(chat, id)
	return nil
}

// handleRevoke applies a "deleted for everyone" notice from the other side.
func handleRevoke(m *waE2E.Message, chat types.JID) bool {
	pm := m.GetProtocolMessage()
	if pm == nil || pm.GetType() != waE2E.ProtocolMessage_REVOKE || pm.GetKey().GetID() == "" {
		return false
	}
	deleteLocal(chat.String(), pm.GetKey().GetID())
	return true
}
