package main

import (
	"context"
	"strings"
	"testing"
	"time"

	"go.mau.fi/whatsmeow/proto/waAICommonDeprecated"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

// Whatever WhatsApp can send is either shown or on the list of things that are deliberately not messages.
// Nothing may disappear without somebody having decided that it should.
func TestNoKindIsDroppedByAccident(t *testing.T) {
	fields := (&waE2E.Message{}).ProtoReflect().Descriptor().Fields()
	for i := 0; i < fields.Len(); i++ {
		fd := fields.Get(i)
		if fd.Message() == nil {
			continue // plain text
		}
		m := &waE2E.Message{}
		m.ProtoReflect().Set(fd, m.ProtoReflect().NewField(fd))
		kind, _, _, _, _ := extract(m)
		if silent := silentFields[fd.Name()]; silent && kind != "" {
			t.Errorf("%s is listed as silent but shows up as %q", fd.Name(), kind)
		} else if !silent && kind == "" {
			t.Errorf("%s would vanish without a trace", fd.Name())
		}
	}
	for name := range silentFields {
		if fields.ByName(name) == nil {
			t.Errorf("%s is not a field of a message (typo?)", name)
		}
	}
	for name := range fieldNames {
		if fields.ByName(name) == nil {
			t.Errorf("%s is not a field of a message (typo?)", name)
		}
	}
}

func TestPlaceholders(t *testing.T) {
	note := &waE2E.Message{Conversation: proto.String("for dinner")}
	for name, tc := range map[string]struct {
		msg        *waE2E.Message
		what, text string
		preview    string
	}{
		"payment":      {&waE2E.Message{SendPaymentMessage: &waE2E.SendPaymentMessage{NoteMessage: note}}, "payment", "for dinner", "[payment] for dinner"},
		"sticker pack": {&waE2E.Message{StickerPackMessage: &waE2E.StickerPackMessage{Name: proto.String("Cats")}}, "sticker pack", "Cats", "[sticker pack] Cats"},
		"call":         {&waE2E.Message{CallLogMesssage: &waE2E.CallLogMessage{IsVideo: proto.Bool(true)}}, "video call", "", "[video call]"},
		"masked":       {&waE2E.Message{PlaceholderMessage: &waE2E.PlaceholderMessage{}}, "hidden message", "", "[hidden message]"},
		"unknown":      {&waE2E.Message{BotTaskMessage: &waE2E.FutureProofMessage{}}, "", "", "[unsupported message]"},
	} {
		kind, text, meta, thumb, raw := extract(tc.msg)
		if kind != "unsupported" || meta == nil || meta.What != tc.what || text != tc.text || thumb != nil || raw != nil {
			t.Errorf("%s: kind=%q text=%q meta=%+v", name, kind, text, meta)
		}
		if got := preview(msgRow{Kind: kind, Text: text, Media: meta}); got != tc.preview {
			t.Errorf("%s: preview %q, want %q", name, got, tc.preview)
		}
	}
}

// A message often carries key material next to its content. Neither may hide the other or count as a message alone.
func TestProtocolPartsAreIgnored(t *testing.T) {
	skdm := &waE2E.SenderKeyDistributionMessage{GroupID: proto.String("g@g.us")}
	if kind, _, _, _, _ := extract(&waE2E.Message{SenderKeyDistributionMessage: skdm, MessageContextInfo: &waE2E.MessageContextInfo{}}); kind != "" {
		t.Fatalf("key distribution alone became a %q message", kind)
	}
	kind, text, _, _, _ := extract(&waE2E.Message{SenderKeyDistributionMessage: skdm, LocationMessage: &waE2E.LocationMessage{Name: proto.String("Park")}})
	if kind != "location" || text != "Park" {
		t.Fatalf("got %q %q", kind, text)
	}
	if kind, _, _, _, _ := extract(nil); kind != "" {
		t.Fatal("an empty event is not a message")
	}
}

func TestLocations(t *testing.T) {
	kind, text, meta, thumb, raw := extract(&waE2E.Message{LocationMessage: &waE2E.LocationMessage{
		DegreesLatitude: proto.Float64(27.7172), DegreesLongitude: proto.Float64(85.324), Name: proto.String("Garden of Dreams"),
		Address: proto.String("Kathmandu"), URL: proto.String("https://example.com/p"), JPEGThumbnail: []byte{1, 2},
	}})
	if kind != "location" || text != "Garden of Dreams" || meta.Lat != 27.7172 || meta.Lng != 85.324 || meta.Addr != "Kathmandu" ||
		meta.Link != "https://example.com/p" || meta.Live || len(thumb) != 2 || len(raw) == 0 {
		t.Fatalf("location: %q %q %+v", kind, text, meta)
	}
	if got := preview(msgRow{Kind: kind, Text: text, Media: meta}); got != "\U0001F4CD Garden of Dreams" {
		t.Fatalf("preview %q", got)
	}
	kind, text, meta, _, _ = extract(&waE2E.Message{LiveLocationMessage: &waE2E.LiveLocationMessage{DegreesLatitude: proto.Float64(1), Caption: proto.String("on my way")}})
	if kind != "location" || !meta.Live || text != "on my way" {
		t.Fatalf("live location: %q %q %+v", kind, text, meta)
	}
	if got := preview(msgRow{Kind: "location", Media: &mediaMeta{Live: true}}); got != "\U0001F4CD Live location" {
		t.Fatalf("preview %q", got)
	}
}

func TestContactCards(t *testing.T) {
	ram := "BEGIN:VCARD\r\nVERSION:3.0\r\nN:Sharma;Ram;;;\r\nFN:Ram Sharma\r\nORG:Himal Books\\, Patan;\r\nitem1.TEL;waid=9779841234567:+977 984-123\r\n 4567\r\nitem1.X-ABLabel:Mobile\r\nTEL;TYPE=WORK:01-555 0100\r\nEND:VCARD"
	kind, text, meta, _, raw := extract(&waE2E.Message{ContactMessage: &waE2E.ContactMessage{DisplayName: proto.String("Ram"), Vcard: proto.String(ram)}})
	if kind != "contact" || text != "Ram" || len(raw) == 0 || len(meta.Cards) != 1 {
		t.Fatalf("contact: %q %q %+v", kind, text, meta)
	}
	c := meta.Cards[0]
	if c.Name != "Ram Sharma" || c.Org != "Himal Books, Patan" || len(c.Phones) != 2 {
		t.Fatalf("card: %+v", c)
	}
	if c.Phones[0] != (contactPhone{Number: "+977 984-1234567", WA: "9779841234567"}) || c.Phones[1] != (contactPhone{Number: "01-555 0100"}) {
		t.Fatalf("phones: %+v", c.Phones)
	}

	kind, text, meta, _, _ = extract(&waE2E.Message{ContactsArrayMessage: &waE2E.ContactsArrayMessage{DisplayName: proto.String("2 contacts"), Contacts: []*waE2E.ContactMessage{
		{DisplayName: proto.String("Ram"), Vcard: proto.String(ram)}, {DisplayName: proto.String("Sita"), Vcard: proto.String("garbage")},
	}}})
	if kind != "contact" || text != "Ram, Sita" || len(meta.Cards) != 2 || meta.Cards[1].Name != "Sita" { // a broken card still shows its name
		t.Fatalf("contacts: %q %q %+v", kind, text, meta)
	}
}

func TestVideoNoteIsAVideo(t *testing.T) {
	kind, _, meta, _, raw := extract(&waE2E.Message{PtvMessage: &waE2E.VideoMessage{Mimetype: proto.String("video/mp4"), Seconds: proto.Uint32(7)}})
	if kind != "video" || !meta.Note || meta.Dur != 7 {
		t.Fatalf("%q %+v", kind, meta)
	}
	if _, err := downloadable(kind, raw); err != nil {
		t.Fatalf("cannot be downloaded: %v", err)
	}
	if got := preview(msgRow{Kind: kind, Media: meta}); got != "[video note]" {
		t.Fatalf("preview %q", got)
	}
}

func TestGroupInvite(t *testing.T) {
	kind, text, meta, _, raw := extract(&waE2E.Message{GroupInviteMessage: &waE2E.GroupInviteMessage{GroupJID: proto.String("1203@g.us"), InviteCode: proto.String("abc"),
		InviteExpiration: proto.Int64(1800000000), GroupName: proto.String("Hikers"), Caption: proto.String("join us")}})
	if kind != "invite" || text != "Hikers" || meta.Desc != "join us" || meta.End != 1800000000 {
		t.Fatalf("%q %q %+v", kind, text, meta)
	}
	inv, err := storedInvite(raw)
	if err != nil || inv.GetInviteCode() != "abc" || inv.GetGroupJID() != "1203@g.us" {
		t.Fatalf("the invite cannot be used later: %v %v", inv, err)
	}
	if got := preview(msgRow{Kind: kind, Text: text, Media: meta}); got != "\u2709\uFE0F Invite to Hikers" {
		t.Fatalf("preview %q", got)
	}
	if _, err := storedInvite(nil); err == nil {
		t.Fatal("a message without an invite must be refused")
	}
}

func TestJoiningNeedsAnInviteFromSomebodyElse(t *testing.T) {
	openTestDB(t)
	invite := &waE2E.Message{GroupInviteMessage: &waE2E.GroupInviteMessage{GroupJID: proto.String("not a group"), InviteCode: proto.String("x")}}
	received(t, "mine", true, invite)
	received(t, "broken", false, invite)
	received(t, "text", false, &waE2E.Message{Conversation: proto.String("join us")})
	for _, id := range []string{"mine", "broken", "text", "missing"} {
		if _, _, joined, err := joinFromInvite(context.Background(), ann.String(), id); err == nil || joined {
			t.Errorf("%s was accepted", id)
		}
	}
}

func TestEvents(t *testing.T) {
	kind, text, meta, _, _ := extract(&waE2E.Message{EventMessage: &waE2E.EventMessage{Name: proto.String("Picnic"), Description: proto.String("bring food"), StartTime: proto.Int64(1800000000),
		EndTime: proto.Int64(1800003600), JoinLink: proto.String("https://call.whatsapp.com/x"), IsCanceled: proto.Bool(true), Location: &waE2E.LocationMessage{Name: proto.String("Lake")}}})
	if kind != "event" || text != "Picnic" || meta.Desc != "bring food" || meta.Start != 1800000000 || meta.End != 1800003600 || meta.Addr != "Lake" ||
		meta.Link != "https://call.whatsapp.com/x" || !meta.Canceled {
		t.Fatalf("%q %q %+v", kind, text, meta)
	}
	if got := preview(msgRow{Kind: kind, Text: text, Media: meta}); got != "\U0001F4C5 Picnic" {
		t.Fatalf("preview %q", got)
	}
	// scheduled calls count in milliseconds
	_, _, meta, _, _ = extract(&waE2E.Message{ScheduledCallCreationMessage: &waE2E.ScheduledCallCreationMessage{Title: proto.String("Standup"), ScheduledTimestampMS: proto.Int64(1800000000000)}})
	if meta.Start != 1800000000 {
		t.Fatalf("start = %d", meta.Start)
	}
}

func TestBusinessMessages(t *testing.T) {
	hydrated := func(text, foot string, b ...*waE2E.HydratedTemplateButton) *waE2E.TemplateMessage_HydratedFourRowTemplate {
		return &waE2E.TemplateMessage_HydratedFourRowTemplate{HydratedContentText: proto.String(text), HydratedFooterText: proto.String(foot), HydratedButtons: b}
	}
	urlButton := func(label, url string) *waE2E.HydratedTemplateButton {
		return &waE2E.HydratedTemplateButton{HydratedButton: &waE2E.HydratedTemplateButton_UrlButton{UrlButton: &waE2E.HydratedTemplateButton_HydratedURLButton{DisplayText: proto.String(label), URL: proto.String(url)}}}
	}

	otp := hydrated("123456 is your code", "Expires in 10 minutes", urlButton("Copy code", "https://www.whatsapp.com/otp/code/?otp_type=COPY_CODE&code=otp123456"))
	kind, text, meta, _, _ := extract(&waE2E.Message{TemplateMessage: &waE2E.TemplateMessage{HydratedTemplate: otp}})
	if kind != "text" || text != "123456 is your code\nExpires in 10 minutes" {
		t.Fatalf("template: %q %q", kind, text)
	}
	if len(meta.Buttons) != 1 || meta.Buttons[0] != (msgButton{Label: "Copy code", Copy: "123456"}) {
		t.Fatalf("code button: %+v", meta.Buttons)
	}

	pic := hydrated("Your ticket", "", urlButton("Track", "https://shop.example/t/1"))
	pic.Title = &waE2E.TemplateMessage_HydratedFourRowTemplate_ImageMessage{ImageMessage: &waE2E.ImageMessage{Mimetype: proto.String("image/jpeg")}}
	kind, text, meta, _, raw := extract(&waE2E.Message{TemplateMessage: &waE2E.TemplateMessage{Format: &waE2E.TemplateMessage_HydratedFourRowTemplate_{HydratedFourRowTemplate: pic}}})
	if kind != "image" || text != "Your ticket" || len(raw) == 0 || len(meta.Buttons) != 1 || meta.Buttons[0].URL != "https://shop.example/t/1" {
		t.Fatalf("template with a picture: %q %q %+v", kind, text, meta)
	}

	flow := func(name, params string) *waE2E.InteractiveMessage_NativeFlowMessage_NativeFlowButton {
		return &waE2E.InteractiveMessage_NativeFlowMessage_NativeFlowButton{Name: proto.String(name), ButtonParamsJSON: proto.String(params)}
	}
	kind, text, meta, _, _ = extract(&waE2E.Message{InteractiveMessage: &waE2E.InteractiveMessage{
		Header: &waE2E.InteractiveMessage_Header{Title: proto.String("Order 7")}, Body: &waE2E.InteractiveMessage_Body{Text: proto.String("is ready")},
		InteractiveMessage: &waE2E.InteractiveMessage_NativeFlowMessage_{NativeFlowMessage: &waE2E.InteractiveMessage_NativeFlowMessage{Buttons: []*waE2E.InteractiveMessage_NativeFlowMessage_NativeFlowButton{
			flow("cta_url", `{"display_text":"Open","url":"https://shop.example"}`), flow("cta_copy", `{"display_text":"Copy","copy_code":"SAVE10"}`),
			flow("cta_call", `{"display_text":"Call us","phone_number":"+97715550100"}`), flow("quick_reply", `{"display_text":"Thanks"}`), flow("quick_reply", `not json`),
		}}},
	}})
	want := []msgButton{{Label: "Open", URL: "https://shop.example"}, {Label: "Copy", Copy: "SAVE10"}, {Label: "Call us", Phone: "+97715550100"}, {Label: "Thanks"}}
	if kind != "text" || text != "Order 7\nis ready" || len(meta.Buttons) != len(want) {
		t.Fatalf("interactive: %q %q %+v", kind, text, meta)
	}
	for i := range want {
		if meta.Buttons[i] != want[i] {
			t.Errorf("button %d: %+v, want %+v", i, meta.Buttons[i], want[i])
		}
	}

	kind, text, _, _, _ = extract(&waE2E.Message{ListMessage: &waE2E.ListMessage{Title: proto.String("Menu"), Description: proto.String("Pick one"), Sections: []*waE2E.ListMessage_Section{
		{Title: proto.String("Food"), Rows: []*waE2E.ListMessage_Row{{Title: proto.String("Momo"), Description: proto.String("steamed")}, {Title: proto.String("Dal")}}}}}})
	if kind != "text" || text != "Menu\nPick one\n\u2022 Momo \u2013 steamed\n\u2022 Dal" {
		t.Fatalf("list: %q %q", kind, text)
	}

	for name, m := range map[string]*waE2E.Message{
		"button reply":   {ButtonsResponseMessage: &waE2E.ButtonsResponseMessage{Response: &waE2E.ButtonsResponseMessage_SelectedDisplayText{SelectedDisplayText: "Yes"}}},
		"list reply":     {ListResponseMessage: &waE2E.ListResponseMessage{Title: proto.String("Yes")}},
		"template reply": {TemplateButtonReplyMessage: &waE2E.TemplateButtonReplyMessage{SelectedDisplayText: proto.String("Yes")}},
		"flow reply":     {InteractiveResponseMessage: &waE2E.InteractiveResponseMessage{Body: &waE2E.InteractiveResponseMessage_Body{Text: proto.String("Yes")}}},
		"ai reply":       {RichResponseMessage: &waE2E.AIRichResponseMessage{Submessages: []*waAICommonDeprecated.AIRichResponseSubMessage{{MessageText: proto.String("Yes")}}}},
	} {
		if kind, text, _, _, _ := extract(m); kind != "text" || text != "Yes" {
			t.Errorf("%s: %q %q", name, kind, text)
		}
	}
}

// A business can ask that a security code is not shown on linked devices. WaChat is one.
func TestMaskedCodeStaysHidden(t *testing.T) {
	kind, text, meta, thumb, raw := extract(&waE2E.Message{TemplateMessage: &waE2E.TemplateMessage{HydratedTemplate: &waE2E.TemplateMessage_HydratedFourRowTemplate{
		HydratedContentText: proto.String("123456 is your code"), MaskLinkedDevices: proto.Bool(true)}}})
	if kind != "unsupported" || text != "" || meta.What != "hidden message" || len(meta.Buttons) != 0 || thumb != nil || raw != nil {
		t.Fatalf("the code leaked: %q %q %+v", kind, text, meta)
	}
}

func TestNewerPollVersions(t *testing.T) {
	poll := &waE2E.PollCreationMessage{Name: proto.String("Lunch?"), Options: []*waE2E.PollCreationMessage_Option{{OptionName: proto.String("Yes")}, {OptionName: proto.String("No")}}}
	for name, m := range map[string]*waE2E.Message{
		"v4": {PollCreationMessageV4: &waE2E.FutureProofMessage{Message: &waE2E.Message{PollCreationMessage: poll}}},
		"v5": {PollCreationMessageV5: poll}, "v6": {PollCreationMessageV6: poll},
	} {
		if kind, text, meta, _, _ := extract(m); kind != "poll" || text != "Lunch?" || len(meta.Options) != 2 {
			t.Errorf("%s: %q %q %+v", name, kind, text, meta)
		}
	}
	kind, text, _, _, _ := extract(&waE2E.Message{PollResultSnapshotMessage: &waE2E.PollResultSnapshotMessage{Name: proto.String("Lunch?"),
		PollVotes: []*waE2E.PollResultSnapshotMessage_PollVote{{OptionName: proto.String("Yes"), OptionVoteCount: proto.Int64(3)}, {OptionName: proto.String("No"), OptionVoteCount: proto.Int64(1)}}}})
	if kind != "text" || text != "\U0001F4CA Lunch?\nYes: 3\nNo: 1" {
		t.Fatalf("results: %q %q", kind, text)
	}
}

// Replies, mentions and the forwarded mark live in a context that every kind carries in its own sub-message.
func TestContextOfEveryKind(t *testing.T) {
	ci := &waE2E.ContextInfo{StanzaID: proto.String("q1")}
	n := 0
	fields := (&waE2E.Message{}).ProtoReflect().Descriptor().Fields()
	for i := 0; i < fields.Len(); i++ {
		fd := fields.Get(i)
		if fd.Message() == nil || fd.Message().Fields().ByName("contextInfo") == nil {
			continue
		}
		m := &waE2E.Message{}
		m.ProtoReflect().Set(fd, m.ProtoReflect().NewField(fd))
		setContext(m, ci)
		if contextOf(m).GetStanzaID() != "q1" {
			t.Errorf("%s lost its context", fd.Name())
		}
		n++
	}
	if n < 20 {
		t.Fatalf("only %d kinds checked", n)
	}
	if contextOf(nil) != nil || contextOf(&waE2E.Message{Conversation: proto.String("x")}) != nil {
		t.Fatal("made up a context")
	}
}

func TestNewKindsSurviveStorage(t *testing.T) {
	openTestDB(t)
	chat := types.NewJID("111", types.DefaultUserServer)
	ev := func(id string, m *waE2E.Message) *events.Message {
		return &events.Message{Info: types.MessageInfo{ID: id, Timestamp: time.Unix(1000, 0), MessageSource: types.MessageSource{Chat: chat, Sender: chat}}, Message: m}
	}
	fwd := &waE2E.ContextInfo{IsForwarded: proto.Bool(true), ForwardingScore: proto.Uint32(3)}
	row, ok := rowFromEvent(ev("e1", &waE2E.Message{LocationMessage: &waE2E.LocationMessage{DegreesLatitude: proto.Float64(5), Name: proto.String("Park"), ContextInfo: fwd}}))
	if !ok {
		t.Fatal("dropped")
	}
	if isNew, err := saveMessage(row); err != nil || !isNew {
		t.Fatal(isNew, err)
	}
	got := listMessages(chat.String(), 10, 0)
	if len(got) != 1 || got[0].Kind != "location" || got[0].Media == nil || got[0].Media.Lat != 5 || got[0].Forwarded != 3 {
		t.Fatalf("stored: %+v", got)
	}
	if last := listChats()[0]["last"].(string); !strings.Contains(last, "Park") {
		t.Fatalf("chat list shows %q", last)
	}
	// forwarded without a count is still forwarded
	row, _ = rowFromEvent(ev("e2", &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{Text: proto.String("x"), ContextInfo: &waE2E.ContextInfo{IsForwarded: proto.Bool(true)}}}))
	if row.Forwarded != 1 {
		t.Fatalf("forwarded = %d", row.Forwarded)
	}
}
