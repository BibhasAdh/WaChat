package main

import (
	"context"
	"errors"
	"sort"
	"strings"

	"go.mau.fi/whatsmeow/types"
)

// Contacts. WhatsApp's own address-book sync (app state) fills whatsmeow's contact store with the names
// saved on the phone; we list those and can look up any phone number to start a new chat.

// digitsOnly keeps just 0-9 from a typed phone number such as "+1 (555) 010-0100".
func digitsOnly(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// validPhone: international number without leading zeros, 7-15 digits (E.164).
func validPhone(d string) bool {
	return len(d) >= 7 && len(d) <= 15 && d[0] != '0'
}

func listContacts(ctx context.Context) []map[string]any {
	all, err := wa.Store.Contacts.GetAllContacts(ctx)
	out := make([]map[string]any, 0, len(all))
	if err != nil {
		return out
	}
	for j, ci := range all {
		if j.Server != types.DefaultUserServer && j.Server != types.HiddenUserServer {
			continue
		}
		name := ci.FullName
		if name == "" {
			name = ci.FirstName
		}
		saved := name != ""
		if name == "" {
			name = ci.BusinessName
		}
		if name == "" {
			name = ci.PushName
		}
		if name == "" || isSelf(j) {
			continue
		}
		jid, phone := j, j.User
		if j.Server == types.HiddenUserServer {
			if pn, err := wa.Store.LIDs.GetPNForLID(ctx, j); err == nil && !pn.IsEmpty() {
				phone = pn.User
			} else {
				phone = ""
			}
		}
		out = append(out, map[string]any{"jid": canonJID(ctx, jid).String(), "name": name, "phone": phone, "saved": saved})
	}
	sort.Slice(out, func(a, b int) bool {
		sa, sb := out[a]["saved"].(bool), out[b]["saved"].(bool)
		if sa != sb {
			return sa // address-book contacts before people only seen by their profile name
		}
		return strings.ToLower(out[a]["name"].(string)) < strings.ToLower(out[b]["name"].(string))
	})
	return out
}

// lookupPhone checks whether a typed number is on WhatsApp and returns the JID to chat with.
func lookupPhone(ctx context.Context, query string) (map[string]any, error) {
	d := digitsOnly(query)
	if !validPhone(d) {
		return nil, errors.New("enter the full number with country code, e.g. +1 555 010 0100")
	}
	res, err := wa.IsOnWhatsApp(ctx, []string{"+" + d})
	if err != nil {
		return nil, err
	}
	if len(res) == 0 || !res[0].IsIn {
		return map[string]any{"found": false, "phone": d}, nil
	}
	jid := canonJID(ctx, res[0].JID.ToNonAD())
	name := contactName(ctx, jid)
	if name == "" && res[0].VerifiedName != nil && res[0].VerifiedName.Details != nil {
		name = res[0].VerifiedName.Details.GetVerifiedName()
	}
	return map[string]any{"found": true, "jid": jid.String(), "phone": d, "name": name}, nil
}
