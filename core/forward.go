package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// Forwarding. A photo or file that was sent recently is still on WhatsApp's servers, so the copy just points at it and
// goes out at once. Older ones may be gone there and are uploaded again from the local file.

const mediaReuse = 7 * 24 * time.Hour

// forwardSource loads everything we know about a stored message.
func forwardSource(chat, id string) (m msgRow, err error) {
	var meta, mentions sql.NullString
	if db.QueryRow(`SELECT id,chat,sender,from_me,ts,kind,text,meta,raw,thumb,mentions,fwd FROM messages WHERE chat=? AND id=?`, chat, id).
		Scan(&m.ID, &m.Chat, &m.Sender, &m.FromMe, &m.TS, &m.Kind, &m.Text, &meta, &m.raw, &m.thumb, &mentions, &m.Forwarded) != nil {
		return m, errors.New("that message is not stored here")
	}
	m.Media = &mediaMeta{}
	_ = json.Unmarshal([]byte(meta.String), m.Media)
	_ = json.Unmarshal([]byte(mentions.String), &m.Mentions)
	return m, nil
}

// wrapMedia puts a media part into a message.
func wrapMedia(file whatsmeow.DownloadableMessage) *waE2E.Message {
	switch v := file.(type) {
	case *waE2E.ImageMessage:
		return &waE2E.Message{ImageMessage: v}
	case *waE2E.VideoMessage:
		return &waE2E.Message{VideoMessage: v}
	case *waE2E.StickerMessage:
		return &waE2E.Message{StickerMessage: v}
	case *waE2E.AudioMessage:
		return &waE2E.Message{AudioMessage: v}
	case *waE2E.DocumentMessage:
		return &waE2E.Message{DocumentMessage: v}
	}
	return nil
}

// storedContent rebuilds the content of a stored message. file is its media part, if it has one.
func storedContent(kind, text string, raw []byte) (msg *waE2E.Message, file whatsmeow.DownloadableMessage) {
	if len(raw) > 0 {
		if kind == "location" || kind == "contact" || kind == "invite" { // these are stored whole
			msg = &waE2E.Message{}
			if proto.Unmarshal(raw, msg) == nil {
				return msg, nil
			}
		} else if f, err := downloadable(kind, raw); err == nil {
			return wrapMedia(f), f
		}
	}
	return &waE2E.Message{Conversation: proto.String(text)}, nil
}

// forwardScore counts the hops. What you wrote yourself and forward on is not marked as forwarded.
func forwardScore(src msgRow) int {
	if src.FromMe {
		return src.Forwarded
	}
	return src.Forwarded + 1
}

// forwardCopy builds the message to send: the same content, without the reply or anything else it came with.
func forwardCopy(src msgRow) (*waE2E.Message, whatsmeow.DownloadableMessage, error) {
	ci := &waE2E.ContextInfo{}
	if n := forwardScore(src); n > 0 {
		ci.IsForwarded, ci.ForwardingScore = proto.Bool(true), proto.Uint32(uint32(n))
	}
	switch src.Kind {
	case "text":
		ci.MentionedJID = src.Mentions // so that tagged people show up with a name and not as a number
		msg := &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{Text: proto.String(src.Text), ContextInfo: ci}}
		if src.Media != nil && src.Media.Preview != nil {
			p := *src.Media.Preview
			p.thumb = src.thumb
			addPreview(msg, src.Text, &p)
		}
		return msg, nil, nil
	case "image", "video", "audio", "document", "sticker", "location", "contact":
		if len(src.raw) == 0 {
			break
		}
		msg, file := storedContent(src.Kind, src.Text, src.raw)
		if once, ok := file.(interface{ GetViewOnce() bool }); ok && once.GetViewOnce() {
			break
		}
		setContext(msg, ci)
		return msg, file, nil
	}
	return nil, nil, errors.New("this kind of message cannot be forwarded from here")
}

// needsUpload says whether the file of a message sent at that time has to be uploaded again to forward it.
func needsUpload(file whatsmeow.DownloadableMessage, sent int64) bool {
	if len(file.GetMediaKey()) == 0 { // channel media is not encrypted
		return true
	}
	if f, ok := file.(interface{ GetMediaKeyTimestamp() int64 }); ok && f.GetMediaKeyTimestamp() > 0 {
		sent = f.GetMediaKeyTimestamp() // the file can be older than the message
	}
	return time.Since(time.Unix(sent, 0)) > mediaReuse
}

