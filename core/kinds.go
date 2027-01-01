package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// Messages that are neither plain text nor a media file: places, contact cards, events, group invites and what
// businesses send. Whatever is left after that becomes a placeholder ("open it on your phone"), so that a message
// can never go missing without a trace.

// silentFields are the parts of a message that nobody wrote as one: keys, votes, settings, stories, and copies of or
// changes to other messages. Everything that is not listed here is shown.
var silentFields = map[protoreflect.Name]bool{
	// keys and plumbing
	"senderKeyDistributionMessage": true, "fastRatchetKeySenderKeyDistributionMessage": true, "messageContextInfo": true,
	"protocolMessage": true, "deviceSentMessage": true, "groupRootKeyShare": true, "rootSecretDistributeMessage": true,
	"stickerSyncRmrMessage": true, "messageHistoryBundle": true, "messageHistoryNotice": true, "call": true, "chat": true,
	// something about another message
	"reactionMessage": true, "encReactionMessage": true, "pollUpdateMessage": true, "pollAddOptionMessage": true,
	"keepInChatMessage": true, "pinInChatMessage": true, "commentMessage": true, "encCommentMessage": true,
	"encEventResponseMessage": true, "secretEncryptedMessage": true, "scheduledCallEditMessage": true,
	"requestLocationUpdateMessage": true, "splitPaymentUpdateMessage": true,
	"albumMessage":           true, // only announces the photos, which follow as messages of their own
	"associatedChildMessage": true, // the HD copy of a photo or video, or the clip of a motion photo
	"eventCoverImage":        true, "pollCreationOptionImageMessage": true,
	// settings
	"limitSharingMessage": true, "acp2SettingMessage": true, "botPlatformRegistrationSuccessMessage": true,
	// stories, which have their own place, and channel posts that are not published yet
	"statusAddYours": true, "statusNotificationMessage": true, "statusQuestionAnswerMessage": true, "statusQuotedMessage": true,
	"statusStickerInteractionMessage": true, "statusLinkPreviewMetadata": true, "questionResponseMessage": true,
	"groupStatusMessage": true, "groupStatusMessageV2": true, "newsletterAdminProfileStatusMessage": true, "newsletterScheduledMessage": true,
}

// fieldNames says in words what a placeholder stands for. Kinds without a name are an "unsupported message".
var fieldNames = map[protoreflect.Name]string{
	"sendPaymentMessage": "payment", "requestPaymentMessage": "payment", "declinePaymentRequestMessage": "payment", "cancelPaymentRequestMessage": "payment",
	"paymentInviteMessage": "payment", "paymentReminderMessage": "payment", "splitPaymentMessage": "payment", "paymentDetailsMessage": "payment", "invoiceMessage": "payment",
	"stickerPackMessage": "sticker pack", "bcallMessage": "call", "placeholderMessage": "hidden message", "conditionalRevealMessage": "scheduled message",
	"viewOnceMessage": "one-time message", "viewOnceMessageV2": "one-time message", "viewOnceMessageV2Extension": "one-time message",
	"instantImageMessage": "instant photo", "instantVideoMessage": "instant video", "requestPhoneNumberMessage": "phone number request", "requestLocationMessage": "location request",
	"statusMentionMessage": "status mention", "groupStatusMentionMessage": "status mention",
	"newsletterAdminInviteMessage": "channel admin invite", "newsletterFollowerInviteMessageV2": "channel invite",
	"templateMessage": "business message", "highlyStructuredMessage": "business message", "interactiveMessage": "business message", "buttonsMessage": "business message",
	"listMessage": "business message", "productMessage": "product", "orderMessage": "order", "musicMessage": "song", "richResponseMessage": "AI reply",
}

// contactCard is one person on a shared contact card.
type contactCard struct {
	Name   string         `json:"name"`
	Org    string         `json:"org,omitempty"`
	Phones []contactPhone `json:"phones,omitempty"`
}

type contactPhone struct {
	Number string `json:"number"`       // as written on the card
	WA     string `json:"wa,omitempty"` // the WhatsApp number behind it (digits only), if there is one
}

