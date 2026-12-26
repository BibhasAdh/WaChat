package main

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

// Profile and group pictures: cached on disk, rechecked at most once a day, and fetched
// with limited concurrency so we never hammer WhatsApp with lookups.

var (
	avatarDir  string
	avatarSem  = make(chan struct{}, 2)
	avatarHTTP = &http.Client{Timeout: 20 * time.Second}
)

const avatarTTL = 24 * 3600

func initAvatarDir(dataDir string) error {
	avatarDir = filepath.Join(dataDir, "avatars")
	return os.MkdirAll(avatarDir, 0o700)
}

// avatarFile names the file by chat and picture id, so a changed picture gets a new path
// (and the UI's image cache can never show a stale one).
func avatarFile(jid, picID string) string {
	h := sha1.Sum([]byte(jid))
	return filepath.Join(avatarDir, hex.EncodeToString(h[:8])+"-"+sanitizeID(picID)+".jpg")
}

func sanitizeID(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' {
			return r
		}
		return '_'
	}, s)
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.Size() > 0
}

// pictureHost reports whether u is an https URL on WhatsApp's CDN; we never fetch anything else.
func pictureHost(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" {
		return false
	}
	h := strings.ToLower(u.Hostname())
	for _, suf := range []string{".whatsapp.net", ".whatsapp.com", ".fbcdn.net"} {
		if strings.HasSuffix(h, suf) {
			return true
		}
	}
	return false
}

// ensureAvatar returns the cached picture path for a chat, or "" if it has none (or hides it).
// A transient failure such as being offline returns an error and is not remembered.
func ensureAvatar(ctx context.Context, chat string) (string, error) {
	v, err, _ := flight.Do("av|"+chat, func() (any, error) {
		picID, status, ts, found := getAvatar(chat)
		have := found && status == "ok" && fileExists(avatarFile(chat, picID))
		if found && time.Now().Unix()-ts < avatarTTL {
			if have {
				return avatarFile(chat, picID), nil
			}
			if status == "none" {
				return "", nil
			}
		}

		avatarSem <- struct{}{}
		defer func() { <-avatarSem }()

		jid, err := types.ParseJID(chat)
		if err != nil {
			return "", err
		}
		if jid.Server == types.NewsletterServer {
			path, id, err := channelPicture(ctx, jid, ifThen(have, picID), false)
			if err != nil {
				return "", err
			}
			if have && picID != id {
				_ = os.Remove(avatarFile(chat, picID))
			}
			putAvatar(chat, id, ifThen(path != "", "ok")+ifThen(path == "", "none"), time.Now().Unix())
			return path, nil
		}
		info, err := fetchPictureInfo(ctx, jid, ifThen(have, picID), true)
		now := time.Now().Unix()
		switch {
		case errors.Is(err, whatsmeow.ErrProfilePictureNotSet), errors.Is(err, whatsmeow.ErrProfilePictureUnauthorized):
			putAvatar(chat, "", "none", now)
			return "", nil
		case err != nil:
			return "", err
		case info == nil: // WhatsApp says our cached picture is still current
			putAvatar(chat, picID, "ok", now)
			return avatarFile(chat, picID), nil
		}
		if !pictureHost(info.URL) {
			return "", fmt.Errorf("unexpected picture host")
		}
		path := avatarFile(chat, info.ID)
		if err := downloadTo(ctx, info.URL, path); err != nil {
			return "", err
		}
		if have && picID != info.ID {
			_ = os.Remove(avatarFile(chat, picID))
		}
		putAvatar(chat, info.ID, "ok", now)
		return path, nil
	})
	if err != nil {
		return "", err
	}
	return v.(string), nil
}

// fullAvatarFile is where the full-size version of a picture is kept, apart from its preview.
func fullAvatarFile(jid, picID string) string { return avatarFile(jid, "full_"+picID) }

// fullAvatar returns the path of a chat's full-size picture, or "" if it has none (or hides it).
// It always asks WhatsApp for the current picture, but only downloads one it does not have yet.
func fullAvatar(ctx context.Context, chat string) (string, error) {
	v, err, _ := flight.Do("avfull|"+chat, func() (any, error) {
		jid, err := types.ParseJID(chat)
		if err != nil {
			return "", err
		}
		var path string
		if jid.Server == types.NewsletterServer {
			if path, _, err = channelPicture(ctx, jid, "", true); err != nil || path == "" {
				return "", err
			}
		} else {
			info, err := fetchPictureInfo(ctx, jid, "", false)
			switch {
			case errors.Is(err, whatsmeow.ErrProfilePictureNotSet), errors.Is(err, whatsmeow.ErrProfilePictureUnauthorized):
				return "", nil
			case err != nil:
				return "", err
			case info == nil || !pictureHost(info.URL):
				return "", errors.New("unexpected picture reply")
			}
			path = fullAvatarFile(chat, info.ID)
			if !fileExists(path) {
				if err := downloadTo(ctx, info.URL, path); err != nil {
					return "", err
				}
			}
		}
		removeOldFullAvatars(chat, path)
		return path, nil
	})
	if err != nil {
		return "", err
	}
	return v.(string), nil
}

// removeOldFullAvatars deletes a chat's earlier full-size pictures, keeping only the current one.
func removeOldFullAvatars(chat, keep string) {
	old, _ := filepath.Glob(strings.TrimSuffix(fullAvatarFile(chat, ""), ".jpg") + "*.jpg")
	for _, p := range old {
		if p != keep {
			_ = os.Remove(p)
		}
	}
}

func ifThen(ok bool, s string) string {
	if ok {
		return s
	}
	return ""
}

// fetchPictureInfo asks for the small preview or the full-size picture. Hidden-ID (LID) contacts are retried by phone number.
func fetchPictureInfo(ctx context.Context, jid types.JID, existing string, preview bool) (*types.ProfilePictureInfo, error) {
	params := &whatsmeow.GetProfilePictureParams{Preview: preview, ExistingID: existing}
	info, err := wa.GetProfilePictureInfo(ctx, jid, params)
	if err != nil && jid.Server == types.HiddenUserServer {
		if pn, e := wa.Store.LIDs.GetPNForLID(ctx, jid); e == nil && !pn.IsEmpty() {
			return wa.GetProfilePictureInfo(ctx, pn, params)
		}
	}
	return info, err
}

func downloadTo(ctx context.Context, src, dst string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, src, nil)
	if err != nil {
		return err
	}
	resp, err := avatarHTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("picture download: HTTP %d", resp.StatusCode)
	}
	tmp := dst + ".part"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, io.LimitReader(resp.Body, 5<<20))
	f.Close()
	if err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, dst)
}

// handlePicture reacts to someone (or a group) changing their picture.
func handlePicture(v *events.Picture) {
	jid := v.JID.String()
	staleAvatar(jid)
	emit(map[string]any{"type": "avatar_changed", "jid": jid})
}
