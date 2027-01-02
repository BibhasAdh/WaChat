package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"go.mau.fi/whatsmeow"
)

// Local cache so the UI can render chats and history from disk before the network is up.

var db *sql.DB

func openDB(path string) error {
	var err error
	db, err = sql.Open("sqlite", "file:"+path+"?_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=busy_timeout(5000)")
	if err != nil {
		return err
	}
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`
CREATE TABLE IF NOT EXISTS chats(
  jid TEXT PRIMARY KEY, name TEXT NOT NULL DEFAULT '', last_text TEXT NOT NULL DEFAULT '',
  last_ts INTEGER NOT NULL DEFAULT 0, unread INTEGER NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS messages(
  id TEXT NOT NULL, chat TEXT NOT NULL, sender TEXT NOT NULL, push_name TEXT NOT NULL DEFAULT '',
  from_me INTEGER NOT NULL, ts INTEGER NOT NULL, kind TEXT NOT NULL, text TEXT NOT NULL DEFAULT '',
  PRIMARY KEY(chat, id));
CREATE INDEX IF NOT EXISTS messages_chat_ts ON messages(chat, ts);
CREATE TABLE IF NOT EXISTS receipts(
  chat TEXT NOT NULL, msg_id TEXT NOT NULL, user TEXT NOT NULL, type TEXT NOT NULL, ts INTEGER NOT NULL,
  PRIMARY KEY(chat, msg_id, user));
CREATE TABLE IF NOT EXISTS avatars(
  jid TEXT PRIMARY KEY, pic_id TEXT NOT NULL DEFAULT '', status TEXT NOT NULL, ts INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS settings(key TEXT PRIMARY KEY, value TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS transcripts(chat TEXT NOT NULL, id TEXT NOT NULL, text TEXT NOT NULL, PRIMARY KEY(chat,id));
CREATE TABLE IF NOT EXISTS uploads(key TEXT PRIMARY KEY, resp TEXT NOT NULL, ts INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS reactions(
  chat TEXT NOT NULL, msg_id TEXT NOT NULL, user TEXT NOT NULL, emoji TEXT NOT NULL, ts INTEGER NOT NULL,
  PRIMARY KEY(chat, msg_id, user));
CREATE TABLE IF NOT EXISTS poll_votes(
  chat TEXT NOT NULL, poll_id TEXT NOT NULL, voter TEXT NOT NULL, options TEXT NOT NULL, ts INTEGER NOT NULL,
  PRIMARY KEY(chat, poll_id, voter));
CREATE TABLE IF NOT EXISTS star_sync(chat TEXT NOT NULL, id TEXT NOT NULL, value INTEGER NOT NULL, ts INTEGER NOT NULL, PRIMARY KEY(chat, id));
CREATE TABLE IF NOT EXISTS scheduled(
  id INTEGER PRIMARY KEY AUTOINCREMENT, chat TEXT NOT NULL, text TEXT NOT NULL, mentions TEXT NOT NULL, url TEXT NOT NULL,
  ts INTEGER NOT NULL, msg_id TEXT NOT NULL, problem TEXT NOT NULL DEFAULT '');
CREATE TABLE IF NOT EXISTS pins(chat TEXT NOT NULL, id TEXT NOT NULL, ts INTEGER NOT NULL, until INTEGER NOT NULL, PRIMARY KEY(chat, id));
CREATE TABLE IF NOT EXISTS motion(chat TEXT NOT NULL, id TEXT NOT NULL, owner TEXT NOT NULL, raw BLOB NOT NULL, PRIMARY KEY(chat, id));
CREATE TABLE IF NOT EXISTS channels(
  jid TEXT PRIMARY KEY, name TEXT NOT NULL, descr TEXT NOT NULL, subs INTEGER NOT NULL, verified INTEGER NOT NULL,
  muted INTEGER NOT NULL, admin INTEGER NOT NULL, invite TEXT NOT NULL, reactions INTEGER NOT NULL,
  synced_to INTEGER NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS flag_sync(
  chat TEXT NOT NULL, flag TEXT NOT NULL, value INTEGER NOT NULL, ts INTEGER NOT NULL, PRIMARY KEY(chat, flag));`)
	if err != nil {
		return err
	}
	_, _ = db.Exec(`DELETE FROM uploads WHERE key NOT LIKE 'v2|%'`) // v1 entries lacked the media key
	// Columns added after v0; ignore "duplicate column" on already-migrated databases.
	for _, col := range []string{"meta TEXT", "raw BLOB", "thumb BLOB", "reply TEXT", "mentions TEXT", "seen INTEGER NOT NULL DEFAULT 1", "edited INTEGER NOT NULL DEFAULT 0",
		"server_id INTEGER NOT NULL DEFAULT 0", "views INTEGER NOT NULL DEFAULT 0", "rx_counts TEXT", // these three: channel posts
		"fwd INTEGER NOT NULL DEFAULT 0", "starred INTEGER NOT NULL DEFAULT 0"} {
		if _, e := db.Exec("ALTER TABLE messages ADD COLUMN " + col); e != nil && !strings.Contains(e.Error(), "duplicate column") {
			return e
		}
	}
	// See chatflags.go. phone_flags: the phone's settings for this chat were taken over.
	for _, col := range []string{"archived", "pinned", "muted_until", "phone_flags", "marked"} {
		if _, e := db.Exec("ALTER TABLE chats ADD COLUMN " + col + " INTEGER NOT NULL DEFAULT 0"); e != nil && !strings.Contains(e.Error(), "duplicate column") {
			return e
		}
	}
	return nil
}