// msgButton is a button under a business message. One without URL, code or phone number is an answer, which only
// the phone can give.
type msgButton struct {
	Label string `json:"label"`
	URL   string `json:"url,omitempty"`
	Copy  string `json:"copy,omitempty"`
	Phone string `json:"phone,omitempty"`
}

// extractOther is extract for everything that is not text, a poll or a media file.
func extractOther(m *waE2E.Message) (kind, text string, meta *mediaMeta, thumb, raw []byte) {
	keep := func(part *waE2E.Message) []byte { b, _ := proto.Marshal(part); return b }
	switch {
	case m.GetLocationMessage() != nil:
		l := m.GetLocationMessage()
		return "location", joinLines(l.GetName(), l.GetComment()), &mediaMeta{Lat: l.GetDegreesLatitude(), Lng: l.GetDegreesLongitude(), Addr: l.GetAddress(), Link: webLink(l.GetURL()), Live: l.GetIsLive()},
			l.GetJPEGThumbnail(), keep(&waE2E.Message{LocationMessage: l})
	case m.GetLiveLocationMessage() != nil: // we only get the starting point, not the movement
		l := m.GetLiveLocationMessage()
		return "location", l.GetCaption(), &mediaMeta{Lat: l.GetDegreesLatitude(), Lng: l.GetDegreesLongitude(), Live: true}, l.GetJPEGThumbnail(), nil
	case m.GetContactMessage() != nil:
		c := m.GetContactMessage()
		names, cards := contactCards([]*waE2E.ContactMessage{c})
		return "contact", names, &mediaMeta{Cards: cards}, nil, keep(&waE2E.Message{ContactMessage: c})
	case m.GetContactsArrayMessage() != nil:
		c := m.GetContactsArrayMessage()
		names, cards := contactCards(c.GetContacts())
		return "contact", names, &mediaMeta{Cards: cards}, nil, keep(&waE2E.Message{ContactsArrayMessage: c})
	case m.GetGroupInviteMessage() != nil:
		g := m.GetGroupInviteMessage()
		return "invite", g.GetGroupName(), &mediaMeta{Desc: g.GetCaption(), End: unixSeconds(g.GetInviteExpiration())}, g.GetJPEGThumbnail(), keep(&waE2E.Message{GroupInviteMessage: g})
	case m.GetEventMessage() != nil:
		e := m.GetEventMessage()
		return "event", e.GetName(), &mediaMeta{Desc: e.GetDescription(), Start: unixSeconds(e.GetStartTime()), End: unixSeconds(e.GetEndTime()), Link: webLink(e.GetJoinLink()),
			Addr: joinLines(e.GetLocation().GetName(), e.GetLocation().GetAddress()), Canceled: e.GetIsCanceled()}, nil, nil
	case m.GetEventInviteMessage() != nil:
		e := m.GetEventInviteMessage()
		return "event", e.GetEventTitle(), &mediaMeta{Desc: e.GetCaption(), Start: unixSeconds(e.GetStartTime()), End: unixSeconds(e.GetEndTime()), Link: webLink(e.GetCallLink()),
			Addr: e.GetLocationName(), Canceled: e.GetIsCanceled()}, e.GetJPEGThumbnail(), nil
	case m.GetScheduledCallCreationMessage() != nil:
		c := m.GetScheduledCallCreationMessage()
		title := c.GetTitle()
		if title == "" {
			title = "Scheduled call"
		}
		return "event", title, &mediaMeta{Start: unixSeconds(c.GetScheduledTimestampMS())}, nil, nil
	}
	if b, ok := businessBody(m); ok {
		return b.row()
	}
	return placeholder(m)
}

