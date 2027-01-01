package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/appstate"
	"go.mau.fi/whatsmeow/proto/waSyncAction"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

// fakePhone collects what would be sent to WhatsApp, or refuses it.
type fakePhone struct {
	got  []string
	fail map[string]error // index of the change -> error
	hook func()
}

func (p *fakePhone) send(_ context.Context, patch appstate.PatchInfo) error {
	for _, m := range patch.Mutations {
		if err := p.fail[m.Index[0]]; err != nil {
			return err
		}
		v := m.Value
		switch m.Index[0] {
		case appstate.IndexMute:
			p.got = append(p.got, fmt.Sprintf("mute %s %v %d", m.Index[1], v.GetMuteAction().GetMuted(), v.GetMuteAction().GetMuteEndTimestamp()))
		case appstate.IndexPin:
			p.got = append(p.got, fmt.Sprintf("pin %s %v", m.Index[1], v.GetPinAction().GetPinned()))
		case appstate.IndexArchive:
			r := v.GetArchiveChatAction().GetMessageRange()
			p.got = append(p.got, fmt.Sprintf("archive %s %v last=%s@%d", m.Index[1], v.GetArchiveChatAction().GetArchived(), r.GetMessages()[0].GetKey().GetID(), r.GetLastMessageTimestamp()))
		}
	}
	if p.hook != nil {
		p.hook()
	}
	return nil
}

func (p *fakePhone) flush(t *testing.T, want ...string) {
	t.Helper()
	p.got = nil
	flushFlags(context.Background(), p.send)
	if got := strings.Join(p.got, "; "); got != strings.Join(want, "; ") {
		t.Fatalf("sent %q, want %q", got, strings.Join(want, "; "))
	}
}

func flagsOf(t *testing.T, chat string) chatFlags {
	t.Helper()
	for _, c := range listChats() {
		if c["jid"] == chat {
			return chatFlags{Archived: c["archived"].(bool), Pinned: c["pinned"].(int64), Muted: c["muted"].(int64)}
		}
	}
	return chatFlags{}
}

func mustSet(t *testing.T, chat, flag string, value int64, at time.Time) {
	t.Helper()
	if err := setFlag(chat, flag, value, at); err != nil {
		t.Fatal(err)
	}
}

var noon = time.Now().Truncate(time.Second)

func TestFlagsAreAppliedHereAtOnceAndSentOnce(t *testing.T) {
	openTestDB(t)
	a := ann.String()
	seedChat(t, a, 2) // newest message: 111@lidb at 101
	until := noon.Add(8 * time.Hour).Unix()
	mustSet(t, a, flagMute, until, noon)
	mustSet(t, a, flagPin, noon.Unix(), noon.Add(time.Second))
	if f := flagsOf(t, a); f != (chatFlags{Pinned: noon.Unix(), Muted: until}) {
		t.Fatalf("flags: %+v", f)
	}
	p := &fakePhone{}
	p.flush(t, fmt.Sprintf("mute 111@lid true %d", until*1000), "pin 111@lid true")
	p.flush(t) // nothing left

	mustSet(t, a, flagArchive, 1, noon.Add(2*time.Second))
	if f := flagsOf(t, a); !f.Archived || f.Pinned != 0 || f.Muted != until { // archiving unpins, on the phone as well
		t.Fatalf("flags: %+v", f)
	}
	p.flush(t, "archive 111@lid true last=111@lidb@101", "pin 111@lid false")

	mustSet(t, a, flagArchive, 0, noon.Add(3*time.Second))
	mustSet(t, a, flagMute, mutedForever, noon.Add(4*time.Second))
	p.flush(t, "archive 111@lid false last=111@lidb@101", "mute 111@lid true -1")
	mustSet(t, a, flagMute, 0, noon.Add(5*time.Second))
	p.flush(t, "mute 111@lid false 0")
}

// The time of a change decides who wins, so the phone has to get the time you made it, not the time it was sent.
func TestPatchCarriesTheTimeOfTheChange(t *testing.T) {
	openTestDB(t)
	seedChat(t, ann.String(), 1)
	mustSet(t, ann.String(), flagPin, 5, noon.Add(-time.Hour))
	flushFlags(context.Background(), func(_ context.Context, patch appstate.PatchInfo) error {
		if !patch.Timestamp.Equal(noon.Add(-time.Hour)) {
			t.Errorf("timestamp %v", patch.Timestamp)
		}
		return nil
	})
}