// replyInfo describes the message a reply quotes. Sender is the quoted author's JID.
type replyInfo struct {
	ID     string `json:"id"`
	Sender string `json:"sender"`
	Kind   string `json:"kind"`
	Text   string `json:"text"`
	Story  bool   `json:"story,omitempty"` // it quotes a story, not a message of the chat
}

// mediaMeta is what the UI needs to lay out and label a media message.
type mediaMeta struct {
	Mime string `json:"mime,omitempty"`
	Name string `json:"name,omitempty"`
	W    int    `json:"w,omitempty"`
	H    int    `json:"h,omitempty"`
	Anim bool   `json:"anim,omitempty"`
	Gif  bool   `json:"gif,omitempty"` // a video sent as a looping GIF
	Dur  int    `json:"dur,omitempty"`
	Size uint64 `json:"size,omitempty"`

	Options []string `json:"options,omitempty"` // a poll's choices
	Multi   bool     `json:"multi,omitempty"`   // a poll that allows more than one choice

	Note     bool          `json:"note,omitempty"` // a round video note
	Lat      float64       `json:"lat,omitempty"`  // a place
	Lng      float64       `json:"lng,omitempty"`
	Live     bool          `json:"live,omitempty"`  // a live location (we only know where it started)
	Addr     string        `json:"addr,omitempty"`  // where a place or an event is
	Link     string        `json:"link,omitempty"`  // web page of a place, or call link of an event
	Desc     string        `json:"desc,omitempty"`  // what an event is about, or the words that came with an invite
	Start    int64         `json:"start,omitempty"` // an event's times in unix seconds; End is also when an invite expires
	End      int64         `json:"end,omitempty"`
	Canceled bool          `json:"canceled,omitempty"`
	Cards    []contactCard `json:"cards,omitempty"`   // shared contacts
	Buttons  []msgButton   `json:"buttons,omitempty"` // under a business message
	What     string        `json:"what,omitempty"`    // what a placeholder stands for
	Preview  *linkPreview  `json:"preview,omitempty"` // of the link in a text
	Bg       string        `json:"bg,omitempty"`      // background of a text story, as #rrggbb
}

