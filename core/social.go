package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

// ---- reactions ----

func setReaction(chat, id, user, emoji string, ts int64) {
	if emoji == "" {
		_, _ = db.Exec(`DELETE FROM reactions WHERE chat=? AND msg_id=? AND user=?`, chat, id, user)
		return
	}
	_, _ = db.Exec(`INSERT INTO reactions(chat,msg_id,user,emoji,ts) VALUES(?,?,?,?,?)
ON CONFLICT(chat,msg_id,user) DO UPDATE SET emoji=excluded.emoji, ts=excluded.ts WHERE excluded.ts >= ts`, chat, id, user, emoji, ts)
}

// voterOf names who an event came from: "me" for ourselves (this or another of our devices).
func voterOf(v *events.Message) string {
	if v.Info.IsFromMe {
		return "me"
	}
	return v.Info.Sender.ToNonAD().String()
}

// handleReaction stores somebody's reaction to a message and tells the UI. An empty emoji takes it back.
func handleReaction(ctx context.Context, v *events.Message) bool {
	rm := v.Message.GetReactionMessage()
	if rm == nil || rm.GetKey().GetID() == "" {
		return false
	}
	chat, id, user, emoji := canonJID(ctx, v.Info.Chat).String(), rm.GetKey().GetID(), voterOf(v), rm.GetText()
	setReaction(chat, id, user, emoji, v.Info.Timestamp.UnixMilli())
	emit(map[string]any{"type": "reaction", "chat": chat, "id": id, "user": user, "emoji": emoji})
	return true
}

func sendReaction(ctx context.Context, chat types.JID, id, emoji string) error {
	if id == "" {
		return errors.New("no message")
	}
	if len([]rune(emoji)) > 12 { // a couple with two skin tones is 10
		return errors.New("that is not an emoji")
	}
	if chat.Server == types.NewsletterServer {
		return reactToPost(ctx, chat, id, emoji)
	}
	_, _, sender, fromMe, _, err := getQuoted(chat.String(), id)
	if err != nil {
		return errors.New("that message is not stored here")
	}
	var sj types.JID
	if !fromMe {
		if sj, err = types.ParseJID(sender); err != nil {
			return err
		}
	}
	if _, err := sendMsg(ctx, chat, wa.BuildReaction(chat, sj, id, emoji)); err != nil {
		return err
	}
	setReaction(chat.String(), id, "me", emoji, time.Now().UnixMilli())
	emit(map[string]any{"type": "reaction", "chat": chat.String(), "id": id, "user": "me", "emoji": emoji})
	return nil
}

// ---- polls ----

func pollOf(m *waE2E.Message) *waE2E.PollCreationMessage {
	switch {
	case m.GetPollCreationMessage() != nil:
		return m.GetPollCreationMessage()
	case m.GetPollCreationMessageV2() != nil:
		return m.GetPollCreationMessageV2()
	case m.GetPollCreationMessageV3() != nil:
		return m.GetPollCreationMessageV3()
	case m.GetPollCreationMessageV5() != nil: // (V4 is an envelope around one of the others)
		return m.GetPollCreationMessageV5()
	case m.GetPollCreationMessageV6() != nil:
		return m.GetPollCreationMessageV6()
	}
	return nil
}

func setVotes(chat, id, voter string, opts []int, ts int64) {
	if opts == nil {
		opts = []int{}
	}
	b, _ := json.Marshal(opts)
	_, _ = db.Exec(`INSERT INTO poll_votes(chat,poll_id,voter,options,ts) VALUES(?,?,?,?,?)
ON CONFLICT(chat,poll_id,voter) DO UPDATE SET options=excluded.options, ts=excluded.ts WHERE excluded.ts >= ts`, chat, id, voter, string(b), ts)
}

func pollOptions(chat, id string) []string {
	var meta string
	if db.QueryRow(`SELECT COALESCE(meta,'') FROM messages WHERE chat=? AND id=? AND kind='poll'`, chat, id).Scan(&meta) != nil {
		return nil
	}
	var mm mediaMeta
	_ = json.Unmarshal([]byte(meta), &mm)
	return mm.Options
}

// optionNumbers turns the hashes people vote with back into positions in the poll.
func optionNumbers(opts []string, hashes [][]byte) []int {
	out := []int{}
	for i, h := range whatsmeow.HashPollOptions(opts) {
		for _, want := range hashes {
			if bytes.Equal(h, want) {
				out = append(out, i)
				break
			}
		}
	}
	return out
}

