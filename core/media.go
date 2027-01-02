package main

import (
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"golang.org/x/sync/singleflight"
	"google.golang.org/protobuf/proto"
)

var (
	mediaDir   string // decrypted media cache (bounded, safe to purge)
	stickerDir string // user's saved stickers (never purged)
	flight     singleflight.Group
)

const mediaCacheLimit = 1 << 30 // 1 GiB

func initMediaDirs(dataDir string) error {
	mediaDir = filepath.Join(dataDir, "media")
	stickerDir = filepath.Join(dataDir, "stickers")
	for _, d := range []string{mediaDir, stickerDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return err
		}
	}
	go evictMedia()
	return initAvatarDir(dataDir)
}

// evictMedia deletes the least recently written cache files once the cache exceeds its limit.
func evictMedia() {
	entries, err := os.ReadDir(mediaDir)
	if err != nil {
		return
	}
	type f struct {
		path string
		size int64
		mod  time.Time
	}
	var files []f
	var total int64
	for _, e := range entries {
		if info, err := e.Info(); err == nil && !e.IsDir() {
			files = append(files, f{filepath.Join(mediaDir, e.Name()), info.Size(), info.ModTime()})
			total += info.Size()
		}
	}
	if total <= mediaCacheLimit {
		return
	}
	sort.Slice(files, func(i, j int) bool { return files[i].mod.Before(files[j].mod) })
	for _, x := range files {
		if total <= mediaCacheLimit*8/10 {
			break
		}
		if os.Remove(x.path) == nil {
			total -= x.size
		}
	}
}

func extFor(kind string, m mediaMeta) string {
	if e := strings.ToLower(filepath.Ext(m.Name)); e != "" && len(e) <= 6 {
		return e
	}
	switch strings.SplitN(m.Mime, ";", 2)[0] {
	case "image/jpeg":
		return ".jpg"
	case "image/png":
		return ".png"
	case "image/webp":
		return ".webp"
	case "image/gif":
		return ".gif"
	case "video/mp4":
		return ".mp4"
	case "video/webm":
		return ".webm"
	case "audio/ogg":
		return ".ogg"
	case "audio/mpeg":
		return ".mp3"
	case "audio/mp4":
		return ".m4a"
	}
	switch kind {
	case "sticker":
		return ".webp"
	case "image":
		return ".jpg"
	case "video":
		return ".mp4"
	case "audio":
		return ".ogg"
	}
	return ".bin"
}

func cachePath(chat, id, kind string, m mediaMeta) string {
	h := sha1.Sum([]byte(chat + "|" + id))
	return filepath.Join(mediaDir, hex.EncodeToString(h[:8])+extFor(kind, m))
}

func downloadable(kind string, raw []byte) (whatsmeow.DownloadableMessage, error) {
	var m interface {
		proto.Message
		whatsmeow.DownloadableMessage
	}
	switch kind {
	case "image":
		m = &waE2E.ImageMessage{}
	case "video":
		m = &waE2E.VideoMessage{}
	case "sticker":
		m = &waE2E.StickerMessage{}
	case "audio":
		m = &waE2E.AudioMessage{}
	case "document":
		m = &waE2E.DocumentMessage{}
	default:
		return nil, fmt.Errorf("kind %q has no media", kind)
	}
	if err := proto.Unmarshal(raw, m); err != nil {
		return nil, err
	}
	return m, nil
}

// ensureMedia returns the path of the decrypted file, downloading it on first use.
func ensureMedia(ctx context.Context, chat, id string) (string, error) {
	kind, meta, raw, err := getMedia(chat, id)
	if err != nil {
		return "", err
	}
	return fetchMedia(ctx, chat+"|"+id, cachePath(chat, id, kind, meta), kind, raw)
}

// fetchMedia downloads the file described by raw to path, unless it is there already. Callers with the same key share
// one download.
func fetchMedia(ctx context.Context, key, path, kind string, raw []byte) (string, error) {
	v, err, _ := flight.Do(key, func() (any, error) {
		if st, err := os.Stat(path); err == nil && st.Size() > 0 {
			now := time.Now()
			_ = os.Chtimes(path, now, now) // recently used files survive eviction
			return path, nil
		}
		if len(raw) == 0 {
			return "", errors.New("no download info stored for this message")
		}
		dm, err := downloadable(kind, raw)
		if err != nil {
			return "", err
		}
		tmp := path + ".part"
		f, err := os.Create(tmp)
		if err != nil {
			return "", err
		}
		err = wa.DownloadToFile(ctx, dm, f)
		f.Close()
		if err != nil {
			os.Remove(tmp)
			return "", err
		}
		return path, os.Rename(tmp, path)
	})
	if err != nil {
		return "", err
	}
	return v.(string), nil
}