// placeholder stands in for a message WaChat cannot show. The kind is empty when there is nothing to show at all.
func placeholder(m *waE2E.Message) (kind, text string, meta *mediaMeta, thumb, raw []byte) {
	r := m.ProtoReflect()
	fields := r.Descriptor().Fields()
	for i := 0; i < fields.Len(); i++ {
		fd := fields.Get(i)
		if fd.Message() == nil || !r.Has(fd) || silentFields[fd.Name()] {
			continue
		}
		what, named := fieldNames[fd.Name()]
		if w, ok := r.Get(fd).Message().Interface().(*waE2E.FutureProofMessage); ok && !named && w.GetMessage() != nil {
			return extract(w.GetMessage()) // only an envelope: show what is in it
		}
		if c := m.GetCallLogMesssage(); c != nil {
			if what = "voice call"; c.GetIsVideo() {
				what = "video call"
			}
		}
		return "unsupported", placeholderNote(m), &mediaMeta{What: what}, nil, nil
	}
	return "", "", nil, nil, nil
}

// placeholderNote is the part of an unsupported message that can still be read here.
func placeholderNote(m *waE2E.Message) string {
	for _, note := range []*waE2E.Message{m.GetSendPaymentMessage().GetNoteMessage(), m.GetRequestPaymentMessage().GetNoteMessage()} {
		if _, text, _, _, _ := extract(note); text != "" {
			return text
		}
	}
	for _, s := range []string{m.GetInvoiceMessage().GetNote(), m.GetPaymentReminderMessage().GetDescription(), m.GetSplitPaymentMessage().GetDescription(),
		m.GetStickerPackMessage().GetName(), m.GetNewsletterAdminInviteMessage().GetNewsletterName(), m.GetNewsletterFollowerInviteMessageV2().GetNewsletterName()} {
		if s != "" {
			return s
		}
	}
	return ""
}

// ---- small helpers ----

// joinLines puts the parts that are not empty on lines of their own.
func joinLines(parts ...string) string {
	var out []string
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return strings.Join(out, "\n")
}

// unixSeconds accepts a time in seconds or milliseconds: WhatsApp uses both.
func unixSeconds(t int64) int64 {
	if t > 100_000_000_000 {
		return t / 1000
	}
	return t
}

// webLink returns s if it is an ordinary web address. Nothing else may end up behind a button.
func webLink(s string) string {
	if u, err := url.Parse(s); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return ""
	}
	return s
}

// ---- contact cards ----

func contactCards(list []*waE2E.ContactMessage) (names string, cards []contactCard) {
	var all []string
	for _, c := range list {
		card := parseCard(c.GetDisplayName(), c.GetVcard())
		if name := c.GetDisplayName(); name != "" {
			all = append(all, name)
		} else if card.Name != "" {
			all = append(all, card.Name)
		}
		cards = append(cards, card)
	}
	return strings.Join(all, ", "), cards
}

