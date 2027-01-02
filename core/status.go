package main

import (
	"context"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"time"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

// Posting stories and answering other people's. Photos and videos are posted with the ordinary send commands, addressed
// to status@broadcast. Who can see a story follows the setting on your phone.

const maxStoryText = 700

var hexColor = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

func argb(color string) uint32 {
	n, _ := strconv.ParseUint(strings.TrimPrefix(color, "#"), 16, 32)
	return 0xff000000 | uint32(n)
}

// storyMessage is a text story on a coloured background.
func storyMessage(text, color string) (*waE2E.Message, error) {
	text = strings.TrimSpace(text)
	if text == "" || len([]rune(text)) > maxStoryText {
		return nil, errors.New("a story needs a text of up to 700 characters")
	}
	if !hexColor.MatchString(color) {
		return nil, errors.New("bad colour")
	}
	return &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{Text: proto.String(text), BackgroundArgb: proto.Uint32(argb(color)),
		TextArgb: proto.Uint32(0xffffffff), Font: waE2E.ExtendedTextMessage_SYSTEM.Enum()}}, nil
}

func postTextStory(ctx context.Context, text, color string) (msgRow, error) {
	msg, err := storyMessage(text, color)
	if err != nil {
		return msgRow{}, err
	}
	resp, err := sendMsg(ctx, types.StatusBroadcastJID, msg)
	if err != nil {
		return msgRow{}, err
	}
	m := msgRow{ID: resp.ID, Chat: statusChat, FromMe: true, TS: resp.Timestamp.Unix()}
	if wa.Store.ID != nil {
		m.Sender = wa.Store.ID.ToNonAD().String()
	}
	m.Kind, m.Text, m.Media, _, _ = extract(msg)
	_, err = saveMessage(m)
	return m, err
}

// storyAudience says in words who will see your next story.
func storyAudience(p types.StatusPrivacy) string {
	n := strconv.Itoa(len(p.List))
	switch p.Type {
	case types.StatusPrivacyTypeWhitelist:
		return "Only the " + n + " people you chose on your phone"
	case types.StatusPrivacyTypeBlacklist:
		return "Your contacts, except the " + n + " you left out on your phone"
	}
	return "Your contacts"
}

// storyReply builds an answer to a story. It goes to the person's own chat and quotes the story.
func storyReply(story msgRow, text string) (*waE2E.Message, *replyInfo, types.JID, error) {
	var none types.JID
	if text = strings.TrimSpace(text); text == "" {
		return nil, nil, none, errors.New("write something first")
	}
	poster, err := types.ParseJID(story.Sender)
	if err != nil {
		return nil, nil, none, err
	}
	poster = poster.ToNonAD()
	shown := story.Text
	if shown == "" {
		shown = preview(story)
	}
	quoted, _ := storedContent(story.Kind, shown, story.raw)
	ci := &waE2E.ContextInfo{StanzaID: proto.String(story.ID), Participant: proto.String(poster.String()), RemoteJID: proto.String(statusChat), QuotedMessage: quoted}
	return &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{Text: proto.String(text), ContextInfo: ci}},
		&replyInfo{ID: story.ID, Sender: poster.String(), Kind: story.Kind, Text: story.Text, Story: true}, poster, nil
}

func answerStory(ctx context.Context, id, text string) (msgRow, error) {
	story, err := forwardSource(statusChat, id)
	if err != nil {
		return msgRow{}, errors.New("that story is gone")
	}
	if story.FromMe {
		return msgRow{}, errors.New("this is your own story")
	}
	if time.Since(time.Unix(story.TS, 0)) > storyTTL {
		return msgRow{}, errors.New("that story has expired")
	}
	msg, quote, to, err := storyReply(story, text)
	if err != nil {
		return msgRow{}, err
	}
	to = canonJID(ctx, to)
	resp, err := sendMsg(ctx, to, msg)
	if err != nil {
		return msgRow{}, err
	}
	m := msgRow{ID: resp.ID, Chat: to.String(), FromMe: true, TS: resp.Timestamp.Unix(), Kind: "text", Text: strings.TrimSpace(text), Reply: quote}
	if wa.Store.ID != nil {
		m.Sender = wa.Store.ID.String()
	}
	_, err = saveMessage(m)
	return m, err
}
