package main

import (
	"context"
	"sort"
	"strings"

	"go.mau.fi/whatsmeow/types"
)

type communityGroup struct {
	JID      string `json:"jid"`
	Name     string `json:"name"`
	Announce bool   `json:"announce,omitempty"`
}

type community struct {
	JID    string           `json:"jid"`
	Name   string           `json:"name"`
	Groups []communityGroup `json:"groups"`
}

// buildCommunities arranges the joined groups under the community they are linked to. Groups that belong
// to no community are left out. The announcements group comes first, the rest by name.
func buildCommunities(groups []*types.GroupInfo) []community {
	byJID := map[types.JID]*community{}
	get := func(jid types.JID) *community {
		c := byJID[jid]
		if c == nil {
			c = &community{JID: jid.String(), Groups: []communityGroup{}}
			byJID[jid] = c
		}
		return c
	}
	for _, g := range groups {
		if g.IsParent {
			get(g.JID).Name = g.Name
		} else if !g.LinkedParentJID.IsEmpty() {
			c := get(g.LinkedParentJID)
			c.Groups = append(c.Groups, communityGroup{JID: g.JID.String(), Name: g.Name, Announce: g.IsDefaultSubGroup})
		}
	}
	out := make([]community, 0, len(byJID))
	for _, c := range byJID {
		sort.Slice(c.Groups, func(i, j int) bool {
			a, b := c.Groups[i], c.Groups[j]
			if a.Announce != b.Announce {
				return a.Announce
			}
			return strings.ToLower(a.Name) < strings.ToLower(b.Name)
		})
		if c.Name == "" { // we are in some of its groups but were not told about the community itself
			c.Name = "Community"
			for _, g := range c.Groups {
				if g.Announce && g.Name != "" {
					c.Name = g.Name
				}
			}
		}
		out = append(out, *c)
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return out
}

func listCommunities(ctx context.Context) ([]community, error) {
	groups, err := wa.GetJoinedGroups(ctx)
	if err != nil {
		return nil, err
	}
	return buildCommunities(groups), nil
}