// handlePollVote decrypts somebody's vote on a poll and tells the UI.
func handlePollVote(ctx context.Context, v *events.Message) bool {
	pu := v.Message.GetPollUpdateMessage()
	if pu == nil {
		return false
	}
	id := pu.GetPollCreationMessageKey().GetID()
	chat := canonJID(ctx, v.Info.Chat).String()
	opts := pollOptions(chat, id)
	if id == "" || len(opts) == 0 {
		return true // a poll we do not have
	}
	vote, err := wa.DecryptPollVote(ctx, v)
	if err != nil {
		return true
	}
	idx, voter := optionNumbers(opts, vote.GetSelectedOptions()), voterOf(v)
	setVotes(chat, id, voter, idx, v.Info.Timestamp.UnixMilli())
	emit(map[string]any{"type": "poll_votes", "chat": chat, "id": id, "voter": voter, "options": idx})
	return true
}

func sendPoll(ctx context.Context, to types.JID, question string, options []string, multi bool) (msgRow, error) {
	question = strings.TrimSpace(question)
	var opts []string
	seen := map[string]bool{}
	for _, o := range options {
		if o = strings.TrimSpace(o); o != "" && !seen[o] {
			seen[o] = true
			opts = append(opts, o)
		}
	}
	switch {
	case question == "" || len([]rune(question)) > 255:
		return msgRow{}, errors.New("a poll needs a question of up to 255 characters")
	case len(opts) < 2 || len(opts) > 12:
		return msgRow{}, errors.New("a poll needs 2 to 12 different options")
	}
	for _, o := range opts {
		if len([]rune(o)) > 100 {
			return msgRow{}, errors.New("an option can be at most 100 characters")
		}
	}
	selectable := 1
	if multi {
		selectable = 0 // any number
	}
	resp, err := sendMsg(ctx, to, wa.BuildPollCreation(question, opts, selectable))
	if err != nil {
		return msgRow{}, err
	}
	self := ""
	if wa.Store.ID != nil {
		self = wa.Store.ID.String()
	}
	m := msgRow{ID: resp.ID, Chat: to.String(), Sender: self, FromMe: true, IsGroup: to.Server == types.GroupServer,
		TS: resp.Timestamp.Unix(), Kind: "poll", Text: question, Media: &mediaMeta{Options: opts, Multi: multi}}
	_, err = saveMessage(m)
	return m, err
}

// sendVote sets our choice on a poll (an empty list takes the vote back). It returns the chosen option numbers.
func sendVote(ctx context.Context, chat types.JID, id string, names []string) ([]int, error) {
	kind, _, sender, fromMe, _, err := getQuoted(chat.String(), id)
	if err != nil || kind != "poll" {
		return nil, errors.New("that poll is not stored here")
	}
	opts := pollOptions(chat.String(), id)
	idx := []int{}
	for _, n := range names {
		found := false
		for i, o := range opts {
			if o == n {
				idx, found = append(idx, i), true
				break
			}
		}
		if !found {
			return nil, errors.New("that is not an option of the poll")
		}
	}
	from := sender
	if fromMe {
		from = ownParticipant(ctx, chat)
	}
	sj, err := types.ParseJID(from)
	if err != nil {
		return nil, err
	}
	info := &types.MessageInfo{ID: id, MessageSource: types.MessageSource{Chat: chat, Sender: sj.ToNonAD(), IsFromMe: fromMe, IsGroup: chat.Server == types.GroupServer}}
	msg, err := wa.BuildPollVote(ctx, info, names)
	if err != nil {
		return nil, err
	}
	if _, err := sendMsg(ctx, chat, msg); err != nil {
		return nil, err
	}
	setVotes(chat.String(), id, "me", idx, time.Now().UnixMilli())
	emit(map[string]any{"type": "poll_votes", "chat": chat.String(), "id": id, "voter": "me", "options": idx})
	return idx, nil
}

// attachSocial adds reactions and poll votes to messages loaded from one chat.
func attachSocial(chat string, ms []msgRow) {
	if len(ms) == 0 {
		return
	}
	at := make(map[string]int, len(ms))
	args := []any{chat}
	marks := make([]string, 0, len(ms))
	for i, m := range ms {
		at[m.ID] = i
		args = append(args, m.ID)
		marks = append(marks, "?")
	}
	in := strings.Join(marks, ",")
	if rows, err := db.Query(`SELECT msg_id,user,emoji FROM reactions WHERE chat=? AND msg_id IN (`+in+`)`, args...); err == nil {
		for rows.Next() {
			var id, user, emoji string
			if rows.Scan(&id, &user, &emoji) == nil {
				m := &ms[at[id]]
				if m.Reactions == nil {
					m.Reactions = map[string]string{}
				}
				m.Reactions[user] = emoji
			}
		}
		rows.Close()
	}
	if rows, err := db.Query(`SELECT poll_id,voter,options FROM poll_votes WHERE chat=? AND poll_id IN (`+in+`)`, args...); err == nil {
		for rows.Next() {
			var id, voter, raw string
			if rows.Scan(&id, &voter, &raw) == nil {
				var idx []int
				if json.Unmarshal([]byte(raw), &idx) == nil && len(idx) > 0 {
					m := &ms[at[id]]
					if m.Votes == nil {
						m.Votes = map[string][]int{}
					}
					m.Votes[voter] = idx
				}
			}
		}
		rows.Close()
	}
}

