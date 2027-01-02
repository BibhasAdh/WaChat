package main

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"time"

	"go.mau.fi/whatsmeow/appstate"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

func runCommand(ctx context.Context, c command) {
	ctx = withReply(ctx, c.ReplyID) // media sends quote this message when it is set
	reply := func(ok bool, extra map[string]any) {
		m := map[string]any{"type": "reply", "id": c.ID, "ok": ok}
		for k, v := range extra {
			m[k] = v
		}
		emit(m)
	}
	fail := func(err error) { reply(false, map[string]any{"error": err.Error()}) }

	if err := channelRefuses(c); err != nil {
		fail(err)
		return
	}

	switch c.Cmd {
	case "ping":
		reply(true, nil)
	case "chats":
		reply(true, map[string]any{"chats": listChats()})
	case "messages":
		limit := c.Limit
		if limit <= 0 || limit > 500 {
			limit = 100
		}
		msgs := listMessages(c.Chat, limit, c.Before)
		for i := range msgs {
			fillMentionNames(ctx, &msgs[i])
			if msgs[i].Kind == "audio" {
				msgs[i].Transcript, _ = getTranscript(msgs[i].Chat, msgs[i].ID)
			}
		}
		reply(true, map[string]any{"messages": msgs})
	case "group_members":
		jid, err := types.ParseJID(c.Chat)
		if err != nil {
			fail(err)
			return
		}
		info, err := wa.GetGroupInfo(ctx, jid)
		if err != nil {
			fail(err)
			return
		}
		members := []map[string]any{}
		for _, p := range info.Participants {
			if isSelf(p.JID) || isSelf(p.PhoneNumber) || isSelf(p.LID) {
				continue
			}
			name := contactName(ctx, p.JID)
			if name == "" && !p.PhoneNumber.IsEmpty() {
				name = contactName(ctx, p.PhoneNumber)
			}
			members = append(members, map[string]any{"jid": p.JID.ToNonAD().String(), "user": p.JID.User, "phone": p.PhoneNumber.User, "name": name})
		}
		reply(true, map[string]any{"members": members})
	case "avatar":
		p, err := ensureAvatar(ctx, c.Chat)
		if err != nil {
			fail(err)
			return
		}
		reply(true, map[string]any{"path": p})
	case "avatar_full":
		p, err := fullAvatar(ctx, c.Chat)
		if err != nil {
			fail(err)
			return
		}
		reply(true, map[string]any{"path": p})
	case "presence":
		// Only claim to be online while the window is focused, or WhatsApp stops notifying the phone.
		p := types.PresenceUnavailable
		if c.Available {
			p = types.PresenceAvailable
		}
		if err := wa.SendPresence(ctx, p); err != nil {
			fail(err)
			return
		}
		reply(true, nil)
	case "typing":
		jid, err := types.ParseJID(c.Chat)
		if err != nil {
			fail(err)
			return
		}
		st := types.ChatPresence(c.State)
		if st != types.ChatPresenceComposing && st != types.ChatPresencePaused {
			fail(errors.New("bad typing state"))
			return
		}
		media := types.ChatPresenceMediaText
		if c.Key == "audio" {
			media = types.ChatPresenceMediaAudio
		}
		if err := wa.SendChatPresence(ctx, jid, st, media); err != nil {
			fail(err)
			return
		}
		reply(true, nil)
	case "archive_chat", "pin_chat", "mute_chat", "mark_unread":
		if err := flagCommand(ctx, c); err != nil {
			fail(err)
			return
		}
		reply(true, nil)
	case "delete_chat":
		if c.Chat == "" || c.Chat == statusChat {
			fail(errors.New("bad chat"))
			return
		}
		deleteChatLocal(c.Chat)
		reply(true, nil)
	case "edit_msg":
		if err := editMessage(ctx, c.Chat, c.MsgID, c.Text); err != nil {
			fail(err)
			return
		}
		reply(true, nil)
	case "reject_call":
		if err := rejectCall(ctx, c.To, c.MsgID); err != nil {
			fail(err)
			return
		}
		reply(true, nil)
	case "delete_msg":
		if err := deleteMessage(ctx, c.Chat, c.MsgID, c.Value); err != nil {
			fail(err)
			return
		}
		reply(true, nil)
	case "subscribe":
		if jid, err := types.ParseJID(c.Chat); err == nil {
			_ = wa.SubscribePresence(ctx, jid)
		}
		reply(true, nil)
	case "receipts":
		reply(true, map[string]any{"receipts": listReceipts(c.Chat, c.MsgID)})
	case "group_size":
		jid, err := types.ParseJID(c.Chat)
		if err != nil {
			fail(err)
			return
		}
		info, err := wa.GetGroupInfo(ctx, jid)
		if err != nil {
			fail(err)
			return
		}
		others := 0 // everyone except us
		for _, p := range info.Participants {
			if !isSelf(p.JID) && !isSelf(p.PhoneNumber) && !isSelf(p.LID) {
				others++
			}
		}
		reply(true, map[string]any{"n": others})
	case "read":
		marked := markRead(c.Chat)
		reply(true, nil)
		if marked {
			go pushFlags(ctx, false)
		}
		sendReadReceipts(ctx, c.Chat)
	case "settings":
		reply(true, map[string]any{"settings": map[string]any{"send_receipts": getSetting("send_receipts", "1") == "1"}})
	case "set_setting":
		if c.Key != "send_receipts" { // the UI may only change settings we know about
			fail(errors.New("unknown setting"))
			return
		}
		v := "0"
		if c.Value {
			v = "1"
		}
		setSetting(c.Key, v)
		reply(true, nil)
	case "send_voice", "send_voice_opus":
		jid, err := types.ParseJID(c.To)
		if err != nil {
			fail(err)
			return
		}
		send := sendVoice
		if c.Cmd == "send_voice_opus" {
			send = sendVoiceOpus
		}
		m, err := send(ctx, jid, c.Data)
		if err != nil {
			fail(err)
			return
		}
		reply(true, map[string]any{"message": m})
	case "group_info", "group_set", "group_participants", "group_invite", "group_leave", "group_photo":
		res, err := groupCommand(ctx, c)
		if err != nil {
			fail(err)
			return
		}
		if res == nil {
			res = map[string]any{}
		}
		reply(true, res)
	case "dm_info", "dm_block", "dm_disappearing":
		res, err := dmCommand(ctx, c)
		if err != nil {
			fail(err)
			return
		}
		reply(true, res)
	case "transcribe_status":
		ok, why := whisperReady()
		reply(true, map[string]any{"available": ok, "reason": why})
	case "transcribe":
		text, err := transcribe(ctx, c.Chat, c.MsgID, c.Data)
		if err != nil {
			fail(err)
			return
		}
		reply(true, map[string]any{"text": text})
	case "hello": // the UI asks once its listener is up, in case it missed the startup "ready" event
		paired := wa != nil && wa.Store != nil && wa.Store.ID != nil
		reply(true, map[string]any{"paired": paired, "self": selfUsers(), "name": selfName()})
		if png, ok := lastQR.Load().(string); ok && !paired {
			emit(map[string]any{"type": "qr", "png": png})
		}
	case "contacts":
		reply(true, map[string]any{"contacts": listContacts(ctx)})
	case "lookup":
		res, err := lookupPhone(ctx, c.Query)
		if err != nil {
			fail(err)
			return
		}
		reply(true, res)
	case "send_image_data":
		jid, err := types.ParseJID(c.To)
		if err != nil {
			fail(err)
			return
		}
		m, err := sendPastedImage(withOnce(ctx, c.Value), jid, c.Data, c.Text) // Value: for one-time viewing
		if err != nil {
			fail(err)
			return
		}
		reply(true, map[string]any{"message": m})
	case "media":
		p, err := ensureMedia(ctx, c.Chat, c.MsgID)
		if err != nil {
			fail(err)
			return
		}
		reply(true, map[string]any{"path": p})
	case "motion": // the clip of a live photo
		p, err := ensureMotion(ctx, c.Chat, c.MsgID)
		if err != nil {
			fail(err)
			return
		}
		reply(true, map[string]any{"path": p})
	case "channels", "channel_lookup", "channel_open", "channel_follow", "channel_mute":
		res, err := channelCommand(ctx, c)
		if err != nil {
			fail(err)
			return
		}
		reply(true, res)
	case "communities":
		list, err := listCommunities(ctx)
		if err != nil {
			fail(err)
			return
		}
		reply(true, map[string]any{"communities": list})
	case "react":
		jid, err := types.ParseJID(c.Chat)
		if err != nil {
			fail(err)
			return
		}
		if err := sendReaction(ctx, jid, c.MsgID, c.Text); err != nil {
			fail(err)
			return
		}
		reply(true, nil)
	case "send_poll":
		jid, err := types.ParseJID(c.To)
		if err != nil {
			fail(err)
			return
		}
		m, err := sendPoll(ctx, jid, c.Text, c.Options, c.Value)
		if err != nil {
			fail(err)
			return
		}
		reply(true, map[string]any{"message": m})
	case "vote_poll":
		jid, err := types.ParseJID(c.Chat)
		if err != nil {
			fail(err)
			return
		}
		idx, err := sendVote(ctx, jid, c.MsgID, c.Options)
		if err != nil {
			fail(err)
			return
		}
		reply(true, map[string]any{"options": idx})
	case "forward":
		to, err := types.ParseJID(c.To)
		if err != nil {
			fail(err)
			return
		}
		m, err := forwardMessage(ctx, c.Chat, c.MsgID, to)
		if err != nil {
			fail(err)
			return
		}
		fillMentionNames(ctx, &m)
		reply(true, map[string]any{"message": m})
	case "join_group":
		group, name, joined, err := joinFromInvite(ctx, c.Chat, c.MsgID)
		if err != nil {
			fail(err)
			return
		}
		reply(true, map[string]any{"jid": group.String(), "name": name, "joined": joined})
	case "search_msgs":
		reply(true, map[string]any{"hits": searchMessages(c.Chat, c.Query, 500)})
	case "search_all": // Value: in channels instead of chats
		reply(true, map[string]any{"hits": searchEverywhere(ctx, c.Query, c.Value, 50)})
	case "stories":
		reply(true, map[string]any{"groups": listStories(ctx)})
	case "stats":
		reply(true, homeStats())
	case "load_older":
		if err := requestOlder(ctx, c.Chat); err != nil {
			fail(err)
			return
		}
		reply(true, nil)
	case "save_media":
		if err := saveMedia(ctx, c.Chat, c.MsgID, c.Path, c.Key == "motion"); err != nil {
			fail(err)
			return
		}
		reply(true, nil)
	case "send_file", "send_sticker":
		jid, err := types.ParseJID(c.To)
		if err != nil {
			fail(err)
			return
		}
		var m msgRow
		if c.Cmd == "send_file" {
			m, err = sendFile(withOnce(withProgress(ctx, c.ID), c.Value), jid, c.Path, c.Text)
		} else {
			m, err = sendSticker(ctx, jid, c.Path)
		}
		if err != nil {
			fail(err)
			return
		}
		reply(true, map[string]any{"message": m})
	case "send_location", "send_contacts", "send_video_note":
		jid, err := types.ParseJID(c.To)
		if err != nil {
			fail(err)
			return
		}
		var m msgRow
		switch c.Cmd {
		case "send_contacts":
			m, err = sendContacts(ctx, jid, c.JIDs)
		case "send_video_note":
			m, err = sendVideoNote(ctx, jid, c.Data, c.Thumb, c.Seconds)
		default: // Text: its name, Query: its address
			var msg *waE2E.Message
			if msg, err = locationMessage(c.Lat, c.Lng, c.Text, c.Query); err == nil {
				m, err = sendContent(ctx, jid, msg)
			}
		}
		if err != nil {
			fail(err)
			return
		}
		reply(true, map[string]any{"message": m})
	case "find_places":
		list, err := findPlaces(ctx, c.Query)
		if err != nil {
			fail(err)
			return
		}
		reply(true, map[string]any{"places": list})
	case "export_chat":
		res, err := exportChat(ctx, c.Chat, c.Path, c.Key)
		if err != nil {
			fail(err)
			return
		}
		reply(true, map[string]any{"result": res})
	case "send_gif":
		jid, err := types.ParseJID(c.To)
		if err != nil {
			fail(err)
			return
		}
		m, err := sendGif(ctx, jid, c.URL)
		if err != nil {
			fail(err)
			return
		}
		reply(true, map[string]any{"message": m})
	case "my_photo":
		// Change (Path) or remove (empty Path) your own profile picture.
		if wa.Store.ID == nil {
			fail(errors.New("not logged in"))
			return
		}
		self := wa.Store.ID.ToNonAD()
		var jpg []byte
		if c.Path != "" {
			var perr error
			if jpg, perr = squareJPEG(c.Path); perr != nil {
				fail(perr)
				return
			}
		}
		if _, perr := wa.SetGroupPhoto(ctx, self, jpg); perr != nil {
			fail(perr)
			return
		}
		staleAvatar(self.String())
		emit(map[string]any{"type": "avatar_changed", "jid": self.String()})
		reply(true, nil)
	case "stickers":
		list := listStickers()
		reply(true, map[string]any{"stickers": list})
		go prewarmStickers(context.Background(), list[:min(len(list), 30)]) // newest first, capped
	case "add_sticker":
		dst, err := addSticker(c.Path)
		if err != nil {
			fail(err)
			return
		}
		reply(true, map[string]any{"stickers": listStickers()})
		go prewarmStickers(context.Background(), []string{dst})
	case "add_sticker_data":
		// A sticker the UI made itself (from a photo or a GIF), sent as base64 WebP.
		data, derr := base64.StdEncoding.DecodeString(c.Data)
		if derr != nil {
			fail(derr)
			return
		}
		dst, err := addStickerBytes(data)
		if err != nil {
			fail(err)
			return
		}
		reply(true, map[string]any{"stickers": listStickers()})
		go prewarmStickers(context.Background(), []string{dst})
	case "remove_sticker":
		if err := removeSticker(c.Path); err != nil {
			fail(err)
			return
		}
		reply(true, map[string]any{"stickers": listStickers()})
	case "save_sticker":
		p, err := ensureMedia(ctx, c.Chat, c.MsgID)
		dst := ""
		if err == nil {
			dst, err = addSticker(p)
		}
		if err != nil {
			fail(err)
			return
		}
		reply(true, map[string]any{"stickers": listStickers()})
		go prewarmStickers(context.Background(), []string{dst})
	case "save_file":
		p, err := ensureMedia(ctx, c.Chat, c.MsgID)
		if err != nil {
			fail(err)
			return
		}
		dst, err := saveToDownloads(p, c.Text)
		if err != nil {
			fail(err)
			return
		}
		reply(true, map[string]any{"path": dst})
	case "send_text":
		jid, err := types.ParseJID(c.To)
		if err != nil {
			fail(err)
			return
		}
		m, err := sendText(ctx, jid, c.Text, c.ReplyID, validMentions(c.Mentions), c.URL, wa.GenerateMessageID())
		if err != nil {
			fail(err)
			return
		}
		reply(true, map[string]any{"msg_id": m.ID, "ts": m.TS})
	case "link_preview":
		p, err := previewFor(ctx, c.URL)
		if err != nil {
			fail(err)
			return
		}
		reply(true, map[string]any{"preview": p, "thumb": jpegURI(p.thumb)})
	case "star":
		if err := starMessages(c.Chat, c.IDs, c.Value, time.Now()); err != nil {
			fail(err)
			return
		}
		reply(true, nil)
		pushStars(ctx)
	case "starred": // Chat: empty for all
		reply(true, map[string]any{"messages": starredMessages(ctx, c.Chat, 500)})
	case "pinned_msgs":
		reply(true, map[string]any{"messages": pinnedMessages(ctx, c.Chat, time.Now())})
	case "pin_msg": // Seconds: for how long, 0 to unpin
		if err := pinMessage(ctx, c.Chat, c.MsgID, c.Seconds); err != nil {
			fail(err)
			return
		}
		reply(true, nil)
	case "storage":
		list, err := storageByChat()
		if err != nil {
			fail(err)
			return
		}
		reply(true, map[string]any{"chats": list})
	case "clear_storage": // Value: all chats
		freed, err := clearStorage(c.Chat, c.Value)
		if err != nil {
			fail(err)
			return
		}
		reply(true, map[string]any{"bytes": freed})
	case "gallery":
		list, err := galleryPage(ctx, c.Chat, c.Key, c.Offset, c.Limit)
		if err != nil {
			fail(err)
			return
		}
		reply(true, map[string]any{"messages": list})
	case "read_image":
		data, mime, err := readImage(c.Path)
		if err != nil {
			fail(err)
			return
		}
		reply(true, map[string]any{"data": data, "mime": mime})
	case "schedule_add", "schedule_list", "schedule_cancel", "schedule_now":
		res, err := scheduleCommand(ctx, c)
		if err != nil {
			fail(err)
			return
		}
		reply(true, res)
	case "story_audience":
		p, err := wa.GetStatusPrivacy(ctx)
		if err != nil || len(p) == 0 {
			reply(false, map[string]any{"error": "could not ask WhatsApp who can see your stories"})
			return
		}
		reply(true, map[string]any{"text": storyAudience(p[0])})
	case "post_story":
		m, err := postTextStory(ctx, c.Text, c.Key)
		if err != nil {
			fail(err)
			return
		}
		reply(true, map[string]any{"message": m})
	case "story_reply":
		m, err := answerStory(ctx, c.MsgID, c.Text)
		if err != nil {
			fail(err)
			return
		}
		reply(true, map[string]any{"message": m})
	case "forget_everything":
		if err := forgetEverything(ctx); err != nil {
			fail(err)
			return
		}
		reply(true, nil)
	default:
		reply(false, map[string]any{"error": "unknown cmd: " + c.Cmd})
	}
}

