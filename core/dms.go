package main

import (
	"context"
	"errors"
	"strconv"
	"time"

	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

// One-to-one chat settings: about text, disappearing messages, and blocking.

func ephemKey(chat string) string { return "ephem:" + chat }

// noteEphemeral remembers the disappearing-messages timer a chat is using, as seen on messages in it
// (WhatsApp stamps the timer on every message of such a chat) or as set from this app.
func noteEphemeral(chat string, seconds uint32) {
	setSetting(ephemKey(chat), strconv.FormatUint(uint64(seconds), 10))
}

func knownEphemeral(chat string) int {
	n, err := strconv.Atoi(getSetting(ephemKey(chat), "0"))
	if err != nil || n < 0 {
		return 0
	}
	return n
}

func isBlocked(ctx context.Context, jid types.JID) bool {
	list, err := wa.GetBlocklist(ctx, "")
	if err != nil || list == nil {
		return false
	}
	var lid types.JID
	if jid.Server == types.DefaultUserServer {
		lid, _ = wa.Store.LIDs.GetLIDForPN(ctx, jid)
	}
	for _, it := range list.Items {
		if !it.Active {
			continue
		}
		if (!it.PN.IsEmpty() && it.PN.User == jid.User) || it.LID.User == jid.User || (!lid.IsEmpty() && it.LID.User == lid.User) {
			return true
		}
	}
	return false
}

// dmJID accepts only a person's JID, never a group, broadcast list or ourselves.
func dmJID(s string) (types.JID, error) {
	jid, err := types.ParseJID(s)
	if err != nil || (jid.Server != types.DefaultUserServer && jid.Server != types.HiddenUserServer) || jid.User == "" {
		return types.JID{}, errors.New("not a one-to-one chat")
	}
	jid = jid.ToNonAD()
	if isSelf(jid) {
		return types.JID{}, errors.New("this is your own chat")
	}
	return jid, nil
}

func dmCommand(ctx context.Context, c command) (map[string]any, error) {
	jid, err := dmJID(c.Chat)
	if err != nil {
		return nil, err
	}
	switch c.Cmd {
	case "dm_info":
		out := map[string]any{"name": contactName(ctx, jid), "phone": "", "about": "",
			"blocked": isBlocked(ctx, jid), "disappearing": knownEphemeral(jid.String())}
		phone := jid
		if jid.Server == types.HiddenUserServer {
			if pn, err := wa.Store.LIDs.GetPNForLID(ctx, jid); err == nil && !pn.IsEmpty() {
				phone = pn
			} else {
				phone = types.JID{}
			}
		}
		if !phone.IsEmpty() {
			out["phone"] = phone.User
		}
		if info, err := wa.GetUserInfo(ctx, []types.JID{jid}); err == nil {
			if ui, ok := info[jid]; ok {
				out["about"] = ui.Status
			}
		}
		return out, nil
	case "dm_block":
		action := events.BlocklistChangeActionUnblock
		if c.Value {
			action = events.BlocklistChangeActionBlock
		}
		_, err := wa.UpdateBlocklist(ctx, jid, action, "")
		return map[string]any{"blocked": c.Value}, err
	case "dm_disappearing":
		d, ok := disappearingDurations[c.Seconds]
		if !ok {
			return nil, errors.New("unsupported disappearing-messages duration")
		}
		if err := wa.SetDisappearingTimer(ctx, jid, d, time.Time{}); err != nil {
			return nil, err
		}
		noteEphemeral(jid.String(), uint32(c.Seconds))
		return map[string]any{"disappearing": c.Seconds}, nil
	}
	return nil, errors.New("unknown command")
}
