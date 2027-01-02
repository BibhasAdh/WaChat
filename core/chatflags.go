package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/appstate"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waSyncAction"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

// Mute, pin and archive. WhatsApp keeps these settings per chat and copies them between your devices, so a change made
// here also happens on the phone and the other way round. A change takes effect here at once and waits in flag_sync
// until WhatsApp has taken it, if need be until the next connection. If a chat was changed on both sides meanwhile,
// the later change wins.

const (
	flagMute    = "mute"    // value: unix time until which the chat is silent, or mutedForever
	flagPin     = "pin"     // value: unix time at which it was pinned
	flagArchive = "archive" // value: 1
	flagUnread  = "unread"  // marked as unread, as a reminder; value: 1

	mutedForever = -1
	maxPinned    = 3                  // the phone has room for no more
	flagSyncAge  = 7 * 24 * time.Hour // a change WhatsApp has not taken for this long is given up
)

var flagColumn = map[string]string{flagMute: "muted_until", flagPin: "pinned", flagArchive: "archived", flagUnread: "marked"}

type chatFlags struct {
	Archived bool
	Pinned   int64
	Muted    int64
	Marked   bool
}

// flagChange is a change WhatsApp does not know about yet.
type flagChange struct {
	Chat, Flag string
	Value      int64
	TS         int64 // when you made it, in unix milliseconds
}

type refusedFlag struct {
	flagChange
	Err error
}

// ---- here ----

// putFlag stores a value and reports whether it was a different one before.
func putFlag(chat, flag string, value int64) bool {
	col := flagColumn[flag]
	q := `UPDATE chats SET ` + col + `=?2 WHERE jid=?1 AND ` + col + `<>?2`
	if value != 0 { // may be a chat we have no messages of yet
		q = `INSERT INTO chats(jid,` + col + `) VALUES(?1,?2) ON CONFLICT(jid) DO UPDATE SET ` + col + `=excluded.` + col + ` WHERE ` + col + `<>excluded.` + col
	}
	res, err := db.Exec(q, chat, value)
	if err != nil {
		return false
	}
	n, _ := res.RowsAffected()
	if flag == flagArchive && value != 0 { // an archived chat is never pinned
		_, _ = db.Exec(`UPDATE chats SET pinned=0 WHERE jid=?`, chat)
	}
	return n > 0
}

func emitFlags(chat string) {
	var f chatFlags
	_ = db.QueryRow(`SELECT archived,pinned,muted_until,marked FROM chats WHERE jid=?`, chat).Scan(&f.Archived, &f.Pinned, &f.Muted, &f.Marked)
	emit(map[string]any{"type": "chat_flags", "jid": chat, "archived": f.Archived, "pinned": f.Pinned, "muted": f.Muted, "marked": f.Marked})
}

// setFlag makes a change you asked for: it applies here right away and is queued for WhatsApp. A value of 0 clears it.
func setFlag(chat, flag string, value int64, at time.Time) error {
	jid, err := types.ParseJID(chat)
	if err != nil || jid.User == "" || jid.Server == types.BroadcastServer || jid.Server == types.NewsletterServer {
		return errors.New("that is not a chat")
	}
	if flag == flagPin && value != 0 {
		var archived bool
		var others int
		_ = db.QueryRow(`SELECT COALESCE((SELECT archived FROM chats WHERE jid=?1),0),
  (SELECT COUNT(*) FROM chats WHERE pinned>0 AND archived=0 AND last_ts>0 AND jid<>?1)`, chat).Scan(&archived, &others)
		if archived {
			return errors.New("an archived chat cannot be pinned")
		}
		if others >= maxPinned {
			return fmt.Errorf("you can pin up to %d chats", maxPinned)
		}
	}
	putFlag(chat, flag, value)
	_, err = db.Exec(`INSERT OR REPLACE INTO flag_sync(chat,flag,value,ts) VALUES(?,?,?,?)`, chat, flag, value, at.UnixMilli())
	if flag == flagArchive && value != 0 {
		_, _ = db.Exec(`DELETE FROM flag_sync WHERE chat=? AND flag=?`, chat, flagPin) // archiving unpins on the phone as well
	}
	return err
}

// flagCommand handles mute, pin and archive from the UI.
func flagCommand(ctx context.Context, c command) error {
	now := time.Now()
	flag, value := flagArchive, int64(0)
	switch c.Cmd {
	case "archive_chat":
		if c.Value {
			value = 1
		}
	case "pin_chat":
		flag = flagPin
		if c.Value {
			value = now.Unix()
		}
	case "mark_unread":
		flag, value = flagUnread, 1
	case "mute_chat": // Seconds: how long, 0 to unmute, negative for always
		flag = flagMute
		if c.Seconds < 0 {
			value = mutedForever
		} else if c.Seconds > 0 {
			value = now.Unix() + int64(c.Seconds)
		}
	}
	if err := setFlag(c.Chat, flag, value, now); err != nil {
		return err
	}
	emitFlags(c.Chat)
	go pushFlags(ctx, true)
	return nil
}

