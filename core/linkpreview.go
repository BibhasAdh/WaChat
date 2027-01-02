package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"syscall"
	"time"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"golang.org/x/image/draw"
	"golang.org/x/net/html"
	"golang.org/x/net/html/charset"
	"google.golang.org/protobuf/proto"
)

// Link previews. The sender's device makes them: it opens the page and sends its title, description and a small picture
// along with the text. Previews of links in messages you receive therefore never touch the web.

const (
	previewPage    = 2 << 20 // how much of a page is read to find its title
	previewImage   = 8 << 20
	previewPixels  = 40_000_000
	previewSide    = 240 // long side of the small picture
	previewTimeout = 10 * time.Second
)

// linkPreview is what a message says about the link in it.
type linkPreview struct {
	URL   string `json:"url"`
	Title string `json:"title,omitempty"`
	Desc  string `json:"desc,omitempty"`
	thumb []byte
}

var (
	previewMu    sync.Mutex
	previewCache = map[string]*linkPreview{}

	previewLocal = false // tests serve their pages from this computer
)

var carrierNAT = netip.MustParsePrefix("100.64.0.0/10")

// publicAddr keeps previews away from your own computer and network: a link must not be able to reach the router.
func publicAddr(_, address string, _ syscall.RawConn) error {
	ap, err := netip.ParseAddrPort(address)
	if err != nil {
		return err
	}
	a := ap.Addr().Unmap()
	if !previewLocal && (!a.IsGlobalUnicast() || a.IsPrivate() || carrierNAT.Contains(a)) {
		return errors.New("that address is not on the public internet")
	}
	return nil
}

var previewHTTP = &http.Client{
	Timeout: previewTimeout,
	Transport: &http.Transport{DialContext: (&net.Dialer{Timeout: 5 * time.Second, Control: publicAddr}).DialContext,
		TLSHandshakeTimeout: 5 * time.Second, IdleConnTimeout: 30 * time.Second, MaxIdleConns: 4},
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 || webLink(req.URL.String()) == "" {
			return errors.New("too many redirects")
		}
		return nil
	},
}

func previewGet(ctx context.Context, link, accept string, limit int64) ([]byte, *http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, link, nil)
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; LinkPreview/1.0)")
	req.Header.Set("Accept", accept)
	resp, err := previewHTTP.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, nil, errors.New("the page answered " + resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit))
	return b, resp, err
}

// previewFor returns the preview of a page, from memory if it was asked for before.
func previewFor(ctx context.Context, link string) (*linkPreview, error) {
	if p := cachedPreview(link); p != nil {
		return p, nil
	}
	if webLink(link) == "" || len(link) > 2048 {
		return nil, errors.New("not a web address")
	}
	page, resp, err := previewGet(ctx, link, "text/html,application/xhtml+xml", previewPage)
	if err != nil {
		return nil, err
	}
	kind := resp.Header.Get("Content-Type")
	if kind != "" && !strings.Contains(kind, "html") {
		return nil, errors.New("that link is not a web page")
	}
	p, picture := readPage(page, kind)
	if p.Title == "" {
		return nil, errors.New("the page has no title")
	}
	p.URL = link
	if u, err := resp.Request.URL.Parse(picture); picture != "" && err == nil && webLink(u.String()) != "" {
		if b, _, err := previewGet(ctx, u.String(), "image/jpeg,image/png,image/webp,image/gif", previewImage); err == nil {
			p.thumb = smallJPEG(b, previewSide)
		}
	}
	previewMu.Lock()
	defer previewMu.Unlock()
	if len(previewCache) >= 200 {
		clear(previewCache)
	}
	previewCache[link] = p
	return p, nil
}

func cachedPreview(link string) *linkPreview {
	previewMu.Lock()
	defer previewMu.Unlock()
	return previewCache[link]
}