type msgRow struct {
	ID       string `json:"id"`
	Chat     string `json:"chat"`
	Sender   string `json:"sender"`
	PushName string `json:"push_name"`
	FromMe   bool   `json:"from_me"`
	IsGroup  bool   `json:"is_group"`
	TS       int64  `json:"ts"`
	Kind     string `json:"kind"`
	Text     string `json:"text"`
	Edited   bool   `json:"edited,omitempty"`

	Media        *mediaMeta        `json:"media,omitempty"`
	ThumbURI     string            `json:"thumb,omitempty"`
	Reply        *replyInfo        `json:"reply,omitempty"`
	Mentions     []string          `json:"mentions,omitempty"`      // JIDs tagged with @
	MentionNames map[string]string `json:"mention_names,omitempty"` // user part -> display name, filled when sent to the UI
	Delivered    int               `json:"dlv,omitempty"`           // people the message reached (includes those who read it)
	Read         int               `json:"rd,omitempty"`            // people who read it
	Transcript   string            `json:"tr,omitempty"`            // speech-to-text of a voice message, if one was made
	Reactions    map[string]string `json:"reactions,omitempty"`     // who reacted -> emoji ("me" is us)
	Votes        map[string][]int  `json:"votes,omitempty"`         // a poll: who voted -> chosen option numbers
	ServerID     int               `json:"-"`                       // channel posts: the id WhatsApp counts them by
	Views        int               `json:"views,omitempty"`         // channel posts: how many people saw it
	RxCounts     map[string]int    `json:"rx_counts,omitempty"`     // channel posts: emoji -> how many used it
	Forwarded    int               `json:"fwd,omitempty"`           // how many times it was forwarded on its way here
	Starred      bool              `json:"starred,omitempty"`
	Motion       bool              `json:"motion,omitempty"` // a live photo: an image with a clip (see motion.go)
	thumb        []byte            // inline JPEG preview, sent to the UI as a data URI
	raw          []byte            // marshaled WhatsApp media message, needed to download later
}

// preview is the one-line version of a message for the chat list. label() in app.js says the same.
func preview(m msgRow) string {
	or := func(s, fallback string) string {
		if s != "" {
			return s
		}
		return fallback
	}
	meta := mediaMeta{}
	if m.Media != nil {
		meta = *m.Media
	}
	switch m.Kind {
	case "location":
		if meta.Live {
			return "\U0001F4CD " + or(m.Text, "Live location")
		}
		return "\U0001F4CD " + or(m.Text, "Location")
	case "contact":
		return "\U0001F464 " + or(m.Text, "Contact")
	case "invite":
		return "\u2709\uFE0F Invite to " + or(m.Text, "a group")
	case "event":
		return "\U0001F4C5 " + or(m.Text, "Event")
	case "unsupported":
		return strings.TrimSpace("[" + or(meta.What, "unsupported message") + "] " + m.Text)
	}
	if m.Text != "" {
		return m.Text
	}
	switch m.Kind {
	case "sticker":
		return "[sticker]"
	case "image":
		return "[image]"
	case "video":
		if meta.Note {
			return "[video note]"
		}
		return "[video]"
	case "audio":
		return "[voice message]"
	case "viewonce":
		return "[one-time " + oneTimeWord(m.Media) + "]"
	case "document":
		return "[file]"
	case "poll":
		return "\U0001F4CA Poll"
	}
	return ""
}

// saveMessage stores m and updates its chat. It reports whether the message was new.
// saveMessage stores a message that just arrived (counts as unread, needs a read receipt when viewed).
func saveMessage(m msgRow) (bool, error) { return saveMessageAs(m, true) }