func emitMessage(m msgRow) {
	if m.ThumbURI == "" {
		m.ThumbURI = jpegURI(m.thumb)
	}
	emit(struct {
		Type string `json:"type"`
		msgRow
	}{"message", m})
}

// contextField finds the part of a message that carries its context (what it replies to, whom it tags, whether it was
// forwarded). Nearly every kind has one, always under the same name.
func contextField(m *waE2E.Message) (part protoreflect.Message, field protoreflect.FieldDescriptor) {
	m.ProtoReflect().Range(func(fd protoreflect.FieldDescriptor, v protoreflect.Value) bool {
		if fd.Message() == nil {
			return true
		}
		if f := fd.Message().Fields().ByName("contextInfo"); f != nil {
			part, field = v.Message(), f
			return false
		}
		return true
	})
	return part, field
}

// contextOf returns the context of a message, or nil if it has none.
func contextOf(m *waE2E.Message) *waE2E.ContextInfo {
	part, field := contextField(m)
	if field == nil || !part.Has(field) {
		return nil
	}
	ci, _ := part.Get(field).Message().Interface().(*waE2E.ContextInfo)
	return ci
}

// replyOf extracts the quoted-message preview from an incoming message, if it is a reply.
func replyOf(m *waE2E.Message) *replyInfo {
	ci := contextOf(m)
	if ci == nil || ci.GetStanzaID() == "" {
		return nil
	}
	r := &replyInfo{ID: ci.GetStanzaID(), Sender: ci.GetParticipant(), Story: ci.GetRemoteJID() == statusChat}
	if q := ci.GetQuotedMessage(); q != nil {
		r.Kind, r.Text, _, _, _ = extract(q)
	}
	return r
}

