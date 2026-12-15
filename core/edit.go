package main

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
)

// Editing messages. WhatsApp lets you change the text of your own message for 15 minutes after sending it.

const editWindow = 15 * time.Minute

// editMessage sends the new text to the chat and, once WhatsApp accepted it, updates our own copy.
func editMessage(ctx context.Context, chat, id, text string) error {
	jid, err := types.ParseJID(chat)
	if err != nil || id == "" || len(id) > 64 {
		return errors.New("bad message")
	}
	if text == "" {
		return errors.New("a message cannot be empty")
	}
	var fromMe bool
	var ts int64
	var kind string
	var reply, mentions *string
	if db.QueryRow(`SELECT from_me,ts,kind,reply,mentions FROM messages WHERE chat=? AND id=?`, chat, id).Scan(&fromMe, &ts, &kind, &reply, &mentions) != nil {
		return errors.New("message not found")
	}
	if !fromMe || kind != "text" {
		return errors.New("you can only edit your own text messages")
	}
	if time.Since(time.Unix(ts, 0)) > editWindow+time.Minute {
		return errors.New("messages can only be edited for 15 minutes after sending")
	}
	replyID := ""
	if reply != nil {
		var r replyInfo
		if json.Unmarshal([]byte(*reply), &r) == nil {
			replyID = r.ID
		}
	}
	var tagged []string
	if mentions != nil {
		_ = json.Unmarshal([]byte(*mentions), &tagged)
	}
	content, _ := buildText(ctx, jid, text, replyID, tagged)
	if _, err := sendMsg(ctx, jid, wa.BuildEdit(jid, id, content)); err != nil {
		return err
	}
	applyEdit(chat, id, text)
	return nil
}

// applyEdit stores the new text of a message and tells the UI.
func applyEdit(chat, id, text string) {
	res, err := db.Exec(`UPDATE messages SET text=?, edited=1 WHERE chat=? AND id=? AND kind='text'`, text, chat, id)
	if err != nil {
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return
	}
	refreshChatPreview(chat)
	emit(map[string]any{"type": "edited", "chat": chat, "id": id, "text": text})
}

// handleEdit applies an edit someone else made. Only the original sender may edit a message.
func handleEdit(m *waE2E.Message, chat types.JID, fromMe bool) bool {
	pm := m.GetProtocolMessage()
	if pm == nil || pm.GetType() != waE2E.ProtocolMessage_MESSAGE_EDIT || pm.GetKey().GetID() == "" {
		return false
	}
	_, text, _, _, _ := extract(pm.GetEditedMessage())
	if text == "" {
		return true
	}
	chatStr := chat.String()
	var was bool
	if db.QueryRow(`SELECT from_me FROM messages WHERE chat=? AND id=?`, chatStr, pm.GetKey().GetID()).Scan(&was) != nil || was != fromMe {
		return true // not a message we have, or someone else's attempt to edit it
	}
	applyEdit(chatStr, pm.GetKey().GetID(), text)
	return true
}
