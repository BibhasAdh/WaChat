package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

// Channels (WhatsApp calls them newsletters internally). Unlike chats, their posts live on WhatsApp's servers and
// are not end-to-end encrypted: we fetch them page by page and keep a local copy. Every post has a server id that
// grows with time; it is what paging, reactions and view counts refer to.

const (
	channelPage     = 50
	channelMaxPages = 5 // how far back one sync goes to close a gap before it gives up on the older cached posts
	channelSyncGap  = 10 * time.Minute
)

type channelInfo struct {
	JID       string `json:"jid"`
	Name      string `json:"name"`
	Desc      string `json:"desc"`
	Subs      int    `json:"subs"`
	Verified  bool   `json:"verified"`
	Muted     bool   `json:"muted"`
	Admin     bool   `json:"admin"` // we may post in it
	Invite    string `json:"invite"`
	Reactions bool   `json:"reactions"` // followers may react
}

func isChannel(chat string) bool { return strings.HasSuffix(chat, "@"+types.NewsletterServer) }

func channelFrom(n *types.NewsletterMetadata) channelInfo {
	t := n.ThreadMeta
	c := channelInfo{JID: n.ID.String(), Name: t.Name.Text, Desc: t.Description.Text, Subs: t.SubscriberCount, Invite: t.InviteCode,
		Verified:  t.VerificationState == types.NewsletterVerificationStateVerified,
		Reactions: !strings.EqualFold(string(t.Settings.ReactionCodes.Value), string(types.NewsletterReactionsModeNone)),
		Muted:     true} // WhatsApp mutes channels until you ask for their notifications
	if v := n.ViewerMeta; v != nil {
		c.Muted = v.Mute != types.NewsletterMuteOff
		c.Admin = v.Role == types.NewsletterRoleAdmin || v.Role == types.NewsletterRoleOwner
	}
	return c
}

// ---- the channels we follow ----

func saveChannel(c channelInfo) {
	_, _ = db.Exec(`INSERT INTO channels(jid,name,descr,subs,verified,muted,admin,invite,reactions) VALUES(?,?,?,?,?,?,?,?,?)
ON CONFLICT(jid) DO UPDATE SET name=excluded.name, descr=excluded.descr, subs=excluded.subs, verified=excluded.verified,
  muted=excluded.muted, admin=excluded.admin, invite=excluded.invite, reactions=excluded.reactions`,
		c.JID, c.Name, c.Desc, c.Subs, c.Verified, c.Muted, c.Admin, c.Invite, c.Reactions)
	setChatName(c.JID, c.Name, true)
}

// forgetChannel drops a channel we no longer follow, with its cached posts.
func forgetChannel(jid string) {
	_, _ = db.Exec(`DELETE FROM channels WHERE jid=?`, jid)
	deleteChatLocal(jid)
}

func listChannels() []channelInfo {
	out := []channelInfo{}
	rows, err := db.Query(`SELECT jid,name,descr,subs,verified,muted,admin,invite,reactions FROM channels ORDER BY name COLLATE NOCASE`)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var c channelInfo
		if rows.Scan(&c.JID, &c.Name, &c.Desc, &c.Subs, &c.Verified, &c.Muted, &c.Admin, &c.Invite, &c.Reactions) == nil {
			out = append(out, c)
		}
	}
	return out
}

// replaceChannels makes the stored list match what WhatsApp says we follow.
func replaceChannels(list []channelInfo) {
	keep := map[string]bool{}
	for _, c := range list {
		keep[c.JID] = true
		saveChannel(c)
	}
	for _, c := range listChannels() {
		if !keep[c.JID] {
			forgetChannel(c.JID)
		}
	}
}

func refreshChannels(ctx context.Context) error {
	_, err, _ := flight.Do("channels", func() (any, error) {
		subs, err := wa.GetSubscribedNewsletters(ctx)
		if err != nil {
			return nil, err
		}
		list := make([]channelInfo, 0, len(subs))
		for _, n := range subs {
			if n != nil {
				list = append(list, channelFrom(n))
			}
		}
		replaceChannels(list)
		return nil, nil
	})
	return err
}