// ---- search inside one chat ----

type searchHit struct {
	ID string `json:"id"`
	TS int64  `json:"ts"`
}

// containing is the LIKE pattern (ESCAPE '\') for texts that contain q.
func containing(q string) string {
	return "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(q) + "%"
}

// searchMessages finds messages of a chat whose text (or voice-note transcript) contains q, newest first.
func searchMessages(chat, q string, limit int) []searchHit {
	q = strings.TrimSpace(q)
	out := []searchHit{}
	if chat == "" || q == "" {
		return out
	}
	like := containing(q)
	rows, err := db.Query(`SELECT id,ts FROM messages WHERE chat=? AND (text LIKE ? ESCAPE '\' OR
  EXISTS(SELECT 1 FROM transcripts t WHERE t.chat=messages.chat AND t.id=messages.id AND t.text LIKE ? ESCAPE '\'))
ORDER BY ts DESC, rowid DESC LIMIT ?`, chat, like, like, limit)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var h searchHit
		if rows.Scan(&h.ID, &h.TS) == nil {
			out = append(out, h)
		}
	}
	return out
}

// ---- search in all chats ----

type globalHit struct {
	ID       string `json:"id"`
	Chat     string `json:"chat"`
	TS       int64  `json:"ts"`
	Sender   string `json:"sender"`
	PushName string `json:"push_name"`
	FromMe   bool   `json:"from_me"`
	Kind     string `json:"kind"`
	Text     string `json:"text"` // the part of the message around the match
}

// searchEverywhere finds messages (or their transcripts) that contain q in all chats, or in all channels, newest first.
func searchEverywhere(ctx context.Context, q string, channels bool, limit int) []globalHit {
	q = strings.TrimSpace(q)
	out := []globalHit{}
	if q == "" {
		return out
	}
	rows, err := db.Query(`SELECT m.id,m.chat,m.ts,m.sender,m.push_name,m.from_me,m.kind,
  CASE WHEN m.text LIKE ?1 ESCAPE '\' THEN m.text ELSE COALESCE(t.text,'') END, COALESCE(m.mentions,'')
FROM messages m LEFT JOIN transcripts t ON t.chat=m.chat AND t.id=m.id
WHERE m.chat<>?2 AND (m.chat LIKE '%@newsletter')=?3 AND (m.text LIKE ?1 ESCAPE '\' OR t.text LIKE ?1 ESCAPE '\')
ORDER BY m.ts DESC, m.rowid DESC LIMIT ?4`, containing(q), statusChat, channels, limit)
	if err != nil {
		return out
	}
	tagged := map[int]msgRow{}
	for rows.Next() {
		var h globalHit
		var mentions string
		if rows.Scan(&h.ID, &h.Chat, &h.TS, &h.Sender, &h.PushName, &h.FromMe, &h.Kind, &h.Text, &mentions) == nil {
			if mentions != "" {
				m := msgRow{Text: h.Text}
				_ = json.Unmarshal([]byte(mentions), &m.Mentions)
				tagged[len(out)] = m
			}
			out = append(out, h)
		}
	}
	rows.Close()
	for i, m := range tagged {
		fillMentionNames(ctx, &m)
		out[i].Text = textWithNames(m)
	}
	for i := range out {
		out[i].Text = snippet(out[i].Text, q)
	}
	return out
}

// textWithNames is a message's text with the numbers of tagged people replaced by their names.
func textWithNames(m msgRow) string {
	text := m.Text
	for user, name := range m.MentionNames {
		text = strings.ReplaceAll(text, "@"+user, "@"+name)
	}
	return text
}

// snippet returns the part of text around the first match of q, on one line.
func snippet(text, q string) string {
	const before, length = 30, 160
	oneLine := func(s string) []rune { return []rune(strings.Join(strings.Fields(s), " ")) }
	lower := func(rs []rune) string { // rune by rune, so that positions stay the same
		low := make([]rune, len(rs))
		for i, r := range rs {
			low[i] = unicode.ToLower(r)
		}
		return string(low)
	}
	rs := oneLine(text)
	start := 0
	if head, _, found := strings.Cut(lower(rs), lower(oneLine(q))); found {
		start = max(0, utf8.RuneCountInString(head)-before)
	}
	end := min(len(rs), start+length)
	out := string(rs[start:end])
	if start > 0 {
		out = "\u2026" + out
	}
	if end < len(rs) {
		out += "\u2026"
	}
	return out
}
