"use strict";
// Gallery, starred messages, selecting several messages, scheduled messages, link previews while you type, pictures that
// wait to be sent, and posting stories. Loaded after app.js and uses its functions.

// ---- photos and videos in the viewer ------------------------------------------------------------------
const viewable = (m) => (m.kind === "image" || (m.kind === "video" && !m.media?.note)) && !!m.id && !m.pending;
const GALLERY_PAGE = 60;
const DOWN_ICON = '<path d="M12 4v11M7.5 10.8 12 15.3l4.5-4.5M5 19.5h14"/>';
const COPY_ICON = '<rect x="8.5" y="8.5" width="11" height="11" rx="2.5"/><path d="M15.5 8.5V7A2.5 2.5 0 0 0 13 4.5H7A2.5 2.5 0 0 0 4.5 7v6A2.5 2.5 0 0 0 7 15.5h1.5"/>';
const FWD_ICON = '<path d="M15 7l5 5-5 5M20 12H10a6 6 0 0 0-6 6"/>';
const CHAT_ICON = '<path d="M4 5h16v11H9l-5 4z"/>';

async function copyPicture(m) {
  try {
    const bmp = await createImageBitmap(await (await fetch(await mediaURL(m))).blob());
    const c = document.createElement("canvas"); c.width = bmp.width; c.height = bmp.height;
    c.getContext("2d").drawImage(bmp, 0, 0);
    await navigator.clipboard.write([new ClipboardItem({ "image/png": new Promise((ok) => c.toBlob(ok, "image/png")) })]); // the clipboard only takes PNG
    toast("Picture copied");
  } catch (e) { toast("Could not copy it: " + (e.message || e)); }
}

async function replyFromViewer(m, text) {
  const r = await call({ cmd: "send_text", to: m.chat, text, reply_id: m.id });
  if (!r.ok) return toast("Reply failed: " + r.error);
  playSfx("send");
  onMessage({ id: r.msg_id, chat: m.chat, from_me: true, is_group: m.chat.endsWith("@g.us"), kind: "text", text, sender: "", ts: r.ts, noFx: true,
    reply: { id: m.id, sender: m.from_me ? [...selfUsers][0] || "" : m.sender, kind: m.kind, text: m.text } });
  toast("Reply sent");
}

// What the viewer shows of a message. away: it was opened from a list, so offer to go to the message.
function viewerItem(m, away) {
  return {
    id: m.id, video: m.kind === "video", loop: !!m.media?.gif, thumb: m.thumb, w: m.media?.w, h: m.media?.h, text: mentionText(m),
    title: m.from_me ? "You" : m.push_name || nameOf(m.sender), sub: new Date(m.ts * 1000).toLocaleString([], { day: "numeric", month: "short", year: "numeric", hour: "2-digit", minute: "2-digit" }),
    load: () => mediaURL(m), clip: m.motion ? () => mediaURL(m, "motion") : null,
    reply: isChannel(m.chat) ? null : (text) => replyFromViewer(m, text),
    actions: () => [
      ["Save", DOWN_ICON, (b) => (m.motion ? popMenu(b, [["Save photo", () => saveMedia(m)], ["Save live clip", () => saveMedia(m, true)]]) : saveMedia(m))],
      m.kind === "image" && ["Copy", COPY_ICON, () => copyPicture(m)],
      canForward(m) && ["Forward", FWD_ICON, () => openForward(m)],
      away && ["Show in chat", CHAT_ICON, () => { PhotoViewer.close(); goToMessage(m); }],
    ].filter(Boolean),
  };
}
// Older photos and videos of a chat, page by page, after the newest n.
function olderMedia(chat, n, away) {
  return async () => {
    const r = await call({ cmd: "gallery", chat, key: "media", offset: n, limit: GALLERY_PAGE });
    if (!r.ok) return [];
    n += r.messages.length;
    return r.messages.reverse().map((m) => viewerItem(m, away));
  };
}
function openMedia(m) {
  const all = current?.jid === m.chat ? curMsgs.filter(viewable) : [];
  const i = all.indexOf(m);
  if (i < 0) return PhotoViewer.open({ items: [viewerItem(m)], autoplay: !calm() });
  PhotoViewer.open({ items: all.map((x) => viewerItem(x)), index: i, more: olderMedia(m.chat, all.length), autoplay: !calm() });
}

// A small menu next to a button.
function popMenu(anchor, items) {
  const r = anchor.getBoundingClientRect();
  showMenu(items, r.left, r.bottom + 6);
}

