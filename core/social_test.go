package main

import (
	"context"
	"strings"
	"testing"
	"unicode/utf8"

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

func TestSearchEverywhere(t *testing.T) {
	openTestDB(t)
	ctx := context.Background()
	news := testChannel.String()
	for i, m := range []msgRow{
		{ID: "1", Chat: "a@lid", Sender: "a@lid", Text: "Dinner at 8?"},
		{ID: "2", Chat: "g@g.us", Sender: "b@lid", PushName: "Bea", Text: "no dinner today"},
		{ID: "3", Chat: "a@lid", FromMe: true, Kind: "image", Text: "dinner is served"},
		{ID: "4", Chat: statusChat, Sender: "a@lid", Text: "dinner story"},
		{ID: "5", Chat: news, Sender: news, Text: "dinner recipes"},
		{ID: "6", Chat: "a@lid", Sender: "a@lid", Kind: "audio"},
		{ID: "7", Chat: "a@lid", Sender: "a@lid", Text: "100% unrelated"},
	} {
		if m.Kind == "" {
			m.Kind = "text"
		}
		m.TS = int64(1000 + i)
		if _, err := saveMessage(m); err != nil {
			t.Fatal(err)
		}
	}
	putTranscript("a@lid", "6", "are we having dinner or not")
	ids := func(q string, channels bool, limit int) string {
		s := ""
		for _, h := range searchEverywhere(ctx, q, channels, limit) {
			s += h.ID
		}
		return s
	}
	for _, tc := range []struct {
		q        string
		channels bool
		limit    int
		want     string
	}{
		{"dinner", false, 50, "6321"}, // newest first, stories and channels left out
		{"dinner", true, 50, "5"},     // the Channels tab looks through posts instead
		{"dinner", false, 2, "63"}, {"0%", false, 50, "7"}, {" ", false, 50, ""}, {"nothing", false, 50, ""},
	} {
		if got := ids(tc.q, tc.channels, tc.limit); got != tc.want {
			t.Errorf("search %q (channels %v) = %q, want %q", tc.q, tc.channels, got, tc.want)
		}
	}
	h := searchEverywhere(ctx, "dinner", false, 50)
	if h[0].Kind != "audio" || h[0].Text != "are we having dinner or not" {
		t.Errorf("a transcript hit must show the transcript: %+v", h[0])
	}
	if !h[1].FromMe || h[1].Chat != "a@lid" || h[1].TS != 1002 || h[2].PushName != "Bea" || h[2].Chat != "g@g.us" {
		t.Errorf("hits: %+v", h)
	}
}

func TestSnippet(t *testing.T) {
	long := strings.Repeat("word ", 40) + "the NEEDLE\n is here " + strings.Repeat("tail ", 60)
	got := snippet(long, "needle")
	if !strings.HasPrefix(got, "\u2026") || !strings.HasSuffix(got, "\u2026") || !strings.Contains(got, "the NEEDLE is here") || len([]rune(got)) > 170 {
		t.Fatalf("%q", got)
	}
	for text, want := range map[string]string{"short needle": "short needle", "  two\n\nlines ": "two lines", "": ""} {
		if got := snippet(text, "needle"); got != want {
			t.Errorf("%q -> %q", text, got)
		}
	}
	if got := snippet(strings.Repeat("\u0928\u092E\u0938\u094D\u0924\u0947 ", 60)+"needle", "needle"); !strings.HasSuffix(got, "needle") || !utf8.ValidString(got) {
		t.Fatalf("%q", got)
	}
}

// Tagged people are stored as numbers. A search result shows their names, like the chat does.
func TestNamesInSearchResults(t *testing.T) {
	m := msgRow{Text: "ask @12345 or @999", Mentions: []string{"12345@lid"}, MentionNames: map[string]string{"12345": "Ram"}}
	if got := textWithNames(m); got != "ask @Ram or @999" {
		t.Fatal(got)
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
