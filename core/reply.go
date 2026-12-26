package main

import (
	"context"

	"go.mau.fi/whatsmeow/proto/waE2E"
)

type replyKey struct{}

// withReply makes media sends started under ctx quote the stored message id (empty: no quote).
func withReply(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, replyKey{}, id)
}

func replyFrom(ctx context.Context) string {
	id, _ := ctx.Value(replyKey{}).(string)
	return id
}

// setContext attaches reply/mention context to whichever kind of message msg carries.
func setContext(msg *waE2E.Message, ci *waE2E.ContextInfo) {
	switch {
	case msg.GetImageMessage() != nil:
		msg.ImageMessage.ContextInfo = ci
	case msg.GetVideoMessage() != nil:
		msg.VideoMessage.ContextInfo = ci
	case msg.GetStickerMessage() != nil:
		msg.StickerMessage.ContextInfo = ci
	case msg.GetAudioMessage() != nil:
		msg.AudioMessage.ContextInfo = ci
	case msg.GetDocumentMessage() != nil:
		msg.DocumentMessage.ContextInfo = ci
	}
}
