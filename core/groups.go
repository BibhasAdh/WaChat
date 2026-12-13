package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/draw"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"os"
	"time"
	"unicode/utf8"

	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/webp"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"
)

// Group management. Everything coming from the UI is validated here before it reaches WhatsApp.

const (
	maxGroupName  = 25 // WhatsApp's subject limit, in characters
	maxGroupTopic = 2048
	maxAddAtOnce  = 50
)

var disappearingDurations = map[int]time.Duration{
	0:       0,
	86400:   24 * time.Hour,
	604800:  7 * 24 * time.Hour,
	7776000: 90 * 24 * time.Hour,
}

func validGroupName(s string) (string, error) {
	s = trimSpace(s)
	switch n := utf8.RuneCountInString(s); {
	case n == 0:
		return "", errors.New("the group name cannot be empty")
	case n > maxGroupName:
		return "", fmt.Errorf("the group name is limited to %d characters (this one has %d)", maxGroupName, n)
	}
	return s, nil
}

func validGroupTopic(s string) (string, error) {
	s = trimSpace(s)
	if n := utf8.RuneCountInString(s); n > maxGroupTopic {
		return "", fmt.Errorf("the description is limited to %d characters (this one has %d)", maxGroupTopic, n)
	}
	return s, nil
}

func trimSpace(s string) string {
	// strings.TrimSpace, inlined to keep this file's imports focused on what it validates
	start, end := 0, len(s)
	for start < end && (s[start] == ' ' || s[start] == '\t' || s[start] == '\n' || s[start] == '\r') {
		start++
	}
	for end > start && (s[end-1] == ' ' || s[end-1] == '\t' || s[end-1] == '\n' || s[end-1] == '\r') {
		end--
	}
	return s[start:end]
}

func participantAction(s string) (whatsmeow.ParticipantChange, bool) {
	switch a := whatsmeow.ParticipantChange(s); a {
	case whatsmeow.ParticipantChangeAdd, whatsmeow.ParticipantChangeRemove,
		whatsmeow.ParticipantChangePromote, whatsmeow.ParticipantChangeDemote:
		return a, true
	}
	return "", false
}

// parseParticipants checks the people a request wants to change. We never remove ourselves this
// way (that is "leave group"), and the list is capped.
func parseParticipants(in []string, action whatsmeow.ParticipantChange) ([]types.JID, error) {
	valid := validMentions(in) // only well-formed person JIDs, capped, device suffix stripped
	if len(valid) == 0 {
		return nil, errors.New("no valid people selected")
	}
	if len(in) > maxAddAtOnce {
		return nil, fmt.Errorf("at most %d people at a time", maxAddAtOnce)
	}
	out := make([]types.JID, 0, len(valid))
	for _, s := range valid {
		j, err := types.ParseJID(s)
		if err != nil {
			continue
		}
		if action == whatsmeow.ParticipantChangeRemove && isSelf(j) {
			return nil, errors.New("use \"Leave group\" to remove yourself")
		}
		out = append(out, j)
	}
	return out, nil
}

// groupView is everything the settings panel needs, including whether we are an admin.
func groupView(ctx context.Context, info *types.GroupInfo) map[string]any {
	selfAdmin := false
	members := make([]map[string]any, 0, len(info.Participants))
	for _, p := range info.Participants {
		me := isSelf(p.JID) || isSelf(p.PhoneNumber) || isSelf(p.LID)
		admin := p.IsAdmin || p.IsSuperAdmin
		if me && admin {
			selfAdmin = true
		}
		name := contactName(ctx, p.JID)
		if name == "" && !p.PhoneNumber.IsEmpty() {
			name = contactName(ctx, p.PhoneNumber)
		}
		if name == "" {
			name = p.DisplayName
		}
		members = append(members, map[string]any{
			"jid": p.JID.ToNonAD().String(), "user": p.JID.User, "phone": p.PhoneNumber.User,
			"name": name, "admin": admin, "owner": p.IsSuperAdmin, "me": me,
		})
	}
	return map[string]any{
		"name": info.Name, "topic": info.Topic, "announce": info.IsAnnounce, "locked": info.IsLocked,
		"disappearing": int(info.DisappearingTimer), "created": info.GroupCreated.Unix(),
		"self_admin": selfAdmin, "members": members,
	}
}