// readPage finds the title, description and picture a page names in its head.
func readPage(page []byte, contentType string) (p *linkPreview, picture string) {
	var in io.Reader = bytes.NewReader(page)
	if r, err := charset.NewReader(in, contentType); err == nil {
		in = r
	}
	found := map[string]string{}
	z := html.NewTokenizer(in)
	for inTitle := false; ; {
		tt := z.Next()
		if tt == html.ErrorToken {
			break
		}
		switch t := z.Token(); tt {
		case html.TextToken:
			if inTitle && found["<title>"] == "" {
				found["<title>"] = t.Data
			}
		case html.EndTagToken:
			inTitle = false
		case html.StartTagToken, html.SelfClosingTagToken:
			inTitle = t.Data == "title" && tt == html.StartTagToken
			if t.Data != "meta" {
				continue
			}
			var name, content string
			for _, a := range t.Attr {
				switch a.Key {
				case "property", "name":
					name = strings.ToLower(a.Val)
				case "content":
					content = a.Val
				}
			}
			if found[name] == "" {
				found[name] = content
			}
		}
	}
	first := func(limit int, names ...string) string {
		for _, n := range names {
			if rs := []rune(strings.Join(strings.Fields(found[n]), " ")); len(rs) > limit {
				return string(rs[:limit-1]) + "\u2026"
			} else if len(rs) > 0 {
				return string(rs)
			}
		}
		return ""
	}
	return &linkPreview{Title: first(200, "og:title", "twitter:title", "<title>"), Desc: first(300, "og:description", "twitter:description", "description")},
		strings.TrimSpace(firstOf(found["og:image:secure_url"], found["og:image"], found["og:image:url"], found["twitter:image"]))
}

func firstOf(list ...string) string {
	for _, s := range list {
		if s != "" {
			return s
		}
	}
	return ""
}

// smallJPEG shrinks a picture to at most side pixels. It returns nothing for what it cannot read.
func smallJPEG(data []byte, side int) []byte {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width*cfg.Height > previewPixels {
		return nil
	}
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil
	}
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	if long := max(w, h); long > side {
		w, h = max(1, w*side/long), max(1, h*side/long)
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(dst, dst.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src) // JPEG has no transparency
	draw.CatmullRom.Scale(dst, dst.Bounds(), src, src.Bounds(), draw.Over, nil)
	var out bytes.Buffer
	if jpeg.Encode(&out, dst, &jpeg.Options{Quality: 78}) != nil {
		return nil
	}
	return out.Bytes()
}

// addPreview puts a preview into a text message, if it belongs to a link in it.
func addPreview(msg *waE2E.Message, text string, p *linkPreview) *waE2E.Message {
	if p == nil {
		return msg
	}
	matched := p.URL
	if !strings.Contains(text, matched) { // "www.example.com" is stored with the https:// it was opened with
		if matched = strings.TrimPrefix(matched, "https://"); !strings.Contains(text, matched) {
			return msg
		}
	}
	e := msg.GetExtendedTextMessage()
	if e == nil {
		e = &waE2E.ExtendedTextMessage{Text: proto.String(text)}
		msg = &waE2E.Message{ExtendedTextMessage: e}
	}
	e.MatchedText, e.Title, e.JPEGThumbnail = proto.String(matched), proto.String(p.Title), p.thumb
	if p.Desc != "" {
		e.Description = proto.String(p.Desc)
	}
	return msg
}

// textExtras is what a text message carries besides its text: a link preview, or the background of a story.
func textExtras(e *waE2E.ExtendedTextMessage) (meta *mediaMeta, thumb []byte) {
	if c := e.GetBackgroundArgb(); c != 0 {
		meta = &mediaMeta{Bg: "#" + hex6(c)}
	}
	link := e.GetMatchedText()
	if link == "" || e.GetTitle() == "" || !strings.Contains(e.GetText(), link) { // a preview may not point somewhere else than the text
		return meta, nil
	}
	if u, err := url.Parse(link); err == nil && u.Scheme == "" {
		link = "https://" + link
	}
	if link = webLink(link); link == "" {
		return meta, nil
	}
	if meta == nil {
		meta = &mediaMeta{}
	}
	meta.Preview = &linkPreview{URL: link, Title: e.GetTitle(), Desc: e.GetDescription()}
	return meta, e.GetJPEGThumbnail()
}

func hex6(argb uint32) string {
	const digits = "0123456789abcdef"
	out := make([]byte, 6)
	for i := range out {
		out[i] = digits[argb>>(20-4*i)&15]
	}
	return string(out)
}

func jpegURI(b []byte) string {
	if len(b) == 0 {
		return ""
	}
	return "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(b)
}