func TestOnlyThreePins(t *testing.T) {
	openTestDB(t)
	chat := func(i int) string { return fmt.Sprintf("%d@lid", i) }
	for i := 1; i <= 4; i++ {
		seedChat(t, chat(i), 1)
	}
	for i := 1; i <= 3; i++ {
		mustSet(t, chat(i), flagPin, int64(i), noon)
	}
	if setFlag(chat(4), flagPin, 4, noon) == nil {
		t.Fatal("a fourth pin must be refused")
	}
	if f := flagsOf(t, chat(4)); f.Pinned != 0 {
		t.Fatal("refused, but pinned anyway")
	}
	mustSet(t, chat(3), flagPin, 9, noon) // already pinned: fine
	mustSet(t, chat(1), flagArchive, 1, noon)
	mustSet(t, chat(4), flagPin, 4, noon) // archiving one made room
	if setFlag(chat(1), flagPin, 5, noon) == nil {
		t.Fatal("an archived chat cannot be pinned")
	}
}

// Pinned chats must be there even when 500 others are newer.
func TestPinnedChatsAreAlwaysListed(t *testing.T) {
	openTestDB(t)
	seedChat(t, ann.String(), 1)
	mustSet(t, ann.String(), flagPin, 1, noon)
	for i := range 510 {
		_, _ = db.Exec(`INSERT INTO chats(jid,last_ts) VALUES(?,?)`, fmt.Sprintf("x%d@lid", i), 10000+i)
	}
	if flagsOf(t, ann.String()).Pinned == 0 {
		t.Fatal("the pinned chat fell off the list")
	}
}

func TestFlagsOnlyForChats(t *testing.T) {
	openTestDB(t)
	for _, chat := range []string{"", "nonsense", statusChat, testChannel.String()} {
		if setFlag(chat, flagMute, mutedForever, noon) == nil {
			t.Errorf("%q accepted", chat)
		}
	}
	if len(pendingFlags()) != 0 {
		t.Fatal("queued anyway")
	}
}

func TestChangesWaitForTheConnection(t *testing.T) {
	for _, err := range []error{whatsmeow.ErrNotConnected, fmt.Errorf("wrapped: %w", whatsmeow.ErrIQDisconnected), whatsmeow.ErrIQTimedOut} {
		t.Run(err.Error(), func(t *testing.T) {
			openTestDB(t)
			seedChat(t, ann.String(), 1)
			mustSet(t, ann.String(), flagMute, mutedForever, noon)
			mustSet(t, ann.String(), flagPin, 7, noon.Add(time.Second))
			p := &fakePhone{fail: map[string]error{"mute": err}}
			p.flush(t) // offline: the second one is not even tried, so the order stays
			if refused := flushFlags(context.Background(), p.send); len(refused) != 0 {
				t.Fatalf("being offline is not a refusal: %+v", refused)
			}
			p.fail = nil
			p.flush(t, "mute 111@lid true -1", "pin 111@lid true")
		})
	}
}

// A refusal is reported, does not hold up other changes, and is tried again later.
func TestRefusedChange(t *testing.T) {
	openTestDB(t)
	seedChat(t, ann.String(), 1)
	mustSet(t, ann.String(), flagMute, mutedForever, noon)
	mustSet(t, ann.String(), flagPin, 7, noon.Add(time.Second))
	p := &fakePhone{fail: map[string]error{"mute": errors.New("no")}}
	refused := flushFlags(context.Background(), p.send)
	if len(refused) != 1 || refused[0].Flag != flagMute || refused[0].Err == nil || len(p.got) != 1 {
		t.Fatalf("refused %+v, sent %v", refused, p.got)
	}
	if flagsOf(t, ann.String()).Muted != mutedForever {
		t.Fatal("it must stay in effect here")
	}
	p.fail = nil
	p.flush(t, "mute 111@lid true -1")
	// but not for ever
	mustSet(t, ann.String(), flagMute, 0, time.Now().Add(-flagSyncAge-time.Hour))
	p.flush(t)
}