var (
	vcardUnfold   = strings.NewReplacer("\r\n ", "", "\r\n\t", "", "\n ", "", "\n\t", "") // long lines continue on the next one after a space
	vcardUnescape = strings.NewReplacer(`\,`, ",", `\;`, ";", `\n`, " ", `\N`, " ", `\\`, `\`)
)

// parseCard reads the name, organisation and phone numbers of a vCard. name is used when the card has none.
func parseCard(name, vcard string) contactCard {
	card := contactCard{Name: name}
	for _, ln := range strings.Split(vcardUnfold.Replace(vcard), "\n") {
		key, val, ok := strings.Cut(strings.TrimRight(ln, "\r"), ":")
		if !ok {
			continue
		}
		params := strings.Split(key, ";")
		field := strings.ToUpper(params[0])
		field = field[strings.LastIndexByte(field, '.')+1:] // "item1.TEL" is a TEL with a label
		switch field {
		case "FN":
			if v := strings.TrimSpace(vcardUnescape.Replace(val)); v != "" {
				card.Name = v
			}
		case "ORG":
			card.Org = strings.TrimSpace(vcardUnescape.Replace(strings.ReplaceAll(strings.Trim(val, ";"), ";", ", ")))
		case "TEL":
			p := contactPhone{Number: strings.TrimSpace(vcardUnescape.Replace(val))}
			for _, x := range params[1:] {
				if k, v, ok := strings.Cut(x, "="); ok && strings.EqualFold(k, "waid") {
					p.WA = digitsOnly(v)
				}
			}
			if p.Number != "" {
				card.Phones = append(card.Phones, p)
			}
		}
	}
	return card
}

// ---- group invites ----

func storedInvite(raw []byte) (*waE2E.GroupInviteMessage, error) {
	var m waE2E.Message
	if len(raw) == 0 || proto.Unmarshal(raw, &m) != nil || m.GetGroupInviteMessage() == nil {
		return nil, errors.New("that message is not a group invite")
	}
	return m.GetGroupInviteMessage(), nil
}

// joinFromInvite accepts the group invite in a stored message. joined is false when an admin has to approve it first.
func joinFromInvite(ctx context.Context, chat, id string) (group types.JID, name string, joined bool, err error) {
	_, _, sender, fromMe, raw, err := getQuoted(chat, id)
	if err != nil {
		return group, "", false, errors.New("that message is not stored here")
	}
	if fromMe {
		return group, "", false, errors.New("this is your own invite")
	}
	inv, err := storedInvite(raw)
	if err != nil {
		return group, "", false, err
	}
	if group, err = types.ParseJID(inv.GetGroupJID()); err != nil || group.Server != types.GroupServer {
		return group, "", false, errors.New("the invite does not name a group")
	}
	from, err := types.ParseJID(sender)
	if err != nil {
		return group, "", false, err
	}
	if err = wa.JoinGroupWithInvite(ctx, group, from.ToNonAD(), inv.GetInviteCode(), inv.GetInviteExpiration()); err != nil {
		return group, "", false, err
	}
	name = inv.GetGroupName()
	if info, e := wa.GetGroupInfo(ctx, group); e == nil {
		joined = true
		if info.Name != "" {
			name = info.Name
		}
		setChatName(group.String(), name, true)
	}
	return group, name, joined, nil
}

// ---- business messages ----

// bizBody is a business message taken apart: what it says, the picture or file on top of it, and its buttons.
type bizBody struct {
	text    string
	header  *waE2E.Message
	buttons []msgButton
	masked  bool // the business asked that linked devices do not show it (security codes)
}

func (b bizBody) row() (kind, text string, meta *mediaMeta, thumb, raw []byte) {
	if b.masked {
		return "unsupported", "", &mediaMeta{What: "hidden message"}, nil, nil
	}
	if b.header != nil {
		if kind, text, meta, thumb, raw = extract(b.header); kind == "image" || kind == "video" || kind == "document" {
			meta.Buttons = b.buttons
			return kind, joinLines(text, b.text), meta, thumb, raw
		} else if kind == "location" {
			b.text = joinLines(b.text, text, meta.Addr)
		}
	}
	if b.text == "" {
		return "unsupported", "", &mediaMeta{What: "business message"}, nil, nil
	}
	if len(b.buttons) > 0 {
		return "text", b.text, &mediaMeta{Buttons: b.buttons}, nil, nil
	}
	return "text", b.text, nil, nil, nil
}

// headerOf picks the media on top of a business message, if any.
func headerOf(img *waE2E.ImageMessage, vid *waE2E.VideoMessage, doc *waE2E.DocumentMessage, loc *waE2E.LocationMessage) *waE2E.Message {
	switch {
	case img != nil:
		return &waE2E.Message{ImageMessage: img}
	case vid != nil:
		return &waE2E.Message{VideoMessage: vid}
	case doc != nil:
		return &waE2E.Message{DocumentMessage: doc}
	case loc != nil:
		return &waE2E.Message{LocationMessage: loc}
	}
	return nil
}

func businessBody(m *waE2E.Message) (bizBody, bool) {
	switch {
	case m.GetTemplateMessage() != nil:
		return templateBody(m.GetTemplateMessage()), true
	case m.GetHighlyStructuredMessage() != nil:
		return templateBody(m.GetHighlyStructuredMessage().GetHydratedHsm()), true
	case m.GetInteractiveMessage() != nil:
		return interactiveBody(m.GetInteractiveMessage()), true
	case m.GetButtonsMessage() != nil:
		b := m.GetButtonsMessage()
		out := bizBody{text: joinLines(b.GetText(), b.GetContentText(), b.GetFooterText()), header: headerOf(b.GetImageMessage(), b.GetVideoMessage(), b.GetDocumentMessage(), b.GetLocationMessage())}
		for _, x := range b.GetButtons() {
			if label := x.GetButtonText().GetDisplayText(); label != "" {
				out.buttons = append(out.buttons, msgButton{Label: label})
			} else if btn, ok := flowButton(x.GetNativeFlowInfo().GetParamsJSON()); ok {
				out.buttons = append(out.buttons, btn)
			}
		}
		return out, true
	case m.GetListMessage() != nil:
		l := m.GetListMessage()
		parts := []string{l.GetTitle(), l.GetDescription()}
		for _, s := range l.GetSections() {
			for _, r := range s.GetRows() {
				row := "\u2022 " + r.GetTitle()
				if r.GetDescription() != "" {
					row += " \u2013 " + r.GetDescription()
				}
				parts = append(parts, row)
			}
		}
		return bizBody{text: joinLines(append(parts, l.GetFooterText())...)}, true
	case m.GetProductMessage() != nil:
		p := m.GetProductMessage().GetProduct()
		out := bizBody{text: joinLines(p.GetTitle(), price(p.GetCurrencyCode(), p.GetPriceAmount1000()), p.GetDescription(), m.GetProductMessage().GetBody())}
		if p.GetProductImage() != nil {
			out.header = &waE2E.Message{ImageMessage: p.GetProductImage()}
		}
		if link := webLink(p.GetURL()); link != "" {
			out.buttons = []msgButton{{Label: "View product", URL: link}}
		}
		return out, true
	case m.GetOrderMessage() != nil:
		o := m.GetOrderMessage()
		items := ""
		if n := o.GetItemCount(); n > 0 {
			items = fmt.Sprintf("%d item(s)", n)
		}
		text := joinLines(o.GetOrderTitle(), items, price(o.GetTotalCurrencyCode(), o.GetTotalAmount1000()), o.GetMessage())
		if text != "" {
			text = "\U0001F6D2 " + text
		}
		return bizBody{text: text}, true

	// answers to business messages, given on the phone or by a customer
	case m.GetButtonsResponseMessage().GetSelectedDisplayText() != "":
		return bizBody{text: m.GetButtonsResponseMessage().GetSelectedDisplayText()}, true
	case m.GetTemplateButtonReplyMessage().GetSelectedDisplayText() != "":
		return bizBody{text: m.GetTemplateButtonReplyMessage().GetSelectedDisplayText()}, true
	case m.GetListResponseMessage().GetTitle() != "":
		return bizBody{text: m.GetListResponseMessage().GetTitle()}, true
	case m.GetInteractiveResponseMessage().GetBody().GetText() != "":
		return bizBody{text: m.GetInteractiveResponseMessage().GetBody().GetText()}, true

	// plain words in an unusual wrapping
	case m.GetPollResultSnapshotMessage() != nil || m.GetPollResultSnapshotMessageV3() != nil:
		p := m.GetPollResultSnapshotMessage()
		if p == nil {
			p = m.GetPollResultSnapshotMessageV3()
		}
		parts := []string{"\U0001F4CA " + p.GetName()}
		for _, v := range p.GetPollVotes() {
			parts = append(parts, fmt.Sprintf("%s: %d", v.GetOptionName(), v.GetOptionVoteCount()))
		}
		return bizBody{text: joinLines(parts...)}, true
	case m.GetMusicMessage().GetEmbeddedMusic().GetTitle() != "":
		s := m.GetMusicMessage().GetEmbeddedMusic()
		text := "\U0001F3B5 " + s.GetTitle()
		if s.GetAuthor() != "" {
			text += " \u2014 " + s.GetAuthor()
		}
		return bizBody{text: text}, true
	case len(m.GetRichResponseMessage().GetSubmessages()) > 0:
		var parts []string
		for _, s := range m.GetRichResponseMessage().GetSubmessages() {
			parts = append(parts, s.GetMessageText())
		}
		if text := joinLines(parts...); text != "" {
			return bizBody{text: text}, true
		}
	}
	return bizBody{}, false
}

func templateBody(t *waE2E.TemplateMessage) bizBody {
	if t.GetInteractiveMessageTemplate() != nil {
		return interactiveBody(t.GetInteractiveMessageTemplate())
	}
	h := t.GetHydratedTemplate()
	if h == nil {
		h = t.GetHydratedFourRowTemplate()
	}
	out := bizBody{masked: h.GetMaskLinkedDevices(), text: joinLines(h.GetHydratedTitleText(), h.GetHydratedContentText(), h.GetHydratedFooterText()),
		header: headerOf(h.GetImageMessage(), h.GetVideoMessage(), h.GetDocumentMessage(), h.GetLocationMessage())}
	for _, x := range h.GetHydratedButtons() {
		switch {
		case x.GetUrlButton() != nil:
			u := x.GetUrlButton()
			if code := otpCode(u.GetURL()); code != "" {
				out.buttons = append(out.buttons, msgButton{Label: u.GetDisplayText(), Copy: code})
			} else {
				out.buttons = append(out.buttons, msgButton{Label: u.GetDisplayText(), URL: webLink(u.GetURL())})
			}
		case x.GetCallButton() != nil:
			out.buttons = append(out.buttons, msgButton{Label: x.GetCallButton().GetDisplayText(), Phone: x.GetCallButton().GetPhoneNumber()})
		case x.GetQuickReplyButton() != nil:
			out.buttons = append(out.buttons, msgButton{Label: x.GetQuickReplyButton().GetDisplayText()})
		}
	}
	return out
}

func interactiveBody(m *waE2E.InteractiveMessage) bizBody {
	h := m.GetHeader()
	out := bizBody{text: joinLines(h.GetTitle(), h.GetSubtitle(), m.GetBody().GetText(), m.GetFooter().GetText()),
		header: headerOf(h.GetImageMessage(), h.GetVideoMessage(), h.GetDocumentMessage(), h.GetLocationMessage())}
	for _, x := range m.GetNativeFlowMessage().GetButtons() {
		if btn, ok := flowButton(x.GetButtonParamsJSON()); ok {
			out.buttons = append(out.buttons, btn)
		}
	}
	for _, c := range m.GetCarouselMessage().GetCards() {
		card := interactiveBody(c)
		out.text = joinLines(out.text, card.text)
		out.buttons = append(out.buttons, card.buttons...)
		if out.header == nil {
			out.header = card.header
		}
	}
	return out
}

// flowButton reads the JSON that describes a button of an interactive message.
func flowButton(params string) (msgButton, bool) {
	var p struct {
		Text  string `json:"display_text"`
		Title string `json:"title"`
		URL   string `json:"url"`
		Code  string `json:"copy_code"`
		Phone string `json:"phone_number"`
	}
	if json.Unmarshal([]byte(params), &p) != nil {
		return msgButton{}, false
	}
	b := msgButton{Label: p.Text, URL: webLink(p.URL), Copy: p.Code, Phone: p.Phone}
	if b.Label == "" {
		b.Label = p.Title
	}
	if code := otpCode(p.URL); code != "" {
		b.URL, b.Copy = "", code
	}
	return b, b.Label != ""
}

// otpCode finds the code in WhatsApp's own "copy code" links (https://www.whatsapp.com/otp/...).
func otpCode(link string) string {
	u, err := url.Parse(link)
	if err != nil || (u.Hostname() != "whatsapp.com" && u.Hostname() != "www.whatsapp.com") || !strings.HasPrefix(u.Path, "/otp/") {
		return ""
	}
	if c := u.Query().Get("code"); c != "" {
		return strings.TrimPrefix(c, "otp")
	}
	if code, ok := strings.CutPrefix(u.Path, "/otp/copy/"); ok {
		return code
	}
	return ""
}

func price(currency string, amount1000 int64) string {
	if amount1000 <= 0 {
		return ""
	}
	return strings.TrimSpace(fmt.Sprintf("%s %.2f", currency, float64(amount1000)/1000))
}