// uploadCached uploads data, or reuses a recent upload of identical bytes. Concurrent calls for the
// same bytes (for example a send racing a background prewarm) share one upload.
func uploadCached(ctx context.Context, data []byte, mt whatsmeow.MediaType) (whatsmeow.UploadResponse, error) {
	h := sha256.Sum256(data)
	key := "v2|" + hex.EncodeToString(h[:]) + "|" + string(mt)
	v, err, _ := flight.Do("up|"+key, func() (any, error) {
		if up, ok := getUpload(key); ok {
			fmt.Fprintf(os.Stderr, "upload: reused cached upload (%d KB)\n", len(data)/1024)
			return up, nil
		}
		t := time.Now()
		var up whatsmeow.UploadResponse
		var err error
		if id, ok := ctx.Value(progressKey{}).(int); ok {
			up, err = uploadWithProgress(ctx, data, mt, id)
		} else {
			up, err = wa.Upload(ctx, data, mt)
		}
		fmt.Fprintf(os.Stderr, "upload: %d KB in %d ms (err=%v)\n", len(data)/1024, time.Since(t).Milliseconds(), err)
		if err == nil && !onceFrom(ctx) { // (the key to a one-time photo is not kept)
			putUpload(key, up)
		}
		return up, err
	})
	if err != nil {
		return whatsmeow.UploadResponse{}, err
	}
	return v.(whatsmeow.UploadResponse), nil
}

var prewarmMu sync.Mutex

// prewarmStickers uploads library stickers in the background so sending one later is instant.
func prewarmStickers(ctx context.Context, paths []string) {
	prewarmMu.Lock() // one prewarm batch at a time
	defer prewarmMu.Unlock()
	for _, p := range paths {
		if data, err := os.ReadFile(p); err == nil {
			_, _ = uploadCached(ctx, data, whatsmeow.MediaImage)
		}
	}
}
func guessMime(path string) string {
	ext := strings.ToLower(filepath.Ext(path))
	switch ext {
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".png":
		return "image/png"
	case ".webp":
		return "image/webp"
	case ".gif":
		return "image/gif"
	case ".mp4", ".m4v":
		return "video/mp4"
	case ".mov":
		return "video/quicktime"
	case ".webm":
		return "video/webm"
	}
	if m := mime.TypeByExtension(ext); m != "" {
		return m
	}
	return "application/octet-stream"
}

func isAnimatedWebP(data []byte) bool {
	return len(data) > 30 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP" && strings.Contains(string(data[12:min(len(data), 64)]), "ANIM")
}

// sendFile uploads path and sends it to a chat as an image, video or document.
func sendFile(ctx context.Context, to types.JID, path, caption string) (msgRow, error) {
	return sendFileEx(ctx, to, path, caption, false)
}

// sendFileEx is sendFile with an option to mark a video as a looping GIF.
func sendFileEx(ctx context.Context, to types.JID, path, caption string, gif bool) (msgRow, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return msgRow{}, err
	}
	mt := guessMime(path)
	name := filepath.Base(path)
	kind, wmt := "document", whatsmeow.MediaDocument
	switch {
	case strings.HasPrefix(mt, "image/"):
		kind, wmt = "image", whatsmeow.MediaImage
	case strings.HasPrefix(mt, "video/"):
		kind, wmt = "video", whatsmeow.MediaVideo
	}
	if onceFrom(ctx) {
		if err := onceAllowed(to, kind); err != nil {
			return msgRow{}, err
		}
	}
	up, err := uploadCached(ctx, data, wmt)
	if err != nil {
		return msgRow{}, err
	}
	var msg *waE2E.Message
	var sub proto.Message
	switch kind {
	case "image":
		im := &waE2E.ImageMessage{URL: &up.URL, DirectPath: &up.DirectPath, MediaKey: up.MediaKey, Mimetype: &mt,
			FileEncSHA256: up.FileEncSHA256, FileSHA256: up.FileSHA256, FileLength: &up.FileLength}
		if caption != "" {
			im.Caption = &caption
		}
		msg, sub = &waE2E.Message{ImageMessage: im}, im
	case "video":
		vm := &waE2E.VideoMessage{URL: &up.URL, DirectPath: &up.DirectPath, MediaKey: up.MediaKey, Mimetype: &mt,
			FileEncSHA256: up.FileEncSHA256, FileSHA256: up.FileSHA256, FileLength: &up.FileLength}
		if caption != "" {
			vm.Caption = &caption
		}
		if gif {
			vm.GifPlayback = proto.Bool(true)
			vm.GifAttribution = waE2E.VideoMessage_GIPHY.Enum()
		}
		msg, sub = &waE2E.Message{VideoMessage: vm}, vm
	default:
		dm := &waE2E.DocumentMessage{URL: &up.URL, DirectPath: &up.DirectPath, MediaKey: up.MediaKey, Mimetype: &mt,
			FileEncSHA256: up.FileEncSHA256, FileSHA256: up.FileSHA256, FileLength: &up.FileLength, FileName: &name}
		if caption != "" {
			dm.Caption = &caption
		}
		msg, sub = &waE2E.Message{DocumentMessage: dm}, dm
	}
	return finishSend(ctx, to, msg, sub, kind, caption, mediaMeta{Mime: mt, Name: name, Size: up.FileLength, Gif: gif}, data, path)
}