// Changing your mind while the first change is on its way must not lose the second.
func TestChangeDuringSending(t *testing.T) {
	openTestDB(t)
	a := ann.String()
	seedChat(t, a, 1)
	mustSet(t, a, flagMute, mutedForever, noon)
	p := &fakePhone{}
	p.hook = func() {
		p.hook = nil
		mustSet(t, a, flagMute, 0, noon.Add(time.Second))
	}
	p.flush(t, "mute 111@lid true -1")
	// WhatsApp now echoes the first change back to us
	handlePhoneFlag(context.Background(), ann, flagMute, mutedForever, noon)
	if flagsOf(t, a).Muted != 0 {
		t.Fatal("the echo undid the newer change")
	}
	p.flush(t, "mute 111@lid false 0")
}

func TestPhoneChanges(t *testing.T) {
	openTestDB(t)
	a, ctx := ann.String(), context.Background()
	seedChat(t, a, 1)
	mute := func(act *waSyncAction.MuteAction, at time.Time) {
		handleEvent(ctx, &events.Mute{JID: ann, Timestamp: at, Action: act})
	}
	mute(&waSyncAction.MuteAction{Muted: proto.Bool(true), MuteEndTimestamp: proto.Int64(-1)}, noon)
	if f := flagsOf(t, a); f.Muted != mutedForever {
		t.Fatalf("muted = %d", f.Muted)
	}
	end := noon.Add(time.Hour)
	mute(&waSyncAction.MuteAction{Muted: proto.Bool(true), MuteEndTimestamp: proto.Int64(end.UnixMilli())}, noon)
	if f := flagsOf(t, a); f.Muted != end.Unix() {
		t.Fatalf("muted = %d, want %d", f.Muted, end.Unix())
	}
	mute(&waSyncAction.MuteAction{Muted: proto.Bool(false)}, noon)
	handleEvent(ctx, &events.Pin{JID: ann, Timestamp: noon, Action: &waSyncAction.PinAction{Pinned: proto.Bool(true)}})
	if f := flagsOf(t, a); f != (chatFlags{Pinned: noon.Unix()}) {
		t.Fatalf("flags: %+v", f)
	}
	handleEvent(ctx, &events.Archive{JID: ann, Timestamp: noon, Action: &waSyncAction.ArchiveChatAction{Archived: proto.Bool(true)}})
	if f := flagsOf(t, a); f != (chatFlags{Archived: true}) {
		t.Fatalf("flags: %+v", f)
	}
	if n := len(pendingFlags()); n != 0 {
		t.Fatalf("%d changes would be sent back to where they came from", n)
	}
	// channels are muted elsewhere; they must not turn into chats here
	handleEvent(ctx, &events.Mute{JID: testChannel, Timestamp: noon, Action: &waSyncAction.MuteAction{Muted: proto.Bool(true)}})
	if flagsOf(t, testChannel.String()).Muted != 0 {
		t.Fatal("a channel became a chat")
	}
}

// A change on both sides: the later one wins, whichever arrives first.
func TestTheNewerChangeWins(t *testing.T) {
	a, ctx := ann.String(), context.Background()
	t.Run("ours", func(t *testing.T) {
		openTestDB(t)
		seedChat(t, a, 1)
		mustSet(t, a, flagArchive, 1, noon)
		handlePhoneFlag(ctx, ann, flagArchive, 0, noon.Add(-time.Minute))
		if !flagsOf(t, a).Archived || len(pendingFlags()) != 1 {
			t.Fatal("an older change on the phone undid ours")
		}
	})
	t.Run("the phone's", func(t *testing.T) {
		openTestDB(t)
		seedChat(t, a, 1)
		mustSet(t, a, flagArchive, 1, noon)
		handlePhoneFlag(ctx, ann, flagArchive, 0, noon.Add(time.Minute))
		if flagsOf(t, a).Archived || len(pendingFlags()) != 0 {
			t.Fatal("our older change would overwrite the phone's")
		}
	})
}

