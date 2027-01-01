package main

import (
	"context"
	"math"
	"sort"
	"time"

	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

// Stories ("status"). WhatsApp delivers them as messages in the pseudo-chat status@broadcast; they live
// 24 hours. We keep them in the messages table (so media download works) but never list them as a chat.

const (
	statusChat = "status@broadcast"
	storyTTL   = 24 * time.Hour
)

func handleStory(ctx context.Context, v *events.Message) {
	m, ok := rowFromEvent(v)
	if !ok || m.Kind == "unsupported" { // the story viewer has nothing to show for a placeholder
		return
	}
	m.Chat = statusChat
	if v.Info.IsFromMe && wa.Store.ID != nil {
		m.Sender = wa.Store.ID.ToNonAD().String()
	}
	if isNew, err := saveMessageAs(m, false); err == nil && isNew {
		emit(map[string]any{"type": "story", "sender": m.Sender, "id": m.ID})
	}
}

type storyGroup struct {
	JID   string   `json:"jid"`
	Name  string   `json:"name"`
	Me    bool     `json:"me"`
	Items []msgRow `json:"items"`
}

// listStories returns the live stories grouped by poster, most recently updated poster first.
func listStories(ctx context.Context) []storyGroup {
	cutoff := time.Now().Add(-storyTTL).Unix()
	_, _ = db.Exec(`DELETE FROM messages WHERE chat=? AND ts<?`, statusChat, cutoff-3600)
	rows := listMessages(statusChat, 1000, math.MaxInt64) // oldest first
	by := map[string]*storyGroup{}
	var order []string
	for _, m := range rows { // a person's stories play in the order they were posted
		if m.TS < cutoff {
			continue
		}
		jid, err := types.ParseJID(m.Sender)
		if err != nil {
			continue
		}
		key := personKey(ctx, jid)
		g := by[key]
		if g == nil {
			name := contactName(ctx, jid)
			if name == "" {
				name = m.PushName
			}
			if name == "" {
				name = "+" + jid.User
			}
			g = &storyGroup{JID: jid.ToNonAD().String(), Name: name, Me: m.FromMe || isSelf(jid)}
			by[key] = g
			order = append(order, key)
		}
		g.Items = append(g.Items, m)
	}
	out := make([]storyGroup, 0, len(order))
	for _, k := range order {
		out = append(out, *by[k])
	}
	sort.SliceStable(out, func(a, b int) bool {
		return out[a].Items[len(out[a].Items)-1].TS > out[b].Items[len(out[b].Items)-1].TS
	})
	return out
}
