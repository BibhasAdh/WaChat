package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"html"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"go.mau.fi/whatsmeow/types"
)

// Exporting a chat to a file of your own: plain text, or a web page with its photos in a folder beside it. It holds what
// is stored on this computer; nothing is downloaded for it.

const exportPage = 500

type exportResult struct {
	Messages int `json:"messages"`
	Files    int `json:"files"`   // copied
	Missing  int `json:"missing"` // photos and files that are not on this computer
}

// exportName says who wrote a message.
func exportName(ctx context.Context, m msgRow) string {
	if m.FromMe {
		if n := selfName(); n != "" {
			return n
		}
		return "You"
	}
	if j, err := types.ParseJID(m.Sender); err == nil {
		if n := contactName(ctx, j); n != "" {
			return n
		}
	}
	if m.PushName != "" {
		return m.PushName
	}
	if !m.IsGroup {
		if n := chatName(m.Chat); n != "" {
			return n
		}
	}
	user, _, _ := strings.Cut(m.Sender, "@")
	user, _, _ = strings.Cut(user, ":")
	return "+" + user
}

func exportChat(ctx context.Context, chat, dest, format string) (res exportResult, err error) {
	if format != "txt" && format != "html" {
		return res, errors.New("bad format")
	}
	if !filepath.IsAbs(dest) || !strings.EqualFold(filepath.Ext(dest), "."+format) {
		return res, errors.New("choose a file name that ends in ." + format)
	}
	dest = filepath.Clean(dest)
	title := chatName(chat)
	if title == "" {
		title, _, _ = strings.Cut(chat, "@")
	}
	tmp := dest + ".part"
	f, err := os.Create(tmp)
	if err != nil {
		return res, err
	}
	defer os.Remove(tmp) // (already renamed if all went well)
	w := bufio.NewWriter(f)
	folder := strings.TrimSuffix(dest, filepath.Ext(dest)) + "_files"
	if format == "html" {
		fmt.Fprintf(w, exportHead, html.EscapeString(title), html.EscapeString(title), time.Now().Format("2 January 2006"))
	}
	day := ""
	for offset := 0; ; offset += exportPage {
		page := queryMessages(`WHERE chat=? ORDER BY ts,rowid LIMIT ? OFFSET ?`, chat, exportPage, offset)
		for _, m := range page {
			m.IsGroup = strings.HasSuffix(m.Chat, "@g.us")
			fillMentionNames(ctx, &m)
			if m.Kind == "audio" {
				m.Transcript, _ = getTranscript(m.Chat, m.ID)
			}
			name, file := exportName(ctx, m), ""
			if src := exportFile(m); src != "" {
				if format == "txt" {
					file = filepath.Base(src)
				} else if file, err = copyBeside(src, folder); err != nil {
					f.Close()
					return res, err
				}
				res.Files++
			} else if isMediaKind(m.Kind) {
				res.Missing++
			}
			if format == "txt" {
				writeText(w, m, name)
			} else {
				if d := time.Unix(m.TS, 0).Format("Monday, 2 January 2006"); d != day {
					day = d
					fmt.Fprintf(w, "<h2>%s</h2>\n", d)
				}
				writeHTML(w, m, name, filepath.Base(folder), file)
			}
			res.Messages++
		}
		if len(page) < exportPage {
			break
		}
	}
	if format == "html" {
		_, _ = w.WriteString("</main></body></html>\n")
	} else {
		res.Files = 0 // a text only names them
	}
	if err = errors.Join(w.Flush(), f.Close()); err != nil {
		return res, err
	}
	if res.Messages == 0 {
		return res, errors.New("there are no messages in this chat on this computer")
	}
	return res, os.Rename(tmp, dest)
}

func isMediaKind(kind string) bool {
	switch kind {
	case "image", "video", "audio", "document", "sticker":
		return true
	}
	return false
}

// exportFile is the downloaded file of a message, or nothing.
func exportFile(m msgRow) string {
	if !isMediaKind(m.Kind) || m.Media == nil {
		return ""
	}
	if p := cachePath(m.Chat, m.ID, m.Kind, *m.Media); fileExists(p) {
		return p
	}
	return ""
}

func copyBeside(src, folder string) (name string, err error) {
	if err = os.MkdirAll(folder, 0o755); err != nil {
		return "", err
	}
	name = filepath.Base(src)
	return name, copyFile(src, filepath.Join(folder, name))
}

