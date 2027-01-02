package main

import (
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// What the downloaded photos, videos and files take up on this computer, chat by chat. Clearing removes only the files:
// the messages stay, and their media is downloaded again when you open it, for as long as WhatsApp still has it.

const freshFile = 10 * time.Minute // may still be in use, or be written to right now

type chatStorage struct {
	Chat  string `json:"chat"` // empty: files that belong to no message (any more)
	Bytes int64  `json:"bytes"`
	Files int    `json:"files"`
}

type storedFile struct {
	path    string
	chat    string
	size    int64
	starred bool
}

// storedFiles lists the files of the media cache with the chat each one belongs to.
func storedFiles() ([]storedFile, error) {
	type owner struct {
		chat    string
		starred bool
	}
	owners := map[string]owner{}
	rows, err := db.Query(`SELECT chat,id,starred FROM messages WHERE kind IN ('image','video','audio','document','sticker')`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var chat, id string
		var starred bool
		if rows.Scan(&chat, &id, &starred) == nil {
			for _, key := range []string{id, id + "|motion"} { // (without extension, which depends on the sort of file)
				owners[strings.TrimSuffix(filepath.Base(cachePath(chat, key, "", mediaMeta{})), ".bin")] = owner{chat, starred}
			}
		}
	}
	rows.Close()
	entries, err := os.ReadDir(mediaDir)
	if err != nil {
		return nil, err
	}
	var out []storedFile
	for _, e := range entries {
		info, err := e.Info()
		if err != nil || e.IsDir() {
			continue
		}
		name, _, _ := strings.Cut(e.Name(), ".")
		o, known := owners[name]
		if !known && time.Since(info.ModTime()) < freshFile {
			continue
		}
		out = append(out, storedFile{filepath.Join(mediaDir, e.Name()), o.chat, info.Size(), o.starred})
	}
	return out, nil
}

// storageByChat sums that up, largest first.
func storageByChat() ([]chatStorage, error) {
	files, err := storedFiles()
	if err != nil {
		return nil, err
	}
	by := map[string]*chatStorage{}
	for _, f := range files {
		s := by[f.chat]
		if s == nil {
			s = &chatStorage{Chat: f.chat}
			by[f.chat] = s
		}
		s.Bytes += f.size
		s.Files++
	}
	out := make([]chatStorage, 0, len(by))
	for _, s := range by {
		out = append(out, *s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Bytes > out[j].Bytes })
	return out, nil
}

// clearStorage deletes the files of one chat (empty: those of no message), or of all of them. Starred messages keep theirs.
func clearStorage(chat string, all bool) (freed int64, err error) {
	files, err := storedFiles()
	if err != nil {
		return 0, err
	}
	failed := 0
	for _, f := range files {
		if f.starred || (!all && f.chat != chat) {
			continue
		}
		if os.Remove(f.path) == nil {
			freed += f.size
		} else {
			failed++
		}
	}
	if failed > 0 && freed == 0 {
		return 0, errors.New("the files are in use")
	}
	return freed, nil
}