// ---- to the phone ----

func pendingFlags() []flagChange {
	rows, err := db.Query(`SELECT chat,flag,value,ts FROM flag_sync ORDER BY ts, rowid`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []flagChange
	for rows.Next() {
		var ch flagChange
		if rows.Scan(&ch.Chat, &ch.Flag, &ch.Value, &ch.TS) == nil {
			out = append(out, ch)
		}
	}
	return out
}

// flagPatch is the change in WhatsApp's own terms.
func flagPatch(target types.JID, ch flagChange) appstate.PatchInfo {
	var p appstate.PatchInfo
	switch ch.Flag {
	case flagMute:
		var end *int64 // nil: always
		if ch.Value > 0 {
			end = proto.Int64(ch.Value * 1000)
		}
		p = appstate.BuildMuteAbs(target, ch.Value != 0, end)
	case flagPin:
		p = appstate.BuildPin(target, ch.Value != 0)
	case flagArchive:
		ts, key := lastMessageKey(target, ch.Chat)
		p = appstate.BuildArchive(target, ch.Value != 0, ts, key)
	case flagUnread:
		ts, key := lastMessageKey(target, ch.Chat)
		p = appstate.BuildMarkChatAsRead(target, ch.Value == 0, ts, key)
	}
	p.Timestamp = time.UnixMilli(ch.TS)
	return p
}

// lastMessageKey names a chat's newest message: archiving covers the messages up to that one.
func lastMessageKey(target types.JID, chat string) (time.Time, *waCommon.MessageKey) {
	var id, sender string
	var fromMe bool
	var ts int64
	if db.QueryRow(`SELECT id,sender,from_me,ts FROM messages WHERE chat=? ORDER BY ts DESC, rowid DESC LIMIT 1`, chat).Scan(&id, &sender, &fromMe, &ts) != nil {
		return time.Time{}, nil
	}
	key := &waCommon.MessageKey{RemoteJID: proto.String(target.String()), FromMe: proto.Bool(fromMe), ID: proto.String(id)}
	if j, err := types.ParseJID(sender); err == nil && !fromMe && target.Server == types.GroupServer {
		key.Participant = proto.String(j.ToNonAD().String())
	}
	return time.Unix(ts, 0), key
}

// offline says whether err only means that there was no connection (any more).
func offline(err error) bool {
	return transient(err) || errors.Is(err, whatsmeow.ErrIQDisconnected) || errors.Is(err, whatsmeow.ErrIQTimedOut)
}

var flagMu sync.Mutex // one at a time: every change builds on the one before it

// flushFlags sends the waiting changes in the order they were made. It returns the ones WhatsApp refused; those, and
// whatever is left when the connection drops, stay in the queue for the next time.
func flushFlags(ctx context.Context, send func(context.Context, appstate.PatchInfo) error) (refused []refusedFlag) {
	flagMu.Lock()
	defer flagMu.Unlock()
	_, _ = db.Exec(`DELETE FROM flag_sync WHERE ts<?`, time.Now().Add(-flagSyncAge).UnixMilli())
	for _, ch := range pendingFlags() {
		jid, err := types.ParseJID(ch.Chat)
		if err == nil {
			err = send(ctx, flagPatch(canonJID(ctx, jid), ch))
		}
		if offline(err) {
			return refused
		}
		if err != nil {
			refused = append(refused, refusedFlag{ch, err})
			continue
		}
		// (not if it was changed again while this was under way)
		_, _ = db.Exec(`DELETE FROM flag_sync WHERE chat=? AND flag=? AND ts=?`, ch.Chat, ch.Flag, ch.TS)
	}
	return refused
}

// pushFlags sends the waiting changes to WhatsApp. tell: let the UI know about refusals, as you are waiting for it.
func pushFlags(ctx context.Context, tell bool) {
	if wa == nil || wa.Store == nil || wa.Store.ID == nil {
		return
	}
	for _, r := range flushFlags(ctx, wa.SendAppState) {
		fmt.Fprintf(os.Stderr, "sync %s of %s: %v\n", r.Flag, r.Chat, r.Err)
		if tell {
			emit(map[string]any{"type": "sync_failed", "jid": r.Chat, "flag": r.Flag, "error": r.Err.Error()})
		}
	}
}

// ---- from the phone ----

// handlePhoneFlag applies a change made on the phone. Our own changes come back this way too, once WhatsApp took them.
func handlePhoneFlag(ctx context.Context, jid types.JID, flag string, value int64, at time.Time) {
	if jid.User == "" || jid.Server == types.NewsletterServer || jid.Server == types.BroadcastServer {
		return
	}
	chat := canonJID(ctx, jid).String()
	var ours int64
	if db.QueryRow(`SELECT ts FROM flag_sync WHERE chat=? AND flag=?`, chat, flag).Scan(&ours) == nil {
		if ours > at.UnixMilli() {
			return // we changed it after that, and the phone is about to hear of it
		}
		_, _ = db.Exec(`DELETE FROM flag_sync WHERE chat=? AND flag=?`, chat, flag)
	}
	if putFlag(chat, flag, value) {
		emitFlags(chat)
	}
}

func muteValue(a *waSyncAction.MuteAction) int64 {
	if !a.GetMuted() {
		return 0
	}
	if end := a.GetMuteEndTimestamp(); end > 0 {
		return unixSeconds(end)
	}
	return mutedForever
}

func onOff(on bool, value int64) int64 {
	if on {
		return value
	}
	return 0
}

// importFlags takes over what the phone has set for chats we have not asked about yet, and returns the ones that
// changed. It never takes a chat out of the archive: older versions of WaChat had one of their own, without the phone.
func importFlags(ctx context.Context, lookup func(context.Context, types.JID) (types.LocalChatSettings, error)) (changed []string) {
	var chats []string
	if rows, err := db.Query(`SELECT jid FROM chats WHERE phone_flags=0`); err == nil {
		for rows.Next() {
			var s string
			if rows.Scan(&s) == nil {
				chats = append(chats, s)
			}
		}
		rows.Close()
	}
	for _, chat := range chats {
		if jid, err := types.ParseJID(chat); err == nil && jid.Server != types.NewsletterServer {
			st, err := lookup(ctx, jid)
			if twin := twinJID(ctx, jid); err == nil && !st.Found && !twin.IsEmpty() {
				st, err = lookup(ctx, twin)
			}
			if err != nil {
				continue // ask again next time
			}
			var muted, pinned int64
			if st.MutedUntil.Equal(store.MutedForever) {
				muted = mutedForever
			} else if st.MutedUntil.After(time.Now()) {
				muted = st.MutedUntil.Unix()
			}
			if st.Pinned { // since when is not recorded, unless we know already
				_ = db.QueryRow(`SELECT MAX(pinned,1) FROM chats WHERE jid=?`, chat).Scan(&pinned)
			}
			news := []flagChange{{Flag: flagPin, Value: pinned}, {Flag: flagMute, Value: muted}}
			if st.Archived {
				news = append(news, flagChange{Flag: flagArchive, Value: 1})
			}
			was := len(changed)
			for _, ch := range news {
				var waiting int // our own change, which the phone has not heard of yet
				_ = db.QueryRow(`SELECT COUNT(*) FROM flag_sync WHERE chat=? AND flag=?`, chat, ch.Flag).Scan(&waiting)
				if waiting == 0 && putFlag(chat, ch.Flag, ch.Value) && len(changed) == was {
					changed = append(changed, chat)
				}
			}
		}
		_, _ = db.Exec(`UPDATE chats SET phone_flags=1 WHERE jid=?`, chat)
	}
	return changed
}

// twinJID is the other address of the same person (phone number or @lid), if we know it.
func twinJID(ctx context.Context, j types.JID) (twin types.JID) {
	if wa == nil || wa.Store == nil || wa.Store.LIDs == nil {
		return twin
	}
	switch j.Server {
	case types.DefaultUserServer:
		twin, _ = wa.Store.LIDs.GetLIDForPN(ctx, j)
	case types.HiddenUserServer:
		twin, _ = wa.Store.LIDs.GetPNForLID(ctx, j)
	}
	return twin
}

// takePhoneFlags runs importFlags on what the library has stored, and tells the UI. It costs next to nothing when
// there are no new chats, so it runs before every incoming message: a muted chat is quiet from its first one.
func takePhoneFlags(ctx context.Context) {
	if wa == nil || wa.Store == nil || wa.Store.ID == nil || wa.Store.ChatSettings == nil {
		return
	}
	for _, chat := range importFlags(ctx, wa.Store.ChatSettings.GetChatSettings) {
		emitFlags(chat)
	}
}

// retakePhoneFlags does that for every chat again, after WhatsApp sent the complete settings anew.
func retakePhoneFlags(ctx context.Context) {
	_, _ = db.Exec(`UPDATE chats SET phone_flags=0`)
	takePhoneFlags(ctx)
}
