package main

import (
	"context"
	"os"
	"testing"
	"time"

	"go.mau.fi/whatsmeow/appstate"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waSyncAction"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

func TestPins(t *testing.T) {
	openTestDB(t)
	const chat = "1@g.us"
	now := time.Unix(1_900_000_000, 0)
	for _, id := range []string{"A", "B", "C", "D"} {
		put(t, msgRow{ID: id, Chat: chat, Sender: "11@s.whatsapp.net", TS: 1, Kind: "text", Text: id})
	}
	pin := func(id string, on bool, at time.Time, secs uint32) {
		kind := waE2E.PinInChatMessage_UNPIN_FOR_ALL
		if on {
			kind = waE2E.PinInChatMessage_PIN_FOR_ALL
		}
		v := &events.Message{Info: types.MessageInfo{Timestamp: at}, Message: &waE2E.Message{
			PinInChatMessage:   &waE2E.PinInChatMessage{Key: &waCommon.MessageKey{ID: proto.String(id)}, Type: kind.Enum()},
			MessageContextInfo: &waE2E.MessageContextInfo{MessageAddOnDurationInSecs: proto.Uint32(secs)}}}
		if !handlePin(v, chat) {
			t.Fatal("not taken for a pin")
		}
	}
	shown := func(at time.Time) (ids string) {
		for _, m := range pinnedMessages(context.Background(), chat, at) {
			ids += m.ID
		}
		return
	}
	pin("A", true, now, 3600)
	pin("B", true, now.Add(time.Second), 0) // no duration given: a week
	pin("B", false, now.Add(3*time.Second), 0)
	pin("B", true, now.Add(2*time.Second), 3600) // arrives late
	if got := shown(now.Add(time.Minute)); got != "A" {
		t.Errorf("pinned: %q, want A", got)
	}
	pin("C", true, now.Add(4*time.Second), 0)
	pin("D", true, now.Add(5*time.Second), 0)
	pin("B", true, now.Add(6*time.Second), 0)
	if got := shown(now.Add(time.Minute)); got != "BDC" {
		t.Errorf("pinned: %q, want the last three", got)
	}
	deleteLocal(chat, "D")
	if got := shown(now.Add(2 * time.Hour)); got != "BC" {
		t.Errorf("pinned: %q, want BC (A ran out, D was deleted)", got)
	}
	if handlePin(&events.Message{Message: &waE2E.Message{Conversation: proto.String("x")}}, chat) {
		t.Error("a text taken for a pin")
	}
}

func TestMarkUnread(t *testing.T) {
	openTestDB(t)
	ctx := context.Background()
	ann := types.NewJID("11", types.DefaultUserServer)
	chat := ann.String()
	put(t, msgRow{ID: "A", Chat: chat, Sender: chat, TS: 50, Kind: "text", Text: "a"})
	markRead(chat)
	marked := func() bool { return listChats()[0]["marked"].(bool) }
	at := time.Now()
	if err := setFlag(chat, flagUnread, 1, at); err != nil || !marked() {
		t.Fatalf("not marked: %v", err)
	}
	var sent []bool
	send := func(_ context.Context, p appstate.PatchInfo) error {
		sent = append(sent, p.Mutations[0].Value.GetMarkChatAsReadAction().GetRead())
		return nil
	}
	flushFlags(ctx, send)
	if !markRead(chat) || marked() {
		t.Error("still marked after reading")
	}
	if markRead(chat) {
		t.Error("reported a mark that was gone already")
	}
	flushFlags(ctx, send)
	if len(sent) != 2 || sent[0] || !sent[1] {
		t.Errorf("sent read=%v, want false then true", sent)
	}
	phone := func(read bool, when time.Time) {
		handleMarkRead(ctx, &events.MarkChatAsRead{JID: ann, Timestamp: when, Action: &waSyncAction.MarkChatAsReadAction{Read: proto.Bool(read)}})
	}
	phone(false, at.Add(time.Hour))
	if !marked() {
		t.Error("the phone's mark was not taken over")
	}
	phone(true, at.Add(2*time.Hour))
	if marked() {
		t.Error("read on the phone, but still marked")
	}
}

func TestStorage(t *testing.T) {
	openTestDB(t)
	mediaDir = t.TempDir()
	file := func(chat, id string, size int, old bool) string {
		p := cachePath(chat, id, "image", mediaMeta{})
		if err := os.WriteFile(p, make([]byte, size), 0o600); err != nil {
			t.Fatal(err)
		}
		if old {
			_ = os.Chtimes(p, time.Now().Add(-time.Hour), time.Now().Add(-time.Hour))
		}
		return p
	}
	put(t, msgRow{ID: "1", Chat: "a@s.whatsapp.net", TS: 1, Kind: "image"})
	put(t, msgRow{ID: "2", Chat: "a@s.whatsapp.net", TS: 2, Kind: "image", Starred: true})
	put(t, msgRow{ID: "3", Chat: "b@s.whatsapp.net", TS: 3, Kind: "video"})
	file("a@s.whatsapp.net", "1", 100, false)
	starred := file("a@s.whatsapp.net", "2", 50, false)
	file("a@s.whatsapp.net", "1|motion", 30, false)
	other := file("b@s.whatsapp.net", "3", 500, false)
	file("gone", "9", 7, true)
	fresh := file("gone", "10", 7, false)

	list, err := storageByChat()
	if err != nil || len(list) != 3 || list[0] != (chatStorage{"b@s.whatsapp.net", 500, 1}) || list[1] != (chatStorage{"a@s.whatsapp.net", 180, 3}) || list[2] != (chatStorage{"", 7, 1}) {
		t.Fatalf("storage: %+v %v", list, err)
	}
	if freed, err := clearStorage("a@s.whatsapp.net", false); err != nil || freed != 130 || !fileExists(starred) || !fileExists(other) {
		t.Errorf("cleared %d (%v), starred kept %v, other chat kept %v", freed, err, fileExists(starred), fileExists(other))
	}
	if freed, _ := clearStorage("", true); freed != 507 || !fileExists(starred) || !fileExists(fresh) {
		t.Errorf("cleared %d", freed)
	}
}
