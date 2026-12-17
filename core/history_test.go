package main

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestHistoryIsStoredQuietly(t *testing.T) {
	openTestDB(t)
	live := msgRow{ID: "new", Chat: "a@s.whatsapp.net", Sender: "a@s.whatsapp.net", TS: 2000, Kind: "text", Text: "recent"}
	if _, err := saveMessage(live); err != nil {
		t.Fatal(err)
	}
	old := msgRow{ID: "old", Chat: "a@s.whatsapp.net", Sender: "a@s.whatsapp.net", TS: 1000, Kind: "text", Text: "from the phone"}
	if isNew, err := saveMessageAs(old, false); err != nil || !isNew {
		t.Fatalf("history not stored: %v %v", isNew, err)
	}
	if isNew, _ := saveMessageAs(old, false); isNew {
		t.Fatal("the same history message was stored twice")
	}
	var unread, seen int
	var last string
	_ = db.QueryRow(`SELECT unread,last_text FROM chats WHERE jid=?`, live.Chat).Scan(&unread, &last)
	_ = db.QueryRow(`SELECT seen FROM messages WHERE id='old'`).Scan(&seen)
	if unread != 1 {
		t.Fatalf("history changed the unread count: %d", unread)
	}
	if last != "recent" {
		t.Fatalf("history replaced the chat preview: %q", last)
	}
	if seen != 1 {
		t.Fatal("history would trigger read receipts when viewed")
	}
	msgs := listMessages(live.Chat, 10, 1<<62)
	if len(msgs) != 2 {
		t.Fatalf("want 2 messages, got %d", len(msgs))
	}
}

func TestStoriesAreNotChats(t *testing.T) {
	openTestDB(t)
	s := msgRow{ID: "s1", Chat: statusChat, Sender: "111@s.whatsapp.net", TS: 5000, Kind: "image", Text: "caption"}
	if isNew, err := saveMessageAs(s, false); err != nil || !isNew {
		t.Fatalf("story not stored: %v %v", isNew, err)
	}
	var n int
	_ = db.QueryRow(`SELECT COUNT(*) FROM chats WHERE jid=?`, statusChat).Scan(&n)
	if n != 0 {
		t.Fatal("a story created a chat-list entry")
	}
	if got := listMessages(statusChat, 10, 1<<62); len(got) != 1 || got[0].Sender != "111@s.whatsapp.net" {
		t.Fatalf("story not readable back: %+v", got)
	}
}

func TestStoriesPlayOldestFirst(t *testing.T) {
	openTestDB(t)
	now := time.Now().Unix()
	for _, s := range []struct {
		id  string
		age int64
	}{{"middle", 200}, {"newest", 100}, {"oldest", 300}} {
		m := msgRow{ID: s.id, Chat: statusChat, Sender: "111@s.whatsapp.net", TS: now - s.age, Kind: "text", Text: s.id}
		if _, err := saveMessageAs(m, false); err != nil {
			t.Fatal(err)
		}
	}
	groups := listStories(context.Background())
	if len(groups) != 1 {
		t.Fatalf("want one person, got %+v", groups)
	}
	var ids []string
	for _, m := range groups[0].Items {
		ids = append(ids, m.ID)
	}
	if got := strings.Join(ids, ","); got != "oldest,middle,newest" {
		t.Fatalf("story order: %s", got)
	}
}
