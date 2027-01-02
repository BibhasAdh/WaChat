package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

// Sending what the other files only receive: one-time photos and videos, places, contact cards and round video notes.

// ---- one-time media ----

type onceKey struct{}

// withOnce makes a photo or video sent under ctx one the other person can open a single time.
func withOnce(ctx context.Context, once bool) context.Context {
	return context.WithValue(ctx, onceKey{}, once)
}

func onceFrom(ctx context.Context) bool {
	on, _ := ctx.Value(onceKey{}).(bool)
	return on
}

func onceAllowed(to types.JID, kind string) error {
	if kind != "image" && kind != "video" {
		return errors.New("only photos and videos can be sent for one-time viewing")
	}
	if to.Server != types.DefaultUserServer && to.Server != types.HiddenUserServer && to.Server != types.GroupServer {
		return errors.New("one-time photos can only be sent to a chat")
	}
	return nil
}

// wrapOnce marks a photo or video as one-time.
func wrapOnce(msg *waE2E.Message) *waE2E.Message {
	if i := msg.GetImageMessage(); i != nil {
		i.ViewOnce = proto.Bool(true)
	}
	if v := msg.GetVideoMessage(); v != nil {
		v.ViewOnce = proto.Bool(true)
	}
	return &waE2E.Message{ViewOnceMessage: &waE2E.FutureProofMessage{Message: msg}}
}

// ---- messages without a file ----

// sendContent sends a message that needs no upload and stores it the way a received one would be.
func sendContent(ctx context.Context, to types.JID, msg *waE2E.Message) (msgRow, error) {
	var quote *replyInfo
	if id := replyFrom(ctx); id != "" {
		ci := &waE2E.ContextInfo{}
		if quote = addQuote(ctx, ci, to, id); quote != nil {
			setContext(msg, ci)
		}
	}
	resp, err := sendMsg(ctx, to, msg)
	if err != nil {
		return msgRow{}, err
	}
	m := msgRow{ID: resp.ID, Chat: to.String(), FromMe: true, IsGroup: to.Server == types.GroupServer, TS: resp.Timestamp.Unix(), Reply: quote}
	m.Kind, m.Text, m.Media, m.thumb, m.raw = extract(msg)
	if wa.Store.ID != nil {
		m.Sender = wa.Store.ID.String()
	}
	_, err = saveMessage(m)
	return m, err
}

// ---- places ----

func locationMessage(lat, lng float64, name, address string) (*waE2E.Message, error) {
	if math.IsNaN(lat) || math.IsNaN(lng) || math.Abs(lat) > 90 || math.Abs(lng) > 180 || (lat == 0 && lng == 0) {
		return nil, errors.New("that is not a place on the map")
	}
	l := &waE2E.LocationMessage{DegreesLatitude: proto.Float64(lat), DegreesLongitude: proto.Float64(lng)}
	if name = strings.TrimSpace(name); name != "" {
		l.Name = proto.String(name)
	}
	if address = strings.TrimSpace(address); address != "" {
		l.Address = proto.String(address)
	}
	return &waE2E.Message{LocationMessage: l}, nil
}

type place struct {
	Name    string  `json:"name"`
	Address string  `json:"address"`
	Lat     float64 `json:"lat"`
	Lng     float64 `json:"lng"`
}

const placeSearch = "https://nominatim.openstreetmap.org/search"

// findPlaces looks a place up in OpenStreetMap. It runs only when you press Search: what you typed goes to their server.
func findPlaces(ctx context.Context, q string) ([]place, error) {
	if q = strings.TrimSpace(q); q == "" || len(q) > 200 {
		return nil, errors.New("type a place or an address")
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, placeSearch+"?"+url.Values{"format": {"jsonv2"}, "limit": {"8"}, "q": {q}}.Encode(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "WaChat desktop") // their rules ask every program to say what it is
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, errors.New("the map service answered " + resp.Status)
	}
	return readPlaces(io.LimitReader(resp.Body, 1<<20))
}

func readPlaces(r io.Reader) ([]place, error) {
	var found []struct {
		Name, Lat, Lon string
		Display        string `json:"display_name"`
	}
	if err := json.NewDecoder(r).Decode(&found); err != nil {
		return nil, errors.New("the map service sent something unreadable")
	}
	out := []place{}
	for _, f := range found {
		lat, e1 := strconv.ParseFloat(f.Lat, 64)
		lng, e2 := strconv.ParseFloat(f.Lon, 64)
		if e1 != nil || e2 != nil {
			continue
		}
		p := place{Name: f.Name, Address: f.Display, Lat: lat, Lng: lng}
		if p.Name == "" {
			p.Name, _, _ = strings.Cut(f.Display, ",")
		}
		p.Address = strings.TrimPrefix(strings.TrimPrefix(p.Address, p.Name), ", ")
		out = append(out, p)
	}
	return out, nil
}

