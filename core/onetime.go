package main

import (
	"context"

	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

// One-time photos and videos are usually not delivered to linked devices at all: WhatsApp sends only an
// "unavailable, view_once" notice. We turn that notice into a placeholder row so the chat shows that
// something arrived (the picture itself can only be opened on the phone).
func oneTimeRow(v *events.UndecryptableMessage) msgRow {
	return msgRow{
		ID: v.Info.ID, Chat: canonJID(context.Background(), v.Info.Chat).String(), Sender: v.Info.Sender.String(),
		PushName: v.Info.PushName, FromMe: v.Info.IsFromMe, IsGroup: v.Info.IsGroup,
		TS: v.Info.Timestamp.Unix(), Kind: "viewonce", Media: &mediaMeta{},
	}
}

func handleUnavailable(ctx context.Context, v *events.UndecryptableMessage) {
	if v.UnavailableType != events.UnavailableTypeViewOnce || v.Info.Chat == types.StatusBroadcastJID {
		return
	}
	m := oneTimeRow(v)
	isNew, err := saveMessage(m)
	if err != nil || !isNew {
		return
	}
	resolveName(ctx, v.Info.Chat, v.Info.PushName, v.Info.IsFromMe)
	takePhoneFlags(ctx)
	emitMessage(m)
}