// ownParticipant is how our own JID appears as a quoted author in this chat (LID or phone number).
func ownParticipant(ctx context.Context, chat types.JID) string {
	if wa.Store.ID == nil {
		return ""
	}
	if chat.Server == types.GroupServer && !wa.Store.LID.IsEmpty() {
		if info, err := wa.GetGroupInfo(ctx, chat); err == nil && info.AddressingMode == types.AddressingModeLID {
			return wa.Store.LID.ToNonAD().String()
		}
	}
	return wa.Store.ID.ToNonAD().String()
}

func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// validMentions keeps only well-formed JIDs, capped so a message cannot tag the whole world.
func validMentions(in []string) []string {
	var out []string
	for _, s := range in {
		j, err := types.ParseJID(s)
		if err != nil || len(out) >= 50 {
			continue
		}
		// Only people: phone-number or hidden-ID users with a numeric user part.
		if (j.Server != types.DefaultUserServer && j.Server != types.HiddenUserServer) || !allDigits(j.User) {
			continue
		}
		out = append(out, j.ToNonAD().String())
	}
	return out
}

// buildText makes a text message, optionally quoting a stored message and/or tagging people.
func buildText(ctx context.Context, chat types.JID, text, quotedID string, mentions []string) (*waE2E.Message, *replyInfo) {
	ci := &waE2E.ContextInfo{MentionedJID: mentions}
	info := addQuote(ctx, ci, chat, quotedID)
	if info == nil && len(mentions) == 0 {
		return &waE2E.Message{Conversation: proto.String(text)}, nil // plain text needs no context
	}
	return &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{Text: proto.String(text), ContextInfo: ci}}, info
}

