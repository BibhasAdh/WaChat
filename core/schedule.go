package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"go.mau.fi/whatsmeow/types"
)

// Scheduled messages. They wait here, not at WhatsApp, so they only go out while WaChat runs. One that is long overdue
// (the computer was off or asleep) is not sent on its own any more: you are asked what to do with it.

const (
	scheduleGrace = 15 * time.Minute
	scheduleMax   = 366 * 24 * time.Hour
	scheduleTick  = 5 * time.Second

	missedNote = "missed"
)

type scheduled struct {
	ID       int64    `json:"id"`
	Chat     string   `json:"chat"`
	Text     string   `json:"text"`
	Mentions []string `json:"mentions,omitempty"`
	URL      string   `json:"url,omitempty"` // the link to show a preview of
	At       int64    `json:"at"`
	Problem  string   `json:"problem,omitempty"` // why it was not sent: "missed" or an error
	msgID    string   // fixed from the start, so that WhatsApp never delivers it twice
}

func scheduleChanged() { emit(map[string]any{"type": "scheduled"}) }

func scheduleMessage(s scheduled, now time.Time) error {
	jid, err := types.ParseJID(s.Chat)
	at := time.Unix(s.At, 0)
	switch {
	case err != nil || jid.User == "" || jid.Server == types.BroadcastServer || jid.Server == types.NewsletterServer:
		return errors.New("messages to this chat cannot be scheduled")
	case strings.TrimSpace(s.Text) == "":
		return errors.New("write the message first")
	case !at.After(now):
		return errors.New("pick a time in the future")
	case at.After(now.Add(scheduleMax)):
		return errors.New("pick a time within the next year")
	}
	tagged, _ := json.Marshal(s.Mentions)
	_, err = db.Exec(`INSERT INTO scheduled(chat,text,mentions,url,ts,msg_id) VALUES(?,?,?,?,?,?)`, s.Chat, s.Text, string(tagged), s.URL, s.At, s.msgID)
	return err
}

func queryScheduled(tail string, args ...any) []scheduled {
	out := []scheduled{}
	rows, err := db.Query(`SELECT id,chat,text,mentions,url,ts,problem,msg_id FROM scheduled `+tail, args...)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var s scheduled
		var tagged string
		if rows.Scan(&s.ID, &s.Chat, &s.Text, &tagged, &s.URL, &s.At, &s.Problem, &s.msgID) == nil {
			_ = json.Unmarshal([]byte(tagged), &s.Mentions)
			out = append(out, s)
		}
	}
	return out
}

func listScheduled() []scheduled { return queryScheduled(`ORDER BY ts,id`) }

func cancelScheduled(id int64) error {
	res, err := db.Exec(`DELETE FROM scheduled WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errors.New("that message was sent or removed already")
	}
	return nil
}

// sendScheduledNow makes a waiting message due.
func sendScheduledNow(id int64, now time.Time) error {
	res, err := db.Exec(`UPDATE scheduled SET ts=?, problem='' WHERE id=?`, now.Unix(), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errors.New("that message was sent or removed already")
	}
	return nil
}

// runDue sends what is due, and marks what has been due for too long.
func runDue(now time.Time, send func(scheduled) error) {
	changed := false
	if res, err := db.Exec(`UPDATE scheduled SET problem=? WHERE problem='' AND ts<?`, missedNote, now.Add(-scheduleGrace).Unix()); err == nil {
		n, _ := res.RowsAffected()
		changed = n > 0
	}
	for _, s := range queryScheduled(`WHERE problem='' AND ts<=? ORDER BY ts,id`, now.Unix()) {
		var still int // not if it was removed while the ones before it were sent
		if _ = db.QueryRow(`SELECT COUNT(*) FROM scheduled WHERE id=?`, s.ID).Scan(&still); still == 0 {
			continue
		}
		err := send(s)
		if err != nil && offline(err) {
			break // it stays due, until the connection is back or it is too late
		}
		if err != nil {
			_, _ = db.Exec(`UPDATE scheduled SET problem=? WHERE id=?`, err.Error(), s.ID)
		} else {
			_, _ = db.Exec(`DELETE FROM scheduled WHERE id=?`, s.ID)
		}
		changed = true
	}
	if changed {
		scheduleChanged()
	}
}

// scheduler runs for as long as the program does.
func scheduler(ctx context.Context) {
	for range time.Tick(scheduleTick) {
		if wa == nil || !wa.IsLoggedIn() {
			continue
		}
		runDue(time.Now(), func(s scheduled) error {
			jid, err := types.ParseJID(s.Chat)
			if err != nil {
				return err
			}
			done := make(chan error, 1)
			v, _ := sendQueues.LoadOrStore(s.Chat, &sendQueue{}) // in line with what you are sending yourself
			v.(*sendQueue).push(func() {
				if s.URL != "" {
					_, _ = previewFor(ctx, s.URL) // without one the message simply goes out without a preview
				}
				m, err := sendText(ctx, jid, s.Text, "", s.Mentions, s.URL, s.msgID)
				if err == nil {
					fillMentionNames(ctx, &m)
					emitMessage(m)
				}
				done <- err
			})
			return <-done
		})
	}
}

func scheduleCommand(ctx context.Context, c command) (map[string]any, error) {
	var err error
	switch c.Cmd {
	case "schedule_add":
		err = scheduleMessage(scheduled{Chat: c.To, Text: c.Text, Mentions: validMentions(c.Mentions), URL: webLink(c.URL), At: c.At, msgID: wa.GenerateMessageID()}, time.Now())
	case "schedule_cancel":
		err = cancelScheduled(c.Ref)
	case "schedule_now":
		err = sendScheduledNow(c.Ref, time.Now())
	case "schedule_list":
	default:
		err = fmt.Errorf("unknown cmd: %s", c.Cmd)
	}
	if err != nil {
		return nil, err
	}
	if c.Cmd != "schedule_list" {
		scheduleChanged()
	}
	return map[string]any{"scheduled": listScheduled()}, nil
}
