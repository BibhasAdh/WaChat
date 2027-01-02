package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
)

// Messages to one chat must leave in the order they were typed. Every command runs in its own goroutine, so two
// quick sends used to race each other and could arrive swapped. Sending commands now line up per chat; different
// chats still send in parallel.

type sendQueue struct {
	mu      sync.Mutex
	q       []func()
	running bool
}

var sendQueues sync.Map // chat -> *sendQueue

func (s *sendQueue) push(fn func()) {
	s.mu.Lock()
	s.q = append(s.q, fn)
	if s.running {
		s.mu.Unlock()
		return
	}
	s.running = true
	s.mu.Unlock()
	go s.drain()
}

func (s *sendQueue) drain() {
	for {
		s.mu.Lock()
		if len(s.q) == 0 {
			s.running = false
			s.mu.Unlock()
			return
		}
		fn := s.q[0]
		s.q = s.q[1:]
		s.mu.Unlock()
		fn()
	}
}

// ordered says which commands change a chat's message order, and which chat they belong to.
func ordered(c command) (string, bool) {
	switch c.Cmd {
	case "send_text", "send_file", "send_sticker", "send_gif", "send_voice", "send_voice_opus", "send_image_data", "send_poll", "forward", "post_story", "story_reply", "send_location", "send_contacts", "send_video_note":
		return c.To, c.To != ""
	case "edit_msg", "pin_msg":
		return c.Chat, c.Chat != ""
	}
	return "", false
}

// dispatch runs a command: in order for the sending ones, straight away for everything else.
func dispatch(ctx context.Context, c command) {
	if key, ok := ordered(c); ok {
		v, _ := sendQueues.LoadOrStore(key, &sendQueue{})
		v.(*sendQueue).push(func() { runCommand(ctx, c) })
		return
	}
	go runCommand(ctx, c)
}

// transient says whether a send failed only because the connection was briefly down.
func transient(err error) bool {
	return errors.Is(err, whatsmeow.ErrNotConnected) || errors.Is(err, whatsmeow.ErrNotLoggedIn) ||
		errors.Is(err, context.DeadlineExceeded)
}

// sendMsg sends with a fixed message ID. If the connection drops for a moment, it waits for the automatic
// reconnect and tries again with the same ID, so WhatsApp never delivers the message twice.
func sendMsg(ctx context.Context, to types.JID, msg *waE2E.Message) (whatsmeow.SendResponse, error) {
	return sendMsgID(ctx, to, msg, wa.GenerateMessageID())
}

func sendMsgID(ctx context.Context, to types.JID, msg *waE2E.Message, id types.MessageID) (whatsmeow.SendResponse, error) {
	var resp whatsmeow.SendResponse
	var err error
	for attempt := 0; attempt < 5; attempt++ {
		resp, err = wa.SendMessage(ctx, to, msg, whatsmeow.SendRequestExtra{ID: id})
		if err == nil || !transient(err) {
			return resp, err
		}
		fmt.Fprintf(os.Stderr, "send retry %d: %v\n", attempt+1, err)
		select {
		case <-ctx.Done():
			return resp, ctx.Err()
		case <-time.After(time.Duration(1+attempt) * time.Second):
		}
	}
	return resp, err
}