// sendText sends a text message and stores it. url: the link in it to show a preview of, if one was made.
func sendText(ctx context.Context, to types.JID, text, replyID string, mentions []string, url string, id types.MessageID) (msgRow, error) {
	msg, quote := buildText(ctx, to, text, replyID, mentions)
	if url != "" && to.Server != types.NewsletterServer {
		msg = addPreview(msg, text, cachedPreview(url))
	}
	resp, err := sendMsgID(ctx, to, msg, id)
	if err != nil {
		return msgRow{}, err
	}
	m := msgRow{ID: resp.ID, Chat: to.String(), FromMe: true, IsGroup: to.Server == types.GroupServer, TS: resp.Timestamp.Unix(), Kind: "text", Text: text,
		Reply: quote, Mentions: mentions, ServerID: resp.ServerID}
	m.Media, m.thumb = textExtras(msg.GetExtendedTextMessage())
	if wa.Store.ID != nil {
		m.Sender = wa.Store.ID.String()
	}
	_, _ = saveMessage(m)
	return m, nil
}

// addQuote makes ci quote a stored message (so the recipient sees it as a reply). It returns nil when there
// is nothing to quote: no id given, or the message is not in the local store.
func addQuote(ctx context.Context, ci *waE2E.ContextInfo, chat types.JID, quotedID string) *replyInfo {
	var info *replyInfo
	if quotedID != "" {
		if kind, qtext, sender, fromMe, raw, err := getQuoted(chat.String(), quotedID); err == nil {
			participant := sender
			if j, err := types.ParseJID(sender); err == nil {
				participant = j.ToNonAD().String()
			}
			if fromMe {
				participant = ownParticipant(ctx, chat)
			}
			text := qtext
			if text == "" { // the recipient should see what it was, even if we cannot pass on the original
				text = preview(msgRow{Kind: kind})
			}
			quoted, _ := storedContent(kind, text, raw) // with the original media the recipient sees its thumbnail
			ci.StanzaID, ci.Participant, ci.QuotedMessage = proto.String(quotedID), proto.String(participant), quoted
			info = &replyInfo{ID: quotedID, Sender: participant, Kind: kind, Text: qtext}
		}
	}
	return info
}

