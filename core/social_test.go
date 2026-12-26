package main

import (
	"testing"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"google.golang.org/protobuf/proto"
)

func TestReactionsAreStoredAndAttached(t *testing.T) {
	openTestDB(t)
	chat := "a@s.whatsapp.net"
	for _, id := range []string{"m1", "m2"} {
		if _, err := saveMessage(msgRow{ID: id, Chat: chat, Sender: chat, TS: 1000, Kind: "text", Text: id}); err != nil {
			t.Fatal(err)
		}
	}
	setReaction(chat, "m1", "me", "\U0001F44D", 10)
	setReaction(chat, "m1", chat, "\u2764\uFE0F", 11)
	setReaction(chat, "m1", chat, "\U0001F602", 12) // a person has one reaction: the newest replaces it
	setReaction(chat, "m1", "me", "\U0001F44D", 5)  // an older update arriving late changes nothing
	got := map[string]msgRow{}
	for _, m := range listMessages(chat, 10, 0) {
		got[m.ID] = m
	}
	if r := got["m1"].Reactions; len(r) != 2 || r["me"] != "\U0001F44D" || r[chat] != "\U0001F602" {
		t.Fatalf("reactions: %v", r)
	}
	if got["m2"].Reactions != nil {
		t.Fatal("m2 should have none")
	}
	setReaction(chat, "m1", "me", "", 20) // taking it back
	if r := listMessages(chat, 10, 0)[0].Reactions; len(r) != 1 {
		t.Fatalf("after removal: %v", r)
	}
}

func TestPollIsStoredWithVotes(t *testing.T) {
	openTestDB(t)
	chat := "g@g.us"
	pm := &waE2E.Message{PollCreationMessage: &waE2E.PollCreationMessage{
		Name:                   proto.String("Lunch?"),
		Options:                []*waE2E.PollCreationMessage_Option{{OptionName: proto.String("Pizza")}, {OptionName: proto.String("Sushi")}, {OptionName: proto.String("Tacos")}},
		SelectableOptionsCount: proto.Uint32(1),
	}}
	kind, text, meta, _, _ := extract(pm)
	if kind != "poll" || text != "Lunch?" || meta == nil || len(meta.Options) != 3 || meta.Multi {
		t.Fatalf("extract: %q %q %+v", kind, text, meta)
	}
	if _, err := saveMessage(msgRow{ID: "p1", Chat: chat, Sender: "1@s.whatsapp.net", TS: 1000, Kind: kind, Text: text, Media: meta}); err != nil {
		t.Fatal(err)
	}
	if got := pollOptions(chat, "p1"); len(got) != 3 || got[1] != "Sushi" {
		t.Fatalf("options: %v", got)
	}
	idx := optionNumbers(meta.Options, whatsmeow.HashPollOptions([]string{"Tacos", "Pizza"}))
	if len(idx) != 2 || idx[0] != 0 || idx[1] != 2 {
		t.Fatalf("hashes did not map back: %v", idx)
	}
	setVotes(chat, "p1", "me", idx, 10)
	setVotes(chat, "p1", "2@s.whatsapp.net", []int{1}, 11)
	setVotes(chat, "p1", "2@s.whatsapp.net", []int{}, 12) // vote withdrawn
	m := listMessages(chat, 10, 0)[0]
	if len(m.Votes) != 1 || len(m.Votes["me"]) != 2 {
		t.Fatalf("votes: %v", m.Votes)
	}
	if preview(m) != "\U0001F4CA Poll" && m.Text == "" {
		t.Fatal("poll preview")
	}
}

func TestSearchMessages(t *testing.T) {
	openTestDB(t)
	chat := "a@s.whatsapp.net"
	for i, s := range []string{"Dinner at 8?", "100% sure", "snake_case", "dinner done", "unrelated"} {
		if _, err := saveMessage(msgRow{ID: string(rune('a' + i)), Chat: chat, Sender: chat, TS: int64(1000 + i), Kind: "text", Text: s}); err != nil {
			t.Fatal(err)
		}
	}
	_, _ = saveMessage(msgRow{ID: "z", Chat: "b@s.whatsapp.net", Sender: "b", TS: 5000, Kind: "text", Text: "dinner elsewhere"})
	ids := func(q string) string {
		s := ""
		for _, h := range searchMessages(chat, q, 50) {
			s += h.ID
		}
		return s
	}
	for q, want := range map[string]string{"dinner": "da", "100%": "b", "e_c": "c", "%": "b", "_": "c", "  ": "", "nothing": ""} {
		if got := ids(q); got != want {
			t.Errorf("search %q = %q, want %q", q, got, want)
		}
	}
}