// ---- going to a message -------------------------------------------------------------------------------
async function goToMessage(m) {
  const c = chatFor(m.chat);
  closeModal();
  if (current !== c) await openChat(c);
  if (current === c) await showMessage(c, m.id);
}

// ---- gallery of a chat --------------------------------------------------------------------------------
const GALLERY_TABS = [["media", "Media"], ["files", "Files"], ["links", "Links"]];
const monthOf = (ts) => new Date(ts * 1000).toLocaleDateString([], { month: "long", year: "numeric" });

function openGallery(c, tab = "media") {
  const box = h("div", { class: "gal " + tab }), end = h("div", { class: "cnote" }, "Loading\u2026");
  const all = []; // newest first
  let offset = 0, busy = false, done = false, month = "", grid = null;
  const tileLoad = new IntersectionObserver((es) => { for (const e of es) if (e.isIntersecting) { tileLoad.unobserve(e.target); e.target._load?.(); } }, { rootMargin: "300px" });
  const openAt = (m) => PhotoViewer.open({ items: all.map((x) => viewerItem(x, true)).reverse(), index: all.length - 1 - all.indexOf(m), more: olderMedia(c.jid, offset, true), autoplay: !calm() });
  const tile = (m) => {
    const b = h("button", { type: "button", class: "galt", onclick: () => openAt(m), ariaLabel: m.kind === "video" ? "Video" : "Photo" });
    const put = (src) => b.prepend(h("img", { src, alt: "" }));
    if (m.thumb) put(m.thumb); else if (m.kind === "image") { b._load = () => mediaURL(m).then(put, () => {}); tileLoad.observe(b); }
    if (m.kind === "video") b.append(h("span", { class: "galtag" }, m.media?.gif ? "GIF" : [ico("play", 11), m.media?.dur ? fmtDur(m.media.dur) : ""]));
    else if (m.motion) b.append(h("span", { class: "galtag" }, "LIVE"));
    return b;
  };
  const row = (m) => {
    const from = (m.from_me ? "You" : m.push_name || nameOf(m.sender)) + " \u00B7 " + chatTime(m.ts);
    const jump = pillBtn("Show in chat", () => goToMessage(m), "ghost");
    if (tab === "files") return actRow(m.media?.name || "file", [fmtSize(m.media?.size), from].filter(Boolean).join(" \u00B7 "), pillBtn("Save", () => saveFile(m)), jump);
    const link = m.media?.preview?.url || firstLink(m.text) || "";
    return actRow(m.media?.preview?.title || link, m.media?.preview ? link + " \u00B7 " + from : from, pillBtn("Open", () => openLink(link)), jump);
  };
  const load = async () => {
    if (busy || done) return;
    busy = true;
    const r = await call({ cmd: "gallery", chat: c.jid, key: tab, offset, limit: GALLERY_PAGE });
    busy = false;
    if (!box.isConnected) return;
    if (!r.ok) { end.textContent = "Could not load this: " + r.error; return; }
    offset += r.messages.length;
    done = r.messages.length < GALLERY_PAGE;
    for (const m of r.messages) {
      if (all.some((x) => x.id === m.id)) continue; // (a message came in between two pages)
      all.push(m);
      const mo = monthOf(m.ts);
      if (mo !== month) { month = mo; grid = h("div", { class: tab === "media" ? "galgrid" : "icard" }); box.append(infoSec(mo), grid); }
      grid.append(tab === "media" ? tile(m) : row(m));
    }
    end.textContent = all.length ? (done ? "Only what is stored on this computer is listed." : "") : `No ${tab} in this chat on this computer.`;
    if (!done) { seeEnd.unobserve(end); seeEnd.observe(end); } // still in sight? then the next page follows
  };
  const seeEnd = new IntersectionObserver((es) => { if (es.some((e) => e.isIntersecting)) load(); }, { rootMargin: "400px" });
  openInfoPage(display(c), GALLERY_TABS, tab, (id) => openGallery(c, id), [box, end]);
  seeEnd.observe(end);
}