// mentionsOf lists the JIDs a message tags.
func mentionsOf(m *waE2E.Message) []string {
	if ci := contextOf(m); ci != nil {
		return ci.GetMentionedJID()
	}
	return nil
}

// fillMentionNames resolves tagged people to saved-contact names for the UI.
func fillMentionNames(ctx context.Context, m *msgRow) {
	if len(m.Mentions) == 0 {
		return
	}
	m.MentionNames = map[string]string{}
	for _, s := range m.Mentions {
		j, err := types.ParseJID(s)
		if err != nil || isSelf(j) {
			continue
		}
		if n := contactName(ctx, j); n != "" {
			m.MentionNames[j.User] = n
		}
	}
}

// extract returns the displayable kind, caption/text and media info. An empty kind means
// "not a chat message" (reactions, protocol/key-distribution messages and so on, see silentFields) and is dropped.
func extract(m *waE2E.Message) (kind, text string, meta *mediaMeta, thumb, raw []byte) {
	mk := func(sub proto.Message) []byte { b, _ := proto.Marshal(sub); return b }
	switch {
	case m.GetConversation() != "":
		return "text", m.GetConversation(), nil, nil, nil
	case m.GetExtendedTextMessage() != nil:
		meta, thumb = textExtras(m.GetExtendedTextMessage())
		return "text", m.GetExtendedTextMessage().GetText(), meta, thumb, nil
	case pollOf(m) != nil:
		p := pollOf(m)
		var opts []string
		for _, o := range p.GetOptions() {
			opts = append(opts, o.GetOptionName())
		}
		return "poll", p.GetName(), &mediaMeta{Options: opts, Multi: p.GetSelectableOptionsCount() != 1}, nil, nil
	case m.GetStickerMessage() != nil:
		s := m.GetStickerMessage()
		return "sticker", "", &mediaMeta{Mime: s.GetMimetype(), W: int(s.GetWidth()), H: int(s.GetHeight()), Anim: s.GetIsAnimated(), Size: s.GetFileLength()}, nil, mk(s)
	case m.GetImageMessage() != nil:
		i := m.GetImageMessage()
		return "image", i.GetCaption(), &mediaMeta{Mime: i.GetMimetype(), W: int(i.GetWidth()), H: int(i.GetHeight()), Size: i.GetFileLength()}, i.GetJPEGThumbnail(), mk(i)
	case m.GetVideoMessage() != nil || m.GetPtvMessage() != nil:
		v, note := m.GetVideoMessage(), false
		if v == nil {
			v, note = m.GetPtvMessage(), true
		}
		return "video", v.GetCaption(), &mediaMeta{Mime: v.GetMimetype(), W: int(v.GetWidth()), H: int(v.GetHeight()), Dur: int(v.GetSeconds()), Gif: v.GetGifPlayback(), Size: v.GetFileLength(), Note: note}, v.GetJPEGThumbnail(), mk(v)
	case m.GetAudioMessage() != nil:
		a := m.GetAudioMessage()
		return "audio", "", &mediaMeta{Mime: a.GetMimetype(), Dur: int(a.GetSeconds()), Size: a.GetFileLength()}, nil, mk(a)
	case m.GetDocumentMessage() != nil:
		d := m.GetDocumentMessage()
		return "document", d.GetCaption(), &mediaMeta{Mime: d.GetMimetype(), Name: d.GetFileName(), Size: d.GetFileLength()}, d.GetJPEGThumbnail(), mk(d)
	}
	return extractOther(m)
}

