package main

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"os"
)

// What the gallery of a chat shows, and the list of starred messages.

var galleryKinds = map[string]string{
	"media": `kind IN ('image','video') AND COALESCE(json_extract(meta,'$.note'),0)=0`,
	"files": `kind='document'`,
	"links": `kind='text' AND (text LIKE '%http://%' OR text LIKE '%https://%' OR text LIKE '%www.%')`,
}

// galleryPage returns up to limit messages of one sort from a chat, newest first, after skipping the newest offset ones.
func galleryPage(ctx context.Context, chat, sort string, offset, limit int) ([]msgRow, error) {
	cond, ok := galleryKinds[sort]
	if !ok || chat == "" {
		return nil, errors.New("bad gallery request")
	}
	if limit <= 0 || limit > 200 {
		limit = 60
	}
	out := queryMessages(`WHERE chat=? AND `+cond+` ORDER BY ts DESC, rowid DESC LIMIT ? OFFSET ?`, chat, limit, max(0, offset))
	attachMotion(ctx, chat, out)
	return out, nil
}

// starredMessages lists the starred messages of a chat, or of all chats when chat is empty, newest first.
func starredMessages(ctx context.Context, chat string, limit int) []msgRow {
	out := queryMessages(`WHERE starred<>0 AND (?1='' OR chat=?1) ORDER BY ts DESC, rowid DESC LIMIT ?2`, chat, limit)
	for i := range out {
		fillMentionNames(ctx, &out[i])
	}
	return out
}

// readImage hands a picture you picked to the UI, which cannot open files itself, so that you can edit it before it is
// sent. The type is taken from the contents.
func readImage(path string) (data, mime string, err error) {
	st, err := os.Stat(path)
	if err != nil {
		return "", "", err
	}
	if st.IsDir() || st.Size() > 20<<20 {
		return "", "", errors.New("that picture is too large to edit")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return "", "", err
	}
	switch mime = http.DetectContentType(b); mime {
	case "image/png", "image/jpeg", "image/webp":
		return base64.StdEncoding.EncodeToString(b), mime, nil
	}
	return "", "", errors.New("that is not a picture that can be edited")
}