func refreshChannel(ctx context.Context, jid types.JID) error {
	n, err := wa.GetNewsletterInfo(ctx, jid)
	if err != nil {
		return err
	}
	if n == nil {
		return errors.New("that channel no longer exists")
	}
	saveChannel(channelFrom(n))
	return nil
}

func channelsChanged() { emit(map[string]any{"type": "channels_changed"}) }

var (
	channelSyncMu   sync.Mutex
	channelSyncedAt time.Time
)

// syncChannels runs once we are online: it refreshes the list, then fetches what every channel posted meanwhile.
func syncChannels(ctx context.Context) {
	if err := refreshChannels(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "channels:", err)
		return
	}
	channelsChanged()
	channelSyncMu.Lock()
	defer channelSyncMu.Unlock()
	if time.Since(channelSyncedAt) < channelSyncGap { // a flaky connection must not refetch everything each time
		return
	}
	channelSyncedAt = time.Now()
	for _, c := range listChannels() {
		jid, err := types.ParseJID(c.JID)
		if err != nil {
			continue
		}
		if _, err := syncChannel(ctx, jid); err != nil {
			fmt.Fprintf(os.Stderr, "channel %s: %v\n", c.JID, err)
			if transient(err) {
				channelSyncedAt = time.Time{} // went offline: do it over after the reconnect
				break
			}
		}
	}
	channelsChanged()
}

// ---- posts ----

func rxJSON(counts map[string]int) any {
	if counts == nil {
		return nil // unknown, as opposed to "no reactions"
	}
	b, _ := json.Marshal(counts)
	return string(b)
}

// postRow turns a fetched post into the row we cache. ok=false for kinds we do not show.
func postRow(chat types.JID, p *types.NewsletterMessage) (msgRow, bool) {
	if p.Message == nil {
		return msgRow{}, false
	}
	ev := (&events.Message{RawMessage: p.Message, Info: types.MessageInfo{
		MessageSource: types.MessageSource{Chat: chat, Sender: chat}, ID: p.MessageID, ServerID: p.MessageServerID, Timestamp: p.Timestamp,
	}}).UnwrapRaw()
	m, ok := rowFromEvent(ev)
	m.Views, m.RxCounts = p.ViewsCount, p.ReactionCounts
	return m, ok
}

// storePost saves a post, or brings our copy of it up to date. live posts count as unread.
func storePost(m msgRow, live bool) (isNew, edited bool, err error) {
	var id, text string
	err = db.QueryRow(`SELECT id,text FROM messages WHERE chat=? AND (id=? OR (server_id=? AND server_id>0)) LIMIT 1`, m.Chat, m.ID, m.ServerID).Scan(&id, &text)
	if errors.Is(err, sql.ErrNoRows) {
		isNew, err = saveMessageAs(m, live)
		return isNew, false, err
	}
	if err != nil {
		return false, false, err
	}
	edited = text != m.Text
	var raw any
	if len(m.raw) > 0 {
		raw = m.raw // download links expire, so the newest one is worth keeping
	}
	_, err = db.Exec(`UPDATE messages SET text=?, edited=MAX(edited,?), raw=COALESCE(?,raw), server_id=MAX(server_id,?), views=MAX(views,?),
  rx_counts=COALESCE(?,rx_counts) WHERE chat=? AND id=?`, m.Text, edited, raw, m.ServerID, m.Views, rxJSON(m.RxCounts), m.Chat, id)
	if err == nil && edited {
		refreshChatPreview(m.Chat)
		emit(map[string]any{"type": "edited", "chat": m.Chat, "id": id, "text": m.Text})
	}
	return false, edited, err
}

type channelFetch func(before int) ([]*types.NewsletterMessage, error)

func fetchFrom(ctx context.Context, jid types.JID) channelFetch {
	return func(before int) ([]*types.NewsletterMessage, error) {
		return wa.GetNewsletterMessages(ctx, jid, &whatsmeow.GetNewsletterMessagesParams{Count: channelPage, Before: before})
	}
}