// resolveName fills in a chat's display name from group info, saved contacts or the sender's push name.
func resolveName(ctx context.Context, chat types.JID, pushName string, fromMe bool) {
	key := chat.String()
	if chatName(key) != "" {
		return
	}
	name := ""
	if chat.Server == types.GroupServer {
		if info, err := wa.GetGroupInfo(ctx, chat); err == nil {
			name = info.Name
		}
	} else if chat.Server == types.NewsletterServer {
		if info, err := wa.GetNewsletterInfo(ctx, chat); err == nil && info != nil {
			name = info.ThreadMeta.Name.Text
		}
	} else {
		name = contactName(ctx, chat)
		if name == "" && !fromMe {
			name = pushName
		}
	}
	if setChatName(key, name, false) {
		emit(map[string]any{"type": "chat_name", "jid": key, "name": name})
	}
}

func contactName(ctx context.Context, jid types.JID) string {
	if wa == nil || wa.Store == nil {
		return ""
	}
	try := func(j types.JID) string {
		ci, err := wa.Store.Contacts.GetContact(ctx, j)
		if err != nil || !ci.Found {
			return ""
		}
		for _, n := range []string{ci.FullName, ci.FirstName, ci.BusinessName, ci.PushName} {
			if n != "" {
				return n
			}
		}
		return ""
	}
	if n := try(jid); n != "" {
		return n
	}
	if jid.Server == types.HiddenUserServer {
		if pn, err := wa.Store.LIDs.GetPNForLID(ctx, jid); err == nil && !pn.IsEmpty() {
			return try(pn)
		}
	}
	return ""
}

// syncGroupNames refreshes names of all joined groups once we are online.
func syncGroupNames(ctx context.Context) {
	groups, err := wa.GetJoinedGroups(ctx)
	if err != nil {
		return
	}
	for _, g := range groups {
		if setChatName(g.JID.String(), g.Name, true) {
			emit(map[string]any{"type": "chat_name", "jid": g.JID.String(), "name": g.Name})
		}
	}
}