// ---- starred messages ---------------------------------------------------------------------------------
async function starMessages(ms, on) {
  const r = await call({ cmd: "star", chat: ms[0].chat, ids: ms.map((m) => m.id), value: on });
  if (!r.ok) return toast("Could not change the star: " + r.error);
  toast(ms.length > 1 ? `${ms.length} messages ${on ? "starred" : "unstarred"}` : on ? "Starred" : "Star removed");
}
function onStarred(ev) {
  const m = current && ev.chat === current.jid && curMsgs.find((x) => x.id === ev.id);
  if (!m) return;
  m.starred = ev.value;
  const el = msgEls[curMsgs.indexOf(m)], t = el?.querySelector(":scope > .mtime");
  if (t) { t.textContent = timeText(m); t.classList.toggle("star", !!m.starred); }
  const b = el?.querySelector(".a-star span");
  if (b) b.textContent = m.starred ? "Unstar" : "Star";
}
async function openStarred(c) { // c: only of this chat
  const r = await call({ cmd: "starred", chat: c?.jid || "" });
  if (!r.ok) return toast("Could not load them: " + r.error);
  const rows = r.messages.map((m) => {
    const row = actRow(label(m) || "Message", [c ? "" : display(chatFor(m.chat)), m.from_me ? "You" : m.push_name || nameOf(m.sender), chatTime(m.ts)].filter(Boolean).join(" \u00B7 "),
      pillBtn("Unstar", async () => { await starMessages([m], false); row.remove(); }, "ghost"), pillBtn("Show in chat", () => goToMessage(m)));
    return row;
  });
  openInfoPage("Starred messages", [], "", () => {}, rows.length ? [infoSec(c ? display(c) : "All chats"), iCard(rows)]
    : [h("div", { class: "cnote" }, "No starred messages. Right-click a message and choose Star to find it here again.")]);
}

// ---- selecting several messages -----------------------------------------------------------------------
const SELECT_MAX = 50;
let picked = null; // ids of the selected messages while you are selecting, otherwise null
const pickedMsgs = () => curMsgs.filter((m) => picked?.has(m.id));
const canPick = (m) => !!m?.id && !m.pending && !String(m.id).startsWith("tmp-");

function startSelect(m) {
  picked = new Set([m.id]);
  $("msgs").classList.add("selecting");
  closeActions(); paintSelect();
}
function stopSelect() {
  if (!picked) return;
  picked = null;
  $("msgs").classList.remove("selecting");
  paintSelect();
}
function togglePick(m) {
  if (!canPick(m)) return;
  if (picked.delete(m.id)) { if (!picked.size) return stopSelect(); } else if (picked.size >= SELECT_MAX) return toast(`You can select up to ${SELECT_MAX} messages`);
  else picked.add(m.id);
  paintSelect();
}
function paintSelect() {
  [...msgEls].forEach((el, i) => {
    const on = !!picked?.has(curMsgs[i]?.id);
    el.classList.toggle("picked", on);
  });
  for (const b of $("msgs").querySelectorAll(".agrid > .box")) b.classList.toggle("picked", !!picked?.has(b._owner?.dataset.id));
  const bar = $("selbar");
  bar.hidden = !picked;
  if (!picked) return;
  const ms = pickedMsgs(), post = current && isChannel(current.jid), allStarred = ms.every((m) => m.starred);
  const b = (text, run, off) => h("button", { type: "button", class: "ipill ghost", disabled: !!off, onclick: run }, text);
  bar.replaceChildren(h("b", {}, `${ms.length} selected`),
    b("Copy", () => copyMessages(ms), !ms.some((m) => m.text)),
    post ? null : b(allStarred ? "Unstar" : "Star", async () => { stopSelect(); await starMessages(ms, !allStarred); }),
    b("Forward", () => openForward(ms, stopSelect), !ms.every(canForward)),
    b("Delete", () => askDelete(ms, stopSelect)),
    b("Cancel", stopSelect));
  [...bar.childNodes].forEach((n) => { if (n.nodeType === 3) n.remove(); });
}
function copyMessages(ms) {
  ms = ms.filter((m) => m.text);
  const text = ms.length === 1 ? mentionText(ms[0]) : ms.map((m) => `[${new Date(m.ts * 1000).toLocaleString([], { dateStyle: "short", timeStyle: "short" })}] ${m.from_me ? selfNameStr || "You" : m.push_name || nameOf(m.sender)}: ${mentionText(m)}`).join("\n");
  stopSelect();
  copyText(text, ms.length === 1 ? "Message copied" : `${ms.length} messages copied`);
}
// While selecting, a click anywhere on a message picks it, whatever is under the mouse.
$("msgs").addEventListener("click", (e) => {
  if (!picked) return;
  e.preventDefault(); e.stopPropagation();
  const el = e.target.closest(".agrid > .box")?._owner || e.target.closest("#msgs > *");
  const m = curMsgs[[...msgEls].indexOf(el)];
  if (m) togglePick(m);
}, true);
$("msgs").addEventListener("contextmenu", (e) => { if (picked) { e.preventDefault(); e.stopPropagation(); } }, true);
document.addEventListener("keydown", (e) => { if (picked && e.key === "Escape" && $("modal").hidden) { e.stopPropagation(); stopSelect(); } }, true);