// storePage saves one page of posts. Posts newer than unreadAfter are marked unread (0: none are). It returns the
// lowest and highest server id of the page and how many posts were new.
func storePage(jid types.JID, page []*types.NewsletterMessage, unreadAfter int) (lo, hi, added int, err error) {
	chat := jid.String()
	present := map[int]bool{}
	for _, p := range page {
		sid := p.MessageServerID
		if lo == 0 || sid < lo {
			lo = sid
		}
		hi = max(hi, sid)
		if p.Message == nil {
			continue // deleted by the channel
		}
		present[sid] = true
		m, ok := postRow(jid, p)
		if !ok {
			continue
		}
		isNew, _, e := storePost(m, unreadAfter > 0 && sid > unreadAfter)
		if e != nil {
			return lo, hi, added, e
		}
		if isNew {
			added++
		}
	}
	updateStats(chat, page)
	// Whatever we hold inside this range that the server no longer lists was deleted there.
	var gone []string
	if rows, e := db.Query(`SELECT id,server_id FROM messages WHERE chat=? AND server_id>=? AND server_id<=? AND server_id>0`, chat, lo, hi); e == nil {
		for rows.Next() {
			var id string
			var sid int
			if rows.Scan(&id, &sid) == nil && !present[sid] {
				gone = append(gone, id)
			}
		}
		rows.Close()
	}
	for _, id := range gone {
		deleteLocal(chat, id)
	}
	return lo, hi, added, nil
}

// syncChannel fetches the newest posts. The cache must stay free of holes, because paging back starts at its oldest
// post: we walk back until we meet what the last sync had, and drop the older posts if that is too far away.
func syncChannel(ctx context.Context, jid types.JID) (int, error) {
	v, err, _ := flight.Do("channel|"+jid.String(), func() (any, error) { return syncChannelWith(jid, fetchFrom(ctx, jid)) })
	n, _ := v.(int)
	return n, err
}

func syncChannelWith(jid types.JID, fetch channelFetch) (int, error) {
	chat := jid.String()
	var prev int
	_ = db.QueryRow(`SELECT synced_to FROM channels WHERE jid=?`, chat).Scan(&prev)
	before, top, added, joined := 0, 0, 0, false
	for range channelMaxPages {
		page, err := fetch(before)
		if err != nil {
			return added, err
		}
		if len(page) == 0 { // the very beginning of the channel
			joined = true
			break
		}
		lo, hi, n, err := storePage(jid, page, prev)
		added += n
		if err != nil {
			return added, err
		}
		if before > 0 && lo >= before {
			break
		}
		top, before = max(top, hi), lo
		if prev == 0 {
			break // first time: one page is enough, older posts load on demand
		}
		if lo <= prev {
			joined = true
			break
		}
	}
	if !joined && before > 0 {
		_, _ = db.Exec(`DELETE FROM messages WHERE chat=? AND server_id<?`, chat, before)
	}
	if top > prev {
		_, _ = db.Exec(`UPDATE channels SET synced_to=? WHERE jid=?`, top, chat)
	}
	return added, nil
}

// olderPosts fetches the posts before the oldest cached one. 0 means there is nothing older.
func olderPosts(jid types.JID, fetch channelFetch) (int, error) {
	var before int
	_ = db.QueryRow(`SELECT COALESCE(MIN(server_id),0) FROM messages WHERE chat=? AND server_id>0`, jid.String()).Scan(&before)
	for range channelMaxPages { // a whole page can consist of posts we do not show
		page, err := fetch(before)
		if err != nil || len(page) == 0 {
			return 0, err
		}
		lo, _, added, err := storePage(jid, page, 0)
		if err != nil || added > 0 {
			return added, err
		}
		if before > 0 && lo >= before {
			return 0, nil
		}
		before = lo
	}
	return 0, nil
}

