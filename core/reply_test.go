package main

import (
	"context"
	"testing"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
)

func TestMediaCanQuoteAMessage(t *testing.T) {
	openTestDB(t)
	chat := "a@s.whatsapp.net"
	if _, err := saveMessage(msgRow{ID: "q1", Chat: chat, Sender: chat, TS: 1000, Kind: "text", Text: "lunch?"}); err != nil {
		t.Fatal(err)
	}
	jid, _ := types.ParseJID(chat)
	ctx := withReply(context.Background(), "q1")
	if replyFrom(ctx) != "q1" || replyFrom(context.Background()) != "" {
		t.Fatal("reply id not carried by the context")
	}
	ci := &waE2E.ContextInfo{}
	info := addQuote(ctx, ci, jid, replyFrom(ctx))
	if info == nil || info.ID != "q1" || info.Text != "lunch?" || ci.GetStanzaID() != "q1" {
		t.Fatalf("quote not built: %+v %+v", info, ci)
	}
	if addQuote(ctx, &waE2E.ContextInfo{}, jid, "missing") != nil {
		t.Fatal("quoted a message that is not stored")
	}
	for name, msg := range map[string]*waE2E.Message{
		"sticker":  {StickerMessage: &waE2E.StickerMessage{}},
		"image":    {ImageMessage: &waE2E.ImageMessage{}},
		"video":    {VideoMessage: &waE2E.VideoMessage{}},
		"audio":    {AudioMessage: &waE2E.AudioMessage{}},
		"document": {DocumentMessage: &waE2E.DocumentMessage{}},
	} {
		setContext(msg, ci)
		if contextOf(msg).GetStanzaID() != "q1" {
			t.Fatalf("%s did not get the quote", name)
		}
	}
}