// oldFileFields describe parts and previews of a file that only fit the upload they came with.
var oldFileFields = []protoreflect.Name{"streamingSidecar", "firstScanSidecar", "firstScanLength", "scansSidecar", "scanLengths", "midQualityFileSHA256", "midQualityFileEncSHA256",
	"thumbnailDirectPath", "thumbnailSHA256", "thumbnailEncSHA256", "firstFrameLength", "firstFrameSidecar", "staticURL", "metadataURL", "processedVideos", "dashManifestURL"}

// setUpload makes a media part point at a new upload of its file. All kinds of media name these fields alike.
func setUpload(file proto.Message, up whatsmeow.UploadResponse) {
	m := file.ProtoReflect()
	fields := m.Descriptor().Fields()
	for _, name := range oldFileFields {
		if fd := fields.ByName(name); fd != nil {
			m.Clear(fd)
		}
	}
	for name, v := range map[protoreflect.Name]protoreflect.Value{
		"URL": protoreflect.ValueOfString(up.URL), "directPath": protoreflect.ValueOfString(up.DirectPath), "mediaKey": protoreflect.ValueOfBytes(up.MediaKey),
		"fileEncSHA256": protoreflect.ValueOfBytes(up.FileEncSHA256), "fileSHA256": protoreflect.ValueOfBytes(up.FileSHA256), "fileLength": protoreflect.ValueOfUint64(up.FileLength),
		"mediaKeyTimestamp": protoreflect.ValueOfInt64(time.Now().Unix()),
	} {
		m.Set(fields.ByName(name), v)
	}
}

// storeForward saves the copy that was sent, and keeps its file at hand if we have it.
func storeForward(src msgRow, msg *waE2E.Message, file whatsmeow.DownloadableMessage, to types.JID, resp whatsmeow.SendResponse) (msgRow, error) {
	m := msgRow{ID: resp.ID, Chat: to.String(), FromMe: true, IsGroup: to.Server == types.GroupServer, TS: resp.Timestamp.Unix(), Kind: src.Kind, Text: src.Text,
		Mentions: src.Mentions, Forwarded: forwardScore(src), ServerID: resp.ServerID, thumb: src.thumb}
	if wa != nil && wa.Store != nil && wa.Store.ID != nil {
		m.Sender = wa.Store.ID.String()
	}
	if src.Kind == "text" {
		_, _, m.Media, m.thumb, _ = extract(msg)
	} else {
		meta := *src.Media
		meta.Buttons, meta.Note = nil, false // neither is passed on
		m.Media = &meta
		if f, ok := file.(proto.Message); ok {
			m.raw, _ = proto.Marshal(f)
		} else {
			m.raw, _ = proto.Marshal(msg)
		}
	}
	m.ThumbURI = jpegURI(m.thumb)
	if _, err := saveMessage(m); err != nil {
		return m, err
	}
	if file != nil {
		if old := cachePath(src.Chat, src.ID, src.Kind, *src.Media); fileExists(old) {
			_ = copyFile(old, cachePath(m.Chat, m.ID, m.Kind, *m.Media))
		}
	}
	return m, nil
}

func forwardMessage(ctx context.Context, chat, id string, to types.JID) (msgRow, error) {
	src, err := forwardSource(chat, id)
	if err != nil {
		return msgRow{}, err
	}
	msg, file, err := forwardCopy(src)
	if err != nil {
		return msgRow{}, err
	}
	if file != nil && needsUpload(file, src.TS) {
		path, err := ensureMedia(ctx, chat, id)
		if err != nil {
			return msgRow{}, errors.New("the file is no longer available: " + err.Error())
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return msgRow{}, err
		}
		up, err := uploadCached(ctx, data, whatsmeow.GetMediaType(file))
		if err != nil {
			return msgRow{}, err
		}
		setUpload(file.(proto.Message), up)
	}
	resp, err := sendMsg(ctx, to, msg)
	if err != nil {
		return msgRow{}, err
	}
	return storeForward(src, msg, file, to, resp)
}
