package main

import (
	"os"
)

// homeStats feeds the home page: how much is stored locally.
func homeStats() map[string]any {
	var msgs, chats, media, today int64
	_ = db.QueryRow(`SELECT COUNT(*) FROM messages`).Scan(&msgs)
	_ = db.QueryRow(`SELECT COUNT(*) FROM chats WHERE last_ts>0`).Scan(&chats)
	_ = db.QueryRow(`SELECT COUNT(*) FROM messages WHERE ts >= strftime('%s','now','start of day','localtime')`).Scan(&today)
	if es, err := os.ReadDir(mediaDir); err == nil {
		for _, e := range es {
			if info, err := e.Info(); err == nil && !e.IsDir() {
				media += info.Size()
			}
		}
	}
	return map[string]any{"messages": msgs, "chats": chats, "media_bytes": media, "today": today, "online": wa != nil && wa.IsConnected()}
}