// ---- scheduled messages -------------------------------------------------------------------------------
let scheduled = []; // soonest first
const told = new Set(); // ones that failed and were already pointed out
const whenText = (ts) => new Date(ts * 1000).toLocaleString([], { weekday: "short", day: "numeric", month: "short", hour: "2-digit", minute: "2-digit" });

async function loadScheduled() {
  const r = await call({ cmd: "schedule_list" });
  if (r.ok) setScheduled(r.scheduled);
}
function setScheduled(list) {
  scheduled = list || [];
  for (const s of scheduled) {
    if (!s.problem || told.has(s.id)) continue;
    told.add(s.id);
    const c = chatFor(s.chat), text = s.problem === "missed" ? "A scheduled message was not sent: WaChat was not running or not connected at that time." : "A scheduled message could not be sent: " + s.problem;
    toast(AppLock.locked ? "A scheduled message was not sent" : `${display(c)}: ${text}`);
    appActive().then((on) => { if (!on && prefs.notifs && !prefs.dnd) notifyText(c, text); });
  }
  paintScheduled();
}
function paintScheduled() {
  const mine = current ? scheduled.filter((s) => s.chat === current.jid) : [], bad = mine.some((s) => s.problem), b = $("schedbar");
  b.hidden = !mine.length;
  b.classList.toggle("bad", bad);
  b.replaceChildren(ico(bad ? "warn" : "clock", 15), bad ? "A scheduled message was not sent" : mine.length === 1 ? `Scheduled for ${whenText(mine[0].at)}` : `${mine.length} scheduled messages`);
}
function scheduledRows(list, again, withChat) {
  const act = (cmd, ref, ok) => async () => {
    const r = await call({ cmd, ref });
    if (!r.ok) return toast(r.error);
    setScheduled(r.scheduled); toast(ok); again();
  };
  return list.map((s) => actRow(s.text, [withChat ? display(chatFor(s.chat)) : "", whenText(s.at), s.problem === "missed" ? "not sent: WaChat was not running or offline" : s.problem ? "not sent: " + s.problem : ""].filter(Boolean).join(" \u00B7 "),
    pillBtn("Send now", act("schedule_now", s.id, "Sending\u2026"), "ghost"), pillBtn("Remove", act("schedule_cancel", s.id, "Removed"), "danger")));
}
const localInput = (d) => new Date(d - d.getTimezoneOffset() * 60000).toISOString().slice(0, 16); // what <input type=datetime-local> wants
function openSchedule() {
  const c = current;
  if (!c || isChannel(c.jid)) return;
  const at = (days, hour) => { const d = new Date(); d.setDate(d.getDate() + days); d.setHours(hour, 0, 0, 0); return d; };
  const quick = [["In 1 hour", new Date(Date.now() + 3600e3)], ["This evening", at(0, 19)], ["Tomorrow morning", at(1, 9)], ["Tomorrow evening", at(1, 19)]].filter(([, d]) => d > Date.now() + 60e3);
  const text = h("textarea", { class: "pin schtext", rows: 3, placeholder: "Message", value: $("input").value });
  const when = h("input", { class: "pin", type: "datetime-local", value: localInput(quick[0][1]), min: localInput(new Date()) });
  const go = async () => {
    const t = new Date(when.value).getTime(), out = resolveMentions(text.value, c);
    if (!out.text) return toast("Write the message first");
    if (!(t > Date.now())) return toast("Pick a time in the future");
    const r = await call({ cmd: "schedule_add", to: c.jid, text: prefs.freakChats[c.jid] ? freakify(out.text) : out.text, mentions: out.mentions, url: prefs.linkPreviews ? firstLink(out.text) : "", at: Math.floor(t / 1000) });
    if (!r.ok) return toast("Could not schedule it: " + r.error);
    if (current === c) clearBox();
    setScheduled(r.scheduled);
    closeModal(); toast("Scheduled for " + whenText(t / 1000));
  };
  const mine = scheduled.filter((s) => s.chat === c.jid);
  openModal(h("h2", {}, "Schedule a message"), text, h("div", { class: "schquick" }, quick.map(([t, d]) => pillBtn(t, () => { when.value = localInput(d); }, "ghost"))), when,
    h("p", { class: "dim" }, "WaChat has to be running and online at that time; it may be closed to the tray."),
    h("button", { type: "button", class: "psend", onclick: go }, "Schedule"),
    ...(mine.length ? [infoSec("Waiting in this chat"), iCard(scheduledRows(mine, openSchedule))] : []));
  $("mbox").className = "mbox ios";
  text.focus();
}
function openScheduledList() {
  openInfoPage("Scheduled messages", [], "", () => {}, scheduled.length ? [iCard(scheduledRows(scheduled, openScheduledList, true))]
    : [h("div", { class: "cnote" }, "Nothing is waiting to be sent. Use the plus button in a chat to schedule a message.")]);
}
$("schedbar").onclick = openSchedule;