// sendSticker uploads a WebP file and sends it as a sticker.
func sendSticker(ctx context.Context, to types.JID, path string) (msgRow, error) {
	var data []byte
	if path == "builtin:nuke" { // the sticker bundled in the program (see nuke.go)
		data = nukeSticker
	} else {
		var err error
		if data, err = os.ReadFile(path); err != nil {
			return msgRow{}, err
		}
	}
	if len(data) < 12 || string(data[:4]) != "RIFF" || string(data[8:12]) != "WEBP" {
		return msgRow{}, errors.New("stickers must be WebP files")
	}
	up, err := uploadCached(ctx, data, whatsmeow.MediaImage)
	if err != nil {
		return msgRow{}, err
	}
	mt, anim := "image/webp", isAnimatedWebP(data)
	sm := &waE2E.StickerMessage{URL: &up.URL, DirectPath: &up.DirectPath, MediaKey: up.MediaKey, Mimetype: &mt,
		FileEncSHA256: up.FileEncSHA256, FileSHA256: up.FileSHA256, FileLength: &up.FileLength,
		Width: proto.Uint32(512), Height: proto.Uint32(512), IsAnimated: &anim}
	return finishSend(ctx, to, &waE2E.Message{StickerMessage: sm}, sm, "sticker", "",
		mediaMeta{Mime: mt, W: 512, H: 512, Anim: anim, Size: up.FileLength}, data, path)
}

