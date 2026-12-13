package main

import "testing"

func TestTwinChatsMerge(t *testing.T) {
	openTestDB(t)
	const pn, lid = "977@s.whatsapp.net", "72@lid"
	// the real conversation lives under the @lid address; an older copy was started from the phone number
	_, _ = saveMessageAs(msgRow{ID: "a", Chat: lid, Sender: lid, TS: 3000, Kind: "text", Text: "We might die today"}, true)
	_, _ = saveMessageAs(msgRow{ID: "b", Chat: pn, Sender: lid, TS: 1000, Kind: "text", Text: "1st chapter man"}, false)
	_, _ = saveMessageAs(msgRow{ID: "a", Chat: pn, Sender: lid, TS: 3000, Kind: "text", Text: "duplicate of a"}, false)
	setChatName(pn, "Ayush", true)
	_, _ = db.Exec(`UPDATE chats SET last_ts=1000, last_text='1st chapter man' WHERE jid=?`, pn)

	gone := mergeChatsWith(func(s string) string {
		if s == pn {
			return lid
		}
		return s
	})
	if len(gone) != 1 || gone[0] != pn {
		t.Fatalf("merged %v", gone)
	}
	var n int
	_ = db.QueryRow(`SELECT COUNT(*) FROM chats WHERE jid=?`, pn).Scan(&n)
	if n != 0 {
		t.Fatal("the phone-number chat is still listed")
	}
	if got := listMessages(lid, 10, 1<<62); len(got) != 2 {
		t.Fatalf("want 2 messages after merge, got %d", len(got))
	}
	var last, name string
	var ts int64
	_ = db.QueryRow(`SELECT last_text,last_ts,name FROM chats WHERE jid=?`, lid).Scan(&last, &ts, &name)
	if last != "We might die today" || ts != 3000 {
		t.Fatalf("preview is %q at %d, want the newest message", last, ts)
	}
	if name != "Ayush" {
		t.Fatalf("name lost: %q", name)
	}
}