// exportText is what a message says, with a word for what it is if it has no text.
func exportText(m msgRow) string {
	what := preview(msgRow{Kind: m.Kind, Media: m.Media})
	text := textWithNames(m)
	switch {
	case m.Kind == "text":
		return text
	case m.Kind == "document" && m.Media != nil && m.Media.Name != "":
		what = "[file: " + m.Media.Name + "]"
	case m.Kind == "poll" && m.Media != nil:
		return "\U0001F4CA " + text + "\n- " + strings.Join(m.Media.Options, "\n- ")
	case !isMediaKind(m.Kind):
		return preview(m)
	}
	if m.Transcript != "" {
		text = joinLines(text, m.Transcript)
	}
	return joinLines(what, text)
}

func writeText(w *bufio.Writer, m msgRow, name string) {
	edited := ""
	if m.Edited {
		edited = " (edited)"
	}
	fmt.Fprintf(w, "[%s] %s: %s%s\r\n", time.Unix(m.TS, 0).Format("2006-01-02 15:04"), name, strings.ReplaceAll(exportText(m), "\n", "\r\n    "), edited)
}

var exportLink = regexp.MustCompile(`https?://[^\s<>"']+`)

// escapeLinked makes text safe for a web page, with its addresses as links.
func escapeLinked(s string) string {
	var out strings.Builder
	last := 0
	for _, at := range exportLink.FindAllStringIndex(s, -1) {
		out.WriteString(html.EscapeString(s[last:at[0]]))
		u := html.EscapeString(s[at[0]:at[1]])
		out.WriteString(`<a href="` + u + `" rel="noopener noreferrer">` + u + `</a>`)
		last = at[1]
	}
	out.WriteString(html.EscapeString(s[last:]))
	return out.String()
}

func writeHTML(w *bufio.Writer, m msgRow, name, folder, file string) {
	class := "m"
	if m.FromMe {
		class = "m me"
	}
	fmt.Fprintf(w, `<div class="%s"><b>%s</b>`, class, html.EscapeString(name))
	if m.Reply != nil {
		said := m.Reply.Text
		if said == "" {
			said = preview(msgRow{Kind: m.Reply.Kind})
		}
		fmt.Fprintf(w, "<blockquote>%s</blockquote>", html.EscapeString(said))
	}
	text := exportText(m)
	if file != "" {
		src := html.EscapeString(url.PathEscape(folder) + "/" + url.PathEscape(file))
		switch m.Kind {
		case "image", "sticker":
			fmt.Fprintf(w, `<a href="%s"><img loading="lazy" src="%s" alt=""></a>`, src, src)
			text = textWithNames(m)
		case "video":
			fmt.Fprintf(w, `<video controls preload="none" src="%s"></video>`, src)
			text = textWithNames(m)
		case "audio":
			fmt.Fprintf(w, `<audio controls preload="none" src="%s"></audio>`, src)
			text = m.Transcript
		default:
			label := "file"
			if m.Media != nil && m.Media.Name != "" {
				label = m.Media.Name
			}
			fmt.Fprintf(w, `<a href="%s">%s</a>`, src, html.EscapeString(label))
			text = textWithNames(m)
		}
	}
	if text != "" {
		fmt.Fprintf(w, "<p>%s</p>", escapeLinked(text))
	}
	edited := ""
	if m.Edited {
		edited = " \u00B7 edited"
	}
	fmt.Fprintf(w, "<time>%s%s</time></div>\n", time.Unix(m.TS, 0).Format("15:04"), edited)
}

const exportHead = `<!doctype html>
<html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>%s</title>
<style>
:root{color-scheme:light dark;--bg:#fff;--in:#e9e9eb;--text:#1d1d1f;--dim:#6b6b70}
@media (prefers-color-scheme:dark){:root{--bg:#1c1c1e;--in:#3a3a3d;--text:#f5f5f7;--dim:#a1a1a8}}
body{margin:0;background:var(--bg);color:var(--text);font:15px/1.4 "Segoe UI",system-ui,sans-serif}
main{display:flex;flex-direction:column;gap:6px;max-width:760px;margin:0 auto;padding:24px 16px 60px}
h1{margin:0;font-size:22px}h1+p{margin:0 0 12px;color:var(--dim)}
h2{align-self:center;margin:18px 0 6px;color:var(--dim);font-size:12.5px}
.m{align-self:flex-start;max-width:78%%;padding:8px 13px;border-radius:18px;background:var(--in);overflow-wrap:anywhere}
.me{align-self:flex-end;background:#0a6fe0;color:#fff;--dim:#ffffffc2}
.m b{display:block;color:var(--dim);font-size:12px}.m p{margin:0;white-space:pre-wrap}.m a{color:inherit}
.m img,.m video{display:block;max-width:100%%;max-height:420px;margin:4px 0;border-radius:12px}
blockquote{margin:4px 0;padding-left:9px;border-left:3px solid var(--dim);color:var(--dim)}
time{display:block;color:var(--dim);font-size:11px;text-align:right}
</style></head><body><main><h1>%s</h1><p>Exported from WaChat on %s</p>
`
