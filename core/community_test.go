package main

import (
	"testing"

	"go.mau.fi/whatsmeow/types"
)

func TestBuildCommunities(t *testing.T) {
	jid := func(u string) types.JID { return types.NewJID(u, types.GroupServer) }
	group := func(id, name, parent string, announce bool) *types.GroupInfo {
		g := &types.GroupInfo{JID: jid(id)}
		g.Name = name
		if parent != "" {
			g.LinkedParentJID = jid(parent)
		}
		g.IsDefaultSubGroup = announce
		return g
	}
	parent := group("1", "Neighbours", "", false)
	parent.IsParent = true

	got := buildCommunities([]*types.GroupInfo{
		group("3", "Zebra", "1", false),
		group("5", "Plain group", "", false),
		parent,
		group("4", "apples", "1", false),
		group("2", "Neighbours", "1", true),
		group("7", "Orphan news", "6", true),
	})
	if len(got) != 2 || got[0].Name != "Neighbours" || got[1].Name != "Orphan news" {
		t.Fatalf("communities: %+v", got)
	}
	var names []string
	for _, g := range got[0].Groups {
		names = append(names, g.Name)
	}
	if len(names) != 3 || names[0] != "Neighbours" || names[1] != "apples" || names[2] != "Zebra" {
		t.Fatalf("order: %v", names)
	}
}