func setGroupField(ctx context.Context, jid types.JID, c command) error {
	switch c.Key {
	case "name":
		name, err := validGroupName(c.Text)
		if err != nil {
			return err
		}
		if err := wa.SetGroupName(ctx, jid, name); err != nil {
			return err
		}
		if setChatName(jid.String(), name, true) {
			emit(map[string]any{"type": "chat_name", "jid": jid.String(), "name": name})
		}
		return nil
	case "topic":
		topic, err := validGroupTopic(c.Text)
		if err != nil {
			return err
		}
		return wa.SetGroupDescription(ctx, jid, topic)
	case "announce":
		return wa.SetGroupAnnounce(ctx, jid, c.Value)
	case "locked":
		return wa.SetGroupLocked(ctx, jid, c.Value)
	case "disappearing":
		d, ok := disappearingDurations[c.Seconds]
		if !ok {
			return errors.New("unsupported disappearing-messages duration")
		}
		return wa.SetDisappearingTimer(ctx, jid, d, time.Time{})
	}
	return errors.New("unknown group setting")
}

func groupCommand(ctx context.Context, c command) (map[string]any, error) {
	jid, err := types.ParseJID(c.Chat)
	if err != nil || jid.Server != types.GroupServer {
		return nil, errors.New("not a group chat")
	}
	switch c.Cmd {
	case "group_info":
		info, err := wa.GetGroupInfo(ctx, jid)
		if err != nil {
			return nil, err
		}
		return groupView(ctx, info), nil
	case "group_set":
		return nil, setGroupField(ctx, jid, c)
	case "group_participants":
		action, ok := participantAction(c.Action)
		if !ok {
			return nil, errors.New("unknown action")
		}
		people, err := parseParticipants(c.JIDs, action)
		if err != nil {
			return nil, err
		}
		res, err := wa.UpdateGroupParticipants(ctx, jid, people, action)
		if err != nil {
			return nil, err
		}
		results := make([]map[string]any, 0, len(res))
		for _, p := range res {
			results = append(results, map[string]any{"jid": p.JID.ToNonAD().String(), "error": p.Error})
		}
		return map[string]any{"results": results}, nil
	case "group_invite":
		link, err := wa.GetGroupInviteLink(ctx, jid, c.Value) // Value = reset the link first
		if err != nil {
			return nil, err
		}
		return map[string]any{"link": link}, nil
	case "group_leave":
		return nil, wa.LeaveGroup(ctx, jid)
	case "group_photo":
		var jpg []byte // nil removes the photo
		if c.Path != "" {
			if jpg, err = squareJPEG(c.Path); err != nil {
				return nil, err
			}
		}
		if _, err := wa.SetGroupPhoto(ctx, jid, jpg); err != nil {
			return nil, err
		}
		staleAvatar(jid.String())
		emit(map[string]any{"type": "avatar_changed", "jid": jid.String()})
		return nil, nil
	}
	return nil, errors.New("unknown command")
}

// squareJPEG turns any picture (JPEG, PNG, GIF, WebP) into the 640x640 JPEG WhatsApp expects for a group
// photo: centre-cropped to a square, transparency flattened onto white.
func squareJPEG(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.IsDir() {
		return nil, errors.New("not a picture file")
	}
	if st.Size() > 20<<20 {
		return nil, errors.New("picture is too large (max 20 MB)")
	}
	cfg, _, err := image.DecodeConfig(f)
	if err != nil {
		return nil, errors.New("not a supported picture (JPEG, PNG, GIF or WebP)")
	}
	if cfg.Width < 96 || cfg.Height < 96 {
		return nil, errors.New("picture is too small (at least 96 x 96 pixels)")
	}
	if cfg.Width*cfg.Height > 50_000_000 { // refuse before decoding: a small file can expand to gigabytes
		return nil, errors.New("picture dimensions are too large")
	}
	if _, err := f.Seek(0, 0); err != nil {
		return nil, err
	}
	img, _, err := image.Decode(f)
	if err != nil {
		return nil, errors.New("could not read the picture")
	}
	b := img.Bounds()
	side := min(b.Dx(), b.Dy())
	x0, y0 := b.Min.X+(b.Dx()-side)/2, b.Min.Y+(b.Dy()-side)/2
	const out = 640
	dst := image.NewRGBA(image.Rect(0, 0, out, out))
	draw.Draw(dst, dst.Bounds(), image.White, image.Point{}, draw.Src)
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), img, image.Rect(x0, y0, x0+side, y0+side), xdraw.Over, nil)
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, dst, &jpeg.Options{Quality: 85}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
