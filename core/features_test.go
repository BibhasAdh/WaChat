package main

import (
	"context"
	"sync"
	"testing"
	"time"

	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

func seedChat(t *testing.T, jid string, n int) {
	t.Helper()
	for i := 0; i < n; i++ {
		_, err := saveMessage(msgRow{ID: jid + string(rune('a'+i)), Chat: jid, Sender: jid, TS: int64(100 + i), Kind: "text", Text: "hello"})
		if err != nil {
			t.Fatal(err)
		}
	}
}

// Archiving only flags the chat; it must stay listed (the UI decides where to show it) and survive new messages.
func TestArchiveChat(t *testing.T) {
	openTestDB(t)
	seedChat(t, "a@s.whatsapp.net", 2)
	putFlag("a@s.whatsapp.net", flagArchive, 1)
	got := listChats()
	if len(got) != 1 || got[0]["archived"] != true {
		t.Fatalf("chat should be listed and archived: %v", got)
	}
	_, _ = saveMessage(msgRow{ID: "zz", Chat: "a@s.whatsapp.net", Sender: "a@s.whatsapp.net", TS: 500, Kind: "text", Text: "new"})
	if listChats()[0]["archived"] != true {
		t.Fatal("a new message must not un-archive the chat")
	}
	putFlag("a@s.whatsapp.net", flagArchive, 0)
	if listChats()[0]["archived"] != false {
		t.Fatal("unarchive did not work")
	}
}

// Deleting a chat removes it and its cached messages from this app, and a new message brings the chat back.
func TestDeleteChatLocal(t *testing.T) {
	openTestDB(t)
	seedChat(t, "a@s.whatsapp.net", 3)
	seedChat(t, "b@s.whatsapp.net", 1)
	saveReceipt("a@s.whatsapp.net", "a@s.whatsapp.neta", "x@s.whatsapp.net", "read", 1)
	putFlag("a@s.whatsapp.net", flagArchive, 1)
	deleteChatLocal("a@s.whatsapp.net")
	for _, c := range listChats() {
		if c["jid"] == "a@s.whatsapp.net" {
			t.Fatalf("deleted chat is still listed: %v", c)
		}
	}
	if n := len(listMessages("a@s.whatsapp.net", 50, 0)); n != 0 {
		t.Fatalf("%d messages left after deleting the chat", n)
	}
	if d, _ := receiptCounts("a@s.whatsapp.net", "a@s.whatsapp.neta"); d != 0 {
		t.Fatal("receipts left behind")
	}
	if len(listMessages("b@s.whatsapp.net", 50, 0)) != 1 {
		t.Fatal("another chat was touched")
	}
	_, _ = saveMessage(msgRow{ID: "n1", Chat: "a@s.whatsapp.net", Sender: "a@s.whatsapp.net", TS: 900, Kind: "text", Text: "hi again"})
	var back map[string]any
	for _, c := range listChats() {
		if c["jid"] == "a@s.whatsapp.net" {
			back = c
		}
	}
	if back == nil || back["archived"] != false || back["last"] != "hi again" {
		t.Fatalf("the chat should return, no longer archived, when someone writes: %v", back)
	}
}

func editEvent(id, text string) *waE2E.Message {
	return &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{
		Type:          waE2E.ProtocolMessage_MESSAGE_EDIT.Enum(),
		Key:           &waCommon.MessageKey{ID: proto.String(id)},
		EditedMessage: &waE2E.Message{Conversation: proto.String(text)},
	}}
}

// An incoming edit changes the stored text and flags it; only the original sender may edit.
func TestIncomingEdit(t *testing.T) {
	openTestDB(t)
	jid := types.NewJID("111", types.DefaultUserServer)
	_, _ = saveMessage(msgRow{ID: "m1", Chat: jid.String(), Sender: jid.String(), TS: 100, Kind: "text", Text: "teh"})
	if !handleEdit(editEvent("m1", "the"), jid, true) { // claims to come from us, but m1 is theirs
		t.Fatal("an edit is still consumed, even when refused")
	}
	if m := listMessages(jid.String(), 5, 0)[0]; m.Text != "teh" || m.Edited {
		t.Fatalf("an edit from the wrong side was applied: %+v", m)
	}
	handleEdit(editEvent("m1", "the"), jid, false)
	m := listMessages(jid.String(), 5, 0)[0]
	if m.Text != "the" || !m.Edited {
		t.Fatalf("edit not applied: %+v", m)
	}
	if listChats()[0]["last"] != "the" {
		t.Fatal("the chat preview should show the edited text")
	}
	if handleEdit(&waE2E.Message{Conversation: proto.String("plain")}, jid, false) {
		t.Fatal("a normal message is not an edit")
	}
}

// Sending commands for one chat run one at a time, in arrival order; other chats do not wait.
func TestSendQueueKeepsOrder(t *testing.T) {
	var mu sync.Mutex
	var order []int
	var wg sync.WaitGroup
	q := &sendQueue{}
	for i := 0; i < 50; i++ {
		i := i
		wg.Add(1)
		q.push(func() {
			defer wg.Done()
			if i%7 == 0 {
				time.Sleep(2 * time.Millisecond) // a slow one must not let later ones overtake it
			}
			mu.Lock()
			order = append(order, i)
			mu.Unlock()
		})
	}
	wg.Wait()
	for i, v := range order {
		if v != i {
			t.Fatalf("out of order at %d: %v", i, order)
		}
	}
}

func TestOrderedCommands(t *testing.T) {
	if k, ok := ordered(command{Cmd: "send_text", To: "x@s.whatsapp.net"}); !ok || k != "x@s.whatsapp.net" {
		t.Fatal("send_text must be queued by chat")
	}
	if k, ok := ordered(command{Cmd: "edit_msg", Chat: "x@g.us"}); !ok || k != "x@g.us" {
		t.Fatal("edits follow the messages before them")
	}
	if _, ok := ordered(command{Cmd: "chats"}); ok {
		t.Fatal("reads must not wait in the send queue")
	}
}

func TestEditRefusals(t *testing.T) {
	openTestDB(t)
	ctx := context.Background()
	jid := "111@s.whatsapp.net"
	_, _ = saveMessage(msgRow{ID: "mine", Chat: jid, FromMe: true, TS: time.Now().Add(-time.Hour).Unix(), Kind: "text", Text: "old"})
	_, _ = saveMessage(msgRow{ID: "theirs", Chat: jid, FromMe: false, TS: time.Now().Unix(), Kind: "text", Text: "x"})
	_, _ = saveMessage(msgRow{ID: "pic", Chat: jid, FromMe: true, TS: time.Now().Unix(), Kind: "image"})
	for _, tc := range []struct{ id, text string }{{"mine", "new"}, {"theirs", "new"}, {"pic", "new"}, {"mine", ""}, {"nope", "new"}} {
		if err := editMessage(ctx, jid, tc.id, tc.text); err == nil {
			t.Fatalf("edit of %q to %q should be refused", tc.id, tc.text)
		}
	}
}

func TestNukeStickerIsBundled(t *testing.T) {
	if len(nukeSticker) < 12 || string(nukeSticker[:4]) != "RIFF" || string(nukeSticker[8:12]) != "WEBP" {
		t.Fatal("the bundled nuke sticker is missing or not a WebP file")
	}
}