// saveMessageAs with live=false stores history fetched from the phone: never unread, never receipted.
func saveMessageAs(m msgRow, live bool) (bool, error) {
	var meta any
	if m.Media != nil {
		b, _ := json.Marshal(m.Media)
		meta = string(b)
	}
	var reply any
	if m.Reply != nil {
		b, _ := json.Marshal(m.Reply)
		reply = string(b)
	}
	seen := 1 // our own messages need no read receipt; incoming ones get one when the user views them
	if !m.FromMe && live {
		seen = 0
	}
	var mentions any
	if len(m.Mentions) > 0 {
		b, _ := json.Marshal(m.Mentions)
		mentions = string(b)
	}
	res, err := db.Exec(`INSERT OR IGNORE INTO messages(id,chat,sender,push_name,from_me,ts,kind,text,meta,raw,thumb,reply,mentions,seen,server_id,views,rx_counts,fwd,starred) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		m.ID, m.Chat, m.Sender, m.PushName, m.FromMe, m.TS, m.Kind, m.Text, meta, m.raw, m.thumb, reply, mentions, seen, m.ServerID, m.Views, rxJSON(m.RxCounts), m.Forwarded, m.Starred)
	if err != nil {
		return false, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return false, nil
	}
	if m.Chat == statusChat {
		return true, nil // stories are not a conversation: no chat-list entry, no unread count
	}
	unread := 1
	if m.FromMe || !live {
		unread = 0
	}
	_, err = db.Exec(`INSERT INTO chats(jid,last_text,last_ts,unread) VALUES(?,?,?,?)
ON CONFLICT(jid) DO UPDATE SET
  last_text = CASE WHEN excluded.last_ts >= last_ts THEN excluded.last_text ELSE last_text END,
  last_ts = MAX(last_ts, excluded.last_ts), unread = unread + excluded.unread`,
		m.Chat, preview(m), m.TS, unread)
	return true, err
}

// setChatName stores a name; force=false only fills an empty name.
func setChatName(jid, name string, force bool) bool {
	if name == "" {
		return false
	}
	q := `INSERT INTO chats(jid,name) VALUES(?,?) ON CONFLICT(jid) DO UPDATE SET name=excluded.name`
	if !force {
		q += ` WHERE name = ''`
	}
	res, err := db.Exec(q, jid, name)
	if err != nil {
		return false
	}
	n, _ := res.RowsAffected()
	return n > 0
}

func chatName(jid string) string {
	var n string
	_ = db.QueryRow(`SELECT name FROM chats WHERE jid=?`, jid).Scan(&n)
	return n
}

// markRead is you reading a chat. It reports whether the chat had been marked as unread, which the phone should hear of.
func markRead(jid string) (wasMarked bool) {
	_, _ = db.Exec(`UPDATE chats SET unread=0 WHERE jid=?`, jid)
	_ = db.QueryRow(`SELECT marked<>0 FROM chats WHERE jid=?`, jid).Scan(&wasMarked)
	return wasMarked && setFlag(jid, flagUnread, 0, time.Now()) == nil
}

// listChats returns the newest chats and every pinned one. Chats without messages (ts 0) are included if they are muted
// or archived, so the UI knows about that when the first message arrives.
func listChats() []map[string]any {
	rows, err := db.Query(`SELECT jid,name,last_text,last_ts,unread,archived,pinned,muted_until,marked FROM chats
WHERE last_ts>0 OR archived<>0 OR pinned<>0 OR muted_until<>0 ORDER BY pinned>0 DESC, last_ts DESC LIMIT 500`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var jid, name, last string
		var ts, unread, pinned, muted int64
		var archived, marked bool
		if rows.Scan(&jid, &name, &last, &ts, &unread, &archived, &pinned, &muted, &marked) == nil {
			out = append(out, map[string]any{"jid": jid, "name": name, "last": last, "ts": ts, "unread": unread, "archived": archived, "pinned": pinned, "muted": muted, "marked": marked})
		}
	}
	return out
}

// listMessages returns up to limit messages older than before (0 = newest), oldest first.
func listMessages(chat string, limit int, before int64) []msgRow {
	if before == 0 {
		before = 1 << 62
	}
	out := queryMessages(`WHERE chat=? AND ts<? ORDER BY ts DESC, rowid DESC LIMIT ?`, chat, before, limit)
	slices.Reverse(out)
	attachSocial(chat, out)
	attachMotion(context.Background(), chat, out)
	return out
}

// queryMessages loads the messages that tail (WHERE, ORDER BY, LIMIT) selects, without reactions and votes.
func queryMessages(tail string, args ...any) []msgRow {
	rows, err := db.Query(`SELECT id,chat,sender,push_name,from_me,ts,kind,text,meta,thumb,reply,mentions,edited,views,rx_counts,fwd,starred,
  (SELECT COUNT(*) FROM receipts r WHERE r.chat=messages.chat AND r.msg_id=messages.id),
  (SELECT COUNT(*) FROM receipts r WHERE r.chat=messages.chat AND r.msg_id=messages.id AND r.type='read')
FROM messages `+tail, args...)
	if err != nil {
		return []msgRow{}
	}
	defer rows.Close()
	out := []msgRow{}
	for rows.Next() {
		var m msgRow
		var meta, reply, mentions, rx sql.NullString
		var thumb []byte
		if rows.Scan(&m.ID, &m.Chat, &m.Sender, &m.PushName, &m.FromMe, &m.TS, &m.Kind, &m.Text, &meta, &thumb, &reply, &mentions, &m.Edited, &m.Views, &rx, &m.Forwarded, &m.Starred, &m.Delivered, &m.Read) == nil {
			if rx.Valid {
				_ = json.Unmarshal([]byte(rx.String), &m.RxCounts)
			}
			if mentions.Valid {
				_ = json.Unmarshal([]byte(mentions.String), &m.Mentions)
			}
			if reply.Valid {
				m.Reply = &replyInfo{}
				_ = json.Unmarshal([]byte(reply.String), m.Reply)
			}
			m.IsGroup = strings.HasSuffix(m.Chat, "@g.us")
			if meta.Valid {
				m.Media = &mediaMeta{}
				_ = json.Unmarshal([]byte(meta.String), m.Media)
			}
			m.ThumbURI = jpegURI(thumb)
			out = append(out, m)
		}
	}
	return out
}

// getMedia returns what is needed to download a stored media message.
func getMedia(chat, id string) (kind string, meta mediaMeta, raw []byte, err error) {
	var ms sql.NullString
	err = db.QueryRow(`SELECT kind,meta,raw FROM messages WHERE chat=? AND id=?`, chat, id).Scan(&kind, &ms, &raw)
	if ms.Valid {
		_ = json.Unmarshal([]byte(ms.String), &meta)
	}
	return
}

// Uploaded media stays on WhatsApp servers for a while; reuse it instead of uploading the same bytes again.
// whatsmeow.UploadResponse tags its key and hashes `json:"-"`, so it cannot be cached directly.
const uploadTTL = 7 * 24 * 3600

type cachedUpload struct {
	URL           string
	DirectPath    string
	Handle        string
	ObjectID      string
	MediaKey      []byte
	FileEncSHA256 []byte
	FileSHA256    []byte
	FileLength    uint64
}

func getUpload(key string) (whatsmeow.UploadResponse, bool) {
	var resp string
	var ts int64
	var c cachedUpload
	if db.QueryRow(`SELECT resp,ts FROM uploads WHERE key=?`, key).Scan(&resp, &ts) != nil ||
		time.Now().Unix()-ts > uploadTTL || json.Unmarshal([]byte(resp), &c) != nil ||
		len(c.MediaKey) == 0 || len(c.FileEncSHA256) == 0 || len(c.FileSHA256) == 0 {
		return whatsmeow.UploadResponse{}, false
	}
	return whatsmeow.UploadResponse{URL: c.URL, DirectPath: c.DirectPath, Handle: c.Handle, ObjectID: c.ObjectID,
		MediaKey: c.MediaKey, FileEncSHA256: c.FileEncSHA256, FileSHA256: c.FileSHA256, FileLength: c.FileLength}, true
}

func putUpload(key string, up whatsmeow.UploadResponse) {
	b, err := json.Marshal(cachedUpload{up.URL, up.DirectPath, up.Handle, up.ObjectID, up.MediaKey, up.FileEncSHA256, up.FileSHA256, up.FileLength})
	if err == nil {
		_, _ = db.Exec(`INSERT OR REPLACE INTO uploads(key,resp,ts) VALUES(?,?,?)`, key, string(b), time.Now().Unix())
	}
}

// getQuoted loads a stored message so a reply can embed it.
func getQuoted(chat, id string) (kind, text, sender string, fromMe bool, raw []byte, err error) {
	err = db.QueryRow(`SELECT kind,text,sender,from_me,raw FROM messages WHERE chat=? AND id=?`, chat, id).Scan(&kind, &text, &sender, &fromMe, &raw)
	return
}

// saveReceipt records that user got (typ "delivered") or read (typ "read") a message. A read is never downgraded.
func saveReceipt(chat, id, user, typ string, ts int64) {
	_, _ = db.Exec(`INSERT INTO receipts(chat,msg_id,user,type,ts) VALUES(?,?,?,?,?)
ON CONFLICT(chat,msg_id,user) DO UPDATE SET
  type = CASE WHEN excluded.type='read' THEN 'read' ELSE type END,
  ts   = CASE WHEN excluded.type='read' THEN excluded.ts ELSE ts END`, chat, id, user, typ, ts)
}

func receiptCounts(chat, id string) (delivered, read int) {
	_ = db.QueryRow(`SELECT COUNT(*), COALESCE(SUM(type='read'),0) FROM receipts WHERE chat=? AND msg_id=?`, chat, id).Scan(&delivered, &read)
	return
}

func listReceipts(chat, id string) []map[string]any {
	rows, err := db.Query(`SELECT user,type,ts FROM receipts WHERE chat=? AND msg_id=? ORDER BY ts`, chat, id)
	if err != nil {
		return nil
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var user, typ string
		var ts int64
		if rows.Scan(&user, &typ, &ts) == nil {
			out = append(out, map[string]any{"user": user, "type": typ, "ts": ts})
		}
	}
	return out
}

func getAvatar(jid string) (picID, status string, ts int64, found bool) {
	err := db.QueryRow(`SELECT pic_id,status,ts FROM avatars WHERE jid=?`, jid).Scan(&picID, &status, &ts)
	return picID, status, ts, err == nil
}

func putAvatar(jid, picID, status string, ts int64) {
	_, _ = db.Exec(`INSERT OR REPLACE INTO avatars(jid,pic_id,status,ts) VALUES(?,?,?,?)`, jid, picID, status, ts)
}

// staleAvatar forces the next request to recheck with WhatsApp.
func staleAvatar(jid string) {
	_, _ = db.Exec(`UPDATE avatars SET ts=0 WHERE jid=?`, jid)
}

// receiptBatch is a set of incoming messages from one sender that still need a read receipt.
// WhatsApp wants receipts per sender (the participant, in groups).
type receiptBatch struct {
	Sender string
	IDs    []string
	TS     int64 // timestamp of the newest message in the batch
}

func unseenBatches(chat string) []receiptBatch {
	rows, err := db.Query(`SELECT id,sender,ts FROM messages WHERE chat=? AND from_me=0 AND seen=0 ORDER BY ts`, chat)
	if err != nil {
		return nil
	}
	defer rows.Close()
	idx := map[string]int{}
	var out []receiptBatch
	for rows.Next() {
		var id, sender string
		var ts int64
		if rows.Scan(&id, &sender, &ts) != nil {
			continue
		}
		i, ok := idx[sender]
		if !ok {
			i = len(out)
			idx[sender] = i
			out = append(out, receiptBatch{Sender: sender})
		}
		out[i].IDs = append(out[i].IDs, id)
		if ts > out[i].TS {
			out[i].TS = ts
		}
	}
	return out
}

// markSeen records that receipts were handled (sent, or deliberately not sent) for these messages.
func markSeen(chat string, ids []string) {
	tx, err := db.Begin()
	if err != nil {
		return
	}
	for _, id := range ids {
		_, _ = tx.Exec(`UPDATE messages SET seen=1 WHERE chat=? AND id=?`, chat, id)
	}
	_ = tx.Commit()
}

func getSetting(key, def string) string {
	var v string
	if db.QueryRow(`SELECT value FROM settings WHERE key=?`, key).Scan(&v) != nil {
		return def
	}
	return v
}

func setSetting(key, value string) {
	_, _ = db.Exec(`INSERT OR REPLACE INTO settings(key,value) VALUES(?,?)`, key, value)
}

func getTranscript(chat, id string) (string, bool) {
	var t string
	if err := db.QueryRow(`SELECT text FROM transcripts WHERE chat=? AND id=?`, chat, id).Scan(&t); err != nil {
		return "", false
	}
	return t, true
}

func putTranscript(chat, id, text string) {
	_, _ = db.Exec(`INSERT OR REPLACE INTO transcripts(chat,id,text) VALUES(?,?,?)`, chat, id, text)
}

// oneTimeWord names what a one-time message holds, from the mime type we kept.
func oneTimeWord(m *mediaMeta) string {
	if m != nil {
		switch {
		case strings.HasPrefix(m.Mime, "video/"):
			return "video"
		case strings.HasPrefix(m.Mime, "audio/"):
			return "voice message"
		}
	}
	if m == nil || m.Mime == "" {
		return "photo or video" // the phone only told us that something one-time arrived
	}
	return "photo"
}

// deleteChatLocal removes a chat and its cached messages from this app only. Nothing is sent to WhatsApp, so the
// phone keeps the conversation. The chat comes back by itself when a new message arrives.
func deleteChatLocal(jid string) {
	for _, q := range []string{
		`DELETE FROM messages WHERE chat=?`,
		`DELETE FROM receipts WHERE chat=?`,
		`DELETE FROM transcripts WHERE chat=?`,
		`DELETE FROM motion WHERE chat=?`,
		`DELETE FROM star_sync WHERE chat=?`,
		`DELETE FROM pins WHERE chat=?`,
		`DELETE FROM scheduled WHERE chat=?`,
	} {
		_, _ = db.Exec(q, jid)
	}
	_, _ = db.Exec(`UPDATE chats SET last_text='', last_ts=0, unread=0, archived=0, marked=0 WHERE jid=?`, jid)
}