// updateStats stores new view and reaction counts and tells the UI about them.
func updateStats(chat string, posts []*types.NewsletterMessage) {
	items := []map[string]any{}
	for _, p := range posts {
		if p.ViewsCount == 0 && p.ReactionCounts == nil {
			continue
		}
		var id string
		if db.QueryRow(`SELECT id FROM messages WHERE chat=? AND server_id=? AND server_id>0`, chat, p.MessageServerID).Scan(&id) != nil {
			continue
		}
		_, _ = db.Exec(`UPDATE messages SET views=MAX(views,?), rx_counts=COALESCE(?,rx_counts) WHERE chat=? AND id=?`,
			p.ViewsCount, rxJSON(p.ReactionCounts), chat, id)
		it := map[string]any{"id": id, "views": p.ViewsCount}
		if p.ReactionCounts != nil {
			it["rx_counts"] = p.ReactionCounts
		}
		items = append(items, it)
	}
	if len(items) > 0 {
		emit(map[string]any{"type": "channel_stats", "chat": chat, "items": items})
	}
}

// handleChannelMessage takes in a post that was just published, changed or deleted.
func handleChannelMessage(ctx context.Context, v *events.Message) {
	if v.Info.StanzaTag == "status" { // a channel's status update, not a post
		return
	}
	chat := v.Info.Chat.String()
	if v.Info.Edit == types.EditAttributeAdminRevoke || v.Info.Edit == types.EditAttributeSenderRevoke {
		deleteLocal(chat, v.Info.ID)
		return
	}
	if handleRevoke(v.Message, v.Info.Chat) {
		return
	}
	m, ok := rowFromEvent(v)
	if !ok {
		return
	}
	if v.Info.Edit == types.EditAttributeAdminEdit {
		var n int
		if db.QueryRow(`SELECT COUNT(*) FROM messages WHERE chat=? AND id=?`, chat, m.ID).Scan(&n) != nil || n == 0 {
			return // an old post we have not loaded; it arrives edited when we do
		}
	}
	if isNew, _, err := storePost(m, true); err != nil || !isNew {
		return
	}
	emitMessage(m)
	go resolveName(ctx, v.Info.Chat, "", false)
}

// ---- reactions ----

// moveReaction changes our own share of a post's reaction counts from one emoji to another ("" = none).
func moveReaction(counts map[string]int, from, to string) map[string]int {
	out := map[string]int{}
	for k, n := range counts {
		out[k] = n
	}
	if from == to {
		return out
	}
	if from != "" {
		if out[from]--; out[from] <= 0 {
			delete(out, from)
		}
	}
	if to != "" {
		out[to]++
	}
	return out
}

func reactToPost(ctx context.Context, jid types.JID, id, emoji string) error {
	chat := jid.String()
	var sid int
	var raw sql.NullString
	if db.QueryRow(`SELECT server_id,rx_counts FROM messages WHERE chat=? AND id=?`, chat, id).Scan(&sid, &raw) != nil || sid == 0 {
		return errors.New("that post is not stored here")
	}
	if err := wa.NewsletterSendReaction(ctx, jid, sid, emoji, ""); err != nil {
		return err
	}
	var mine string
	_ = db.QueryRow(`SELECT emoji FROM reactions WHERE chat=? AND msg_id=? AND user='me'`, chat, id).Scan(&mine)
	counts := map[string]int{}
	_ = json.Unmarshal([]byte(raw.String), &counts)
	_, _ = db.Exec(`UPDATE messages SET rx_counts=? WHERE chat=? AND id=?`, rxJSON(moveReaction(counts, mine, emoji)), chat, id)
	setReaction(chat, id, "me", emoji, time.Now().UnixMilli())
	return nil
}

// ---- pictures ----

// channelPicture downloads a channel's picture, as a small preview or full size. Channels keep it in their metadata, not in the profile-picture service.
func channelPicture(ctx context.Context, jid types.JID, existing string, full bool) (path, picID string, err error) {
	n, err := wa.GetNewsletterInfo(ctx, jid)
	if err != nil {
		return "", "", err
	}
	if n == nil {
		return "", "", nil
	}
	pic := n.ThreadMeta.Preview
	if n.ThreadMeta.Picture != nil && (full || pic.URL == "" && pic.DirectPath == "") {
		pic = *n.ThreadMeta.Picture
	}
	if pic.URL == "" && pic.DirectPath == "" {
		return "", "", nil
	}
	path = avatarFile(jid.String(), pic.ID)
	if full {
		path = fullAvatarFile(jid.String(), pic.ID)
		existing = pic.ID // the file name carries the id, so a file that is there is current
	}
	if pic.ID != "" && pic.ID == existing && fileExists(path) {
		return path, pic.ID, nil
	}
	if pic.URL != "" && pictureHost(pic.URL) {
		return path, pic.ID, downloadTo(ctx, pic.URL, path)
	}
	data, err := wa.DownloadMediaWithOnlyPath(ctx, pic.DirectPath)
	if err != nil {
		return "", "", err
	}
	return path, pic.ID, os.WriteFile(path, data, 0o600)
}