func handleEvent(ctx context.Context, evt any) {
	switch v := evt.(type) {
	case *events.Connected:
		emit(map[string]any{"type": "connected", "name": selfName()})
		go syncGroupNames(ctx)
		go syncChannels(ctx)
		go func() { // the phone-number <-> @lid map can fill in after startup
			if gone := mergeTwinChats(ctx); len(gone) > 0 {
				moved := map[string]string{}
				for _, pn := range gone {
					moved[pn] = canonString(ctx, pn)
				}
				emit(map[string]any{"type": "chats_merged", "gone": gone, "moved": moved})
			}
		}()
	case *events.Disconnected:
		emit(map[string]any{"type": "disconnected"})
	case *events.PairSuccess:
		emit(map[string]any{"type": "paired", "jid": v.ID.String(), "self": selfUsers(), "name": selfName()})
	case *events.LoggedOut:
		emit(map[string]any{"type": "logged_out"})
	case *events.Contact:
		if name := v.Action.GetFullName(); name != "" && setChatName(v.JID.String(), name, true) {
			emit(map[string]any{"type": "chat_name", "jid": v.JID.String(), "name": name})
		}
	case *events.PushName:
		if setChatName(v.JID.String(), v.NewPushName, false) {
			emit(map[string]any{"type": "chat_name", "jid": v.JID.String(), "name": v.NewPushName})
		}
	case *events.HistorySync:
		handleHistory(v)
	case *events.Receipt:
		handleReceipt(v)
	case *events.MarkChatAsRead:
		handleMarkRead(ctx, v)
	case *events.Mute:
		handlePhoneFlag(ctx, v.JID, flagMute, muteValue(v.Action), v.Timestamp)
	case *events.Pin:
		handlePhoneFlag(ctx, v.JID, flagPin, onOff(v.Action.GetPinned(), max(1, v.Timestamp.Unix())), v.Timestamp)
	case *events.Archive:
		handlePhoneFlag(ctx, v.JID, flagArchive, onOff(v.Action.GetArchived(), 1), v.Timestamp)
	case *events.Star:
		handlePhoneStar(ctx, v)
	case *events.AppStateSyncComplete:
		if v.Name == appstate.WAPatchRegularLow || v.Name == appstate.WAPatchRegularHigh {
			retakePhoneFlags(ctx)
		}
	case *events.OfflineSyncCompleted: // by now we know what the phone did while we were away
		go func() {
			pushFlags(ctx, false)
			pushStars(ctx)
		}()
	case *events.Picture:
		handlePicture(v)
	case *events.ChatPresence:
		if ev, ok := typingEvent(v); ok {
			emit(ev)
		}
	case *events.NewsletterJoin:
		c := channelFrom(&v.NewsletterMetadata)
		saveChannel(c)
		channelsChanged()
	case *events.NewsletterLeave:
		forgetChannel(v.ID.String())
		channelsChanged()
	case *events.NewsletterMuteChange:
		_, _ = db.Exec(`UPDATE channels SET muted=? WHERE jid=?`, v.Mute != types.NewsletterMuteOff, v.ID.String())
		channelsChanged()
	case *events.NewsletterLiveUpdate:
		updateStats(v.JID.String(), v.Messages)
	case *events.Message:
		if v.Info.Chat.Server == types.NewsletterServer {
			handleChannelMessage(ctx, v)
			return
		}
		if handleReaction(ctx, v) || handlePollVote(ctx, v) {
			return
		}
		if handleRevoke(v.Message, v.Info.Chat) {
			return
		}
		if handleEdit(v.Message, canonJID(ctx, v.Info.Chat), v.Info.IsFromMe) {
			return
		}
		if v.Info.Chat == types.StatusBroadcastJID {
			handleStory(ctx, v)
			return
		}
		chat := canonJID(ctx, v.Info.Chat).String()
		if handlePin(v, chat) {
			return
		}
		if id, ok := takeMotion(ctx, v, chat); ok {
			if _, err := storedMotion(ctx, chat, id); err == nil { // otherwise the image is still on its way
				emit(map[string]any{"type": "motion", "chat": chat, "id": id})
			}
			return
		}
		m, ok := rowFromEvent(v)
		if !ok {
			return
		}
		isNew, err := saveMessage(m)
		if err != nil || !isNew {
			return
		}
		fillMentionNames(ctx, &m)
		one := []msgRow{m}
		attachMotion(ctx, m.Chat, one)
		m = one[0]
		takePhoneFlags(ctx)
		emitMessage(m)
		// Looking up a name can take a network round trip. Do it after the message went out, so a slow lookup
		// never holds back the messages behind it.
		go resolveName(ctx, v.Info.Chat, v.Info.PushName, v.Info.IsFromMe)
	case *events.UndecryptableMessage:
		handleUnavailable(ctx, v)
	default:
		handleCall(ctx, evt)
	}
}

// selfUsers lists the user parts that identify us (phone number and LID) so the UI can label our own quotes.
func selfUsers() []string {
	var out []string
	if wa == nil || wa.Store == nil {
		return out
	}
	if wa.Store.ID != nil {
		out = append(out, wa.Store.ID.User)
	}
	if !wa.Store.LID.IsEmpty() {
		out = append(out, wa.Store.LID.User)
	}
	return out
}

func isSelf(j types.JID) bool {
	if j.IsEmpty() {
		return false
	}
	for _, u := range selfUsers() {
		if j.User == u {
			return true
		}
	}
	return false
}