// ---- link preview of what you are typing --------------------------------------------------------------
let link = null;        // { url, preview, thumb } shown above the text box
let linkOff = "";       // address whose preview you closed
let linkTimer = 0, linkSeq = 0;

// The first web address in a text, the way it will be opened.
function firstLink(text) {
  const f = document.createDocumentFragment();
  appendLinked(f, text || "");
  return f.querySelector("a")?.title || "";
}
const mentionsLink = (text, url) => text.includes(url) || text.includes(url.replace("https://", ""));
function paintLink() {
  $("linkbar").hidden = !link;
  if (!link) return;
  $("lkt").textContent = link.preview.title;
  $("lkd").textContent = link.preview.desc || link.url;
  $("lkimg").hidden = !link.thumb;
  if (link.thumb) $("lkimg").src = link.thumb;
}
function noteLink() {
  clearTimeout(linkTimer);
  const text = $("input").value;
  if (link && !mentionsLink(text, link.url)) { link = null; paintLink(); }
  const seq = ++linkSeq;
  if (!prefs.linkPreviews || !current || isChannel(current.jid) || editing || !hasLink(text)) return;
  linkTimer = setTimeout(async () => { // wait until the address is finished
    const url = firstLink(text);
    if (!url || url === linkOff || url === link?.url) return;
    const r = await call({ cmd: "link_preview", url });
    if (seq !== linkSeq || !r.ok) return;
    link = { url, preview: r.preview, thumb: r.thumb }; paintLink();
  }, 900);
}
// The preview to send with a text, which takes it off the screen.
function takeLink(text) {
  const l = link;
  link = null; linkSeq++; clearTimeout(linkTimer); linkOff = ""; paintLink();
  return l && mentionsLink(text, l.url) ? l : null;
}
$("lkx").onclick = () => { linkOff = link?.url || ""; link = null; paintLink(); };
$("input").addEventListener("input", noteLink);

function previewEl(m) {
  const p = m.media?.preview;
  if (!p || !mentionsLink(m.text || "", p.url)) return null; // (the text may have been edited since)
  let host = ""; try { host = new URL(p.url).hostname.replace(/^www\./, ""); } catch (_) { return null; }
  return h("div", { class: "lpv", title: p.url, onclick: (e) => { e.stopPropagation(); openLink(p.url); } },
    m.thumb ? h("img", { src: m.thumb, alt: "" }) : null, h("div", {}, h("b", {}, p.title), p.desc ? h("span", {}, p.desc) : null, h("small", {}, host)));
}

// ---- a picture that waits to be sent: pasted, picked or dropped ----------------------------------------
const EDITABLE = /\.(jpe?g|png|webp)$/i;
const blobOf = (b64, type) => new Blob([Uint8Array.from(atob(b64), (c) => c.charCodeAt(0))], { type });