// What the phone had set before WaChat knew about these settings is taken over once per chat.
func TestPhoneSettingsAreTakenOver(t *testing.T) {
	openTestDB(t)
	ctx := context.Background()
	chat := func(i int) string { return fmt.Sprintf("%d@lid", i) }
	for i := 1; i <= 6; i++ {
		seedChat(t, chat(i), 1)
	}
	_, _ = db.Exec(`UPDATE chats SET archived=1 WHERE jid=?`, chat(5)) // archived in WaChat only, by an older version
	mustSet(t, chat(6), flagMute, 0, noon)                             // just unmuted here, the phone does not know yet
	hour := noon.Add(time.Hour)
	onPhone := map[string]types.LocalChatSettings{
		chat(1): {Found: true, Archived: true},
		chat(2): {Found: true, Pinned: true, MutedUntil: store.MutedForever},
		chat(3): {Found: true, MutedUntil: hour},
		chat(4): {Found: true, MutedUntil: noon.Add(-time.Hour)}, // long over
		chat(5): {Found: true},
		chat(6): {Found: true, MutedUntil: store.MutedForever},
	}
	broken := true
	lookup := func(_ context.Context, j types.JID) (types.LocalChatSettings, error) {
		if broken && j.String() == chat(3) {
			return types.LocalChatSettings{}, errors.New("database is locked")
		}
		return onPhone[j.String()], nil
	}
	if changed := importFlags(ctx, lookup); len(changed) != 2 {
		t.Fatalf("changed: %v", changed)
	}
	broken = false
	importFlags(ctx, lookup) // only the one that failed is asked again
	for i, want := range map[int]chatFlags{1: {Archived: true}, 2: {Pinned: 1, Muted: mutedForever}, 3: {Muted: hour.Unix()}, 4: {}, 5: {Archived: true}, 6: {}} {
		if f := flagsOf(t, chat(i)); f != want {
			t.Errorf("chat %d: %+v, want %+v", i, f, want)
		}
	}
	// later the phone's copy may be stale, so it is not read a second time
	mustSet(t, chat(1), flagArchive, 0, noon)
	if changed := importFlags(ctx, lookup); len(changed) != 0 || flagsOf(t, chat(1)).Archived {
		t.Fatalf("taken over twice: %v", changed)
	}
	if len(pendingFlags()) != 2 { // the two changes made with mustSet, nothing that came from the phone
		t.Fatalf("pending: %+v", pendingFlags())
	}
}

// After linking again, what the phone says now replaces what we remember.
func TestCompleteResyncFollowsThePhone(t *testing.T) {
	openTestDB(t)
	seedChat(t, ann.String(), 1)
	seedChat(t, pal.String(), 1)
	putFlag(ann.String(), flagMute, mutedForever)
	putFlag(ann.String(), flagPin, 500)
	putFlag(pal.String(), flagPin, 600)
	importFlags(context.Background(), func(_ context.Context, j types.JID) (types.LocalChatSettings, error) {
		return types.LocalChatSettings{Found: j == pal, Pinned: j == pal}, nil
	})
	if f := flagsOf(t, ann.String()); f != (chatFlags{}) {
		t.Fatalf("unmuted and unpinned on the phone, but here: %+v", f)
	}
	if f := flagsOf(t, pal.String()); f.Pinned != 600 {
		t.Fatalf("still pinned, but its place changed: %+v", f)
	}
}

// A muted group we have no messages of yet: its first message must already be quiet.
func TestFlagsOfChatsWithoutMessages(t *testing.T) {
	openTestDB(t)
	handlePhoneFlag(context.Background(), pal, flagMute, mutedForever, noon)
	if flagsOf(t, pal.String()).Muted != mutedForever {
		t.Fatal("the app is not told about it")
	}
	handlePhoneFlag(context.Background(), ann, flagMute, 0, noon)
	if len(listChats()) != 1 {
		t.Fatal("unmuting an unknown chat made up an entry")
	}
}

func TestMergedChatsKeepTheirFlags(t *testing.T) {
	openTestDB(t)
	pn, lid := "977@s.whatsapp.net", ann.String()
	seedChat(t, pn, 1)
	seedChat(t, lid, 1)
	mustSet(t, pn, flagPin, 42, noon)
	mustSet(t, pn, flagMute, mutedForever, noon.Add(time.Second))
	mergeChatsWith(func(s string) string { return strings.Replace(s, pn, lid, 1) })
	if f := flagsOf(t, lid); f != (chatFlags{Pinned: 42, Muted: mutedForever}) {
		t.Fatalf("flags: %+v", f)
	}
	(&fakePhone{}).flush(t, "pin 111@lid true", "mute 111@lid true -1")
}