// ---- commands ----

var inviteRe = regexp.MustCompile(`^(?:(?:https?://)?(?:www\.)?whatsapp\.com/channel/)?([A-Za-z0-9_-]{16,64})(?:[/?#].*)?$`)

// inviteCode pulls the code out of a channel link (or accepts the bare code).
func inviteCode(s string) (string, bool) {
	m := inviteRe.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return "", false
	}
	return m[1], true
}

func channelCommand(ctx context.Context, c command) (map[string]any, error) {
	if c.Cmd == "channels" {
		var err error
		if c.Value {
			err = refreshChannels(ctx)
		}
		list := listChannels()
		if err != nil && len(list) == 0 {
			return nil, err
		}
		return map[string]any{"channels": list}, nil
	}
	if c.Cmd == "channel_lookup" {
		code, ok := inviteCode(c.Query)
		if !ok {
			return nil, errors.New("that is not a channel link")
		}
		n, err := wa.GetNewsletterInfoWithInvite(ctx, code)
		if err != nil {
			return nil, err
		}
		if n == nil || n.ID.IsEmpty() {
			return nil, errors.New("no channel found for that link")
		}
		var following bool
		_ = db.QueryRow(`SELECT COUNT(*)>0 FROM channels WHERE jid=?`, n.ID.String()).Scan(&following)
		return map[string]any{"channel": channelFrom(n), "following": following}, nil
	}

	jid, err := types.ParseJID(c.Chat)
	if err != nil || jid.Server != types.NewsletterServer {
		return nil, errors.New("that is not a channel")
	}
	switch c.Cmd {
	case "channel_open": // fetch what is new, and get live view and reaction counts for a while
		added, err := syncChannel(ctx, jid)
		if err != nil {
			return nil, err
		}
		live, err := wa.NewsletterSubscribeLiveUpdates(ctx, jid)
		if err != nil {
			fmt.Fprintln(os.Stderr, "channel live updates:", err)
		}
		return map[string]any{"added": added, "live": int(live.Seconds())}, nil
	case "channel_follow":
		if c.Value {
			if err := wa.FollowNewsletter(ctx, jid); err != nil {
				return nil, err
			}
			if err := refreshChannel(ctx, jid); err != nil {
				return nil, err
			}
			_, err := syncChannel(ctx, jid)
			if err != nil {
				fmt.Fprintln(os.Stderr, "channel sync:", err) // followed all the same; opening it tries again
			}
		} else {
			if err := wa.UnfollowNewsletter(ctx, jid); err != nil {
				return nil, err
			}
			forgetChannel(c.Chat)
		}
		channelsChanged()
		return map[string]any{}, nil
	case "channel_mute":
		if err := wa.NewsletterToggleMute(ctx, jid, c.Value); err != nil {
			return nil, err
		}
		_, _ = db.Exec(`UPDATE channels SET muted=? WHERE jid=?`, c.Value, c.Chat)
		return map[string]any{}, nil
	}
	return nil, errors.New("unknown cmd: " + c.Cmd)
}

// channelRefuses explains why a command cannot be used in a channel (nil: it can).
func channelRefuses(c command) error {
	switch c.Cmd {
	case "send_file", "send_sticker", "send_gif", "send_voice", "send_voice_opus", "send_image_data", "send_poll", "forward", "send_location", "send_contacts", "send_video_note":
		if isChannel(c.To) {
			return errors.New("only text can be posted to a channel from here")
		}
	case "vote_poll":
		if isChannel(c.Chat) {
			return errors.New("vote in channel polls on your phone")
		}
	}
	return nil
}
