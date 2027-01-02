package main

import (
	"context"
	"os"
	"path/filepath"
)

// forgetEverything unlinks this computer from your phone and deletes the messages and media kept here. It is the way
// out for somebody who forgot the code of the app lock. Saved stickers stay; so does everything on the phone.
func forgetEverything(ctx context.Context) error {
	if wa.Store.ID != nil {
		if err := wa.Logout(ctx); err != nil {
			return err // still linked, so nothing may be deleted yet
		}
	}
	rows, err := db.Query(`SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%' AND name<>'settings'`)
	if err != nil {
		return err
	}
	var tables []string
	for rows.Next() {
		var t string
		if rows.Scan(&t) == nil {
			tables = append(tables, t)
		}
	}
	rows.Close()
	for _, t := range tables {
		if _, err := db.Exec(`DELETE FROM "` + t + `"`); err != nil {
			return err
		}
	}
	_, _ = db.Exec(`VACUUM`) // deleted rows would otherwise stay readable in the file
	_, _ = db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
	for _, dir := range []string{mediaDir, avatarDir} {
		files, _ := filepath.Glob(filepath.Join(dir, "*"))
		for _, f := range files {
			_ = os.Remove(f)
		}
	}
	emit(map[string]any{"type": "logged_out"})
	return nil
}
