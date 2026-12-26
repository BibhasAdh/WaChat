package main

import (
	"fmt"
	"testing"
	"time"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

var testChannel = types.NewJID("120363000000000001", types.NewsletterServer)

// fakeChannel serves posts the way WhatsApp does: the newest page before a server id.
type fakeChannel struct {
	posts map[int]string
	top   int
	calls int
}

func newFakeChannel(n int) *fakeChannel {
	f := &fakeChannel{posts: map[int]string{}}
	f.publish(n)
	return f
}

func (f *fakeChannel) publish(n int) {
	for range n {
		f.top++
		f.posts[f.top] = fmt.Sprintf("post %d", f.top)
	}
}

func (f *fakeChannel) fetch(before int) ([]*types.NewsletterMessage, error) {
	f.calls++
	if before == 0 {
		before = f.top + 1
	}
	var out []*types.NewsletterMessage
	for sid := before - 1; sid > 0 && len(out) < channelPage; sid-- {
		if text, ok := f.posts[sid]; ok {
			out = append(out, &types.NewsletterMessage{MessageServerID: sid, MessageID: fmt.Sprintf("ID%d", sid), Timestamp: time.Unix(int64(1000+sid), 0),
				ViewsCount: 7, ReactionCounts: map[string]int{"\U0001F44D": 3}, Message: &waE2E.Message{Conversation: proto.String(text)}})
		}
	}
	return out, nil
}

func followTestChannel(t *testing.T) string {
	t.Helper()
	openTestDB(t)
	saveChannel(channelInfo{JID: testChannel.String(), Name: "News"})
	return testChannel.String()
}

func unreadOf(chat string) (n int) {
	_ = db.QueryRow(`SELECT unread FROM chats WHERE jid=?`, chat).Scan(&n)
	return
}

func mustSync(t *testing.T, f *fakeChannel) int {
	t.Helper()
	n, err := syncChannelWith(testChannel, f.fetch)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func TestChannelFirstSyncIsQuietAndPagesBack(t *testing.T) {
	chat := followTestChannel(t)
	f := newFakeChannel(120)
	if n := mustSync(t, f); n != channelPage || f.calls != 1 {
		t.Fatalf("first sync stored %d posts in %d calls", n, f.calls)
	}
	if u := unreadOf(chat); u != 0 {
		t.Fatalf("old posts must not be unread, got %d", u)
	}
	ms := listMessages(chat, 500, 0)
	last := ms[len(ms)-1]
	if last.Text != "post 120" || last.Views != 7 || last.RxCounts["\U0001F44D"] != 3 || last.FromMe {
		t.Fatalf("newest post is wrong: %+v", last)
	}
	for _, want := range []int{50, 20, 0} {
		if n, err := olderPosts(testChannel, f.fetch); err != nil || n != want {
			t.Fatalf("older posts: got %d (%v), want %d", n, err, want)
		}
	}
	if n := len(listMessages(chat, 500, 0)); n != 120 {
		t.Fatalf("have %d posts, want all 120", n)
	}
}

func TestChannelSyncCountsNewPostsAsUnread(t *testing.T) {
	chat := followTestChannel(t)
	f := newFakeChannel(60)
	mustSync(t, f)
	f.publish(70) // more than one page while we were away
	if n := mustSync(t, f); n != 70 {
		t.Fatalf("stored %d new posts, want 70", n)
	}
	if u := unreadOf(chat); u != 70 {
		t.Fatalf("unread = %d, want 70", u)
	}
	mustSync(t, f)
	if u := unreadOf(chat); u != 70 {
		t.Fatalf("a repeated sync changed unread to %d", u)
	}
}

// If too much was posted to catch up, the older cached posts go, so that paging back never skips the hole.
func TestChannelSyncLeavesNoHole(t *testing.T) {
	chat := followTestChannel(t)
	f := newFakeChannel(50)
	mustSync(t, f)
	f.publish(channelPage*channelMaxPages + 100)
	mustSync(t, f)
	ms := listMessages(chat, 500, 0)
	if len(ms) != channelPage*channelMaxPages {
		t.Fatalf("have %d posts, want %d", len(ms), channelPage*channelMaxPages)
	}
	if n, _ := olderPosts(testChannel, f.fetch); n != channelPage {
		t.Fatalf("paging back stored %d posts, want %d", n, channelPage)
	}
}

func TestChannelEditsAndDeletionsAreFollowed(t *testing.T) {
	chat := followTestChannel(t)
	f := newFakeChannel(5)
	mustSync(t, f)
	f.posts[3] = "corrected"
	delete(f.posts, 4)
	mustSync(t, f)
	ms := listMessages(chat, 500, 0)
	if len(ms) != 4 {
		t.Fatalf("have %d posts, want 4", len(ms))
	}
	if ms[2].Text != "corrected" || !ms[2].Edited || ms[1].Edited {
		t.Fatalf("edit not applied: %+v", ms[2])
	}
}

func TestChannelListFollowsTheServer(t *testing.T) {
	chat := followTestChannel(t)
	mustSync(t, newFakeChannel(5))
	replaceChannels([]channelInfo{{JID: chat, Name: "Renamed"}, {JID: "2@newsletter", Name: "Other"}})
	mustSync(t, newFakeChannel(5)) // the sync position survived the update
	if l := listChannels(); len(l) != 2 || l[1].Name != "Renamed" || chatName(chat) != "Renamed" {
		t.Fatalf("list = %+v", l)
	}
	replaceChannels([]channelInfo{{JID: "2@newsletter", Name: "Other"}})
	if len(listChannels()) != 1 || len(listMessages(chat, 10, 0)) != 0 {
		t.Fatal("an unfollowed channel must disappear with its posts")
	}
}

func TestMoveReaction(t *testing.T) {
	got := moveReaction(map[string]int{"a": 1, "b": 2}, "a", "b")
	if len(got) != 1 || got["b"] != 3 {
		t.Fatalf("got %v", got)
	}
	if got = moveReaction(nil, "", "a"); got["a"] != 1 {
		t.Fatalf("got %v", got)
	}
}

func TestInviteCode(t *testing.T) {
	const code = "0029Va8abcDEF123456789"
	for _, s := range []string{code, "https://whatsapp.com/channel/" + code, " https://www.whatsapp.com/channel/" + code + "/15 ", "whatsapp.com/channel/" + code + "?x=1"} {
		if got, ok := inviteCode(s); !ok || got != code {
			t.Errorf("%q -> %q %v", s, got, ok)
		}
	}
	for _, s := range []string{"", "hello", "https://chat.whatsapp.com/" + code, "https://example.com/channel/" + code} {
		if _, ok := inviteCode(s); ok {
			t.Errorf("%q must be refused", s)
		}
	}
}

func TestChannelRefusesMedia(t *testing.T) {
	if channelRefuses(command{Cmd: "send_file", To: testChannel.String()}) == nil {
		t.Error("files cannot be posted to channels")
	}
	if channelRefuses(command{Cmd: "send_text", To: testChannel.String()}) != nil || channelRefuses(command{Cmd: "send_file", To: "1@s.whatsapp.net"}) != nil {
		t.Error("text to channels and files to people must work")
	}
}