function stagePicture(blob, path) {
  clearPaste();
  pasted = { blob, path, url: URL.createObjectURL(blob), once: false };
  paintOnce();
  $("pimg").src = pasted.url;
  $("pinfo").textContent = `${fmtSize(blob.size)} \u00B7 add a caption and press Enter`;
  $("pastebar").hidden = false;
  $("input").focus();
}
async function readPicture(path) { // null when it is not a picture that can be edited
  const r = await call({ cmd: "read_image", path });
  return r.ok ? blobOf(r.data, r.mime) : null;
}
// One picture waits for a caption or an edit, several photos and videos open in a view of their own (batch.js), and
// everything else goes out at once.
async function attachFiles(paths) {
  const c = current;
  if (!c || !paths?.length || PhotoEditor.isOpen || AppLock.locked) return;
  if (PhotoBatch.isOpen) return PhotoBatch.open(paths);
  if (paths.length > 1 && !isChannel(c.jid) && paths.every(PhotoBatch.fits)) return PhotoBatch.open(paths, c);
  if (paths.length === 1 && EDITABLE.test(paths[0]) && !isChannel(c.jid)) {
    const blob = await readPicture(paths[0]);
    if (current !== c) return;
    if (blob) return stagePicture(blob, paths[0]);
  }
  sendFiles(paths);
}
// For one-time viewing: the other person can open it a single time, on their phone.
function paintOnce() { $("ponce").classList.toggle("on", !!pasted?.once); $("ponce").setAttribute("aria-pressed", String(!!pasted?.once)); }
$("ponce").onclick = () => { if (!pasted) return; pasted.once = !pasted.once; paintOnce(); toast(pasted.once ? "It can be opened once" : "It stays in the chat"); $("input").focus(); };
$("pedit").onclick = async () => {
  const p = pasted;
  if (!p || PhotoEditor.isOpen) return;
  try {
    const r = await PhotoEditor.open(p.blob);
    if (r?.edited && pasted === p) { stagePicture(r.blob); pasted.once = p.once; paintOnce(); }
  } catch (e) { toast("Could not open that picture: " + (e.message || e)); }
};

// ---- posting stories ----------------------------------------------------------------------------------
const STATUS = "status@broadcast";
const STORY_COLORS = ["#1f7a5c", "#2563a8", "#6d3fb0", "#a8325c", "#b4531f", "#3d4a57", "#111111"];

function audienceNote() {
  const p = h("p", { class: "dim" }, "Who can see it follows the setting on your phone.");
  call({ cmd: "story_audience" }).then((r) => { if (r.ok) p.textContent = `Visible for 24 hours to: ${r.text}.`; });
  return p;
}
async function storyPosted(r) {
  if (!r.ok) return toast("Could not post it: " + r.error);
  playSfx("send"); toast("Story posted"); loadStories();
}
function newTextStory() {
  let color = STORY_COLORS[0];
  const text = h("textarea", { class: "sttext", placeholder: "Type a story", maxLength: 700, rows: 5 });
  const paint = () => { text.style.background = color; sw.forEach((b, i) => b.classList.toggle("on", STORY_COLORS[i] === color)); };
  const sw = STORY_COLORS.map((c) => h("button", { type: "button", class: "edsw", title: "Background", style: "background:" + c, onclick: () => { color = c; paint(); } }));
  const post = h("button", { type: "button", class: "psend", onclick: async () => {
    if (!text.value.trim()) return toast("Write something first");
    post.disabled = true;
    const r = await call({ cmd: "post_story", to: STATUS, text: text.value, key: color });
    post.disabled = false;
    if (r.ok) closeModal();
    storyPosted(r);
  } }, "Post story");
  openModal(h("h2", {}, "New story"), text, h("div", { class: "edink" }, sw), audienceNote(), post);
  paint(); text.focus();
}
async function newMediaStory() {
  const sel = await window.__TAURI__.dialog.open({ multiple: false, filters: [{ name: "Photos and videos", extensions: ["jpg", "jpeg", "png", "webp", "mp4"] }] });
  const path = sel && [].concat(sel)[0];
  if (!path) return;
  if (EDITABLE.test(path)) {
    const blob = await readPicture(path);
    if (!blob) return toast("That picture cannot be used");
    let r;
    try { r = await PhotoEditor.open(blob, { action: "Post story", caption: "" }); } catch (_) { return toast("That picture cannot be used"); }
    if (!r) return;
    toast("Posting\u2026");
    return storyPosted(await call(r.edited ? { cmd: "send_image_data", to: STATUS, data: await readAsBase64(r.blob), text: r.caption } : { cmd: "send_file", to: STATUS, path, text: r.caption }));
  }
  const cap = h("input", { class: "pin", placeholder: "Add a caption", maxLength: 1000 });
  openModal(h("h2", {}, "Post this video?"), h("p", {}, path.split(/[\\/]/).pop()), cap, audienceNote(),
    h("button", { type: "button", class: "psend", onclick: async () => { const text = cap.value.trim(); closeModal(); toast("Posting\u2026"); storyPosted(await call({ cmd: "send_file", to: STATUS, path, text })); } }, "Post story"));
  cap.focus();
}
$("snew").onclick = (e) => popMenu(e.currentTarget, [["Text", () => { setTab(false); newTextStory(); }], ["Photo or video", () => { setTab(false); newMediaStory(); }]]);

AppLock.start();
listen("core-event", listener).then(handshake); // last of all: events may need any of the above
