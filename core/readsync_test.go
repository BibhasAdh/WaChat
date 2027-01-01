package main

import (
	"context"
	"testing"
	"time"

	"go.mau.fi/whatsmeow/proto/waSyncAction"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

var (
	ann = types.NewJID("111", types.HiddenUserServer)
	pal = types.NewJID("120363", types.GroupServer)
)

// incoming stores unread messages with the given times; the id of each is "<prefix><time>".
func incoming(t *testing.T, chat types.JID, sender, prefix string, times ...int64) {
	t.Helper()
	for _, ts := range times {
		if _, err := saveMessage(msgRow{ID: prefix + time.Unix(ts, 0).UTC().Format("150405"), Chat: chat.String(), Sender: sender, TS: ts, Kind: "text", Text: "hi"}); err != nil {
			t.Fatal(err)
		}
	}
}

func selfRead(chat types.JID, typ types.ReceiptType, ids ...string) *events.Receipt {
	return &events.Receipt{MessageSource: types.MessageSource{Chat: chat, IsFromMe: true, IsGroup: chat.Server == types.GroupServer}, MessageIDs: ids, Type: typ, Timestamp: time.Now()}
}

// unseen counts the messages that would still get a read receipt when the chat is opened here.
func unseen(chat types.JID) (n int) {
	for _, b := range unseenBatches(chat.String()) {
		n += len(b.IDs)
	}
	return n
}

func TestReadingOnThePhoneClearsUnread(t *testing.T) {
	for _, typ := range []types.ReceiptType{types.ReceiptTypeRead, types.ReceiptTypeReadSelf} { // the second one is used when read receipts are off
		t.Run(string(typ), func(t *testing.T) {
			openTestDB(t)
			incoming(t, ann, ann.String(), "a", 10, 20, 30)
			handleReceipt(selfRead(ann, typ, "a000020")) // everything up to the second message
			if n := unreadOf(ann.String()); n != 1 {
				t.Fatalf("unread = %d, want 1", n)
			}
			if n := unseen(ann); n != 1 { // the phone told the sender already
				t.Fatalf("%d messages would get a second read receipt", n-1)
			}
			handleReceipt(selfRead(ann, typ, "a000030"))
			if n := unreadOf(ann.String()); n != 0 {
				t.Fatalf("unread = %d, want 0", n)
			}
		})
	}
}

// In a group the phone sends one receipt per sender, but it has read everything before those messages too.
func TestReadingAGroupOnThePhone(t *testing.T) {
	openTestDB(t)
	incoming(t, pal, "1@lid", "x", 10, 40)
	incoming(t, pal, "2@lid", "y", 20, 50)
	handleReceipt(selfRead(pal, types.ReceiptTypeRead, "x000010", "x000040"))
	if n := unreadOf(pal.String()); n != 1 {
		t.Fatalf("unread = %d, want only the one after the last read message", n)
	}
}

func TestReceiptsThatMustNotClearUnread(t *testing.T) {
	openTestDB(t)
	incoming(t, ann, ann.String(), "a", 10, 20)
	_, _ = saveMessage(msgRow{ID: "mine", Chat: ann.String(), FromMe: true, TS: 90, Kind: "text", Text: "yo"})
	other := selfRead(ann, types.ReceiptTypeRead, "mine")
	other.IsFromMe, other.Sender = false, ann // she read our message: that says nothing about hers
	for name, r := range map[string]*events.Receipt{
		"read by the other person": other,
		"delivered to our phone":   selfRead(ann, types.ReceiptTypeDelivered, "a000020"),
		"a message we do not have": selfRead(ann, types.ReceiptTypeRead, "nope"),
		"our own message":          selfRead(ann, types.ReceiptTypeRead, "mine"),
	} {
		handleReceipt(r)
		if n := unreadOf(ann.String()); n != 2 {
			t.Fatalf("%s: unread = %d, want 2", name, n)
		}
	}
	if d, r := receiptCounts(ann.String(), "mine"); d != 1 || r != 1 {
		t.Fatalf("her read receipt was not recorded: delivered %d, read %d", d, r)
	}
}

// Chats opened here while offline have unread 0 but receipts still to send. Reading on the phone must not bring a badge back.
func TestReadingOnThePhoneNeverAddsUnread(t *testing.T) {
	openTestDB(t)
	incoming(t, ann, ann.String(), "a", 10, 20, 30)
	markRead(ann.String())
	handleReceipt(selfRead(ann, types.ReceiptTypeRead, "a000010"))
	if n := unreadOf(ann.String()); n != 0 {
		t.Fatalf("unread = %d", n)
	}
}

func TestMarkedAsReadOnThePhone(t *testing.T) {
	openTestDB(t)
	incoming(t, ann, ann.String(), "a", 10, 20, 30)
	mark := func(read bool, upTo int64) {
		handleMarkRead(context.Background(), &events.MarkChatAsRead{JID: ann, Timestamp: time.Unix(1000, 0), Action: &waSyncAction.MarkChatAsReadAction{
			Read: proto.Bool(read), MessageRange: &waSyncAction.SyncActionMessageRange{LastMessageTimestamp: proto.Int64(upTo)}}})
	}
	mark(false, 30)
	if n := unreadOf(ann.String()); n != 3 {
		t.Fatalf("marking as unread changed the count to %d", n)
	}
	mark(true, 20)
	if n := unreadOf(ann.String()); n != 1 {
		t.Fatalf("unread = %d, want 1", n)
	}
	mark(true, 0) // no range: everything before the click
	if n := unreadOf(ann.String()); n != 0 {
		t.Fatalf("unread = %d, want 0", n)
	}
}