func finishSend(ctx context.Context, to types.JID, msg *waE2E.Message, sub proto.Message, kind, caption string, meta mediaMeta, data []byte, _ string) (msgRow, error) {
	var quote *replyInfo
	if id := replyFrom(ctx); id != "" {
		ci := &waE2E.ContextInfo{}
		if quote = addQuote(ctx, ci, to, id); quote != nil {
			setContext(msg, ci)
		}
	}
	once := onceFrom(ctx)
	if once {
		msg = wrapOnce(msg)
	}
	t := time.Now()
	resp, err := sendMsg(ctx, to, msg)
	fmt.Fprintf(os.Stderr, "send %s: %d ms (err=%v)\n", kind, time.Since(t).Milliseconds(), err)
	if err != nil {
		return msgRow{}, err
	}
	raw, _ := proto.Marshal(sub)
	self := ""
	if wa.Store.ID != nil {
		self = wa.Store.ID.String()
	}
	m := msgRow{ID: resp.ID, Chat: to.String(), Sender: self, FromMe: true, IsGroup: to.Server == types.GroupServer,
		TS: resp.Timestamp.Unix(), Kind: kind, Text: caption, Media: &meta, Reply: quote, raw: raw}
	if once { // like one we receive: only a placeholder stays
		m.Kind, m.Text, m.Media, m.raw = "viewonce", "", &mediaMeta{Mime: meta.Mime}, nil
	} else if p, ok := sub.(interface{ GetJPEGThumbnail() []byte }); ok {
		m.thumb = p.GetJPEGThumbnail()
		m.ThumbURI = jpegURI(m.thumb)
	}
	if _, err := saveMessage(m); err != nil || once {
		return m, err
	}
	// Seed the cache so our own media shows instantly without a download.
	if p := cachePath(m.Chat, m.ID, kind, meta); p != "" {
		_ = os.WriteFile(p, data, 0o600)
	}
	return m, nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// addSticker copies a WebP into the sticker library, deduplicated by content hash.
func addSticker(src string) (string, error) {
	data, err := os.ReadFile(src)
	if err != nil {
		return "", err
	}
	return addStickerBytes(data)
}

// addStickerBytes stores WebP data in the sticker library, deduplicated by content hash.
func addStickerBytes(data []byte) (string, error) {
	if len(data) < 12 || string(data[:4]) != "RIFF" || string(data[8:12]) != "WEBP" {
		return "", errors.New("stickers must be WebP files")
	}
	if len(data) > 2<<20 {
		return "", errors.New("that sticker is too large")
	}
	h := sha256.Sum256(data)
	dst := filepath.Join(stickerDir, hex.EncodeToString(h[:10])+".webp")
	if _, err := os.Stat(dst); err == nil {
		return dst, nil
	}
	return dst, os.WriteFile(dst, data, 0o600)
}

// removeSticker deletes one file from the sticker library. The path comes from the UI, so it must be
// a direct child of the library folder and a .webp file; anything else is refused.
func removeSticker(p string) error {
	abs, err := filepath.Abs(p)
	if err != nil {
		return err
	}
	dir, err := filepath.Abs(stickerDir)
	if err != nil {
		return err
	}
	rel, err := filepath.Rel(dir, abs)
	if err != nil || rel == "." || filepath.IsAbs(rel) || strings.HasPrefix(rel, "..") ||
		strings.ContainsRune(rel, filepath.Separator) || !strings.EqualFold(filepath.Ext(rel), ".webp") {
		return errors.New("not a sticker in the library")
	}
	return os.Remove(abs)
}

func listStickers() []string {
	entries, _ := os.ReadDir(stickerDir)
	type s struct {
		p string
		t time.Time
	}
	var all []s
	for _, e := range entries {
		if info, err := e.Info(); err == nil && strings.HasSuffix(e.Name(), ".webp") {
			all = append(all, s{filepath.Join(stickerDir, e.Name()), info.ModTime()})
		}
	}
	sort.Slice(all, func(i, j int) bool { return all[i].t.After(all[j].t) })
	out := make([]string, len(all))
	for i, x := range all {
		out[i] = x.p
	}
	return out
}

// saveToDownloads copies a cached file into the user's Downloads folder without overwriting.
func saveToDownloads(src, name string) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(home, "Downloads")
	_ = os.MkdirAll(dir, 0o755)
	name = filepath.Base(name)
	if name == "" || name == "." {
		name = filepath.Base(src)
	}
	ext := filepath.Ext(name)
	base := strings.TrimSuffix(name, ext)
	dst := filepath.Join(dir, name)
	for i := 1; ; i++ {
		if _, err := os.Stat(dst); os.IsNotExist(err) {
			break
		}
		dst = filepath.Join(dir, fmt.Sprintf("%s (%d)%s", base, i, ext))
	}
	return dst, copyFile(src, dst)
}

const maxPasteBytes = 11 << 20 // keeps the base64 line under the core's 16 MiB command limit

// sendPastedImage sends an image that arrived as base64 (clipboard paste). The type is sniffed from the
// bytes, never trusted from the UI, and the temporary file is always removed.
func sendPastedImage(ctx context.Context, to types.JID, b64, caption string) (msgRow, error) {
	if len(b64) > maxPasteBytes*4/3+16 {
		return msgRow{}, errors.New("image too large (max 11 MB)")
	}
	data, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return msgRow{}, errors.New("bad image data")
	}
	if len(data) > maxPasteBytes {
		return msgRow{}, errors.New("image too large (max 11 MB)")
	}
	ext := map[string]string{"image/png": ".png", "image/jpeg": ".jpg", "image/gif": ".gif", "image/webp": ".webp"}[http.DetectContentType(data)]
	if ext == "" {
		return msgRow{}, errors.New("not a supported image (PNG, JPEG, GIF or WebP)")
	}
	f, err := os.CreateTemp(mediaDir, "paste-*"+ext)
	if err != nil {
		return msgRow{}, err
	}
	defer os.Remove(f.Name())
	_, werr := f.Write(data)
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		return msgRow{}, werr
	}
	return sendFile(ctx, to, f.Name(), caption)
}
