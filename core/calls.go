package main

import (
	"context"
	"errors"

	waBinary "go.mau.fi/whatsmeow/binary"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

// Calls cannot be answered here (that needs audio and video), but the app can say someone is calling and let you
// decline, so you know to pick up your phone.

func callerInfo(ctx context.Context, meta types.BasicCallMeta) map[string]any {
	who := meta.CallCreator
	if who.IsEmpty() {
		who = meta.From
	}
	chat := canonJID(ctx, who.ToNonAD())
	group := ""
	if !meta.GroupJID.IsEmpty() {
		group = meta.GroupJID.String()
		chat = meta.GroupJID
	}
	name := contactName(ctx, who.ToNonAD())
	if name == "" {
		name = chatName(chat.String())
	}
	return map[string]any{"type": "call", "id": meta.CallID, "from": who.ToNonAD().String(), "chat": chat.String(),
		"group": group, "name": name, "ts": meta.Timestamp.Unix()}
}

func hasChild(n *waBinary.Node, tag string) bool {
	if n == nil {
		return false
	}
	for _, c := range n.GetChildren() {
		if c.Tag == tag {
			return true
		}
	}
	return false
}

// handleCall turns call events into UI events. It reports whether evt was a call event.
func handleCall(ctx context.Context, evt any) bool {
	switch v := evt.(type) {
	case *events.CallOffer:
		if isSelf(v.CallCreator) {
			return true // a call we started ourselves
		}
		m := callerInfo(ctx, v.BasicCallMeta)
		m["state"], m["video"] = "ring", hasChild(v.Data, "video")
		emit(m)
	case *events.CallOfferNotice:
		if isSelf(v.CallCreator) {
			return true
		}
		m := callerInfo(ctx, v.BasicCallMeta)
		m["state"], m["video"] = "ring", v.Media == "video"
		emit(m)
	case *events.CallTerminate:
		m := callerInfo(ctx, v.BasicCallMeta)
		m["state"], m["reason"] = "end", v.Reason
		emit(m)
	case *events.CallReject:
		m := callerInfo(ctx, v.BasicCallMeta)
		m["state"], m["reason"] = "end", "rejected"
		emit(m)
	case *events.CallAccept:
		m := callerInfo(ctx, v.BasicCallMeta)
		m["state"], m["reason"] = "end", "answered"
		emit(m)
	default:
		return false
	}
	return true
}

// rejectCall declines an incoming call. from is the caller's JID.
func rejectCall(ctx context.Context, from, id string) error {
	j, err := types.ParseJID(from)
	if err != nil || id == "" || len(id) > 64 {
		return errors.New("bad call")
	}
	return wa.RejectCall(ctx, j, id)
}