// ---- contact cards ----

type person struct{ name, phone string }

var vcardEscape = strings.NewReplacer(`\`, `\\`, `,`, `\,`, `;`, `\;`, "\r", "", "\n", " ")

func contactMessage(people []person) *waE2E.Message {
	var cards []*waE2E.ContactMessage
	for _, p := range people {
		name := vcardEscape.Replace(p.name)
		cards = append(cards, &waE2E.ContactMessage{DisplayName: proto.String(p.name),
			Vcard: proto.String("BEGIN:VCARD\nVERSION:3.0\nN:;" + name + ";;;\nFN:" + name + "\nTEL;type=CELL;type=VOICE;waid=" + p.phone + ":+" + p.phone + "\nEND:VCARD")})
	}
	if len(cards) == 1 {
		return &waE2E.Message{ContactMessage: cards[0]}
	}
	return &waE2E.Message{ContactsArrayMessage: &waE2E.ContactsArrayMessage{DisplayName: proto.String(strconv.Itoa(len(cards)) + " contacts"), Contacts: cards}}
}

const maxContacts = 20

func sendContacts(ctx context.Context, to types.JID, jids []string) (msgRow, error) {
	if len(jids) == 0 || len(jids) > maxContacts {
		return msgRow{}, errors.New("choose 1 to 20 contacts")
	}
	var people []person
	for _, s := range jids {
		j, err := types.ParseJID(s)
		if err != nil {
			return msgRow{}, err
		}
		name := contactName(ctx, j)
		if j.Server == types.HiddenUserServer {
			if j, err = wa.Store.LIDs.GetPNForLID(ctx, j); err != nil || j.IsEmpty() {
				return msgRow{}, errors.New("the phone number of " + name + " is not known")
			}
		}
		if j.Server != types.DefaultUserServer || !allDigits(j.User) {
			return msgRow{}, errors.New("that is not a person")
		}
		if name == "" {
			name = "+" + j.User
		}
		people = append(people, person{name, j.User})
	}
	return sendContent(ctx, to, contactMessage(people))
}

// ---- round video notes ----

const (
	maxNoteSeconds = 60
	noteSide       = 400
)

func videoNote(b64, thumb64 string, seconds int) (data, thumb []byte, err error) {
	if len(b64) > maxPasteBytes*4/3+16 {
		return nil, nil, errors.New("that video note is too large")
	}
	if data, err = base64.StdEncoding.DecodeString(b64); err != nil {
		return nil, nil, errors.New("bad video data")
	}
	if len(data) < 12 || !bytes.Equal(data[4:8], []byte("ftyp")) { // WhatsApp plays only MP4
		return nil, nil, errors.New("that recording is not an MP4 video")
	}
	if flat, err := flatMP4(data); err == nil { // (if that fails, the recording as it is may still play)
		data = flat
	}
	if seconds < 1 || seconds > maxNoteSeconds+1 {
		return nil, nil, errors.New("a video note can be up to a minute long")
	}
	if t, err := base64.StdEncoding.DecodeString(thumb64); err == nil && len(t) < 64<<10 && http.DetectContentType(t) == "image/jpeg" {
		thumb = t
	}
	return data, thumb, nil
}

func sendVideoNote(ctx context.Context, to types.JID, b64, thumb64 string, seconds int) (msgRow, error) {
	data, thumb, err := videoNote(b64, thumb64, seconds)
	if err != nil {
		return msgRow{}, err
	}
	up, err := uploadCached(ctx, data, whatsmeow.MediaVideo)
	if err != nil {
		return msgRow{}, err
	}
	v := &waE2E.VideoMessage{URL: &up.URL, DirectPath: &up.DirectPath, MediaKey: up.MediaKey, Mimetype: proto.String("video/mp4"), FileEncSHA256: up.FileEncSHA256,
		FileSHA256: up.FileSHA256, FileLength: &up.FileLength, Seconds: proto.Uint32(uint32(seconds)), Width: proto.Uint32(noteSide), Height: proto.Uint32(noteSide), JPEGThumbnail: thumb}
	return finishSend(ctx, to, &waE2E.Message{PtvMessage: v}, v, "video", "", mediaMeta{Mime: "video/mp4", W: noteSide, H: noteSide, Dur: seconds, Size: up.FileLength, Note: true}, data, "")
}
