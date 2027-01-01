package main

import (
	"context"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"google.golang.org/protobuf/reflect/protoreflect"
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

// setContext attaches reply/mention/forward context to whichever kind of message msg carries.
func setContext(msg *waE2E.Message, ci *waE2E.ContextInfo) {
	if part, field := contextField(msg); field != nil {
		part.Set(field, protoreflect.ValueOfMessage(ci.ProtoReflect()))
	}
}