// handleReceipt records delivered/read receipts for messages we sent and tells the UI the new totals.
func handleReceipt(v *events.Receipt) {
	if v.IsFromMe || isSelf(v.Sender) {
		handleOwnReceipt(context.Background(), v)
		return
	}
	var typ string
	switch v.Type {
	case types.ReceiptTypeDelivered:
		typ = "delivered"
	case types.ReceiptTypeRead, types.ReceiptTypePlayed:
		typ = "read"
	default:
		return // retry, etc.
	}
	chat := v.Chat.String()
	user := v.Sender.ToNonAD().String()
	if !v.IsGroup {
		user = v.Chat.ToNonAD().String()
	}
	updates := []map[string]any{}
	for _, id := range v.MessageIDs {
		saveReceipt(chat, id, user, typ, v.Timestamp.Unix())
		d, r := receiptCounts(chat, id)
		updates = append(updates, map[string]any{"id": id, "dlv": d, "rd": r})
	}
	emit(map[string]any{"type": "receipt", "chat": chat, "updates": updates})
}

// typingEvent turns a chat-state update into a UI event. Our own other devices are ignored.
// In a DM the "user" is the chat itself, which avoids phone-number/LID mismatches.
func typingEvent(v *events.ChatPresence) (map[string]any, bool) {
	if v.IsFromMe || isSelf(v.Sender) {
		return nil, false
	}
	state := "paused"
	if v.State == types.ChatPresenceComposing {
		state = "composing"
	}
	user := v.Chat.ToNonAD().String()
	if v.IsGroup {
		user = v.Sender.ToNonAD().String()
	}
	media := ""
	if v.Media == types.ChatPresenceMediaAudio {
		media = "audio"
	}
	return map[string]any{"type": "typing", "chat": v.Chat.String(), "user": user, "state": state, "media": media}, true
}

// sendReadReceipts tells WhatsApp which of this chat's incoming messages the user has now seen.
// Messages are only marked handled after the receipt went out, so an offline moment is retried on
// the next call. With the setting off they are marked handled without sending, so switching it back
// on never reveals what was read while it was off.
func sendReadReceipts(ctx context.Context, chat string) {
	batches := unseenBatches(chat)
	if len(batches) == 0 {
		return
	}
	if getSetting("send_receipts", "1") != "1" {
		for _, b := range batches {
			markSeen(chat, b.IDs)
		}
		return
	}
	chatJID, err := types.ParseJID(chat)
	if err != nil || wa == nil {
		return
	}
	for _, b := range batches {
		sender := chatJID // DMs: the contact is the chat
		if chatJID.Server == types.GroupServer {
			if sender, err = types.ParseJID(b.Sender); err != nil {
				continue
			}
			sender = sender.ToNonAD()
		} else if chatJID.Server == types.NewsletterServer {
			sender = types.EmptyJID // posts have no author
		}
		ids := make([]types.MessageID, len(b.IDs))
		copy(ids, b.IDs)
		if err := wa.MarkRead(ctx, ids, time.Unix(b.TS, 0), chatJID, sender); err != nil {
			fmt.Fprintln(os.Stderr, "mark read:", err)
			continue
		}
		markSeen(chat, b.IDs)
	}
}

// selfName is the profile name set on the phone, as WhatsApp reports it ("" until known).
func selfName() string {
	if wa == nil || wa.Store == nil {
		return ""
	}
	return wa.Store.PushName
}

// rowFromEvent turns a decoded WhatsApp message into the row we cache. ok=false for kinds we do not show.
func rowFromEvent(v *events.Message) (msgRow, bool) {
	kind, text, meta, thumb, raw := extract(v.Message)
	// One-time photos/videos/voice notes are meant to be seen once, on the phone. Keep only a
	// placeholder: no thumbnail and no download info, so the picture can never be opened or saved here.
	if v.IsViewOnce && (kind == "image" || kind == "video" || kind == "audio") {
		mime := ""
		if meta != nil {
			mime = meta.Mime
		}
		kind, text, meta, thumb, raw = "viewonce", "", &mediaMeta{Mime: mime}, nil, nil
	}
	if kind == "" {
		return msgRow{}, false
	}
	m := msgRow{
		ServerID: v.Info.ServerID,
		ID:       v.Info.ID, Chat: canonJID(context.Background(), v.Info.Chat).String(), Sender: v.Info.Sender.String(),
		PushName: v.Info.PushName, FromMe: v.Info.IsFromMe, IsGroup: v.Info.IsGroup,
		TS: v.Info.Timestamp.Unix(), Kind: kind, Text: text, Media: meta, thumb: thumb, raw: raw, Reply: replyOf(v.Message), Mentions: mentionsOf(v.Message),
	}
	ci := contextOf(v.Message)
	if ci.GetIsForwarded() {
		m.Forwarded = max(1, int(ci.GetForwardingScore()))
	}
	if !v.Info.IsGroup && v.Info.Chat.Server != types.NewsletterServer && ci != nil {
		noteEphemeral(v.Info.Chat.String(), ci.GetExpiration())
	}
	return m, true
}
