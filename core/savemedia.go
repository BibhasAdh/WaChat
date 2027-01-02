package main

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
)

// saveMedia copies a message's (downloaded if needed) media to a place the user picked in a Save dialog.
// With motion it is the clip of a live photo instead.
func saveMedia(ctx context.Context, chat, id, dest string, motion bool) error {
	if !filepath.IsAbs(dest) {
		return errors.New("choose a full file path")
	}
	dest = filepath.Clean(dest)
	if st, err := os.Stat(dest); err == nil && st.IsDir() {
		return errors.New("that is a folder, not a file")
	}
	if st, err := os.Stat(filepath.Dir(dest)); err != nil || !st.IsDir() {
		return errors.New("that folder does not exist")
	}
	get := ensureMedia
	if motion {
		get = ensureMotion
	}
	src, err := get(ctx, chat, id)
	if err != nil {
		return err
	}
	if sa, _ := filepath.Abs(src); sa == dest {
		return nil
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dest)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		_ = os.Remove(dest)
		return err
	}
	return out.Close()
}
