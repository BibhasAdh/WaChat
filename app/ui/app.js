"use strict";
const { invoke, convertFileSrc } = window.__TAURI__.core;
const { listen } = window.__TAURI__.event;
const $ = (id) => document.getElementById(id);

const chats = new Map(); // jid -> {jid,name,last,ts,unread}
let current = null;     // chat object
let curMsgs = [];       // messages of the open chat, oldest first
const msgEls = $("msgs").getElementsByClassName("m"); // their elements, in the same order (#msgs also has lines between them)
let nextId = 1;
const pending = new Map();

// Send a command to the core and resolve with its reply.
function call(o) {
  const id = nextId++;
  return new Promise((resolve, reject) => {
    pending.set(id, resolve);
    invoke("core_send", { line: JSON.stringify({ id, ...o }) }).catch((e) => { pending.delete(id); reject(e); });
  });
}

const show = (app) => { $("pair").hidden = app; $("app").hidden = !app; };
const display = (c) => c.name || c.jid.split("@")[0];

let clockSkew = 0;       // seconds the WhatsApp servers are ahead of this computer (0 when the clock is right)
let editing = null;      // our own message being edited
let showArchived = false; // the chat list is showing the archive
const nowTs = () => Math.floor(Date.now() / 1000 + clockSkew);

let toastTimer;
function toast(text) {
  const t = [...document.querySelectorAll(".lbnote")].pop() || $("toast"); // the viewer and the editor cover the usual place
  t.textContent = text; t.hidden = false;
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => { t.hidden = true; $("toast").hidden = true; }, 3500);
}

const LABELS = { sticker: "[sticker]", image: "[image]", video: "[video]", audio: "[voice message]", document: "[file]" };
const onceWord = (m) => { const mt = m.media?.mime || ""; return /^video\//.test(mt) ? "video" : /^audio\//.test(mt) ? "voice message" : mt ? "photo" : "photo or video"; };
// One line about a message, for the chat list, popups and quotes. preview() in the core (store.go) says the same.
function label(m) {
  const x = m.media || {}, t = m.text ? plainText(mentionText(m)) : "";
  switch (m.kind) {
    case "poll": return "\u{1F4CA} " + (m.text || "Poll");
    case "location": return "\u{1F4CD} " + (t || (x.live ? "Live location" : "Location"));
    case "contact": return "\u{1F464} " + (t || "Contact");
    case "invite": return "\u2709\uFE0F Invite to " + (t || "a group");
    case "event": return "\u{1F4C5} " + (t || "Event");
    case "unsupported": return `[${x.what || "unsupported message"}] ${t}`.trim();
  }
  return t || (m.kind === "viewonce" ? `[one-time ${onceWord(m)}]` : x.note ? "[video note]" : LABELS[m.kind] || "");
}

// ---- seen indicators ------------------------------------------------------

const groupSize = new Map(); // group jid -> number of other members

// DMs: one grey tick = sent, two = delivered, two blue = read.
// Groups: blue when everyone has read it, otherwise "read/total"; click for the list.
function tickState(m) {
  const dlv = m.dlv || 0, rd = m.rd || 0;
  if (!m.is_group) return { text: dlv ? "\u2713\u2713" : "\u2713", read: rd > 0 };
  const total = groupSize.get(m.chat) || Infinity;
  if (rd >= total) return { text: "\u2713\u2713", read: true };
  const text = dlv >= total ? "\u2713\u2713" : "\u2713";
  return { text: rd ? `${text} ${rd}/${Number.isFinite(total) ? total : "?"}` : text, read: false };
}

function tickEl(m) {
  const t = document.createElement("div");
  const st = tickState(m);
  t.className = "tick" + (st.read ? " read" : "") + (m.is_group ? " grp" : "");
  t.textContent = st.text;
  if (m.is_group) { t.title = "Click to see who has seen this"; t.onclick = (e) => { e.stopPropagation(); showReceipts(m); }; }
  return t;
}

// The seen marker lives only on our most recent message in the chat: if that one was seen, so were
// the ones before it. Called whenever messages are rendered, added, confirmed or get receipts.
function updateTicks() {
  const box = $("msgs");
  let last = -1;
  for (let i = curMsgs.length - 1; i >= 0; i--) if (curMsgs[i].from_me) { last = i; break; }
  for (let i = 0; i < curMsgs.length; i++) {
    const m = curMsgs[i];
    if (!m.from_me) continue;
    const el = msgEls[i];
    if (!el) continue;
    const old = el.querySelector(".tick");
    if (i !== last) { old?.remove(); continue; }
    // The last own message always carries a tick row (invisible until it is sent) so the space under it is
    // reserved from the start: "sent" turning into "seen" then never changes the layout.
    const unsent = !m.id || m.pending || String(m.id).startsWith("tmp-");
    const t = tickEl(m);
    if (unsent) t.classList.add("ph");
    if (old) old.replaceWith(t); else el.appendChild(t);
  }
}
const refreshTick = () => updateTicks();
async function showReceipts(m) {
  const r = await call({ cmd: "receipts", chat: m.chat, msg_id: m.id });
  const when = (ts) => new Date(ts * 1000).toLocaleString([], { hour: "2-digit", minute: "2-digit", day: "numeric", month: "short" });
  const seen = (r.receipts || []).filter((x) => x.type === "read");
  const got = (r.receipts || []).filter((x) => x.type !== "read");
  const total = groupSize.get(m.chat);
  const card = document.createElement("div");
  card.className = "card";
  const section = (title, list) => {
    const h = document.createElement("h4"); h.textContent = `${title} (${list.length})`; card.appendChild(h);
    if (!list.length) { const n = document.createElement("div"); n.className = "none"; n.textContent = "Nobody yet"; card.appendChild(n); }
    for (const x of list) {
      const row = document.createElement("div"); row.className = "row";
      row.innerHTML = "<span></span><span></span>";
      row.firstChild.textContent = nameOf(x.user); row.lastChild.textContent = when(x.ts);
      card.appendChild(row);
    }
  };
  const h = document.createElement("h3");
  h.textContent = "Message info" + (total ? ` \u00B7 ${total} member${total === 1 ? "" : "s"}` : "");
  card.appendChild(h);
  section("Read by", seen);
  section("Delivered to", got);
  const box = $("rcpt");
  box.replaceChildren(card);
  box.hidden = false;
  box.onclick = (e) => { if (e.target === box) box.hidden = true; };
}

// ---- replies ---------------------------------------------------------------

const selfUsers = new Set();     // our own phone-number / LID user parts
const pushNames = new Map();     // user part -> display name learned from messages
let replyTo = null;              // message currently being replied to

const userPart = (jid) => (jid || "").split("@")[0].split(":")[0];

function learn(m) {
  if (m.push_name && !m.from_me && m.sender) pushNames.set(userPart(m.sender), m.push_name);
}

function nameOf(jid) {
  const u = userPart(jid);
  if (selfUsers.has(u)) return "You";
  return pushNames.get(u) || chats.get(u + "@s.whatsapp.net")?.name || u || "Unknown";
}

function quoteEl(r) {
  const q = document.createElement("div");
  q.className = "quote";
  q.innerHTML = "<b></b><span></span>";
  q.firstChild.textContent = nameOf(r.sender) + (r.story ? " \u00B7 Story" : "");
  q.lastChild.replaceChildren(...previewLine(label(r) || "Message"));
  q.onclick = () => {
    if (r.story) return;
    const el = [...msgEls].find((x) => x.dataset.id === r.id);
    if (!el) return toast("Original message is not loaded");
    // Scroll only the message list. scrollIntoView() would also scroll the clipped app frame and shove the whole UI up.
    const box = $("msgs"), er = el.getBoundingClientRect(), br = box.getBoundingClientRect();
    box.scrollTo({ top: Math.max(0, box.scrollTop + (er.top - br.top) - (br.height - er.height) / 2), behavior: "smooth" });
    el.classList.remove("flash"); void el.offsetWidth; el.classList.add("flash");
  };
  return q;
}

function addReplyBtn(d, m) {
  if (!m.id || m.pending || String(m.id).startsWith("tmp-") || d.querySelector(".mact")) return;
  // Reply / Delete slide out from behind the bubble on right-click (see the contextmenu handler below).
  const mk = (cls, title, label, fn) => {
    const b = document.createElement("button");
    b.type = "button"; b.className = "abtn " + cls; b.title = title; b.tabIndex = -1;
    b.innerHTML = `<i></i><span></span>`; b.firstChild.append(ico(label, 16)); b.lastChild.textContent = title;
    b.onclick = (e) => { e.stopPropagation(); closeActions(); fn(); };
    return b;
  };
  const box = document.createElement("div");
  box.className = "mact";
  const post = isChannel(m.chat); // channel posts cannot be replied to, and some channels switch reactions off
  const btns = [];
  if (!post) btns.push(mk("a-reply", "Reply", "reply", () => setReply(m)));
  if (!post || channelOf(m.chat)?.reactions) btns.push(mk("a-react", "React", "smile", () => openReactPicker(m, d)));
  if (canForward(m)) btns.push(mk("a-fwd", "Forward", "forward", () => openForward(m)));
  if (m.kind === "image" || m.kind === "video" || m.kind === "sticker") btns.push(mk("a-save", m.kind === "image" ? "Save image" : "Save", "save", () => saveMedia(m)));
  if (!post) btns.push(mk("a-star", m.starred ? "Unstar" : "Star", "star", () => starMessages([m], !m.starred)));
  if (!post) btns.push(mk("a-pin", isPinned(m) ? "Unpin" : "Pin", "pin", () => togglePin(m)));
  btns.push(mk("a-sel", "Select", "select", () => startSelect(m)));
  if (m.kind === "image" || (m.kind === "video" && m.media?.gif)) btns.push(mk("a-stk", "Save as sticker", "sticker", () => makeSticker(m)));
  if (canEdit(m)) btns.push(mk("a-edit", "Edit", "edit", () => startEdit(m)));
  btns.push(mk("a-del", "Delete", "trash", () => askDelete(m)));
  box.append(...btns);
  d.appendChild(box);
}

// Turn a photo or GIF into a 512x512 WebP sticker and add it to the sticker library.
const stickerBusy = new Set();
async function makeSticker(m) {
  const key = m.chat + "|" + m.id;
  if (stickerBusy.has(key)) return;
  stickerBusy.add(key);
  toast(m.kind === "image" ? "Making sticker\u2026" : "Making animated sticker\u2026");
  let blobUrl = "";
  try {
    const blob = await (await fetch(await mediaURL(m))).blob();
    blobUrl = URL.createObjectURL(blob);
    const bytes = m.kind === "image" ? await StickerMaker.fromImage(blobUrl) : await StickerMaker.fromVideo(blobUrl);
    const r = await call({ cmd: "add_sticker_data", data: bytesToBase64(bytes) });
    if (!r.ok) throw new Error(r.error);
    toast("Saved to your stickers");
    if (!$("stickers").hidden && panelTab === "stk") renderStickerGrid(r.stickers || []);
  } catch (e) {
    toast("Couldn\u2019t make a sticker: " + (e.message || e));
  } finally {
    if (blobUrl) URL.revokeObjectURL(blobUrl);
    stickerBusy.delete(key);
  }
}

let actsOpen = null; // the bubble whose Reply/Delete are showing
// motion: the clip of a live photo instead of the photo.
async function saveMedia(m, motion = false) {
  const r = await call({ cmd: motion ? "motion" : "media", chat: m.chat, msg_id: m.id }); // downloads it first if needed
  if (!r.ok) return toast("Could not download: " + r.error);
  const ext = (r.path.match(/\.([A-Za-z0-9]{1,5})$/) || [])[1] || "jpg";
  const dest = await window.__TAURI__.dialog.save({ defaultPath: `${motion ? "live" : m.kind}-${String(m.id).slice(0, 8)}.${ext}`, filters: [{ name: ext.toUpperCase(), extensions: [ext] }] });
  if (!dest) return;
  const s = await call({ cmd: "save_media", chat: m.chat, msg_id: m.id, path: dest, key: motion ? "motion" : "" });
  toast(s.ok ? "Saved" : "Could not save: " + s.error);
}

function closeActions() {
  if (!actsOpen) return;
  actsOpen.classList.remove("acts");
  actsOpen.querySelectorAll(".abtn").forEach((b) => (b.tabIndex = -1));
  actsOpen = null;
}
$("msgs").addEventListener("contextmenu", (e) => {
  const d = e.target.closest(".m");
  if (!d || !d.querySelector(".mact")) return;
  e.preventDefault();
  const was = d.classList.contains("acts");
  closeActions();
  if (!was) {
    // Keep the stack inside the message area: work out where it will be and nudge it back in, before it opens.
    // If it stuck out for only a moment, the list would scroll, and scrolling closes it.
    const mact = d.querySelector(".mact"), area = $("msgs").getBoundingClientRect();
    if (mact && area.height) {
      const dr = d.getBoundingClientRect(), h2 = mact.scrollHeight, top = dr.top + dr.height / 2 - h2 / 2;
      const pad = 8, shift = top < area.top + pad ? area.top + pad - top : top + h2 > area.bottom - pad ? area.bottom - pad - (top + h2) : 0;
      mact.style.setProperty("--sy", Math.round(shift) + "px");
    }
    d.classList.add("acts"); d.querySelectorAll(".abtn").forEach((b) => (b.tabIndex = 0)); actsOpen = d;
  }
});
document.addEventListener("pointerdown", (e) => { if (actsOpen && !(e.target.closest && e.target.closest(".mact"))) closeActions(); }, true);
document.addEventListener("keydown", (e) => { if (e.key === "Escape") closeActions(); });
$("msgs").addEventListener("scroll", closeActions, { passive: true });

const EVERYONE_WINDOW = 2 * 24 * 3600; // WhatsApp lets you delete for everyone for about two days
// what: a message or several of them. after: called once you decided to delete.
function askDelete(what, after) {
  const c = current, ms = [].concat(what), m = ms[0];
  if (!c || !m?.id) return;
  const canEveryone = ms.every((x) => x.from_me && Date.now() / 1000 - x.ts < EVERYONE_WINDOW);
  const go = async (everyone) => {
    closeModal(); after?.();
    for (const x of ms) {
      const r = await call({ cmd: "delete_msg", chat: c.jid, msg_id: x.id, value: everyone });
      if (!r.ok) return toast("Could not delete: " + r.error);
    }
  };
  const row = (label, everyone) => h("button", { type: "button", class: "irow-danger", onclick: () => go(everyone) }, label);
  const note = ms.length > 1 ? (canEveryone ? "Delete for everyone removes them from their chat too." : "This only removes them from this app.")
    : canEveryone ? "Delete for everyone removes it from their chat too." : m.from_me ? "It is too old to delete for everyone, so only your copy can be removed." : "This only removes it from this app; the sender and others still see it.";
  // When both are possible, "Delete for everyone" is the big button and "for me" is a tiny link in the corner.
  const tiny = canEveryone ? h("button", { type: "button", class: "delme", title: "Remove it from this app only", onclick: () => go(false) }, "delete for me") : null;
  openModal(h("h2", {}, ms.length > 1 ? `Delete ${ms.length} messages?` : "Delete message?"),
    h("p", { class: "dim", style: "margin:0 0 12px" }, note),
    canEveryone ? h("button", { type: "button", class: "delall", onclick: () => go(true) }, "Delete for everyone") : iCard(row("Delete for me", false)),
    h("div", { class: "igap" }),
    iCard(h("button", { type: "button", class: "irow-accent", onclick: closeModal }, "Cancel")),
    tiny ? h("div", { class: "delcorner" }, tiny) : null);
  $("mbox").className = "mbox ios";
}

function removeMessage(chat, id) {
  if (!current || current.jid !== chat) return;
  const i = curMsgs.findIndex((y) => y.id === id);
  if (i < 0) return;
  const wasImg = curMsgs[i].kind === "image";
  curMsgs.splice(i, 1);
  for (const b of msgEls[i]?.querySelectorAll(".agrid > .box") || []) if (b._owner !== msgEls[i]) b._owner?.insertBefore(b, b._owner.querySelector(":scope > .cap, :scope > .tick")); // it showed the other photos of its album too
  msgEls[i]?.remove();
  paintMarks();
  if (wasImg) regroupAlbums();
  if (picked?.delete(id)) { if (picked.size) paintSelect(); else stopSelect(); }
  if (replyTo && replyTo.id === id) clearReply?.();
}

function setReply(m) {
  stopEditing();
  $("replybar").classList.remove("editing");
  replyTo = m;
  $("rname").textContent = m.from_me ? "You" : (m.push_name || nameOf(m.sender));
  $("rtext").textContent = label(m) || "Message";
  $("replybar").hidden = false;
  $("input").focus();
}

// Takes the message being replied to (if any) for a send: { reply_id } for the core and { reply } for the
// optimistic copy. Clears the reply bar, since the reply is now spoken for.
function takeReply() {
  if (!replyTo || editing) return {};
  const q = replyTo;
  clearReply();
  return { reply_id: q.id, reply: { id: q.id, sender: q.from_me ? [...selfUsers][0] || "" : q.sender, kind: q.kind, text: q.text } };
}
function clearReply() { replyTo = null; stopEditing(); $("replybar").classList.remove("editing"); $("replybar").hidden = true; }
// For what is sent from a dialog to chat c: the id it answers, without clearing the bar yet. clearReplyTo does that once it
// was sent, so a failed one can be tried again.
const replyIdFor = (c) => (current === c && replyTo && !editing ? replyTo.id : undefined);
function clearReplyTo(id) { if (id && replyTo?.id === id && !editing) clearReply(); }
// While a message is being edited the box holds its text. Afterwards it gets back what you were writing before.
function stopEditing() {
  if (!editing) return;
  editing = null;
  loadDraft(current);
}
$("rclose").onclick = clearReply;

// ---- editing: WhatsApp allows changing your own text message for 15 minutes ----
const EDIT_WINDOW_S = 15 * 60;
function canEdit(m) {
  return !!(m && m.from_me && m.kind === "text" && m.id && !m.pending && !String(m.id).startsWith("tmp-") && nowTs() - m.ts < EDIT_WINDOW_S - 10);
}
function startEdit(m) {
  if (!canEdit(m)) return toast("Messages can only be edited for 15 minutes after sending");
  if (m.mentions?.length) return toast("Messages that tag people cannot be edited here yet");
  clearReply();
  saveDraft();
  mentionPicks = [];
  editing = m;
  $("rname").textContent = "Editing message";
  $("rtext").textContent = m.text;
  $("replybar").classList.add("editing");
  $("replybar").hidden = false;
  const i = $("input");
  i.value = m.text; autosize(); i.focus();
  try { i.setSelectionRange(i.value.length, i.value.length); } catch (_) { /* not a real textarea */ }
}
// Our own copy and everyone else's copy change when the core reports an edit.
function onEdited(m) {
  if (editing && editing.id === m.id) clearReply();
  if (current && current.jid === m.chat) {
    const i = curMsgs.findIndex((y) => y.id === m.id);
    if (i >= 0) {
      const x = curMsgs[i];
      x.text = m.text; x.edited = true;
      const old = msgEls[i];
      if (old) { const el = msgEl(x); if (actsOpen === old) actsOpen = null; old.replaceWith(el); fixRuns(i - 1, i + 1); updateTicks(); }
    }
  }
  loadChats(); // the chat list preview may be the edited text
}

function fmtSize(n) {
  if (!n) return "";
  return n < 1048576 ? Math.max(1, Math.round(n / 1024)) + " KB" : (n / 1048576).toFixed(1) + " MB";
}
const fmtDur = (s) => `${Math.floor(s / 60)}:${String(s % 60).padStart(2, "0")}`;

function chatFor(jid) {
  let c = chats.get(jid);
  if (!c) { c = { jid, name: "", last: "", ts: 0, unread: 0 }; chats.set(jid, c); }
  return c;
}

// ---- avatars ----------------------------------------------------------------

const avatarURL = new Map();   // jid -> asset url, or "" when the chat has no (visible) picture
const avatarState = new Map(); // jid -> "loading" | time of last failure

const hue = (s) => { let h = 0; for (const ch of s) h = (h * 31 + ch.charCodeAt(0)) >>> 0; return h % 360; };
const initial = (n) => ([...n.trim()][0] || "?").toUpperCase();

// Picture if we have one, otherwise a colored circle with an initial (or a group glyph).
function paintAvatar(el, c) {
  const url = avatarURL.get(c.jid);
  el.replaceChildren();
  if (url) {
    const i = document.createElement("img");
    i.src = url; i.alt = ""; i.draggable = false;
    el.style.background = "none";
    el.appendChild(i);
  } else {
    el.style.background = ""; // (the grey of .av)
    if (c.jid.endsWith("@g.us")) el.append(ico("people", 20)); else el.textContent = initial(display(c));
  }
}

function paintHeader() {
  const h = $("hav");
  h.hidden = !current;
  if (current) paintAvatar(h, current);
}

// Ask the core for a picture. The core serves its disk cache without touching the network;
// failures (for example while still connecting) are retried after 30 s or once we are online.
function requestAvatar(c) {
  if (avatarURL.has(c.jid)) return;
  const st = avatarState.get(c.jid);
  if (st === "loading" || (typeof st === "number" && Date.now() - st < 30000)) return;
  avatarState.set(c.jid, "loading");
  call({ cmd: "avatar", chat: c.jid }).then((r) => {
    if (!r.ok) { avatarState.set(c.jid, Date.now()); return; }
    avatarState.delete(c.jid);
    avatarURL.set(c.jid, r.path ? convertFileSrc(r.path) : "");
    renderChats();
    if (c === current) paintHeader();
    for (const el of avatarEls.get(c.jid) || []) el.isConnected ? paintAvatar(el, el._c) : avatarEls.get(c.jid).delete(el);
  }).catch(() => avatarState.set(c.jid, Date.now()));
}

// Only chats scrolled into view ask for pictures, so we never request hundreds at once.
const chatLazy = new IntersectionObserver((entries) => {
  for (const e of entries) {
    if (!e.isIntersecting) continue;
    chatLazy.unobserve(e.target);
    requestAvatar(e.target._chat);
  }
}, { root: $("chats"), rootMargin: "200px" });

// Small avatar beside incoming messages (shown on the last message of a run from the same person).
const bareJid = (j) => (j || "").replace(/:\d+@/, "@");
const avatarEls = new Map(); // jid -> message avatar elements showing (or waiting for) that picture
const msgLazy = new IntersectionObserver((entries) => {
  for (const e of entries) {
    if (!e.isIntersecting) continue;
    msgLazy.unobserve(e.target);
    requestAvatar(e.target._c);
  }
}, { root: $("msgs"), rootMargin: "300px" });

function mavEl(m) {
  const el = document.createElement("div");
  el.className = "av mav";
  const jid = bareJid(m.is_group ? m.sender : m.chat);
  el._c = { jid, name: m.is_group ? (m.push_name || nameOf(jid)) : (chats.get(m.chat)?.name || m.push_name || "") };
  paintAvatar(el, el._c);
  let set = avatarEls.get(jid);
  if (!set) avatarEls.set(jid, (set = new Set()));
  set.add(el);
  if (!avatarURL.has(jid)) msgLazy.observe(el);
  return el;
}

const senderKey = (m) => (m.from_me ? "me" : m.is_group ? userPart(m.sender) : m.chat);

// Recompute which messages in indexes [from, to] show their avatar: only the last of each run.
// Messages from one sender sent close together form a run: only its last message shows the avatar and the time.
const RUN_GAP = 120; // seconds
function fixRuns(from, to) {
  const box = $("msgs");
  for (let i = Math.max(0, from); i <= Math.min(curMsgs.length - 1, to); i++) {
    const m = curMsgs[i];
    const n = curMsgs[i + 1];
    const end = !n || senderKey(n) !== senderKey(m) || n.ts - m.ts > RUN_GAP;
    const el = msgEls[i];
    el?.classList?.toggle("tend", end);
    if (m.from_me) continue;
    const mav = el?.querySelector(":scope > .mav");
    if (!mav) continue;
    mav.style.visibility = !n || senderKey(n) !== senderKey(m) ? "visible" : "hidden";
  }
  paintMarks();
}
const clockText = (ts) => new Date(ts * 1000).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" });

// ---- albums: photos sent in a burst by one person are shown as a single grid ----
// Every message keeps its own element (the rest of the UI indexes #msgs.children by message), so the
// last photo of a burst becomes the host: the earlier ones are hidden and their pictures move into its grid.
function regroupAlbums() {
  const box = $("msgs");
  if (!box.querySelectorAll) return;
  for (const g of [...box.querySelectorAll(".agrid")]) {
    for (const b of [...g.children]) {
      const o = b._owner;
      if (o) o.insertBefore(b, o.querySelector(":scope > .cap, :scope > .rx, :scope > .mtime, :scope > .tick"));
    }
    g.remove();
  }
  for (const e of box.querySelectorAll(".albm,.album")) e.classList.remove("albm", "album");
  let i = 0;
  while (i < curMsgs.length) {
    const run = [i];
    let j = i;
    while (curMsgs[j].kind === "image" && !curMsgs[j].text && j + 1 < curMsgs.length) {
      const a = curMsgs[j], n = curMsgs[j + 1];
      if (n.kind !== "image" || senderKey(n) !== senderKey(a) || n.ts - a.ts > 60 || a.reply || n.reply) break;
      run.push(++j);
    }
    if (run.length > 1) {
      const els = run.map((k) => msgEls[k]);
      const host = els[els.length - 1];
      if (els.every(Boolean)) {
        const grid = document.createElement("div");
        grid.className = "agrid n" + Math.min(run.length, 5);
        els.forEach((el, k) => {
          const b = el.querySelector(":scope > .box");
          if (!b) return;
          b._owner = el;
          grid.appendChild(b);
          if (el !== host) el.classList.add("albm");
        });
        host.insertBefore(grid, host.querySelector(":scope > .cap, :scope > .rx, :scope > .mtime, :scope > .tick"));
        host.classList.add("album");
      }
    }
    i = j + 1;
  }
}

const MUTE_SVG = '<svg viewBox="0 0 24 24" width="14" height="14" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M6 9a6 6 0 0 1 9.5-4.9M18 10c0 3 .5 5 1.5 6.5M16 17H4.5S6 15 6 9M10 20.5a2.2 2.2 0 0 0 4 0M4 4l16 16"/></svg>';
const PIN_SVG = '<svg viewBox="0 0 24 24" width="14" height="14" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M12 16.5V21M8 4h8M9.5 4v6l-3 3.5v3h11v-3l-3-3.5V4"/></svg>';
// Muted chats make no sound and show no popups, except when somebody tags you in a group.
const isMuted = (c) => c.muted < 0 || c.muted > Date.now() / 1000;
const tagsMe = (m) => !!m.mentions?.some((j) => selfUsers.has(userPart(j)));
const hushed = (c, m) => isMuted(c) && !(m.is_group && tagsMe(m));
const byRecent = (a, b) => b.ts - a.ts;
const pinnedFirst = (a, b) => (b.pinned || 0) - (a.pinned || 0) || byRecent(a, b);

function chatRow(c) {
  const d = document.createElement("div");
  d.className = "chat" + (c === current ? " sel" : "");
  d.innerHTML = '<div class="av"></div><div class="ct"><div class="n"><span></span><span class="cflags"></span><span class="badge" hidden></span></div><div class="p"></div></div>';
  d.querySelector(".cflags").innerHTML = (isMuted(c) ? MUTE_SVG : "") + (c.pinned ? PIN_SVG : "");
  d._chat = c;
  paintAvatar(d.firstChild, c);
  if (!avatarURL.has(c.jid)) chatLazy.observe(d);
  d.querySelector(".n span").textContent = display(c);
  d.title = display(c); // shows the name when the list is collapsed to avatars
  const b = d.querySelector(".badge");
  if (c.unread) { b.hidden = false; b.textContent = c.unread; }
  else if (c.marked) { b.hidden = false; b.classList.add("dot"); b.title = "Marked as unread"; }
  const pEl = d.querySelector(".p"), tl = typingLabel(c), draft = c !== current && drafts.get(c.jid);
  pEl.replaceChildren(...(tl ? [tl] : draft ? [draft.text.replace(/\s+/g, " ")] : previewLine(c.last || "")));
  d.querySelector(".cflags").before(h("time", {}, c.ts ? chatTime(c.ts) : ""));
  if (tl) pEl.classList.add("typing");
  else if (draft) pEl.prepend(h("b", { class: "draft" }, "Draft: "));
  d.onclick = () => openChat(c);
  d.oncontextmenu = (e) => { e.preventDefault(); chatMenu(e, c); };
  if (c.archived) d.classList.add("arch");
  return d;
}

// ---- communities: the groups you have joined, arranged under the community they belong to ----
let commView = false; // the chat list is showing communities
let communities = null; // null until the first successful load
let commError = "";
async function loadCommunities() {
  const r = await call({ cmd: "communities" });
  if (r.ok) {
    communities = r.communities || [];
    commError = "";
    for (const com of communities) for (const g of com.groups) { const c = chatFor(g.jid); if (g.name) c.name = g.name; }
  } else commError = r.error || "not connected";
  renderChats();
}
function setListView(v) { // "chats", "comm" or "chan"
  commView = v === "comm"; chanView = v === "chan";
  if (v !== "chats") showArchived = false;
  if (commView) loadCommunities();
  if (chanView) loadChannels(true);
  $("tab-chats").classList?.toggle("on", v === "chats");
  $("tab-comm").classList?.toggle("on", commView);
  $("tab-chan").classList?.toggle("on", chanView);
  searchEverywhere();
  renderChats();
  backToInput();
}
function updateCommBadge() {
  const b = $("commbadge");
  if (!b) return;
  let n = 0;
  for (const com of communities || []) for (const g of com.groups) n += chats.get(g.jid)?.unread || 0;
  b.hidden = !n; b.textContent = n || "";
}
function renderCommunities(frag, q) {
  visible = [];
  const note = (text) => { const d = document.createElement("div"); d.className = "cnote"; d.textContent = text; frag.appendChild(d); };
  if (!communities) return note(commError ? "Could not load your communities. They will load once WaChat is connected." : "Loading communities\u2026");
  if (!communities.length) return note("You are not in any community.");
  for (const com of communities) {
    const whole = !q || com.name.toLowerCase().includes(q); // a matching community name shows all its groups
    const rows = com.groups.filter((g) => whole || (g.name || "").toLowerCase().includes(q));
    if (!rows.length && !whole) continue;
    const h = document.createElement("div");
    h.className = "comhead"; h.textContent = com.name; h.title = com.name;
    frag.appendChild(h);
    if (!rows.length) note("No groups joined yet.");
    for (const g of rows) {
      const c = chatFor(g.jid);
      visible.push(c);
      const row = chatRow(c);
      if (g.announce) { row.querySelector(".n span").textContent = "Announcements"; row.title = com.name + " announcements"; }
      frag.appendChild(row);
    }
  }
  if (q && !visible.length) note("No matching groups.");
}
$("tab-chats").onclick = () => setListView("chats");
$("tab-comm").onclick = () => setListView("comm");
$("tab-chan").onclick = () => setListView("chan");

// ---- channels: public feeds you follow. They have their own tab and never mix with your chats ----
const isChannel = (jid) => (jid || "").endsWith("@newsletter");
let chanView = false;   // the chat list is showing channels
let channels = null;    // null until the first successful load
let chanError = "";
const channelOf = (jid) => channels?.find((x) => x.jid === jid);
const channelUnread = () => (channels || []).reduce((n, x) => n + (chats.get(x.jid)?.unread || 0), 0);
const fmtCount = (n) => new Intl.NumberFormat([], { notation: "compact", maximumFractionDigits: 1 }).format(n || 0);
const followers = (n) => `${fmtCount(n)} follower${n === 1 ? "" : "s"}`;

async function loadChannels(refresh) {
  const r = await call({ cmd: "channels", value: !!refresh });
  if (r.ok) {
    if (r.channels.length || refresh || channels) channels = r.channels; // an empty cache is not yet "you follow none"
    chanError = "";
    for (const x of r.channels) chatFor(x.jid).name = x.name;
  } else chanError = r.error || "not connected";
  if (current && isChannel(current.jid)) paintComposer();
  renderChats();
}

function updateChanBadge() {
  const n = channelUnread(), b = $("chanbadge");
  b.hidden = !n; b.textContent = n > 99 ? "99+" : n || "";
}

function renderChannels(frag, q) {
  visible = [];
  const note = (text) => frag.appendChild(h("div", { class: "cnote" }, text));
  frag.appendChild(h("button", { type: "button", class: "cpill chanadd", title: "Follow a channel", onclick: openFollowChannel }, ico("plus", 15), "Follow a channel"));
  if (!channels) return note(chanError ? "Could not load your channels: " + chanError : "Loading channels\u2026");
  if (!channels.length) return note("You do not follow any channels yet.");
  const rows = channels.filter((x) => !q || x.name.toLowerCase().includes(q)).map((x) => [x, chatFor(x.jid)]).sort((a, b) => b[1].ts - a[1].ts);
  for (const [x, c] of rows) {
    visible.push(c);
    const row = chatRow(c);
    if (x.verified) row.querySelector(".n span").append(h("i", { class: "vtick", title: "Verified" }, ico("check", 10)));
    if (!c.last) row.querySelector(".p").textContent = followers(x.subs);
    frag.appendChild(row);
  }
  if (!rows.length) note("No matching channels.");
}

// Channels you do not run are read-only: a bar with the mute switch takes the place of the message box.
function paintComposer() {
  const x = current && isChannel(current.jid) ? channelOf(current.jid) : null;
  const chan = !!current && isChannel(current.jid), locked = chan && !x?.admin;
  $("composer").hidden = locked;
  $("chanbar").hidden = !locked;
  $("nukebtn").hidden = chan;
  $("input").disabled = !current || locked;
  for (const id of ["attach", "sbtn", "mic"]) $(id).disabled = !current || chan;
  $("chanmute").hidden = !x;
  $("chanmute").textContent = x?.muted ? "Unmute" : "Mute";
}

let liveTimer = 0;
// Fetch what the channel posted since last time, then keep view and reaction counts live while it is open.
async function openChannel(c) {
  clearTimeout(liveTimer);
  const r = await call({ cmd: "channel_open", chat: c.jid });
  if (current !== c) return;
  if (!r.ok) { if (!curMsgs.length) toast("Could not load the channel: " + r.error); return; }
  if (r.added) { await paintMessages(c); await loadChats(); } // the list preview moves on too
  if (current !== c) return;
  markCurrentRead();
  if (r.live > 0) liveTimer = setTimeout(() => { if (current === c) openChannel(c); }, Math.max(30, r.live - 5) * 1000);
}

function onChannelStats(ev) {
  if (!current || ev.chat !== current.jid) return;
  for (const it of ev.items) {
    const m = curMsgs.find((y) => y.id === it.id);
    if (!m) continue;
    m.views = Math.max(m.views || 0, it.views || 0);
    if (it.rx_counts) m.rx_counts = it.rx_counts;
    const t = msgEls[curMsgs.indexOf(m)]?.querySelector(":scope > .mtime");
    if (t) t.textContent = timeText(m);
    repaintSocial(m);
  }
}

async function setChannelMuted(jid, on) {
  const r = await call({ cmd: "channel_mute", chat: jid, value: on });
  if (!r.ok) { toast("Could not " + (on ? "mute" : "unmute") + ": " + r.error); return false; }
  const x = channelOf(jid);
  if (x) x.muted = on;
  paintComposer();
  toast(on ? "Channel muted" : "You will be notified of new posts");
  return true;
}
$("chanmute").onclick = () => { const x = current && channelOf(current.jid); if (x) setChannelMuted(x.jid, !x.muted); };

async function unfollowChannel(jid) {
  if (!confirm(`Unfollow "${display(chatFor(jid))}"?`)) return;
  const r = await call({ cmd: "channel_follow", chat: jid, value: false });
  if (!r.ok) return toast("Could not unfollow: " + r.error);
  closeModal();
  if (current?.jid === jid) goHome();
  chats.delete(jid);
  toast("Channel unfollowed");
  loadChannels();
}

function openChannelPanel() {
  const c = current, x = c && channelOf(c.jid);
  if (!x) return toast("This channel is not in your list yet");
  const av = h("span", { class: "av hero" }); paintAvatar(av, c);
  const link = "https://whatsapp.com/channel/" + x.invite;
  openInfoPage(x.name, [["overview", "Overview"]], "overview", () => {}, [
    infoHero(av, x.name, `${x.verified ? "Verified channel" : "Channel"} \u00B7 ${followers(x.subs)}`, []),
    ...(x.desc ? [infoSec("About"), iCard(iRow(h("span", { class: "iabout" }, x.desc)))] : []),
    infoSec("This channel"), iCard(
      switchRow("Mute", "No sound or popup for new posts", x.muted, (v) => setChannelMuted(x.jid, v)),
      x.invite ? actRow("Channel link", "Anyone with the link can follow.", pillBtn("Copy", () => copyText(link, "Link copied"), "ghost")) : null,
      h("button", { type: "button", class: "irow-danger", onclick: () => unfollowChannel(x.jid) }, "Unfollow channel"))]);
}

function openFollowChannel() {
  const q = h("input", { type: "text", placeholder: "Paste a channel link (whatsapp.com/channel/\u2026)" });
  const res = h("div", { class: "mlist" });
  const find = async () => {
    if (!q.value.trim()) return;
    res.replaceChildren(h("div", { class: "cnote" }, "Looking it up\u2026"));
    const r = await call({ cmd: "channel_lookup", query: q.value });
    if (!r.ok) return res.replaceChildren(h("div", { class: "cnote" }, "Could not find it: " + r.error));
    const x = r.channel;
    const open = () => { closeModal(); openChat(chatFor(x.jid)); };
    const btn = h("button", { type: "button", class: "psend", onclick: async () => {
      if (r.following) return open();
      btn.disabled = true;
      const f = await call({ cmd: "channel_follow", chat: x.jid, value: true });
      btn.disabled = false;
      if (!f.ok) return toast("Could not follow: " + f.error);
      await loadChannels();
      open();
    } }, r.following ? "Open channel" : "Follow");
    res.replaceChildren(h("div", { class: "chanfound" }, h("b", {}, x.name, x.verified ? h("i", { class: "vtick", title: "Verified" }, "\u2713") : null), h("small", {}, followers(x.subs)), x.desc ? h("p", {}, x.desc) : null), btn);
  };
  q.onkeydown = (e) => { if (e.key === "Enter") { e.preventDefault(); find(); } };
  openModal(h("h2", {}, "Follow a channel"), q, h("button", { type: "button", class: "padd", onclick: find }, "Find channel"), res);
  q.focus();
}

let renderQueued = false;
let lastUnread = -1;
let visible = []; // chats currently listed (after search filtering)
function renderChats() {
  if (renderQueued) return;
  renderQueued = true;
  requestAnimationFrame(() => {
    renderQueued = false;
    const frag = document.createDocumentFragment();
    const q = $("search").value.trim().toLowerCase();
    let unread = 0;
    let marked = false;
    for (const c of chats.values()) if (!isChannel(c.jid)) { unread += c.unread; marked ||= !!c.marked; }
    if (unread !== lastUnread) { lastUnread = unread; invoke("set_unread", { count: unread }); }
    const listed = [...chats.values()].filter((c) => !isChannel(c.jid) && (c.ts > 0 || c === current) && (!q || display(c).toLowerCase().includes(q)));
    const arch = listed.filter((c) => c.archived && c.ts > 0);
    if (!arch.length && showArchived) showArchived = false;
    // Archived chats stay out of the main list (unless you search) and sit behind one "Archived" row.
    const filtered = !q && !showArchived && !chanView && !commView;
    visible = (q ? listed : listed.filter((c) => (showArchived ? c.archived : !c.archived) && (!filtered || inFilter(c)))).sort(pinnedFirst);
    paintFilters(filtered);
    updateChatHead(arch, chanView ? channelUnread() : unread || marked);
    if (chanView) renderChannels(frag, q);
    else if (commView) renderCommunities(frag, q);
    else {
      for (const c of visible) frag.appendChild(chatRow(c));
      if (filtered && !visible.length && filterNote()) frag.append(h("div", { class: "cnote" }, filterNote()));
    }
    renderHits(frag);
    updateCommBadge();
    updateChanBadge();
    $("chats").replaceChildren(frag);
    renderHome();
  });
}

// ---- search in all messages: what the search box finds in them is listed below the matching chats ----
const GS_MIN = 2;  // characters it takes
const GS_MAX = 50; // results the core sends
let gsQuery = "", gsHits = [], gsTimer = 0, gsSeq = 0; // gsHits is the answer to gsQuery
function searchEverywhere() {
  clearTimeout(gsTimer);
  const q = $("search").value.trim(), channels = chanView, seq = ++gsSeq; // the Channels tab looks through posts
  if (q.length < GS_MIN) { gsQuery = ""; gsHits = []; return; }
  gsTimer = setTimeout(async () => {
    const r = await call({ cmd: "search_all", query: q, value: channels });
    if (seq !== gsSeq) return;
    gsQuery = q; gsHits = r.ok ? r.hits : [];
    renderChats();
  }, 200);
}
function clearSearch() { $("search").value = ""; searchEverywhere(); renderChats(); }

// The pieces of text, with every q in a <mark>.
function highlighted(text, q) {
  const low = text.toLowerCase(), w = q.toLowerCase(), out = [];
  let from = 0;
  for (let at; w && (at = low.indexOf(w, from)) >= 0; from = at + w.length) out.push(text.slice(from, at), h("mark", { class: "csm" }, text.slice(at, at + w.length)));
  return [...out, text.slice(from)];
}

function hitRow(x) {
  const c = chatFor(x.chat), q = gsQuery;
  const who = x.from_me ? "You: " : x.chat.endsWith("@g.us") ? (x.push_name || nameOf(x.sender)) + ": " : "";
  const av = h("div", { class: "av" }); paintAvatar(av, c);
  const row = h("div", { class: "chat hit", onclick: () => openHit(x, q) }, av,
    h("div", { class: "ct" }, h("div", { class: "n" }, h("span", {}, display(c)), h("small", {}, chatTime(x.ts))), h("div", { class: "p" }, who, highlighted(x.text, q))));
  row._chat = c;
  if (!avatarURL.has(c.jid)) chatLazy.observe(row);
  return row;
}
function renderHits(frag) {
  const q = $("search").value.trim();
  if (q.length < GS_MIN) return;
  const note = (text) => frag.append(h("div", { class: "cnote" }, text));
  if (gsHits.length) { // while you type, the last answer stays until the next one is in
    frag.append(h("div", { class: "comhead" }, "Messages"), ...gsHits.map(hitRow));
    if (gsHits.length >= GS_MAX) note(`These are the newest ${GS_MAX}. Type more to narrow it down.`);
  } else if (gsQuery === q && !visible.length && !chanView && !commView) note("No chats or messages found.");
}

// Open the chat at the message that was found, with the search inside the chat ready to step to its other matches.
async function openHit(x, q) {
  const c = chatFor(x.chat);
  if (current !== c) await openChat(c);
  if (current !== c) return;
  openChatSearch();
  $("csq").value = q;
  csRun(x);
}

// ---- media ----------------------------------------------------------------

// One download per message, shared by every caller.
const mediaCache = new Map();
// what: "media" for the file of a message, "motion" for the clip of a live photo
function mediaURL(m, what = "media") {
  const key = what + "|" + m.chat + "|" + m.id;
  let p = mediaCache.get(key);
  if (!p) {
    p = call({ cmd: what, chat: m.chat, msg_id: m.id }).then((r) => {
      if (!r.ok) throw new Error(r.error || "download failed");
      return convertFileSrc(r.path);
    });
    p.catch(() => mediaCache.delete(key)); // allow retry
    mediaCache.set(key, p);
  }
  return p;
}

// Images and stickers download when they scroll into view.
const lazy = new IntersectionObserver((entries) => {
  for (const e of entries) {
    if (!e.isIntersecting) continue;
    lazy.unobserve(e.target);
    e.target._load?.();
  }
}, { root: $("msgs"), rootMargin: "400px" });

function fit(w, h, max) {
  if (!w || !h) { w = 320; h = 240; }
  const k = Math.min(1, max / Math.max(w, h));
  return [Math.round(w * k), Math.round(h * k)];
}

function mediaBox(m, max) {
  const box = document.createElement("div");
  box.className = "box";
  const [w, h] = fit(m.media?.w, m.media?.h, max);
  box.style.width = w + "px"; box.style.aspectRatio = w + "/" + h; // reserve space: no layout jump on load, and it can shrink with the window
  return box;
}

// One-time photos, videos and voice notes: only a placeholder. They are meant to be seen once, on the phone.
function renderOnce(m, d) {
  d.classList.add("once");
  const ic = h("span", { class: "onceic" }, ico("once", 20));
  d.append(ic, h("div", { class: "oncet" }, h("b", {}, "One-time " + onceWord(m)), h("small", {}, m.from_me ? "Sent for viewing once" : "Open it on your phone")));
}

function renderSticker(m, d) {
  d.classList.add("stk");
  const box = mediaBox(m, 160);
  box.style.width = box.style.height = "160px";
  const img = document.createElement("img");
  box.appendChild(img);
  img.onerror = () => { img.removeAttribute("src"); img.alt = "sticker failed to load"; console.error("sticker load failed", m.id); };
  if (m.localSrc) img.src = m.localSrc; // optimistic copy of a sticker we are sending
  else {
    box._load = () => mediaURL(m).then((u) => (img.src = u)).catch(() => (img.alt = "sticker unavailable"));
    lazy.observe(box);
  }
  if (m.pending) d.classList.add("pending");
  const star = document.createElement("button");
  star.className = "star"; star.title = "Save sticker"; star.append(ico("star", 16));
  star.onclick = async (e) => {
    e.stopPropagation();
    const r = await call({ cmd: "save_sticker", chat: m.chat, msg_id: m.id });
    toast(r.ok ? "Sticker saved" : "Couldn't save: " + r.error);
  };
  box.appendChild(star);
  d.appendChild(box);
}

function renderImage(m, d) {
  const box = mediaBox(m, 320);
  const img = document.createElement("img");
  if (m.thumb) img.src = m.thumb; // instant blurry preview
  box.appendChild(img);
  box._load = () => mediaURL(m).then((u) => (img.src = u)).catch(() => {});
  lazy.observe(box);
  box.onclick = () => openMedia(m);
  m._box = box;
  if (m.motion) liveTag(box);
  d.appendChild(box);
}
const liveTag = (box) => { if (!box.querySelector(".livetag")) box.append(h("span", { class: "livetag" }, "LIVE")); };
const calm = () => prefs.reduceMotion || !!window.matchMedia?.("(prefers-reduced-motion: reduce)").matches;

// The clip of a live photo arrived after the photo did.
function onMotion(ev) {
  const m = current && ev.chat === current.jid && curMsgs.find((x) => x.id === ev.id);
  if (!m) return;
  m.motion = true;
  if (m._box) liveTag(m._box);
}

// A round video note: click to play it with sound, click again to pause.
function renderNote(m, d) {
  d.classList.add("vnote");
  const box = h("div", { class: "box" }), play = h("div", { class: "play" });
  const idle = () => play.replaceChildren(ico("play", 14), m.media.dur ? fmtDur(m.media.dur) : "");
  idle();
  if (m.thumb) box.append(h("img", { src: m.thumb }));
  box.append(play);
  let v = null;
  box.onclick = async () => {
    if (v) return v.paused ? v.play() : v.pause();
    play.textContent = "\u2026";
    try {
      const src = await mediaURL(m);
      if (v) return; // clicked twice while it was loading
      v = h("video", { src, playsInline: true });
      v.onplay = () => { play.textContent = ""; };
      v.onpause = idle;
      v.onended = () => { v.currentTime = 0; };
      box.querySelector("img")?.remove();
      box.prepend(v);
      await v.play();
    } catch (e) { play.replaceChildren(ico("warn", 16)); toast("Could not play it: " + (e.message || e)); }
  };
  d.appendChild(box);
}

function renderVideo(m, d) {
  if (m.media?.gif) return renderGif(m, d);
  if (m.media?.note) return renderNote(m, d);
  const box = mediaBox(m, 320);
  if (m.thumb) { const img = document.createElement("img"); img.src = m.thumb; box.appendChild(img); }
  const play = document.createElement("div");
  play.className = "play";
  play.append(ico("play", 26));
  if (m.media?.dur) box.appendChild(h("span", { class: "vdur" }, fmtDur(m.media.dur)));
  box.appendChild(play);
  box.onclick = () => openMedia(m);
  d.appendChild(box);
}

// A video marked as a GIF: no play button, no controls, no sound. It loops on its own while it is on screen.
const gifWatch = typeof IntersectionObserver === "function" ? new IntersectionObserver((es) => {
  for (const e of es) {
    const v = e.target;
    if (!e.isIntersecting) { v.pause(); continue; }
    if (v.dataset.loaded) { v.play().catch(() => {}); continue; }
    v.dataset.loaded = "1";
    mediaURL(v._m).then((url) => { v.src = url; v.play().catch(() => {}); }, () => { v.dataset.loaded = ""; v.parentNode?.classList.add("gifbad"); });
  }
}, { rootMargin: "200px" }) : null;
function renderGif(m, d) {
  const box = mediaBox(m, 280);
  box.classList.add("gifbox");
  if (m.thumb) { const img = document.createElement("img"); img.src = m.thumb; box.appendChild(img); }
  const v = document.createElement("video");
  v.muted = true; v.loop = true; v.autoplay = true; v.playsInline = true; v.controls = false; v.disablePictureInPicture = true;
  v.setAttribute("muted", ""); v._m = m;
  // sent GIFs have no stored size: take it from the clip, keeping the bubble within 280px
  v.addEventListener("loadedmetadata", () => {
    if (m.media?.w && m.media?.h || !v.videoWidth) return;
    const [w, h2] = fit(v.videoWidth, v.videoHeight, 280);
    box.style.width = w + "px"; box.style.aspectRatio = w + "/" + h2;
  });
  box.appendChild(v);
  const tag = document.createElement("span"); tag.className = "giftag"; tag.textContent = "GIF"; box.appendChild(tag);
  box.onclick = () => openMedia(m);
  if (gifWatch) gifWatch.observe(v);
  else mediaURL(m).then((url) => { v.src = url; });
  d.appendChild(box);
}

// ---- voice-message transcripts -------------------------------------------------------
// Speech-to-text runs in the core with a bundled model, only when asked. The webview decodes the
// recording (it can read Opus) and hands the core 16 kHz mono PCM.

const MAX_TRANSCRIBE_SECONDS = 300;
let transcribeStatus = null; // { available, reason } once asked

function encodeWav16k(pcm) { // Float32Array (-1..1) -> canonical 44-byte-header WAV bytes
  const n = pcm.length, buf = new ArrayBuffer(44 + n * 2), v = new DataView(buf);
  const str = (o, s) => { for (let i = 0; i < s.length; i++) v.setUint8(o + i, s.charCodeAt(i)); };
  str(0, "RIFF"); v.setUint32(4, 36 + n * 2, true); str(8, "WAVE"); str(12, "fmt ");
  v.setUint32(16, 16, true); v.setUint16(20, 1, true); v.setUint16(22, 1, true);
  v.setUint32(24, 16000, true); v.setUint32(28, 32000, true); v.setUint16(32, 2, true); v.setUint16(34, 16, true);
  str(36, "data"); v.setUint32(40, n * 2, true);
  for (let i = 0; i < n; i++) { const s = Math.max(-1, Math.min(1, pcm[i])); v.setInt16(44 + i * 2, s < 0 ? s * 0x8000 : s * 0x7fff, true); }
  return new Uint8Array(buf);
}

function bytesToBase64(bytes) {
  let s = "";
  for (let i = 0; i < bytes.length; i += 0x8000) s += String.fromCharCode.apply(null, bytes.subarray(i, i + 0x8000));
  return btoa(s);
}

async function recordingAsWav16k(url) {
  const raw = await (await fetch(url)).arrayBuffer();
  const ctx = new AudioContext();
  let decoded;
  try { decoded = await ctx.decodeAudioData(raw); } finally { ctx.close?.(); }
  if (decoded.duration > MAX_TRANSCRIBE_SECONDS) throw new Error("voice message is longer than 5 minutes");
  const off = new OfflineAudioContext(1, Math.max(1, Math.ceil(decoded.duration * 16000)), 16000); // resamples and mixes down to mono
  const src = off.createBufferSource();
  src.buffer = decoded; src.connect(off.destination); src.start();
  const out = await off.startRendering();
  return encodeWav16k(out.getChannelData(0));
}

function addTranscript(m, d) {
  const box = document.createElement("div"); box.className = "vtr";
  const btn = document.createElement("button"); btn.type = "button"; btn.className = "vtr-btn"; btn.textContent = "Transcribe";
  const text = document.createElement("div"); text.className = "vtr-text";
  box.append(btn, text);
  d.appendChild(box);
  let shown = false;
  const show = (t) => { text.textContent = t; text.hidden = false; btn.textContent = "Hide transcript"; d.classList.add("hastr"); shown = true; };
  const hide = () => { text.hidden = true; btn.textContent = "Show transcript"; d.classList.remove("hastr"); shown = false; };
  text.hidden = true;
  if (m.tr) { btn.textContent = "Show transcript"; }
  btn.onclick = async () => {
    if (m.tr) return shown ? hide() : show(m.tr);
    if (btn.disabled) return;
    btn.disabled = true; btn.textContent = "Transcribing\u2026"; btn.classList.add("busy");
    try {
      if (!transcribeStatus) { const s = await call({ cmd: "transcribe_status" }); transcribeStatus = s.ok ? s : null; }
      if (transcribeStatus && !transcribeStatus.available) throw new Error(transcribeStatus.reason || "speech model not installed");
      const wav = await recordingAsWav16k(await mediaURL(m));
      const r = await call({ cmd: "transcribe", chat: m.chat, msg_id: m.id, data: bytesToBase64(wav) });
      if (!r.ok) throw new Error(r.error);
      m.tr = r.text;
      show(r.text);
    } catch (e) { btn.textContent = "Transcribe"; toast("Transcription failed: " + (e.message || e)); }
    finally { btn.disabled = false; btn.classList.remove("busy"); }
  };
}

// Custom voice-message player: play/pause, a seekable progress track, elapsed time and a speed toggle.
// The file is downloaded on first play. Only one message plays at a time.
let playing = null; // { audio, stop() } of the player that is currently running
const SPEEDS = [1, 1.5, 2];

function renderAudio(m, d) {
  const total = m.media?.dur || 0;
  const wrap = document.createElement("div"); wrap.className = "vp";
  const btn = document.createElement("button"); btn.type = "button"; btn.className = "vp-play"; btn.append(ico("play", 16)); btn.title = "Play";
  const track = document.createElement("div"); track.className = "vp-track";
  const fill = document.createElement("div"); fill.className = "vp-fill";
  const knob = document.createElement("div"); knob.className = "vp-knob";
  track.append(fill, knob);
  const time = document.createElement("span"); time.className = "vp-time"; time.textContent = fmtDur(total);
  const spd = document.createElement("button"); spd.type = "button"; spd.className = "vp-speed"; spd.textContent = "1\u00D7"; spd.title = "Playback speed";
  wrap.append(btn, track, time, spd);
  d.appendChild(wrap);
  addTranscript(m, d);

  let a = null, si = 0, loading = false;
  const dur = () => (a && Number.isFinite(a.duration) && a.duration > 0 ? a.duration : total);
  const paint = () => {
    const D = dur(), p = D ? Math.min(1, (a ? a.currentTime : 0) / D) : 0;
    fill.style.width = p * 100 + "%"; knob.style.left = p * 100 + "%";
    time.textContent = a && (a.currentTime > 0 || !a.paused) ? fmtDur(Math.floor(a.currentTime)) : fmtDur(Math.round(D));
  };
  const setIcon = () => { const on = a && !a.paused; btn.replaceChildren(ico(on ? "pause" : "play", 16)); btn.title = on ? "Pause" : "Play"; wrap.classList.toggle("on", !!on); };
  const stop = () => { if (a && !a.paused) a.pause(); };
  async function ensure() {
    if (a) return true;
    loading = true; btn.textContent = "\u2026";
    try {
      a = new Audio(); a.preload = "auto"; a.src = await mediaURL(m);
      a.ontimeupdate = paint; a.onloadedmetadata = paint;
      a.onplay = setIcon; a.onpause = setIcon;
      a.onended = () => { a.currentTime = 0; paint(); setIcon(); };
      return true;
    } catch (e) { toast("Download failed: " + (e.message || e)); btn.replaceChildren(ico("warn", 16)); return false; }
    finally { loading = false; }
  }
  btn.onclick = async () => {
    if (loading) return;
    if (!(await ensure())) return;
    if (!a.paused) return a.pause();
    if (playing && playing.stop !== stop) playing.stop();
    playing = { stop };
    a.playbackRate = SPEEDS[si];
    a.play().catch((e) => toast("Cannot play: " + (e.message || e)));
  };
  spd.onclick = () => { si = (si + 1) % SPEEDS.length; spd.textContent = SPEEDS[si] + "\u00D7"; if (a) a.playbackRate = SPEEDS[si]; };
  const seek = async (e) => {
    if (!(await ensure())) return;
    const r = track.getBoundingClientRect(), D = dur();
    if (!D || !r.width) return;
    a.currentTime = Math.max(0, Math.min(1, (e.clientX - r.left) / r.width)) * D;
    paint();
  };
  track.onpointerdown = (e) => {
    seek(e);
    const move = (ev) => seek(ev), up = () => { window.removeEventListener("pointermove", move); window.removeEventListener("pointerup", up); };
    window.addEventListener("pointermove", move); window.addEventListener("pointerup", up);
  };
}
function renderFile(m, d) {
  const f = document.createElement("div");
  f.className = "file";
  f.innerHTML = '<span class="ic"></span><span><div class="fn"></div><div class="fs"></div></span>';
  f.firstChild.append(ico("file", 22));
  f.querySelector(".fn").textContent = m.media?.name || "file";
  f.querySelector(".fs").textContent = fmtSize(m.media?.size) + " · click to save to Downloads";
  f.onclick = () => saveFile(m);
  d.appendChild(f);
}
async function saveFile(m) {
  toast("Saving…");
  const r = await call({ cmd: "save_file", chat: m.chat, msg_id: m.id, text: m.media?.name || "" });
  toast(r.ok ? "Saved to " + r.path : "Couldn't save: " + r.error);
}

// ---- cards: places, contacts, events, group invites, and placeholders for what cannot be shown here ----
const cardBtn = (text, onclick, title) => h("button", { type: "button", class: "mcbtn", title, onclick: (e) => { e.stopPropagation(); onclick(); } }, text);
// icon, title and up to a few lines below it
const cardEl = (icon, title, lines, ...rest) => h("div", { class: "mcard" },
  h("div", { class: "mctop" }, icon, h("div", { class: "mctx" }, h("b", {}, title), lines.filter(Boolean).map((t) => h("small", {}, t)))), rest.flat());
const cardIcon = (name) => h("span", { class: "mcic" }, ico(name, 20));

function placeCard(m) {
  const x = m.media || {}, lat = x.lat || 0, lng = x.lng || 0;
  const open = () => openLink(`https://www.google.com/maps/search/?api=1&query=${lat},${lng}`);
  const card = cardEl(cardIcon("place"), m.text || (x.live ? "Live location" : "Location"), [x.addr || `${lat.toFixed(5)}, ${lng.toFixed(5)}`, x.live && "Where it started. Follow it on your phone."],
    h("div", { class: "mcbtns" }, cardBtn("Open in Maps", open), x.link ? cardBtn("Website", () => openLink(x.link), x.link) : null));
  if (m.thumb) card.prepend(h("img", { class: "mcmap", src: m.thumb, title: "Open in Maps", onclick: open }));
  return card;
}

// Start (or open) the chat with a phone number.
async function messageNumber(number, name) {
  const r = await call({ cmd: "lookup", query: "+" + number });
  if (!r.ok) return toast("Could not look up that number: " + r.error);
  if (!r.found) return toast("+" + r.phone + " is not on WhatsApp");
  const c = chatFor(r.jid);
  if (!c.name) c.name = r.name || name || "";
  openChat(c);
}
function contactCard(m) {
  const cards = m.media?.cards || [];
  return h("div", { class: "mcards" }, cards.length ? cards.map((p) => {
    const av = h("span", { class: "av" }); paintAvatar(av, { jid: p.phones?.[0]?.wa || p.name, name: p.name || "?" });
    return cardEl(av, p.name || "Contact", [p.org, !p.phones?.length && "No phone number"], (p.phones || []).map((n) =>
      h("div", { class: "mcrow" }, h("span", {}, n.number),
        n.wa ? cardBtn("Message", () => messageNumber(n.wa, p.name)) : null, cardBtn("Copy", () => copyText(n.number, "Number copied")))));
  }) : cardEl(cardIcon("person"), m.text || "Contact", []));
}

const eventTime = (ts) => new Date(ts * 1000).toLocaleString([], { weekday: "short", day: "numeric", month: "short", hour: "2-digit", minute: "2-digit" });
function eventCard(m) {
  const x = m.media || {};
  const sameDay = x.end && new Date(x.start * 1000).toDateString() === new Date(x.end * 1000).toDateString();
  const when = x.start ? eventTime(x.start) + (x.end ? " \u2013 " + (sameDay ? clockText(x.end) : eventTime(x.end)) : "") : "";
  const card = cardEl(cardIcon("calendar"), m.text || "Event", [x.canceled && "Canceled", when, x.addr], x.desc ? h("div", { class: "mcdesc" }, x.desc) : null,
    x.canceled ? null : h("div", { class: "mcbtns" }, x.link ? cardBtn("Join call", () => openLink(x.link), x.link) : null, h("small", { class: "mcnote" }, "Say if you are going on your phone")));
  if (x.canceled) card.classList.add("off");
  return card;
}

function inviteCard(m) {
  const x = m.media || {}, over = x.end && x.end < nowTs(), name = m.text || "this group";
  const join = async () => {
    if (!confirm(`Join "${name}"?`)) return;
    const r = await call({ cmd: "join_group", chat: m.chat, msg_id: m.id });
    if (!r.ok) return toast("Could not join: " + r.error);
    if (!r.joined) return toast("Asked to join. An admin has to approve it.");
    const c = chatFor(r.jid);
    c.name = r.name || name;
    toast("You joined " + c.name);
    openChat(c);
  };
  const icon = m.thumb ? h("span", { class: "av" }, h("img", { src: m.thumb })) : cardIcon("people");
  return cardEl(icon, m.text || "Group", ["Group invite"], x.desc ? h("div", { class: "mcdesc" }, x.desc) : null,
    m.from_me ? null : h("div", { class: "mcbtns" }, over ? h("small", { class: "mcnote" }, "This invite has expired") : cardBtn("Join group", join)));
}

function unsupportedCard(m) {
  const what = m.media?.what || "unsupported message";
  return cardEl(cardIcon(what === "hidden message" ? "lock" : "phone"), what[0].toUpperCase() + what.slice(1), [m.text, "Open it on your phone"]);
}
const CARDS = { location: placeCard, contact: contactCard, event: eventCard, invite: inviteCard, unsupported: unsupportedCard };

// The buttons under a business message. Answers (the ones that do nothing by themselves) can only be given on the phone.
function buttonsEl(list) {
  return h("div", { class: "mcbtns" }, list.map((b) => b.copy ? cardBtn(b.label || "Copy code", () => copyText(b.copy, "Code copied"))
    : b.url ? cardBtn(b.label || "Open", () => openLink(b.url), b.url)
    : b.phone ? cardBtn(b.label || b.phone, () => copyText(b.phone, "Number copied"), b.phone)
    : h("button", { type: "button", class: "mcbtn", disabled: true, title: "Answer on your phone" }, b.label)));
}

// ---- messages -------------------------------------------------------------

// ---- mentions ---------------------------------------------------------------

const MENTION_RE = /@(\d{5,20})/g;
const mentionUsers = (m) => new Set((m.mentions || []).map(userPart));

function mentionName(m, user) {
  if (selfUsers.has(user)) return "You";
  return m.mention_names?.[user] || pushNames.get(user) || chats.get(user + "@s.whatsapp.net")?.name || user;
}

// Plain-text version (chat list preview, notifications): @123456 becomes @Name for tagged people.
function mentionText(m) {
  const t = m.text || "";
  if (!m.mentions?.length) return t;
  const us = mentionUsers(m);
  return t.replace(MENTION_RE, (all, u) => (us.has(u) ? "@" + mentionName(m, u) : all));
}

// Web addresses in message text become links that open in the default browser.
const URL_RE = /\b(?:https?:\/\/|www\.)[^\s<>"']+/gi;
const hasLink = (s) => /https?:\/\/|www\./i.test(s);
function openLink(url) { window.__TAURI__.core.invoke("open_url", { url }).catch((e) => toast("Could not open the link: " + e)); }
function appendLinked(frag, s) {
  let last = 0;
  for (const x of s.matchAll(URL_RE)) {
    let u = x[0], cut = 0;
    // a trailing . , ! ? or a closing bracket belongs to the sentence, not the address (a ")" stays when it has its "(")
    while (u.length > 4) {
      const c = u[u.length - 1];
      if (/[.,;:!?'"\]}]/.test(c) || (c === ")" && (u.match(/\(/g) || []).length < (u.match(/\)/g) || []).length)) { u = u.slice(0, -1); cut++; } else break;
    }
    if (!/^(https?:\/\/[^\s\/?#]+\.[^\s\/?#]{2,}|www\.[^\s\/?#]+\.[^\s\/?#]{2,})/i.test(u)) continue;
    const href = /^www\./i.test(u) ? "https://" + u : u;
    frag.append(s.slice(last, x.index));
    const a = document.createElement("a");
    a.className = "lnk"; a.textContent = u; a.href = href; a.title = href;
    a.onclick = (e) => { e.preventDefault(); e.stopPropagation(); openLink(href); };
    frag.append(a);
    last = x.index + x[0].length - cut;
  }
  frag.append(s.slice(last));
}

// Message body with tagged people highlighted and links clickable. Digits that are not real tags stay as typed.
function renderText(m, el) {
  const t = m.text || "", frag = document.createDocumentFragment();
  if (!m.mentions?.length && !hasLink(t) && !mayFormat(t)) { el.textContent = t; return; }
  const us = m.mentions?.length ? mentionUsers(m) : null;
  formatInto(frag, t, us ? (f, s) => appendTagged(f, s, m, us) : appendLinked);
  el.replaceChildren(frag);
}
// Text with links, and with names for the people in us.
function appendTagged(frag, t, m, us) {
  let last = 0;
  for (const x of t.matchAll(MENTION_RE)) {
    if (!us.has(x[1])) continue;
    appendLinked(frag, t.slice(last, x.index));
    const s = document.createElement("span");
    s.className = "mention" + (selfUsers.has(x[1]) ? " me" : "");
    s.textContent = "@" + mentionName(m, x[1]);
    frag.append(s);
    last = x.index + x[0].length;
  }
  appendLinked(frag, t.slice(last));
}

const timeText = (m) => (m.starred ? "\u2605 " : "") + (m.views ? `${fmtCount(m.views)} view${m.views === 1 ? "" : "s"} \u00B7 ` : "") + clockText(m.ts);
function msgEl(m) {
  const d = buildMsgEl(m);
  const rx = rxEl(m);
  if (rx) d.appendChild(rx);
  if (m.ts) {
    const t = document.createElement("div");
    t.className = "mtime" + (m.starred ? " star" : ""); t.textContent = timeText(m);
    t.title = new Date(m.ts * 1000).toLocaleString();
    d.appendChild(t);
  }
  return d;
}
function buildMsgEl(m) {
  const d = document.createElement("div");
  d.className = "m" + (m.from_me ? " me" : "");
  if (m.id) d.dataset.id = m.id;
  if (!m.from_me) d.appendChild(mavEl(m));
  if (m.mentions?.some((j) => selfUsers.has(userPart(j)))) d.classList.add("mentioned");
  const media = ["sticker", "image", "video", "audio", "document"].includes(m.kind);
  if (media && m.kind !== "sticker") d.classList.add("media");
  if (m.is_group && !m.from_me && m.kind !== "sticker") {
    const s = document.createElement("div");
    s.className = "s"; s.textContent = m.push_name || m.sender.split("@")[0];
    d.appendChild(s);
  }
  if (m.fwd && m.kind !== "sticker") d.appendChild(h("div", { class: "fwd" }, ico("forward", 13), m.fwd >= FORWARDED_OFTEN ? "Forwarded many times" : "Forwarded"));
  if (m.reply) d.appendChild(quoteEl(m.reply));
  if (CARDS[m.kind]) { d.classList.add("carded"); d.appendChild(CARDS[m.kind](m)); addReplyBtn(d, m); return d; }
  switch (m.kind) {
    case "sticker": renderSticker(m, d); addReplyBtn(d, m); return d;
    case "viewonce": renderOnce(m, d); return d;
    case "poll": d.classList.add("pollmsg"); d.appendChild(pollEl(m)); addReplyBtn(d, m); return d;
    case "image": renderImage(m, d); break;
    case "video": renderVideo(m, d); break;
    case "audio": renderAudio(m, d); break;
    case "document": renderFile(m, d); break;
  }
  const lp = previewEl(m);
  if (lp) d.appendChild(lp);
  if (m.text && !(m.kind === "document" && m.text === m.media?.name)) {
    const t = document.createElement("div");
    t.className = media ? "cap" : "";
    renderText(m, t);
    if (m.edited) { const tag = document.createElement("span"); tag.className = "edtag"; tag.textContent = "edited"; t.append(" ", tag); }
    d.appendChild(t);
  } else if (!media) {
    d.classList.add("kind");
    d.textContent = label(m);
  }
  if (m.media?.buttons?.length) d.appendChild(buttonsEl(m.media.buttons));
  addReplyBtn(d, m);
  return d;
}

// "Welcome back, <name>" on the empty first screen. The name is the profile name set on the phone.
let selfNameStr = "";
function setSelfName(n) {
  n = String(n || "").trim();
  if (n) selfNameStr = n;
  renderHome();
  if (typeof paintMe === "function") paintMe();
}

// ---- stories ----------------------------------------------------------------
// Contacts' 24-hour stories, grouped by person. Viewing happens here only: nobody is told you looked.
const SEEN_KEY = "wachat-stories-seen";
let storyGroups = [], storyTab = false;
let seenStories = new Set();
try { seenStories = new Set(JSON.parse(localStorage.getItem(SEEN_KEY) || "[]")); } catch (_) { /* none yet */ }
const markStorySeen = (id) => {
  if (seenStories.has(id)) return;
  seenStories.add(id);
  try { localStorage.setItem(SEEN_KEY, JSON.stringify([...seenStories].slice(-500))); } catch (_) { /* not persisted */ }
  updateStoryBadge();
  if (storyTab) renderStoryList();
};
const unseenCount = (g) => g.items.filter((x) => !seenStories.has(x.id)).length;

function updateStoryBadge() {
  const n = storyGroups.filter((g) => !g.me && unseenCount(g) > 0).length;
  const tb = $("tb-sbadge"); tb.hidden = !n; tb.textContent = n;
}

async function loadStories() {
  const r = await call({ cmd: "stories" });
  if (!r.ok) return;
  storyGroups = r.groups || [];
  updateStoryBadge();
  if (storyTab) renderStoryList();
}

// The story list is a floating panel opened from the top bar (setTab kept as the name of the toggle).
function setTab(open) {
  storyTab = !!open;
  $("stories").hidden = !open;
  if (open) { renderStoryList(); loadStories(); } else backToInput();
}
$("sclose").onclick = () => setTab(false);
document.addEventListener("pointerdown", (e) => {
  if (!storyTab) return;
  if (e.target.closest && (e.target.closest("#stories") || e.target.closest("#tb-stories") || e.target.closest("#tbmenu"))) return;
  setTab(false);
}, true);
document.addEventListener("keydown", (e) => { if (e.key === "Escape" && storyTab && !sv) setTab(false); });

const storyAgo = (ts) => {
  const s = Math.max(0, Date.now() / 1000 - ts);
  return s < 90 ? "Just now" : s < 3600 ? Math.round(s / 60) + " min ago" : Math.round(s / 3600) + " h ago";
};

function renderStoryList() {
  const box = $("slist");
  if (!storyGroups.length) {
    box.replaceChildren(h("div", { class: "sempty" }, h("b", {}, "No stories right now"), h("p", {}, "Stories from your contacts show up here for 24 hours. Only ones posted while this app is linked can appear.")));
    return;
  }
  const rows = storyGroups.map((g, gi) => {
    const unseen = unseenCount(g);
    const av = h("span", { class: "av" }); paintAvatar(av, { jid: g.jid, name: g.name });
    requestAvatar({ jid: g.jid, name: g.name });
    const last = g.items[g.items.length - 1];
    return h("div", { class: "srow2", onclick: () => openStories(gi) },
      h("span", { class: "ring" + (unseen ? " new" : "") }, av),
      h("div", { class: "ct" }, h("div", { class: "n" }, g.me ? "My stories" : g.name),
        h("div", { class: "p" }, `${g.items.length} ${g.items.length === 1 ? "story" : "stories"} \u00B7 ${storyAgo(last.ts)}`)),
      unseen && !g.me ? h("span", { class: "badge" }, String(unseen)) : null);
  });
  box.replaceChildren(...rows);
}

// Full-window viewer: progress bars, tap left/right, hold to pause, Esc to close.
let sv = null;
function openStories(gi) {
  closeStories();
  setTab(false);
  const g = storyGroups[gi];
  if (!g) return;
  let idx = g.items.findIndex((x) => !seenStories.has(x.id));
  if (idx < 0) idx = 0;
  const bars = h("div", { class: "sbars" }, g.items.map(() => h("i", {}, h("b", {}))));
  const av = h("span", { class: "av" }); paintAvatar(av, { jid: g.jid, name: g.name });
  const when = h("small", {});
  const stage = h("div", { class: "sstage" });
  const cap = h("div", { class: "scap", hidden: true });
  const card = h("div", { class: "scard" }, bars,
    h("div", { class: "shead" }, av, h("div", {}, h("b", {}, g.me ? "My stories" : g.name), when), h("button", { type: "button", class: "icon sclosebtn", title: "Close (Esc)", ariaLabel: "Close", onclick: () => closeStories() }, ico("close"))),
    stage, cap,
    h("div", { class: "szone l", onclick: () => go(idx - 1) }), h("div", { class: "szone r", onclick: () => go(idx + 1) }));
  // Answer somebody's story, or take your own down. The story waits while you do.
  const say = h("input", { type: "text", placeholder: "Reply to " + g.name, maxLength: 4000, onfocus: () => hold(true), onblur: () => hold(false) });
  const foot = g.me ? h("button", { type: "button", class: "ipill danger", onclick: async () => {
    hold(true);
    if (!confirm("Delete this story for everyone?")) return hold(false);
    const r = await call({ cmd: "delete_msg", chat: "status@broadcast", msg_id: g.items[idx].id, value: true });
    closeStories();
    toast(r.ok ? "Story deleted" : "Could not delete it: " + r.error);
  } }, "Delete story") : h("form", { onsubmit: async (e) => {
    e.preventDefault();
    const text = say.value.trim();
    if (!text) return;
    say.value = ""; say.blur();
    const r = await call({ cmd: "story_reply", to: g.jid, msg_id: g.items[idx].id, text });
    if (!r.ok) return toast("Reply failed: " + r.error);
    playSfx("send"); onMessage(r.message); toast("Reply sent");
  } }, say, h("button", { class: "ipill" }, "Send"));
  const root = h("div", { class: "sview", onclick: (e) => { if (e.target === root) closeStories(); } }, h("div", { class: "scol" }, card, h("div", { class: "sfoot" }, foot)), h("div", { class: "toast lbnote", hidden: true }));
  root.firstChild.onclick = (e) => { if (e.target === root.firstChild) closeStories(); };
  document.body.appendChild(root);
  let timer = 0, startedAt = 0, remaining = 0, vid = null, paused = false, token = 0;
  sv = { root, close: () => { clearTimeout(timer); vid?.pause(); root.remove(); document.removeEventListener("keydown", onKey, true); sv = null; backToInput(); } };

  const fills = [...bars.children].map((i) => i.firstChild);
  const setFill = (k) => fills.forEach((f, n) => { f.style.animation = "none"; f.style.width = n < k ? "100%" : "0"; });
  const run = (ms) => {
    const f = fills[idx];
    f.style.animation = "none"; void f.offsetWidth;
    f.style.width = "0"; f.style.animation = `sfill ${ms}ms linear forwards`;
    remaining = ms; startedAt = Date.now();
    clearTimeout(timer); timer = setTimeout(() => go(idx + 1), ms);
  };
  const hold = (on) => {
    if (!on && document.activeElement === say) return; // still typing
    if (paused === on || !root.isConnected) return; paused = on;
    const f = fills[idx];
    if (on) { clearTimeout(timer); remaining -= Date.now() - startedAt; f.style.animationPlayState = "paused"; vid?.pause(); }
    else { f.style.animationPlayState = "running"; startedAt = Date.now(); if (vid) vid.play().catch(() => {}); else timer = setTimeout(() => go(idx + 1), remaining); }
  };
  card.addEventListener("pointerdown", () => hold(true));
  for (const ev of ["pointerup", "pointerleave", "pointercancel"]) card.addEventListener(ev, () => hold(false));

  function go(n) {
    if (n < 0) n = 0;
    if (n >= g.items.length) {
      closeStories();
      if (gi + 1 < storyGroups.length) openStories(gi + 1);
      return;
    }
    show(n);
  }
  async function show(n) {
    idx = n; const my = ++token; paused = false;
    clearTimeout(timer); vid?.pause(); vid = null;
    const m = g.items[n];
    setFill(n);
    when.textContent = storyAgo(m.ts);
    cap.hidden = !(m.text && m.kind !== "text"); cap.textContent = m.kind !== "text" ? m.text : "";
    markStorySeen(m.id);
    if (m.kind === "text") {
      stage.replaceChildren(h("div", { class: "stext", style: /^#[0-9a-f]{6}$/.test(m.media?.bg || "") ? "background:" + m.media.bg : "" }, m.text));
      return run(Math.min(12000, 4000 + m.text.length * 50));
    }
    const holder = h("div", { class: "sload" }, m.thumb ? h("img", { src: m.thumb, class: "sblur" }) : null, h("span", {}, "Loading\u2026"));
    stage.replaceChildren(holder);
    let url;
    try { url = await mediaURL({ chat: m.chat, id: m.id }); } catch (_) { if (my === token) { stage.replaceChildren(h("div", { class: "sload" }, "Could not load this story")); run(3000); } return; }
    if (my !== token) return;
    if (m.kind === "video") {
      vid = h("video", { src: url, autoplay: true, playsinline: true, class: "smedia" });
      stage.replaceChildren(vid);
      vid.onloadedmetadata = () => run(Math.max(1000, (vid.duration || m.media?.dur || 10) * 1000));
      vid.onended = () => go(idx + 1);
      vid.onerror = () => run(3000);
    } else if (m.kind === "image" || m.kind === "sticker") {
      const img = h("img", { src: url, class: "smedia" });
      stage.replaceChildren(img);
      img.onload = () => run(6000);
      img.onerror = () => run(3000);
    } else { stage.replaceChildren(h("div", { class: "sload" }, "This kind of story cannot be shown here")); run(3000); }
  }
  function onKey(e) {
    if (e.target === say) { if (e.key === "Escape") say.blur(); e.stopPropagation(); return; }
    if (e.key === "Escape") { e.stopPropagation(); closeStories(); }
    else if (e.key === "ArrowRight") go(idx + 1);
    else if (e.key === "ArrowLeft") go(idx - 1);
    else if (e.key === " ") { e.preventDefault(); hold(!paused); }
  }
  document.addEventListener("keydown", onKey, true);
  show(idx);
}
function closeStories() { sv?.close(); }
// ---- home page ----
let online = false, homeStats = null;
const fmtBytes = (b) => (b < 1048576 ? Math.max(0, Math.round(b / 1024)) + " KB" : b < 1073741824 ? (b / 1048576).toFixed(b < 10485760 ? 1 : 0) + " MB" : (b / 1073741824).toFixed(1) + " GB");
const chatTime = (ts) => {
  const d = new Date(ts * 1000), now = new Date();
  if (d.toDateString() === now.toDateString()) return d.toLocaleTimeString([], { hour: "numeric", minute: "2-digit", ...(prefs.clock === "12" ? { hour12: true } : prefs.clock === "24" ? { hour12: false } : {}) });
  const y = new Date(now); y.setDate(now.getDate() - 1);
  return d.toDateString() === y.toDateString() ? "Yesterday" : d.toLocaleDateString([], { month: "short", day: "numeric" });
};

function renderHome() {
  const w = $("welcome");
  if (!w || !$("main").classList.contains("nochat")) return;
  const now = new Date(), hr = now.getHours();
  const part = hr < 5 ? "Good night" : hr < 12 ? "Good morning" : hr < 18 ? "Good afternoon" : "Good evening";
  $("whello").textContent = selfNameStr ? `${part}, ${selfNameStr}` : "Welcome back";
  $("hdate").textContent = now.toLocaleDateString([], { weekday: "long", month: "long", day: "numeric" });
  const conn = $("hconn");
  conn.textContent = online ? "Online" : "Offline";
  conn.className = "pill " + (online ? "on" : "off");
  let unread = 0, total = 0;
  for (const c of chats.values()) { if (isChannel(c.jid)) continue; unread += c.unread; if (c.ts > 0) total++; }
  $("hs-unread").textContent = unread;
  $("hs-chats").textContent = total;
  if (homeStats) {
    $("hs-today").textContent = homeStats.today;
    $("hs-media").textContent = fmtBytes(homeStats.media_bytes);
  }
  const all = [...chats.values()].filter((c) => c.ts > 0 && !c.archived && !isChannel(c.jid)).sort((a, b) => b.ts - a.ts);
  const unreadChats = all.filter((c) => c.unread);
  const list = (unreadChats.length ? unreadChats : all).slice(0, 6);
  $("hrecent-t").textContent = unreadChats.length ? "Waiting for you" : "Recent chats";
  $("hrecent").replaceChildren(...(list.length ? list.map((c) => {
    const row = h("div", { class: "hchat", onclick: () => openChat(c) });
    const av = h("span", { class: "av" }); paintAvatar(av, c);
    if (!avatarURL.has(c.jid)) requestAvatar(c);
    row.append(av, h("div", { class: "ct" }, h("div", { class: "n" }, display(c)), h("div", { class: "p" }, previewLine(c.last || ""))),
      h("div", { class: "hmeta" }, h("span", {}, chatTime(c.ts)), c.unread ? h("span", { class: "badge" }, String(c.unread)) : null));
    return row;
  }) : [h("p", { class: "dim", style: "margin:6px 2px" }, "No chats yet. Start one with the pencil above the chat list.")]));
}

async function refreshHomeStats() {
  const r = await call({ cmd: "stats" });
  if (r.ok) { homeStats = r; online = !!r.online; renderHome(); }
}

function goHome() {
  navNote({ t: "home" });
  stopSelect();
  if (current) { closeChatSearch(); cancelRecording(); closeModal(); clearReply(); saveDraft(); closeMentions(); stopTyping(); clearPaste(); }
  current = null; curMsgs = [];
  loadDraft(null);
  $("main").classList.add("nochat");
  paintFreak();
  for (const id of ["input", "attach", "sbtn", "mic"]) $(id).disabled = true;
  paintScheduled();
  renderChats();
  renderHome();
  refreshHomeStats();
}
$("homebtn").onclick = goHome;
setInterval(() => { if ($("main").classList.contains("nochat") && !document.hidden) { renderHome(); refreshHomeStats(); } }, 60000);

async function openChat(c) {
  navNote({ t: "chat", jid: c.jid });
  $("main").classList.remove("nochat");
  if (current !== c) {
    stopSelect(); closeChatSearch(); cancelRecording(); closeModal(); clearReply(); saveDraft(); closeMentions(); avatarEls.clear(); stopTyping(); clearPaste();
    loadDraft(c);
  }
  const unread = current === c && unreadFrom ? 0 : c.unread, again = current === c;
  current = c;
  if (c.unread || c.marked) markChatRead(c);
  if (!again) { pins = []; paintPins(); }
  $("title").textContent = display(c);
  paintFreak();
  updateTypingBar();
  paintScheduled();
  noteLink(); // (the draft may have one)
  if (!c.jid.endsWith("@g.us") && !isChannel(c.jid)) call({ cmd: "subscribe", chat: c.jid }); // lets WhatsApp deliver this contact's typing state
  requestAvatar(c);
  paintHeader();
  paintComposer();
  $("ginfo").hidden = false;
  $("ginfo").title = c.jid.endsWith("@g.us") ? "Group settings" : isChannel(c.jid) ? "Channel info" : "Chat settings";
  if (!covered()) $("input").focus(); // (opened from a notification while something else is on top)
  renderChats();
  loadPins(c);
  await paintMessages(c, unread, again);
  if (isChannel(c.jid) && current === c) openChannel(c);
}

async function paintMessages(c, unread = 0, again = false) { // again: the chat was open already, so its unread line stays
  const limit = Math.min(500, Math.max(100, unread + 40));
  const r = await call({ cmd: "messages", chat: c.jid, limit });
  if (current !== c) return; // user switched away meanwhile
  curMsgs = r.messages || [];
  if (unread || !again) markUnreadFrom(unread);
  unreadSeen = viewing();
  newBelow = 0;
  if (curMsgs.length < limit) cacheDone.add(c.jid); else cacheDone.delete(c.jid);
  curMsgs.forEach(learn);
  loadMembers(c);
  if (c.jid.endsWith("@g.us") && !groupSize.has(c.jid)) {
    call({ cmd: "group_size", chat: c.jid }).then((g) => {
      if (!g.ok) return;
      groupSize.set(c.jid, g.n);
      if (current === c) updateTicks();
    });
  }
  const box = $("msgs");
  box.replaceChildren(...curMsgs.map(msgEl));
  fixRuns(0, curMsgs.length - 1);
  regroupAlbums();
  updateTicks();
  box.scrollTop = box.scrollHeight;
  scrollToUnread();
  belowSeen();
  updateOlder();
}

// ---- older history: first from the local cache, then on demand from the phone ----
const cacheDone = new Set();  // chats whose cached history is fully shown
const phoneDone = new Set();  // chats where the phone said there is nothing older
let olderBusy = null;         // jid of a chat we have asked the phone about
let olderTimer = 0;

function updateOlder() {
  const b = $("older");
  const atTop = $("msgs").scrollTop <= 6;
  const show = current && atTop && cacheDone.has(current.jid) && !phoneDone.has(current.jid);
  b.hidden = !show;
  if (!show) return;
  const busy = olderBusy === current.jid;
  b.disabled = busy;
  b.replaceChildren(...(busy ? [] : [ico("up", 15)]), isChannel(current.jid) ? (busy ? "Loading\u2026" : "Load older posts") : busy ? "Asking your phone\u2026" : "Load older messages from phone");
}

async function loadOlderCached(limit = 100) {
  const c = current;
  if (!c || !curMsgs.length || cacheDone.has(c.jid)) return; // (an empty chat has nothing cached to page through)
  // From the same second on, or the rest of a burst would be skipped when it spans two pages.
  const r = await call({ cmd: "messages", chat: c.jid, limit, before: curMsgs[0].ts + 1 });
  if (current !== c) return;
  const page = r.messages || [], have = new Set(curMsgs.map((y) => y.id)), older = page.filter((x) => !have.has(x.id));
  if (!older.length) { cacheDone.add(c.jid); updateOlder(); return; }
  if (page.length < limit) cacheDone.add(c.jid);
  older.forEach(learn);
  const box = $("msgs"), h0 = box.scrollHeight, t0 = box.scrollTop;
  curMsgs = older.concat(curMsgs);
  box.prepend(...older.map(msgEl));
  fixRuns(0, older.length);
  regroupAlbums();
  updateTicks();
  box.scrollTop = t0 + (box.scrollHeight - h0); // keep what the user was looking at in place
  updateOlder();
}

async function askPhoneForOlder() {
  const c = current;
  if (!c || olderBusy) return;
  olderBusy = c.jid; updateOlder();
  const r = await call({ cmd: "load_older", chat: c.jid });
  if (!r.ok) { olderBusy = null; updateOlder(); return toast((isChannel(c.jid) ? "Could not load older posts: " : "Could not ask the phone: ") + r.error); }
  if (isChannel(c.jid)) return; // the posts arrived before this reply did
  clearTimeout(olderTimer);
  olderTimer = setTimeout(() => {
    if (olderBusy !== c.jid) return;
    olderBusy = null; updateOlder();
    toast("Your phone did not answer. Keep it online and try again.");
  }, 45000);
}

function onHistory(m) {
  if (olderBusy === m.chat) { olderBusy = null; clearTimeout(olderTimer); }
  if (!current || current.jid !== m.chat) return;
  if (m.added > 0) { cacheDone.delete(m.chat); if (curMsgs.length) loadOlderCached(); else openChat(current); }
  else { phoneDone.add(m.chat); toast(curMsgs.length ? "No older messages" : "No messages found for this chat"); }
  updateOlder();
}
$("older").onclick = askPhoneForOlder;
$("msgs").addEventListener("scroll", () => { if ($("msgs").scrollTop < 120) loadOlderCached(); updateOlder(); }, { passive: true });

// Scroll to the very end and keep it there while the layout settles: the delivery tick, the new bubble's
// animation and late-loading media all change the height a moment after the message is added.
function stickBottom() {
  const box = $("msgs");
  const go = () => { if (box.scrollHeight - box.scrollTop - box.clientHeight < 200) box.scrollTop = box.scrollHeight; };
  box.scrollTop = box.scrollHeight;
  requestAnimationFrame(go);
  setTimeout(go, 120);
  setTimeout(go, 600);
}

// While a message springs in (and its tick row and buttons appear a moment later) the list can briefly grow past
// its box. Keep the scrollbar invisible for that moment, so it never flashes; the layout does not move.
let quietTimer = 0;
function quietScroll(ms = 1500) {
  const box = $("msgs");
  box.classList?.add("quiet");
  clearTimeout(quietTimer);
  quietTimer = setTimeout(() => box.classList?.remove("quiet"), ms);
}

function onMessage(m) {
  learn(m);
  if (!m.from_me) clearTyping(m.chat, m.is_group ? bareJid(m.sender) : m.chat); // a sent message ends "typing…"
  const c = chatFor(m.chat);
  if (m.name) c.name = m.name;
  if (m.ts >= c.ts) { c.last = label(m); c.ts = m.ts; } // out-of-order arrivals must not replace a newer preview
  if (c === current) {
    // Keep chronological order: batches delivered after a reconnect can arrive out of order.
    let i = curMsgs.length;
    while (i > 0 && curMsgs[i - 1].ts > m.ts) i--;
    curMsgs.splice(i, 0, m);
    const box = $("msgs");
    if (Date.now() / 1000 - m.ts < 20 || m.from_me) quietScroll();
    const atBottom = box.scrollHeight - box.scrollTop - box.clientHeight < 80;
    const fits = box.scrollHeight <= box.clientHeight + 1; // a short chat has no scrollbar yet
    const el = msgEl(m);
    if (!m.noFx && Date.now() / 1000 - m.ts < 20) {
      el.classList.add(m.from_me ? "sendfx" : "rcvfx"); // springs up / slides in
      // The spring overshoots the bottom edge for a moment; in a short chat that would flash a scrollbar.
      if (fits && box.style) { box.style.overflowY = "hidden"; setTimeout(() => { box.style.overflowY = ""; }, 900); }
    }
    box.insertBefore(el, msgEls[i] || null);
    if (m.from_me) unreadFrom = null; // you answered: everything above is read
    else if (!viewing()) { if (!unreadFrom || unreadSeen) { unreadFrom = m.id; unreadN = 0; unreadSeen = false; } unreadN++; }
    fixRuns(i - 1, i);
    if (m.kind === "image") regroupAlbums();
    updateTicks();
    if (atBottom || m.from_me) stickBottom(); else newBelow++;
    belowSeen();
    if (!m.from_me) { if (viewing()) call({ cmd: "read", chat: c.jid }); else c.unread++; }
  } else if (!m.from_me) c.unread++;
  const quiet = isChannel(m.chat) ? channelOf(m.chat)?.muted !== false : hushed(c, m);
  if (!m.from_me && !m.pending && !c.archived && !quiet && !prefs.dnd && m.ts >= Date.now() / 1000 - 60) playSfx("recv"); // not for backlog, nor for archived chats
  maybeNotify(c, m);
  renderChats();
}

// Native notification for new messages we are not already looking at. Backlog delivered after a
// reconnect (older than a minute) is skipped so it does not turn into a flood.
async function maybeNotify(c, m) {
  if (m.from_me || m.pending) return;
  if (isChannel(c.jid) && channelOf(c.jid)?.muted !== false) return; // channels are silent unless you unmute them
  if (c.archived || hushed(c, m)) return; // archived and muted chats keep their unread badge but never pop up
  if (m.ts < Date.now() / 1000 - 60) return;
  if (prefs.dnd || !prefs.notifs) return;
  if (await appActive()) return; // you are looking at the app: no popups for anything
  try {
    if (AppLock.locked) return notifyText(c, "New message");
    if (prefs.notifStyle === "custom") return showToast(c, m);
    const who = m.is_group ? (m.push_name || "Someone") + ": " : "";
    await window.__TAURI__.core.invoke("notify", { title: display(c), body: prefs.notifText ? who + label(m) : "New message", chat: c.jid });
  } catch (e) { console.error("notify failed", e); }
}

// A popup that is not a message. While the app is locked it does not say what it is about.
function notifyText(c, text) {
  const name = AppLock.locked ? "WaChat" : display(c), body = AppLock.locked ? "Unlock WaChat to see what is new" : text;
  const sent = prefs.notifStyle === "custom" ? showToast({ jid: c.jid, name }, { kind: "text", text: body, is_group: false }, { noReply: true })
    : window.__TAURI__.core.invoke("notify", { title: name, body, chat: c.jid });
  sent.catch((e) => console.error("notify failed", e));
}

// WaChat's own popup (a small window in a screen corner), instead of a Windows notification.
function showToast(c, m, opts = {}) {
  const payload = {
    chat: opts.noChat ? "" : c.jid, name: display(c), freak: !AppLock.locked && !!prefs.freakChats[c.jid],
    text: prefs.notifText ? label(m) : "New message", who: m.is_group && prefs.notifText ? (m.push_name || "Someone") : "",
    avatar: (!AppLock.locked && avatarURL.get(c.jid)) || "", secs: prefs.toastSecs, corner: prefs.toastCorner, canReply: !isChannel(c.jid) && !opts.noReply,
  };
  return window.__TAURI__.core.invoke("toast_show", { payload: JSON.stringify(payload), corner: prefs.toastCorner });
}
// Buttons on the popup come back as events.
listen("toast-reply", async (e) => {
  const { chat, text } = e.payload || {};
  const c = chats.get(chat);
  if (!c || !text) return;
  const r = await call({ cmd: "send_text", to: chat, text });
  if (!r.ok) return toast("Reply failed: " + r.error);
  playSfx("send");
  markChatRead(c);
  onMessage({ id: r.msg_id, chat, from_me: true, is_group: chat.endsWith("@g.us"), kind: "text", text, sender: "", ts: nowTs(), noFx: true });
});
listen("toast-read", (e) => {
  const c = chats.get(e.payload);
  if (!c) return;
  markChatRead(c);
  renderChats();
});

// True while the window is on screen and has focus (not hidden to the tray, minimised or behind another app).
async function appActive() {
  try {
    const w = window.__TAURI__.window.getCurrentWindow();
    const [f, v, mi] = await Promise.all([w.isFocused(), w.isVisible(), w.isMinimized()]);
    return f && v && !mi;
  } catch (_) { return document.hasFocus() && !document.hidden; }
}

// Clicking a toast brings the window forward (done natively) and opens that chat.
listen("notif-click", (e) => {
  const c = chats.get(e.payload);
  if (!c) return;
  if (AppLock.locked) AppLock.openLater(c); else openChat(c);
});

// ---- preferences kept on this machine ----
const prefs = {
  dnd: false, closeHides: true, freakChats: {},       // freakChats: chat jid -> true
  sfx: true, sfxVol: 0.6, sfxSend: true, sfxRecv: true, sfxStyle: "pop",
  enterSends: true, clock: "auto", showTyping: true, msgSize: 14, compact: false, reduceMotion: false,
  notifs: true, notifText: true, blurPreviews: false,
  linkPreviews: true, emojiSuggest: true, emojiTone: 0, chatLists: [], lockAfter: 5, lockHidden: false,
  giphyKey: "", updateCheck: true, callAlerts: true,
  notifStyle: "custom", toastCorner: "br", toastSecs: 7,   // "custom" = WaChat popup, "windows" = Windows toast
};
try { Object.assign(prefs, JSON.parse(localStorage.getItem("wachat-prefs") || "{}")); } catch (_) { /* defaults */ }
const PREF_DEFAULTS = JSON.parse(JSON.stringify(prefs));
function applyPrefs() {
  const root = document.documentElement;
  root.style?.setProperty("--msgfs", prefs.msgSize + "px");
  root.toggleAttribute?.("data-compact", !!prefs.compact);
  root.toggleAttribute?.("data-reduce", !!prefs.reduceMotion);
  root.toggleAttribute?.("data-blurprev", !!prefs.blurPreviews);
}
function setPref(k, v) {
  prefs[k] = v;
  applyPrefs();
  try { localStorage.setItem("wachat-prefs", JSON.stringify(prefs)); } catch (_) { /* not persisted */ }
  if (k === "closeHides") window.__TAURI__.core.invoke("set_close_hides", { hide: v }).catch(() => {});
  $("tb-me")?.classList.toggle("dnd", !!prefs.dnd);
  paintFreak();
}
function paintFreak() {
  const on = !!(current && prefs.freakChats[current.jid] && !$("main").classList.contains("nochat"));
  const main = $("main");
  main.toggleAttribute?.("data-freak", on);
  if (on && !$("roses")) {
    // a handful of roses drifting up behind the chat (transform/opacity only, so it stays cheap on the GPU)
    const box = h("div", { id: "roses", "aria-hidden": "true" });
    const FLOATERS = ["\uD83C\uDF39", "\uD83C\uDF39", "\uD83C\uDF39", "\uD83D\uDC8B", "\u2764\uFE0F\u200D\uD83D\uDD25", "\uD83D\uDC98", "\uD83D\uDD25"];
    for (let k = 0; k < 16; k++) {
      const r = h("span", {}, FLOATERS[k % FLOATERS.length]);
      r.style.cssText = `left:${Math.round(3 + (k * 92) / 16 + Math.random() * 5)}%;font-size:${18 + Math.round(Math.random() * 18)}px;animation-duration:${9 + Math.round(Math.random() * 8)}s;animation-delay:-${Math.round(Math.random() * 16)}s;--sway:${Math.round(14 + Math.random() * 26)}px`;
      box.append(r);
    }
    main.prepend(box);
  }
  const i = $("input");
  if (i) i.placeholder = current && prefs.freakChats[current.jid] ? "Message \uD83D\uDE0F" : "Message";
}

// ---- freak mode: outgoing text gets a flirty, teasing makeover (suggestive, never explicit) ----
const FREAK_WORDS = [
  [/^(hi|hey|hello|yo|sup)$/i, "heyyy you"], [/^(yes|yeah|yep|yup|ok|okay)$/i, "mmm yesss, baby"], [/^(no|nope|nah)$/i, "mmm nooo, not yet~"],
  [/^(please|pls|plz)$/i, "pleeease, I\u2019m begging"], [/^(love)$/i, "crave"], [/^(like)$/i, "can\u2019t stop thinking about"], [/^(cute|pretty)$/i, "irresistible"],
  [/^(hot)$/i, "scorching"], [/^(nice)$/i, "deliciously nice"], [/^(miss)$/i, "ache for"],
  [/^(later)$/i, "later, when I get my hands on you"], [/^(tonight)$/i, "tonight, all night"], [/^(bed)$/i, "bed, with you in it"],
  [/^(kiss)$/i, "kiss you slowly"], [/^(night)$/i, "night, trouble"], [/^(morning)$/i, "morning, gorgeous"], [/^(tired)$/i, "worn out, you wicked thing"],
  [/^(lol|haha|hahaha|lmao)$/i, "hehe, you\u2019re bad"], [/^(thanks|thank|ty)$/i, "mmm you\u2019re too good to me"], [/^(sorry)$/i, "sorry, punish me later"],
];
const FREAK_OPEN = ["mmm\u2026 ", "oh, ", "mmm, ", "ooh, ", "ohhh ", "mmm, you know what? ", "god, ", "babe, ", "honestly? ", "okay, don\u2019t laugh\u2026 ", "mmm, I\u2019ve been thinking\u2026 ", "listen, trouble: ", "", ""];
const FREAK_END = [
  " \uD83D\uDE0F", " \uD83D\uDD25", " \uD83D\uDE08", " \uD83E\uDD75", " \uD83D\uDC8B", " mmm~", " \uD83D\uDE0F\uD83D\uDD25", " \uD83D\uDE08\uD83D\uDC8B", "~ \uD83D\uDC8B",
  ", you\u2019re trouble \uD83D\uDE08", ", and you know it \uD83D\uDE0F", ", don\u2019t tempt me \uD83D\uDD25", " \u2014 you\u2019re driving me crazy \uD83E\uDD75",
  ", come say that to my face \uD83D\uDE0F", " \u2014 I dare you \uD83D\uDE08", ", behave\u2026 or don\u2019t \uD83D\uDE08\uD83D\uDD25", " \u2014 now I can\u2019t focus \uD83E\uDD75\uD83D\uDC8B",
  " \u2014 say it again, slower \uD83D\uDE0F", ", you absolute menace \uD83D\uDD25", " \u2014 my heart is doing things \uD83E\uDD75", ", and I\u2019m not even sorry \uD83D\uDE08",
  " \u2014 keep talking like that and see what happens \uD83D\uDD25", ", you\u2019re dangerous, you know that? \uD83D\uDC8B", " \u2014 you\u2019re making me blush and I hate it \uD83E\uDD75",
];const pick = (xs) => xs[Math.floor(Math.random() * xs.length)];
function freakify(text) {
  return text.split(/(\n+)/).map((line) => {
    if (!line.trim() || /^\n+$/.test(line)) return line;
    // leave links, @mentions and bare numbers alone
    const words = line.split(/(\s+)/).map((w) => {
      if (!w.trim() || /^@|:\/\/|^\d+$/.test(w)) return w;
      const m = w.match(/^([^A-Za-z]*)([A-Za-z]+)([^A-Za-z]*)$/);
      if (!m) return w;
      for (const [re, rep] of FREAK_WORDS) if (re.test(m[2])) return m[1] + rep + m[3];
      return w;
    });
    let s = words.join("").trim();
    if (/:\/\/\S+$/.test(s) || /^@\S+$/.test(s)) return s;     // a line ending in a link, or a bare mention: untouched
    if (!/[\uD83D\uD83E]/.test(s)) s = pick(FREAK_OPEN) + s;    // (already emoji-heavy lines keep their own mood)
    s = s.replace(/[.!?,]+$/, "");
    return s + pick(FREAK_END);
  }).join("");
}
window.__TAURI__.core.invoke("set_close_hides", { hide: prefs.closeHides }).catch(() => {});
applyPrefs();

// ---- sound effects: tiny synthesised blips, so there are no audio files to ship ----
const Sfx = (() => {
  let ctx = null;
  const ac = () => {
    if (ctx) return ctx;
    const C = window.AudioContext || window.webkitAudioContext;
    if (!C) return null;
    try { ctx = new C(); } catch (_) { return null; }
    return ctx;
  };
  const tone = (a, t, f0, f1, dur, vol, type = "sine") => {
    const o = a.createOscillator(), g = a.createGain();
    o.type = type;
    o.frequency.setValueAtTime(f0, t);
    if (f1 !== f0) o.frequency.exponentialRampToValueAtTime(f1, t + dur);
    g.gain.setValueAtTime(0.0001, t);
    g.gain.exponentialRampToValueAtTime(Math.max(0.0002, vol), t + 0.012);
    g.gain.exponentialRampToValueAtTime(0.0001, t + dur);
    o.connect(g); g.connect(a.destination);
    o.start(t); o.stop(t + dur + 0.03);
  };
  const STYLES = {
    pop:   { name: "Pop",     send: (a, t, v) => { tone(a, t, 420, 880, 0.11, v); tone(a, t + 0.02, 840, 1320, 0.08, v * 0.3, "triangle"); },
                              recv: (a, t, v) => { tone(a, t, 880, 880, 0.16, v * 0.9); tone(a, t + 0.11, 1175, 1175, 0.24, v * 0.8); } },
    chime: { name: "Chime",   send: (a, t, v) => { tone(a, t, 988, 988, 0.2, v * 0.7, "triangle"); tone(a, t + 0.07, 1480, 1480, 0.18, v * 0.4, "triangle"); },
                              recv: (a, t, v) => { [784, 988, 1319].forEach((f, i) => tone(a, t + i * 0.09, f, f, 0.3, v * 0.7, "triangle")); } },
    drop:  { name: "Droplet", send: (a, t, v) => tone(a, t, 760, 260, 0.16, v),
                              recv: (a, t, v) => { tone(a, t, 500, 980, 0.12, v); tone(a, t + 0.13, 620, 1040, 0.16, v * 0.7); } },
  };
  return {
    STYLES,
    state: () => (ctx ? ctx.state : "none"),
    warm() { const a = ac(); a?.resume?.(); }, // call from a user gesture so the engine allows sound later
    // A phone-style double ring for an incoming call.
    ring(vol) {
      try {
        const a = ac();
        if (!a || !a.createOscillator) return;
        a.resume?.();
        const t = a.currentTime + 0.01, v = Math.max(0, Math.min(1, vol)) * 0.3;
        for (const o of [0, 0.42]) { tone(a, t + o, 880, 880, 0.3, v, "triangle"); tone(a, t + o, 1320, 1320, 0.3, v * 0.35, "sine"); }
      } catch (e) { console.error("sound failed", e); }
    },
    // The nuke: a bomb whistling down for `fall` seconds, then a deep boom, a crackling blast and a long rumble.
    nuke(vol, fall) {
      try {
        const a = ac();
        if (!a || !a.createOscillator || !a.createBuffer) return;
        a.resume?.();
        const v = Math.max(0, Math.min(1, vol)), t0 = a.currentTime + 0.02, hit = t0 + Math.max(0.1, fall);
        const out = a.createDynamicsCompressor(); // keeps the blast loud without clipping
        const master = a.createGain(); master.gain.value = 0.9 * v;
        out.connect(master); master.connect(a.destination);
        const noise = (secs, brown) => {
          const buf = a.createBuffer(1, Math.ceil(a.sampleRate * secs), a.sampleRate), d = buf.getChannelData(0);
          let last = 0;
          for (let i = 0; i < d.length; i++) { const w = Math.random() * 2 - 1; last = brown ? (last + 0.02 * w) / 1.02 : w; d[i] = brown ? last * 3.5 : w; }
          const s = a.createBufferSource(); s.buffer = buf; return s;
        };
        // falling whistle
        const wo = a.createOscillator(), wg = a.createGain(), wf = a.createBiquadFilter();
        wo.type = "sawtooth"; wo.frequency.setValueAtTime(1700, t0); wo.frequency.exponentialRampToValueAtTime(240, hit);
        wf.type = "bandpass"; wf.Q.value = 4; wf.frequency.setValueAtTime(1700, t0); wf.frequency.exponentialRampToValueAtTime(240, hit);
        wg.gain.setValueAtTime(0.0001, t0); wg.gain.exponentialRampToValueAtTime(0.5, hit - 0.05); wg.gain.linearRampToValueAtTime(0.0001, hit + 0.04);
        wo.connect(wf); wf.connect(wg); wg.connect(out); wo.start(t0); wo.stop(hit + 0.06);
        // blast: noise that closes from bright to dull
        const bl = noise(2.6, false), bf = a.createBiquadFilter(), bg = a.createGain();
        bf.type = "lowpass"; bf.frequency.setValueAtTime(5200, hit); bf.frequency.exponentialRampToValueAtTime(110, hit + 2.2);
        bg.gain.setValueAtTime(0.0001, hit); bg.gain.exponentialRampToValueAtTime(1, hit + 0.012); bg.gain.exponentialRampToValueAtTime(0.0001, hit + 2.5);
        bl.connect(bf); bf.connect(bg); bg.connect(out); bl.start(hit); bl.stop(hit + 2.6);
        // thump: a sine falling through the floor
        const th = a.createOscillator(), tg = a.createGain();
        th.type = "sine"; th.frequency.setValueAtTime(120, hit); th.frequency.exponentialRampToValueAtTime(26, hit + 1);
        tg.gain.setValueAtTime(0.0001, hit); tg.gain.exponentialRampToValueAtTime(1.2, hit + 0.015); tg.gain.exponentialRampToValueAtTime(0.0001, hit + 1.3);
        th.connect(tg); tg.connect(out); th.start(hit); th.stop(hit + 1.4);
        // rumble: slow brown noise
        const ru = noise(3.6, true), rf = a.createBiquadFilter(), rg = a.createGain();
        rf.type = "lowpass"; rf.frequency.value = 180;
        rg.gain.setValueAtTime(0.0001, hit); rg.gain.exponentialRampToValueAtTime(0.9, hit + 0.12); rg.gain.exponentialRampToValueAtTime(0.0001, hit + 3.4);
        ru.connect(rf); rf.connect(rg); rg.connect(out); ru.start(hit); ru.stop(hit + 3.6);
      } catch (e) { console.error("sound failed", e); }
    },
    play(kind, style, vol) {
      try { // a sound problem must never get in the way of sending or receiving
        const a = ac();
        if (!a || !a.createOscillator) return;
        a.resume?.();
        const s = STYLES[style] || STYLES.pop;
        s[kind](a, a.currentTime + 0.01, Math.max(0, Math.min(1, vol)) * 0.32);
      } catch (e) { console.error("sound failed", e); }
    },
  };
})();
// Browsers keep audio locked until the page has been clicked or typed in. Unlock it on the first gesture,
// so a message that arrives later (no gesture involved) can still make its sound.
for (const ev of ["pointerdown", "keydown"]) document.addEventListener(ev, () => Sfx.warm(), { once: true, capture: true });
function playSfx(kind) {
  if (!prefs.sfx || (kind === "send" ? !prefs.sfxSend : !prefs.sfxRecv)) return;
  Sfx.play(kind, prefs.sfxStyle, prefs.sfxVol);
}

async function loadChats() {
  const r = await call({ cmd: "chats" });
  for (const x of r.chats || []) Object.assign(chatFor(x.jid), x);
  renderChats();
}

let gotReady = false;
const listener = (e) => {
  const m = JSON.parse(e.payload);
  switch (m.type) {
    case "reply": { const f = pending.get(m.id); if (f) { pending.delete(m.id); f(m); } break; }
    case "ready":
      if (gotReady) break; // the startup message and the reply to our own "hello" can both arrive
      gotReady = true;
      setSelfName(m.name);
      (m.self || []).forEach((u) => selfUsers.add(u));
      if (m.paired) { show(true); loadChats(); loadChannels(); loadSettings(); refreshHomeStats(); loadStories(); loadScheduled(); } // render from cache before the network is up
      else $("status").textContent = "Waiting for QR…";
      break;
    case "qr": show(false); $("qr").src = m.png; $("status").textContent = "Scan with your phone"; break;
    case "qr_status": $("status").textContent = m.event; break;
    case "paired": setSelfName(m.name); (m.self || []).forEach((u) => selfUsers.add(u)); show(true); loadChats(); loadSettings(); break;
    case "chat_name": {
      const c = chatFor(m.jid); c.name = m.name;
      if (c === current) $("title").textContent = display(c);
      renderChats();
      break;
    }
    case "logged_out": show(false); $("qr").removeAttribute("src"); $("status").textContent = "Logged out — restart to re-link"; break;
    case "disconnected": online = false; renderHome(); break;
    case "connected":
      online = true;
      setSelfName(m.name);
      for (const [jid, st] of avatarState) if (typeof st === "number") avatarState.delete(jid); // retry what failed while offline
      sendPresence();
      markCurrentRead(); // retry receipts that could not be sent while offline
      loadCommunities();
      if (current && isChannel(current.jid)) openChannel(current);
      renderChats();
      break;
    case "channels_changed": loadChats(); loadChannels(); break;
    case "channel_stats": onChannelStats(m); break;
    case "avatar_changed": {
      avatarURL.delete(m.jid); avatarState.delete(m.jid);
      requestAvatar(chats.get(m.jid) || { jid: m.jid, name: "" });
      if (m.jid === meJid) { meJid = ""; paintMe(); }
      break;
    }
    case "message": onMessage(m); break;
    case "history": onHistory(m); break;
    case "upload": uploadProgress(m.id, m.sent, m.total); break;
    case "story": loadStories(); break;
    case "chat_flags": // muted, pinned or archived, here or on the phone
      Object.assign(chatFor(m.jid), { archived: m.archived, pinned: m.pinned, muted: m.muted, marked: m.marked });
      renderChats();
      break;
    case "chat_read": chatFor(m.chat).unread = m.unread; renderChats(); break; // read on the phone
    case "sync_failed": toast(`Done here, but ${display(chatFor(m.jid))} did not change on your phone: ${m.error}`); break;
    case "chats_merged":
      for (const [from, to] of Object.entries(m.moved || {})) { moveDraft(from, to); moveInLists(from, to); }
      for (const j of m.gone || []) chats.delete(j);
      if (current && (m.gone || []).includes(current.jid)) goHome();
      loadChats();
      break;
    case "deleted": if (m.chat === "status@broadcast") loadStories(); else { removeMessage(m.chat, m.id); loadChats(); } break;
    case "typing": onTyping(m); break;
    case "edited": onEdited(m); break;
    case "reaction": onReaction(m); break;
    case "motion": onMotion(m); break;
    case "starred": onStarred(m); break;
    case "pins": if (current?.jid === m.chat) loadPins(current); break;
    case "scheduled": loadScheduled(); break;
    case "poll_votes": onPollVotes(m); break;
    case "call": onCall(m); break;
    case "receipt":
      if (current && m.chat === current.jid) {
        for (const u of m.updates) {
          const x = curMsgs.find((y) => y.id === u.id);
          if (x) { x.dlv = u.dlv; x.rd = u.rd; refreshTick(x); if (x === curMsgs[curMsgs.length - 1]) stickBottom(); }
        }
      }
      break;
    case "error": console.error(m.error); break;
    case "core_exited": $("status").textContent = "Core stopped"; break;
  }
};

// The core announces itself ("ready") the instant it starts, which can be before this page is listening.
// Ask for that state explicitly once the listener exists, and keep asking until it answers.
async function handshake() {
  for (let i = 0; i < 20 && !gotReady; i++) {
    const r = await Promise.race([call({ cmd: "hello" }), new Promise((res) => setTimeout(() => res(null), 1500))]);
    if (gotReady) return;
    if (r && r.ok) {
      listener({ payload: JSON.stringify({ type: "ready", paired: r.paired, self: r.self, name: r.name }) });
      return;
    }
  }
}
// ---- sending --------------------------------------------------------------

// Panels that animate out: setting .hidden = true first plays the "leaving" animation, then really hides.
function animateHidden(el, ms = 190) {
  if (!el || !el.classList || !el.hasAttribute) return; // (test doubles)
  let t = 0;
  Object.defineProperty(el, "hidden", {
    configurable: true,
    get() { return el.hasAttribute("hidden") || el.classList.contains("leaving"); },
    set(v) {
      if (v && (el.hasAttribute("hidden") || el.classList.contains("leaving"))) return; // (a second call must not stop the first from finishing)
      clearTimeout(t);
      if (v) {
        el.classList.add("leaving");
        t = setTimeout(() => { el.classList.remove("leaving"); el.setAttribute("hidden", ""); }, ms);
      } else { el.classList.remove("leaving"); el.removeAttribute("hidden"); }
    },
  });
}
["stickers", "fxpop", "recbar", "typingbar"].forEach((id) => animateHidden($(id)));

// Our messages are timed by the WhatsApp servers, so a computer clock that is a few seconds off would make them
// sort wrongly next to the other person's. Learn the difference from every send and use it for the next one,
// and put the message where the server's time says it belongs.
function syncClock(m, serverTs) {
  const d = serverTs - Date.now() / 1000;
  clockSkew = Math.abs(d) < 3 ? 0 : Math.max(-900, Math.min(900, Math.round(d)));
  if (m.ts === serverTs) return;
  m.ts = serverTs;
  const i = curMsgs.indexOf(m);
  if (i < 0) return;
  const rest = curMsgs.filter((y) => y !== m); // where it belongs once it is taken out of the list
  let k = rest.length;
  while (k > 0 && rest[k - 1].ts > m.ts) k--;
  if (k === i) return;
  const box = $("msgs"), el = msgEls[i];
  curMsgs = rest; curMsgs.splice(k, 0, m);
  if (el) { el.remove(); box.insertBefore(el, msgEls[k] || null); }
  fixRuns(Math.min(i, k) - 1, Math.max(i, k) + 1);
  updateTicks();
}

// A little flourish on the Send button when a message goes out.
function heartBurst(from) {
  const r = from.getBoundingClientRect();
  for (let k = 0; k < 9; k++) {
    const s = h("span", { class: "hburst" }, ["\uD83D\uDC8B", "\u2764\uFE0F", "\uD83D\uDD25", "\uD83C\uDF39", "\uD83D\uDE08"][k % 5]);
    s.style.cssText = `left:${r.left + r.width / 2}px;top:${r.top + r.height / 2}px;--dx:${Math.round((Math.random() - 0.5) * 220)}px;--dy:-${Math.round(90 + Math.random() * 150)}px;--rot:${Math.round((Math.random() - 0.5) * 70)}deg;animation-delay:${k * 25}ms`;
    document.body.appendChild(s);
    setTimeout(() => s.remove(), 1300);
  }
}
function flySendButton() {
  const b = $("composer").querySelector?.("button:not(.icon)");
  if (!b) return;
  if ($("main").hasAttribute?.("data-freak")) heartBurst(b);
  b.classList.remove("fly"); void b.offsetWidth; b.classList.add("fly");
}

// ---- drafts: what you typed but did not send stays with its chat, also after a restart ----
const DRAFT_KEY = "wachat-drafts";
const drafts = new Map(); // jid -> { text, picks }: picks are the people tagged in it
try { for (const [jid, d] of Object.entries(JSON.parse(localStorage.getItem(DRAFT_KEY) || "{}"))) if (d?.text) drafts.set(jid, d); } catch (_) { /* none */ }
let draftTimer = 0;
function storeDrafts() {
  clearTimeout(draftTimer); draftTimer = 0;
  try { localStorage.setItem(DRAFT_KEY, JSON.stringify(Object.fromEntries(drafts))); } catch (_) { /* not persisted */ }
}
// The text in the box belongs to the open chat.
function saveDraft() {
  if (!current || editing) return;
  const text = $("input").value;
  if (text.trim()) drafts.set(current.jid, { text, picks: mentionPicks });
  else if (!drafts.delete(current.jid)) return;
  draftTimer ||= setTimeout(storeDrafts, 500);
}
function loadDraft(c) {
  const d = c && drafts.get(c.jid);
  $("input").value = d?.text || "";
  mentionPicks = d?.picks || [];
  closeSuggest();
  autosize();
}
function moveDraft(from, to) {
  const d = drafts.get(from);
  if (d && !drafts.has(to)) drafts.set(to, d);
  if (drafts.delete(from)) storeDrafts();
}
function clearBox() { $("input").value = ""; mentionPicks = []; autosize(); closeMentions(); saveDraft(); noteLink(); }
window.addEventListener("pagehide", () => { if (draftTimer) storeDrafts(); });

// The composer shows "@Name"; WhatsApp wants "@<number>" in the text plus the tagged JIDs alongside.
function resolveMentions(text, c) {
  const mentions = [], names = {};
  if (c.jid.endsWith("@g.us")) {
    const esc = (x) => x.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
    for (const p of [...mentionPicks].sort((a, b) => b.name.length - a.name.length)) { // longest first: "@Sam" must not eat "@Samantha"
      const before = text;
      text = text.replace(new RegExp("@" + esc(p.name) + "(?=\\s|$|[.,!?;:])", "g"), "@" + p.user);
      if (text !== before && !mentions.includes(p.jid)) { mentions.push(p.jid); names[p.user] = p.name; }
    }
  }
  return { text: text.trim(), mentions, names };
}

$("composer").onsubmit = (ev) => {
  ev.preventDefault();
  if (!current) return;
  if (rec) return finishRecording(true); // Enter while recording sends the voice message
  if (review) return sendReview();
  stopTyping();
  if (pasted) { // a pasted image is waiting: the text box is its caption
    const caption = $("input").value.trim();
    clearBox();
    sendPasted(caption);
    return;
  }
  const isGroup = current.jid.endsWith("@g.us");
  let { text, mentions, names } = resolveMentions($("input").value, current);
  if (!text) return;
  if (editing) { // the box holds an edit, not a new message
    const target = editing;
    closeMentions(); clearReply();
    if (text === target.text) return; // nothing changed
    if (!canEdit(target)) return toast("It is too late to edit that message");
    call({ cmd: "edit_msg", chat: target.chat, msg_id: target.id, text }).then((r) => { if (!r.ok) toast("Could not edit: " + r.error); });
    return;
  }
  if (prefs.freakChats[current.jid]) text = freakify(text);

  const c = current;
  const m = { chat: c.jid, from_me: true, is_group: isGroup, text, kind: "text", ts: nowTs(), sender: "" };
  const msg = { cmd: "send_text", to: c.jid, text };
  const lp = takeLink(text);
  if (lp) { msg.url = lp.url; m.media = { preview: lp.preview }; m.thumb = lp.thumb; }
  if (mentions.length) { m.mentions = mentions; m.mention_names = names; msg.mentions = mentions; }
  if (replyTo) {
    const q = replyTo;
    msg.reply_id = q.id;
    m.reply = { id: q.id, sender: q.from_me ? [...selfUsers][0] || "" : q.sender, kind: q.kind, text: q.text };
    clearReply();
  }
  clearBox();
  flySendButton();
  playSfx("send");
  onMessage(m);
  call(msg).then((r) => {
    if (!r.ok) return toast("Send failed: " + r.error);
    // Give the optimistic copy its real id so it can be replied to and quoted right away.
    quietScroll(); // the sent tick and the message buttons are about to change the height
    m.id = r.msg_id;
    if (r.ts) syncClock(m, r.ts);
    const i = curMsgs.indexOf(m), el = msgEls[i];
    if (el) { el.dataset.id = m.id; addReplyBtn(el, m); refreshTick(m); stickBottom(); }
  });
};
async function sendFiles(paths) {
  if (!current || !paths?.length) return;
  if (isChannel(current.jid)) return toast("Files cannot be posted to a channel from here");
  const to = current.jid;
  let reply_id = takeReply().reply_id; // only the first file carries the quote
  for (const path of paths) {
    const name = path.split(/[\\/]/).pop();
    const id = nextId; // the id call() is about to use: the core tags its progress events with it
    uploadProgress(id, 0, 0, name);
    const r = await call({ cmd: "send_file", to, path, reply_id }); reply_id = undefined;
    if (!r.ok) { uploadDone(id, false); toast("Send failed: " + r.error); return; }
    uploadDone(id, true);
    playSfx("send");
    onMessage(r.message);
  }
}

// ---- upload progress tray ----
const uploads = new Map(); // request id -> { row, bar, txt }
function uploadProgress(id, sent, total, name) {
  let u = uploads.get(id);
  if (!u) {
    if (!name) return; // a late event for something already finished
    let tray = document.getElementById("uptray");
    if (!tray) { tray = h("div", { id: "uptray", class: "uptray" }); document.body.appendChild(tray); }
    const bar = h("i"), txt = h("small", {}, "Preparing\u2026");
    const row = h("div", { class: "uprow" }, h("div", { class: "upn" }, h("b", {}, name), txt), h("div", { class: "upbar" }, bar));
    tray.appendChild(row);
    u = { row, bar, txt };
    uploads.set(id, u);
  }
  if (total > 0) {
    const pct = Math.min(100, Math.round((sent / total) * 100));
    u.bar.style.width = pct + "%";
    u.txt.textContent = sent >= total ? "Finishing\u2026" : `${pct}% \u00B7 ${fmtSize(sent)} of ${fmtSize(total)}`;
  }
}
function uploadDone(id, ok) {
  const u = uploads.get(id);
  if (!u) return;
  uploads.delete(id);
  u.bar.style.width = "100%";
  u.row.classList.add(ok ? "ok" : "bad");
  u.txt.textContent = ok ? "Sent" : "Failed";
  setTimeout(() => u.row.classList.add("out"), ok ? 700 : 2500);
  setTimeout(() => u.row.remove(), ok ? 1000 : 2800);
}

async function pickFiles(opts) {
  const sel = await window.__TAURI__.dialog.open({ multiple: true, ...opts });
  return sel ? [].concat(sel) : [];
}

$("attach").onclick = () => toggleAttachMenu();

// Drag & drop gives real file paths, so nothing is read into the webview.
window.__TAURI__.webview.getCurrentWebview().onDragDropEvent((e) => {
  const t = e.payload.type;
  if (t === "enter" || t === "over") $("drop").hidden = !current || AppLock.locked;
  else if (t === "leave") $("drop").hidden = true;
  else if (t === "drop") { $("drop").hidden = true; attachFiles(e.payload.paths); }
});

// ---- sticker panel --------------------------------------------------------

async function sendStickerFile(p, optimistic) {
  if (!current) return;
  playSfx("send");
  const chat = current.jid;
  const { reply_id, reply } = takeReply();
  let tmp = null;
  if (optimistic) { // show it right away (dimmed) and swap in the real message once the server accepts it
    tmp = { id: "tmp-" + nextId, chat, from_me: true, is_group: false, kind: "sticker", text: "", sender: "",
      ts: nowTs(), media: { w: 512, h: 512 }, localSrc: convertFileSrc(p), pending: true, reply };
    onMessage(tmp);
  }
  const r = await call({ cmd: "send_sticker", to: chat, path: p, reply_id });
  if (tmp) {
    const i = curMsgs.indexOf(tmp);
    if (i >= 0) { curMsgs.splice(i, 1); msgEls[i]?.remove(); }
  }
  if (r.ok) { if (r.message) onMessage(tmp ? { ...r.message, noFx: true } : r.message); } // (the dimmed copy already did the entrance)
  else toast("Send failed: " + r.error);
}

// ---- nuke: a bomb drops across the window, then a sticker lands in the chat ----
const NUKE_STICKER = "builtin:nuke"; // the sticker is built into the program, so it exists on every computer
const BOMB_SVG = `<svg viewBox="0 0 60 140" width="64" height="150" aria-hidden="true"><defs><linearGradient id="nkg" x1="0" x2="1"><stop offset="0" stop-color="#2b3340"/><stop offset=".45" stop-color="#6b7686"/><stop offset="1" stop-color="#262d38"/></linearGradient></defs>
<path d="M14 96 L1 126 L17 113Z M46 96 L59 126 L43 113Z M25 108h10v26H25z" fill="#2f3743" stroke="#11151b"/>
<path d="M30 4C45 24 47 44 47 70c0 26-4 36-17 42C17 106 13 96 13 70 13 44 15 24 30 4Z" fill="url(#nkg)" stroke="#11151b" stroke-width="1.5"/>
<rect x="13" y="50" width="34" height="9" fill="#ffd43b"/><rect x="13" y="64" width="34" height="5" fill="#ffd43b"/><path d="M30 38l4 7h-8z" fill="#e03131"/></svg>`;
let nuking = false;
function nukeFx() {
  const o = h("div", { id: "nuke" });
  o.innerHTML = `<div class="nk-bomb">${BOMB_SVG}</div><div class="nk-flash"></div><div class="nk-ring"></div><div class="nk-ring r2"></div><div class="nk-cloud"><i class="stem"></i><i class="c2"></i><i class="c3"></i><i class="c1"></i></div>`;
  document.body.appendChild(o);
  const calm = window.matchMedia?.("(prefers-reduced-motion: reduce)").matches;
  const hit = calm ? 150 : 1150;
  if (prefs.sfx) Sfx.nuke(prefs.sfxVol, hit / 1000);
  setTimeout(() => { o.classList.add("boom"); document.body.classList.add("nk-shake"); }, hit);
  setTimeout(() => document.body.classList.remove("nk-shake"), hit + 700);
  setTimeout(() => o.remove(), hit + 2600);
  return new Promise((res) => setTimeout(res, hit));
}
$("nukebtn").onclick = async () => {
  if (nuking || !current) return;
  nuking = true;
  try {
    await nukeFx();
    await sendStickerFile(localStorage.getItem("wachat-nuke-sticker") || NUKE_STICKER, false);
  } finally { setTimeout(() => { nuking = false; }, 2800); }
};

function renderStickerGrid(list) {
  const g = $("sgrid");
  if (!list.length) {
    g.replaceChildren(h("div", { class: "empty" }, "No stickers yet. Hover a sticker you received and click the star, or add WebP files below."));
    return;
  }
  g.replaceChildren(...list.map((p) => {
    const i = document.createElement("img");
    i.loading = "lazy"; i.src = convertFileSrc(p);
    i.onclick = () => { $("stickers").hidden = true; sendStickerFile(p, true); };
    const w = document.createElement("div");
    w.className = "sitem";
    const x = document.createElement("button");
    x.type = "button"; x.className = "srm"; x.title = "Remove from favourites"; x.append(ico("close", 13));
    x.onclick = async (e) => {
      e.stopPropagation();
      const r = await call({ cmd: "remove_sticker", path: p });
      if (r.ok) { renderStickerGrid(r.stickers || []); toast("Sticker removed"); } else toast("Couldn't remove: " + r.error);
    };
    w.append(i, x);
    return w;
  }));
}

$("sbtn").onclick = async () => {
  const p = $("stickers");
  p.hidden = !p.hidden;
  if (p.hidden) return;
  $("fxpop").hidden = true; // only one of the two pop-ups at a time
  if (panelTab === "emoji") return openEmojiTab();
  if (panelTab === "gif") return openGifTab();
  if (panelTab === "music") return openMusicTab();
  renderStickerGrid((await call({ cmd: "stickers" })).stickers || []);
};

// Clicking anywhere outside the sticker panel closes it (the sticker button itself toggles it).
document.addEventListener("pointerdown", (e) => {
  const p = $("stickers"), t = e.target;
  if (p.hidden || !t || !t.closest) return;
  if (t.closest("#stickers") || t.closest("#sbtn")) return;
  p.hidden = true;
}, true);
document.addEventListener("keydown", (e) => { if (e.key === "Escape" && !$("stickers").hidden) $("stickers").hidden = true; });

// ---- GIF browser (GIPHY). Needs a free API key from developers.giphy.com, kept only on this computer. ----
let panelTab = "emoji";
const gif = { q: "", offset: 0, busy: false, done: false, seq: 0, hs: [0, 0] };
function setPanelTab(t) {
  panelTab = t;
  $("tabstk").classList.toggle("on", t === "stk");
  $("tabgif").classList.toggle("on", t === "gif");
  $("tabmusic").classList.toggle("on", t === "music");
  $("tabemoji").classList.toggle("on", t === "emoji");
  $("emojipane").hidden = t !== "emoji";
  $("stkpane").hidden = t !== "stk";
  $("gifpane").hidden = t !== "gif";
  $("musicpane").hidden = t !== "music";
  stopSong();
}
$("tabstk").onclick = async () => { setPanelTab("stk"); renderStickerGrid((await call({ cmd: "stickers" })).stickers || []); };
$("tabgif").onclick = () => openGifTab();

function openGifTab() {
  setPanelTab("gif");
  if (!prefs.giphyKey) return gifKeyForm();
  if (!$("gifgrid").querySelector("img")) gifSearch($("gifq").value);
  $("gifq").focus();
}
function gifKeyForm() {
  const input = h("input", { type: "text", placeholder: "Paste your GIPHY API key", spellcheck: "false", autocomplete: "off" });
  const save = () => { const k = input.value.trim(); if (!k) return; setPref("giphyKey", k); $("gifgrid").replaceChildren(); gifSearch(""); };
  input.onkeydown = (e) => { if (e.key === "Enter") save(); };
  $("gifgrid").replaceChildren(h("div", { class: "gifkey" },
    h("b", {}, "Connect GIPHY"),
    h("p", {}, "GIF search needs a free API key. Create one at developers.giphy.com (Create an app, choose API), then paste it here. Searches go to GIPHY; the key stays on this computer."),
    input, h("button", { type: "button", class: "gifsave", onclick: save }, "Save key")));
}
function gifSearch(q) {
  gif.q = q.trim(); gif.offset = 0; gif.done = false; gif.seq++;
  gif.hs = [0, 0];
  $("gifgrid").replaceChildren(h("div", { class: "gcols" }, h("div", { class: "gcol" }), h("div", { class: "gcol" })));
  $("gifgrid").scrollTop = 0;
  gifMore();
}
async function gifMore() {
  if (gif.busy || gif.done || !prefs.giphyKey) return;
  gif.busy = true;
  const seq = gif.seq, grid = $("gifgrid");
  try {
    const url = new URL("https://api.giphy.com/v1/gifs/" + (gif.q ? "search" : "trending"));
    url.searchParams.set("api_key", prefs.giphyKey);
    url.searchParams.set("limit", "24"); url.searchParams.set("offset", String(gif.offset)); url.searchParams.set("rating", "pg-13");
    if (gif.q) url.searchParams.set("q", gif.q);
    const res = await fetch(url);
    if (res.status === 401 || res.status === 403) { setPref("giphyKey", ""); if (seq === gif.seq) gifKeyForm(); toast("GIPHY rejected that key"); return; }
    if (!res.ok) throw new Error("HTTP " + res.status);
    const j = await res.json();
    if (seq !== gif.seq) return; // a newer search replaced this one
    const items = j.data || [];
    gif.offset += items.length;
    if (items.length < 24) gif.done = true;
    if (!items.length && !grid.querySelector("img")) grid.append(h("div", { class: "empty" }, "No GIFs found."));
    for (const g of items) {
      const im = g.images || {};
      const prev = (im.fixed_width || {});
      const clip = (im.original_mp4 || {}).mp4 || (im.fixed_height || {}).mp4;
      if (!clip) continue;
      const img = h("img", { loading: "lazy", alt: g.title || "GIF", src: prev.webp || prev.url, title: g.title || "" });
      img.style.aspectRatio = (prev.width || 200) + " / " + (prev.height || 200);
      img.onclick = () => sendGif(clip);
      // two columns, each GIF goes under the shorter one, so the list only ever grows downward
      const col = gif.hs[0] <= gif.hs[1] ? 0 : 1;
      gif.hs[col] += (+prev.height || 200) / (+prev.width || 200);
      grid.querySelectorAll(".gcol")[col]?.append(img);
    }
  } catch (e) {
    if (seq === gif.seq && !grid.querySelector("img")) grid.append(h("div", { class: "empty" }, "Couldn\u2019t reach GIPHY. Check your connection."));
    console.error("gif search failed", e);
  } finally { gif.busy = false; }
}
let gifTimer = 0;
$("gifq").oninput = () => { clearTimeout(gifTimer); gifTimer = setTimeout(() => prefs.giphyKey && gifSearch($("gifq").value), 350); };
$("gifgrid").onscroll = (e) => { const g = e.target; if (g.scrollTop + g.clientHeight > g.scrollHeight - 300) gifMore(); };
async function sendGif(url) {
  if (!current) return;
  const to = current.jid;
  $("stickers").hidden = true;
  playSfx("send");
  toast("Sending GIF\u2026");
  const r = await call({ cmd: "send_gif", to, url, reply_id: takeReply().reply_id });
  if (r.ok) { if (r.message) onMessage(r.message); } else toast("GIF failed: " + r.error);
}


// ---- music: search a song and send its name ----
// Songs come from the iTunes catalogue (no account or key). Sending posts the title and artist as text, with no link.
$("tabmusic").onclick = () => openMusicTab();
const song = { seq: 0, busy: false };
const bigArt = (u) => String(u || "").replace(/\/\d+x\d+(bb)?(-\d+)?\.(jpg|png)/, "/200x200bb.$3");
const oneOf = (l) => l[Math.floor(Math.random() * l.length)];
const LUCKY_GENRES = ["pop", "rock", "hip-hop", "r-n-b", "dance", "indie", "latin", "k-pop", "soul", "country", "electro", "jazz", "punk", "metal", "reggae", "afrobeat", "blues", "folk"];
const ITUNES_GENRES = [0, 14, 21, 18, 15, 6, 17, 7, 20, 12, 24, 2]; // 0 = all genres
const ITUNES_STORES = ["us", "gb", "in", "au", "ca", "de", "fr", "br", "jp", "mx"];
let songAudio = null, songAudioBtn = null;

function stopSong() {
  if (songAudio) { songAudio.pause(); songAudio = null; }
  if (songAudioBtn) { songAudioBtn.classList.remove("on"); songAudioBtn = null; }
}
function toggleSong(s, btn) {
  if (songAudioBtn === btn) return stopSong();
  stopSong();
  songAudio = new Audio(s.preview); songAudioBtn = btn; btn.classList.add("on");
  songAudio.volume = 0.7;
  songAudio.onended = stopSong;
  songAudio.onerror = () => { stopSong(); toast("No preview available for that one"); };
  songAudio.play().catch(() => stopSong());
}

async function itunesSearch(q) {
  const res = await fetch("https://itunes.apple.com/search?media=music&entity=song&limit=15&term=" + encodeURIComponent(q));
  if (!res.ok) throw new Error("Music search answered " + res.status);
  return ((await res.json()).results || []).filter((x) => x.trackName).map((x) => ({
    id: String(x.trackId), title: x.trackName, artist: x.artistName, art: bigArt(x.artworkUrl100), preview: x.previewUrl || "" }));
}
async function songSearch(q) { return itunesSearch(q); }
async function luckySong() { return luckyItunes(); }
async function luckyItunes() { // a random country\u2019s top songs for a random genre
  const g = oneOf(ITUNES_GENRES), url = `https://itunes.apple.com/${oneOf(ITUNES_STORES)}/rss/topsongs/limit=100${g ? "/genre=" + g : ""}/json`;
  const res = await fetch(url);
  if (!res.ok) throw new Error("Music charts answered " + res.status);
  const list = (await res.json()).feed?.entry || [];
  const e = oneOf([].concat(list));
  if (!e) throw new Error("Nothing came up, try again");
  const title = e["im:name"]?.label || "", artist = e["im:artist"]?.label || "";
  const imgs = e["im:image"] || [], links = [].concat(e.link || []);
  const prev = links.find((l) => l.attributes?.rel === "enclosure")?.attributes?.href || "";
  return { id: e.id?.attributes?.["im:id"] || title, title, artist, art: bigArt(imgs[imgs.length - 1]?.label), preview: prev };
}

async function sendPlainText(text) {
  const c = current;
  if (!c) return false;
  const r = await call({ cmd: "send_text", to: c.jid, text });
  if (!r.ok) { toast("Send failed: " + r.error); return false; }
  playSfx("send");
  onMessage({ id: r.msg_id, chat: c.jid, from_me: true, is_group: c.jid.endsWith("@g.us"), kind: "text", text, sender: "", ts: Math.floor(Date.now() / 1000) });
  return true;
}
// Names only by default; "Search in Spotify" adds a link that opens Spotify\u2019s search for the song.
const spotifySearchLink = (s) => "https://open.spotify.com/search/" + encodeURIComponent(s.title + " " + s.artist);
async function sendSong(s, withSpotify) {
  stopSong();
  $("stickers").hidden = true;
  await sendPlainText(`\u{1F3B5} ${s.title} \u2014 ${s.artist}` + (withSpotify ? "\n" + spotifySearchLink(s) : ""));
}
const SPOTIFY_ICON = '<svg viewBox="0 0 24 24" width="18" height="18" aria-hidden="true"><circle cx="12" cy="12" r="11" fill="#1DB954"/><path d="M6.4 9.1c3.9-1.2 8.3-.9 11.6 1M7.1 12.3c3.2-.9 6.5-.6 9.1 1M7.8 15.3c2.5-.7 4.9-.4 6.8.8" fill="none" stroke="#06140a" stroke-width="1.7" stroke-linecap="round"/></svg>';
function spotifyBtn(s, label) {
  const b = h("button", { type: "button", class: label ? "lkspot" : "sspot", title: "Search in Spotify", "aria-label": "Search in Spotify", onclick: (e) => { e.stopPropagation(); sendSong(s, true); } });
  b.innerHTML = SPOTIFY_ICON + (label ? "<span>Search in Spotify</span>" : "");
  return b;
}

function songArt(s) {
  const a = h("span", { class: "sart" });
  if (s.art) a.append(h("img", { src: s.art, alt: "", loading: "lazy", draggable: "false" }));
  return a;
}
function previewBtn(s) {
  if (!s.preview) return null;
  const b = h("button", { type: "button", class: "sprev", title: "Play a 30 second preview", "aria-label": "Play preview" });
  b.innerHTML = '<svg class="i-play" viewBox="0 0 12 12" width="11" height="11" fill="currentColor" aria-hidden="true"><path d="M3 1.8v8.4a.5.5 0 0 0 .77.42l6.6-4.2a.5.5 0 0 0 0-.84l-6.6-4.2A.5.5 0 0 0 3 1.8Z"/></svg><svg class="i-stop" viewBox="0 0 12 12" width="11" height="11" fill="currentColor" aria-hidden="true"><rect x="2.5" y="2.5" width="7" height="7" rx="1.4"/></svg>';
  b.onclick = (e) => { e.stopPropagation(); toggleSong(s, b); };
  return b;
}
function songRow(s) {
  const send = h("button", { type: "button", class: "ssend ic", title: "Send the song name", "aria-label": "Send", onclick: (e) => { e.stopPropagation(); sendSong(s); } });
  send.append(ico("send", 16));
  const row = h("div", { class: "srowsong", tabindex: "0", role: "button", onclick: () => sendSong(s), onkeydown: (e) => { if (e.key === "Enter") sendSong(s); } },
    songArt(s), h("span", { class: "sinfo" }, h("b", {}, s.title), h("small", {}, s.artist)), spotifyBtn(s), send);
  return row;
}
function renderSongs(list, empty) {
  const box = $("songlist");
  if (!list.length) return box.replaceChildren(h("div", { class: "empty" }, empty || "No songs found."));
  box.replaceChildren(...list.map(songRow));
  box.scrollTop = 0;
}
function showSongError(e) {
  console.error("music failed", e);
  $("songlist").replaceChildren(h("div", { class: "empty" }, "Couldn\u2019t get songs: " + (e.message || e)));
}

let songTimer = 0;
async function runSongSearch() {
  const q = $("songq").value.trim(), seq = ++song.seq;
  if (!q) return songHome();
  $("songlist").replaceChildren(h("div", { class: "empty" }, "Searching\u2026"));
  try { const l = await songSearch(q); if (seq === song.seq) renderSongs(l); } catch (e) { if (seq === song.seq) showSongError(e); }
}
function songHome() {
  song.seq++;
  $("songlist").replaceChildren(h("div", { class: "empty" }, "Type a song or an artist, or try your luck."));
}
$("songq").oninput = () => { clearTimeout(songTimer); songTimer = setTimeout(runSongSearch, 380); };
$("songq").onkeydown = (e) => { if (e.key === "Enter") { clearTimeout(songTimer); runSongSearch(); } };

function luckyCard(s) {
  const again = () => feelLucky();
  return h("div", { class: "luckycard" },
    h("div", { class: "lkart" }, songArt(s)),
    h("div", { class: "lkinfo" }, h("small", {}, "Your random pick"), h("b", {}, s.title), h("span", {}, s.artist)),
    h("div", { class: "lkbtns" }, h("button", { type: "button", class: "ssend big", onclick: () => sendSong(s) }, "Send it"),
      h("button", { type: "button", class: "lkagain", onclick: again }, "Another")),
    spotifyBtn(s, true));
}
async function feelLucky() {
  if (song.busy) return;
  song.busy = true; stopSong();
  const seq = ++song.seq, btn = $("lucky");
  btn.classList.add("spin");
  $("songq").value = "";
  try { const s = await luckySong(); if (seq === song.seq) $("songlist").replaceChildren(luckyCard(s)); }
  catch (e) { if (seq === song.seq) showSongError(e); }
  finally { song.busy = false; btn.classList.remove("spin"); }
}
$("lucky").onclick = feelLucky;

function openMusicTab() {
  setPanelTab("music");
  if (!$("songlist").children.length) songHome();
  $("songq").focus();
}
if (typeof MutationObserver === "function") new MutationObserver(() => { if ($("stickers").hidden) { stopSong(); backToInput(); } }).observe($("stickers"), { attributes: true, attributeFilter: ["hidden"] });
$("sadd").onclick = async () => {
  const paths = await pickFiles({ filters: [{ name: "WebP stickers", extensions: ["webp"] }] });
  let list;
  for (const path of paths) {
    const r = await call({ cmd: "add_sticker", path });
    if (r.ok) list = r.stickers; else toast("Couldn't add: " + r.error);
  }
  if (list) renderStickerGrid(list);
};

$("search").oninput = () => { if (!sideOpen) setSide(true, !smallWindow.matches); searchEverywhere(); renderChats(); };
$("search").onkeydown = (e) => {
  if (e.key === "Enter" && visible[0]) { openChat(visible[0]); clearSearch(); }
  else if (e.key === "Enter" && gsHits[0]) { openHit(gsHits[0], gsQuery); clearSearch(); }
  else if (e.key === "Escape") { clearSearch(); $("input").focus(); }
};

document.addEventListener("keydown", (e) => {
  if (e.key === "Escape") { $("stickers").hidden = true; $("rcpt").hidden = true; clearReply(); clearPaste(); cancelRecording(); closeModal(); }
  else if (e.ctrlKey && e.key.toLowerCase() === "k") { e.preventDefault(); findChats(); }
  else if (e.ctrlKey && e.key === ",") { e.preventDefault(); openSettings(); }
  else if (e.ctrlKey && (e.key === "ArrowDown" || e.key === "ArrowUp") && visible.length) {
    // Ctrl+Up/Down: previous / next chat in the list
    e.preventDefault();
    const i = visible.indexOf(current);
    const n = e.key === "ArrowDown" ? Math.min(visible.length - 1, i + 1) : Math.max(0, i - 1);
    openChat(visible[i < 0 ? 0 : n]);
  }
});

// ---- @mention picker --------------------------------------------------------

const groupMembers = new Map(); // group jid -> [{jid, user, phone, name}]
let mentionPicks = [];          // people inserted into the composer: {name, jid, user}
let mentionList = [], mentionSel = 0, mentionAt = -1;

const memberName = (x) => x.name || pushNames.get(x.user) || x.phone || x.user;

function loadMembers(c) {
  if (!c.jid.endsWith("@g.us") || groupMembers.has(c.jid)) return;
  call({ cmd: "group_members", chat: c.jid }).then((r) => { if (r.ok) groupMembers.set(c.jid, r.members || []); });
}

function closeMentions() { $("mentions").hidden = true; mentionList = []; mentionSel = 0; }

function renderMentions() {
  const box = $("mentions");
  box.replaceChildren(...mentionList.map((x, i) => {
    const row = document.createElement("div");
    row.className = "mi" + (i === mentionSel ? " sel" : "");
    row.innerHTML = "<span></span><span></span>";
    row.firstChild.textContent = memberName(x);
    row.lastChild.textContent = x.phone ? "+" + x.phone : "";
    row.onmousedown = (e) => { e.preventDefault(); pickMention(x); }; // keep focus in the input
    return row;
  }));
  box.hidden = !mentionList.length;
  box.querySelector(".sel")?.scrollIntoView({ block: "nearest" });
}

// Open the picker when the text just before the caret is "@query" at a word start in a group.
function updateMentionPicker() {
  const inp = $("input");
  const members = current && groupMembers.get(current.jid);
  const m = /(^|\s)@([^\s@]*)$/.exec(inp.value.slice(0, inp.selectionStart));
  if (!m || !members) return closeMentions();
  const q = m[2].toLowerCase();
  mentionAt = m.index + m[1].length;
  const starts = (x) => memberName(x).toLowerCase().startsWith(q);
  mentionList = members
    .filter((x) => !q || memberName(x).toLowerCase().includes(q) || (x.phone || x.user).includes(q))
    .sort((a, b) => starts(b) - starts(a))
    .slice(0, 8);
  mentionSel = Math.min(mentionSel, Math.max(0, mentionList.length - 1));
  renderMentions();
}

function pickMention(x) {
  const inp = $("input");
  const name = memberName(x).replace(/\s+/g, " ").trim();
  const caret = inp.selectionStart;
  inp.value = inp.value.slice(0, mentionAt) + "@" + name + " " + inp.value.slice(caret);
  const pos = mentionAt + name.length + 2;
  inp.setSelectionRange(pos, pos);
  if (!mentionPicks.some((p) => p.jid === x.jid && p.name === name)) mentionPicks.push({ name, jid: x.jid, user: x.user });
  saveDraft();
  closeMentions();
  inp.focus();
}

$("input").addEventListener("input", updateMentionPicker);
$("input").addEventListener("input", noteTyping);
$("input").addEventListener("input", autosize);
$("input").addEventListener("input", saveDraft);
// The box grows with its text (up to a limit, then scrolls). Enter sends, Shift+Enter starts a new line.
function autosize() {
  const i = $("input");
  i.style.height = "auto";
  const h = Math.min(i.scrollHeight, 150);
  i.style.height = h + "px";
  i.style.overflowY = i.scrollHeight > 150 ? "auto" : "hidden"; // no scrollbar flash while it resizes
}
$("input").addEventListener("keydown", (e) => {
  if (e.key !== "Enter" || e.shiftKey || e.isComposing || e.defaultPrevented) return;
  if (!prefs.enterSends && !e.ctrlKey) return; // "Ctrl+Enter to send" mode: plain Enter makes a new line
  if (!$("mentions").hidden && mentionList.length) return; // the @mention picker owns Enter while open
  e.preventDefault();
  $("composer").onsubmit({ preventDefault() {} });
});
$("input").addEventListener("click", updateMentionPicker);
$("input").addEventListener("blur", closeMentions);
$("input").addEventListener("keyup", (e) => { if (["ArrowLeft", "ArrowRight", "Home", "End"].includes(e.key)) updateMentionPicker(); });
$("input").addEventListener("keydown", (e) => {
  if ($("mentions").hidden || !mentionList.length) return;
  if (e.key === "ArrowDown" || e.key === "ArrowUp") {
    e.preventDefault();
    mentionSel = (mentionSel + (e.key === "ArrowDown" ? 1 : -1) + mentionList.length) % mentionList.length;
    renderMentions();
  } else if (e.key === "Enter" || e.key === "Tab") {
    e.preventDefault(); // Enter must pick the person, not send the message
    pickMention(mentionList[mentionSel]);
  } else if (e.key === "Escape") {
    e.stopPropagation();
    closeMentions();
  }
});
// ---- typing indicators ------------------------------------------------------

const TYPING_TTL = 8000;  // WhatsApp refreshes "composing" every few seconds; expire if the "paused" is lost
const typing = new Map(); // chat jid -> Map(user jid -> {media, timer})

function typingLabel(c) {
  if (!prefs.showTyping) return "";
  const t = typing.get(c.jid);
  if (!t || !t.size) return "";
  const users = [...t.entries()];
  const verb = (media) => (media === "audio" ? "recording audio\u2026" : "typing\u2026");
  if (!c.jid.endsWith("@g.us")) return verb(users[0][1].media);
  if (users.length === 1) return `${nameOf(users[0][0])} is ${verb(users[0][1].media)}`;
  if (users.length === 2) return `${nameOf(users[0][0])} and ${nameOf(users[1][0])} are typing\u2026`;
  return `${users.length} people are typing\u2026`;
}

// The "typing" chip lives inside the text box, at its right end: the typer's picture plus bouncing dots.
// It floats inside the box, so nothing around it moves and no message is covered.
let typerShown = "";
function updateTypingBar() {
  const bar = $("typingbar");
  const label = current ? typingLabel(current) : "";
  bar.hidden = !label;
  $("ttext").textContent = label.replace(/\u2026$/, "");
  bar.title = label.replace(/\u2026$/, "");
  $("input").parentElement?.classList?.toggle("typing", !!label);
  if (!label) return;
  const first = [...typing.get(current.jid).keys()][0];
  const jid = current.jid.endsWith("@g.us") ? bareJid(first) : current.jid;
  if (jid === typerShown && $("tav").firstChild) return;
  typerShown = jid;
  const el = document.createElement("div");
  el.className = "av tav";
  el._c = { jid, name: nameOf(jid) || chats.get(jid)?.name || "" };
  paintAvatar(el, el._c);
  let set = avatarEls.get(jid);
  if (!set) avatarEls.set(jid, (set = new Set()));
  set.add(el);
  if (!avatarURL.has(jid)) msgLazy.observe(el);
  $("tav").replaceChildren(el);
}
function typingChanged(chat) {
  renderChats();
  if (current && current.jid === chat) updateTypingBar();
}

function clearTyping(chat, user) {
  const t = typing.get(chat), e = t?.get(user);
  if (!e) return;
  clearTimeout(e.timer);
  t.delete(user);
  typingChanged(chat);
}

function onTyping(m) {
  let t = typing.get(m.chat);
  if (!t) typing.set(m.chat, (t = new Map()));
  const old = t.get(m.user);
  if (old) clearTimeout(old.timer);
  if (m.state === "composing") {
    t.set(m.user, { media: m.media || "", timer: setTimeout(() => clearTyping(m.chat, m.user), TYPING_TTL) });
  } else t.delete(m.user);
  typingChanged(m.chat);
}

// Our own typing: "composing" at most every 4 s while the box has text, "paused" after 3 s idle,
// when the box empties, on send, when switching chats, or when the window loses focus.
let typingTo = null, typingSentAt = 0, typingTimer = null;

function stopTyping() {
  clearTimeout(typingTimer);
  if (typingTo) { call({ cmd: "typing", chat: typingTo, state: "paused" }); typingTo = null; }
}

function noteTyping() {
  if (!current || isChannel(current.jid)) return;
  if (!$("input").value.trim()) return stopTyping();
  const now = Date.now();
  if (typingTo !== current.jid) stopTyping();
  if (typingTo !== current.jid || now - typingSentAt > 4000) {
    typingTo = current.jid; typingSentAt = now;
    call({ cmd: "typing", chat: typingTo, state: "composing" });
  }
  clearTimeout(typingTimer);
  typingTimer = setTimeout(stopTyping, 3000);
}

// Appear online only while the window is focused; an always-online companion can stop WhatsApp
// from notifying the phone.
function sendPresence() {
  const on = document.hasFocus() && !document.hidden;
  if (!on) stopTyping();
  call({ cmd: "presence", available: on });
}
window.addEventListener("focus", sendPresence);
window.addEventListener("blur", sendPresence);
document.addEventListener("visibilitychange", sendPresence);
// ---- read receipts ------------------------------------------------------------

// "Viewing" = the window is focused and visible. Only then do messages count as read.
const viewing = () => document.hasFocus() && !document.hidden && !AppLock.locked;

function markCurrentRead() {
  if (!current || !viewing()) return;
  unreadSeen = true;
  if (markChatRead(current)) renderChats(); // the core also retries receipts that failed earlier
}
window.addEventListener("focus", markCurrentRead);
document.addEventListener("visibilitychange", markCurrentRead);

let sendReceipts = true;

async function loadSettings() {
  const r = await call({ cmd: "settings" });
  if (r.ok && r.settings) sendReceipts = !!r.settings.send_receipts;
}

async function setReceipts(next) {
  const r = await call({ cmd: "set_setting", key: "send_receipts", value: next });
  if (!r.ok) { toast("Couldn't change the setting: " + r.error); return false; }
  sendReceipts = next;
  return true;
}
// ---- pasting images -----------------------------------------------------------

const MAX_PASTE = 11 * 1024 * 1024;
let pasted = null; // {blob, url, path}: an image waiting to be sent, with the text box as its caption. path: the untouched file it came from

function clearPaste() {
  if (pasted) URL.revokeObjectURL(pasted.url);
  pasted = null;
  $("pastebar").hidden = true;
}
$("pclose").onclick = clearPaste;

const readAsBase64 = (file) => new Promise((resolve, reject) => {
  const r = new FileReader();
  r.onload = () => resolve(String(r.result).split(",")[1] || "");
  r.onerror = () => reject(r.error);
  r.readAsDataURL(file);
});

async function onPaste(e) {
  if (!current || isChannel(current.jid) || e.target?.id === "search" || PhotoEditor.isOpen || PhotoViewer.isOpen || PhotoBatch.isOpen || VideoNote.isOpen) return;
  const cd = e.clipboardData;
  if (!cd) return;
  // Word, Excel and web pages put text plus a rendered picture on the clipboard: keep pasting the text.
  if (cd.getData("text/plain")) return;
  let file = [...(cd.files || [])].find((f) => f.type.startsWith("image/"));
  if (!file) for (const it of cd.items || []) if (it.kind === "file" && it.type.startsWith("image/")) { file = it.getAsFile(); break; }
  if (!file) return;
  e.preventDefault();
  if (file.size > MAX_PASTE) return toast("Image too large to paste (max 11 MB)");
  stagePicture(file);
}
document.addEventListener("paste", onPaste);

async function sendPasted(caption) {
  const p = pasted, to = current.jid, reply_id = takeReply().reply_id;
  clearPaste();
  let data = "";
  if (!p.path) try { data = await readAsBase64(p.blob); } catch (_) { return toast("Couldn't read the image"); }
  toast("Sending image\u2026");
  const r = await call(p.path ? { cmd: "send_file", to, path: p.path, text: caption, reply_id, value: p.once } : { cmd: "send_image_data", to, data, text: caption, reply_id, value: p.once });
  if (!r.ok) return toast("Send failed: " + r.error);
  if (r.message) onMessage(r.message);
}
// ---- voice messages -------------------------------------------------------

let starting = false;
let rec = null;     // recording in progress: { mr, chunks, stream, started, timer, mode, to }
let review = null;  // a finished recording waiting to be previewed / sent: { blob, to, secs, decoded, rendered }
let voiceFx = "none";
let pv = null;      // preview playback: { ctx, src }
const MAX_REC_SECONDS = 600;

function recSupported() { return !!(navigator.mediaDevices?.getUserMedia && window.MediaRecorder); }

async function startRecording() {
  if (!current || rec || review || starting) return;
  if (!recSupported()) return toast("Recording is not available in this window");
  let stream;
  starting = true; // WebView2 may ask for permission first: show that something is happening right away
  $("recbar").hidden = false; $("rectext").textContent = "Waiting for the microphone…"; $("rectime").textContent = "";
  try { stream = await navigator.mediaDevices.getUserMedia({ audio: { channelCount: 1, echoCancellation: true, noiseSuppression: true } }); }
  catch (e) { starting = false; paintRecording(); return toast("Microphone unavailable: " + (e.message || e.name || "permission denied")); }
  starting = false;
  const type = ["audio/webm;codecs=opus", "audio/webm"].find((t) => MediaRecorder.isTypeSupported(t));
  if (!type) { paintRecording(); stream.getTracks().forEach((t) => t.stop()); return toast("This system cannot record Opus audio"); }
  const mr = new MediaRecorder(stream, { mimeType: type, audioBitsPerSecond: 32000 });
  const r = rec = { mr, chunks: [], stream, started: Date.now(), to: current.jid, mode: "cancel" };
  mr.ondataavailable = (e) => { if (e.data.size) r.chunks.push(e.data); };
  mr.onstop = async () => {
    clearInterval(r.timer);
    call({ cmd: "typing", chat: r.to, state: "paused", key: "audio" });
    r.stream.getTracks().forEach((t) => t.stop());
    if (rec === r) rec = null;
    const secs = (Date.now() - r.started) / 1000;
    if (r.mode !== "cancel" && secs < 0.6) { paintRecording(); return toast("Recording too short"); }
    const blob = new Blob(r.chunks, { type: "audio/webm" });
    if (r.mode === "review") review = { blob, to: r.to, secs };
    paintRecording();
    if (r.mode === "send") sendVoiceBlob(blob, r.to, voiceFx);
  };
  mr.start(500);
  const ping = () => call({ cmd: "typing", chat: r.to, state: "composing", key: "audio" }); // "recording audio…" for the other side
  ping();
  r.timer = setInterval(() => {
    if (Math.floor((Date.now() - r.started) / 250) % 12 === 11) ping(); // WhatsApp expires it after a few seconds
    const s = Math.floor((Date.now() - r.started) / 1000);
    $("rectime").textContent = fmtDur(s);
    if (s >= MAX_REC_SECONDS) finishRecording(true);
  }, 250);
  paintRecording();
}

// Effect chips live in two places: the recording/review bar and the pop-up beside the mic (so the effect
// can be chosen before recording). They share one selection, which stays until changed.
function fxChips(afterPick) {
  const list = window.VoiceFx ? VoiceFx.FX : [];
  return list.map((f) => {
    const b = document.createElement("button");
    b.type = "button"; b.className = "fxchip" + (f.id === voiceFx ? " sel" : ""); b.title = f.name; b.dataset.fx = f.id;
    b.textContent = f.name;
    b.onclick = () => { voiceFx = f.id; stopPreview(); renderFx(); if (afterPick) afterPick(); };
    return b;
  });
}

function renderFx() {
  $("fxrow").replaceChildren(...fxChips());
  $("fxpop").replaceChildren(...fxChips(() => { $("fxpop").hidden = true; }));
  const f = window.VoiceFx && VoiceFx.FX.find((x) => x.id === voiceFx);
  const active = !!f && f.id !== "none";
  $("fxbtn").title = "Voice effect: " + (f ? f.name : "Original");
  $("fxbtn").classList.toggle("on", active);
}
$("fxbtn").onclick = (e) => { e.stopPropagation(); const p = $("fxpop"); p.hidden = !p.hidden; if (!p.hidden) { $("stickers").hidden = true; renderFx(); } };
document.addEventListener("click", (e) => { const p = $("fxpop"); if (!p.hidden && !p.contains(e.target)) p.hidden = true; });
renderFx();
function paintRecording() {
  const on = !!(rec || review);
  $("recbar").hidden = !on;
  $("mic").classList.toggle("rec", !!rec);
  $("composer").classList.toggle("rec", !!rec);
  $("recdot").hidden = !rec;
  $("recstop").hidden = !rec;
  $("recpv").hidden = !review;
  $("recsend").hidden = !review;
  $("rectext").textContent = rec ? "Recording\u2026 pick an effect, then Enter sends, Esc cancels" : review ? "Ready \u2014 preview, pick an effect, then send" : "";
  $("rectime").textContent = review ? fmtDur(Math.round(review.secs)) : "0:00";
  $("input").placeholder = rec ? "Recording\u2026" : review ? "Voice message ready" : "Message";
  renderFx();
}

function finishRecording(how) { // true: stop and send, "review": stop and keep, false: stop and discard
  if (!rec) return;
  rec.mode = how === true ? "send" : how === "review" ? "review" : "cancel";
  if (rec.mr.state !== "inactive") rec.mr.stop();
}
function cancelRecording() {
  if (rec) finishRecording(false);
  if (review) { stopPreview(); review = null; paintRecording(); }
}

function stopPreview() {
  if (pv) { try { pv.src.stop(); } catch (_) { /* already stopped */ } pv.ctx.close?.(); pv = null; }
  $("recpv").replaceChildren(ico("play"));
}

async function decodeRecording(blob) {
  const ctx = new AudioContext({ sampleRate: 48000 });
  try { return await ctx.decodeAudioData(await blob.arrayBuffer()); } finally { ctx.close?.(); }
}

async function togglePreview() {
  if (pv) return stopPreview();
  if (!review) return;
  const r = review, ctx = new AudioContext({ sampleRate: 48000 });
  try {
    r.decoded ||= await ctx.decodeAudioData(await r.blob.arrayBuffer());
    let buf = r.decoded;
    if (voiceFx !== "none") {
      r.rendered ||= {};
      r.rendered[voiceFx] ||= await VoiceFx.render(r.decoded, voiceFx);
      const pcm = r.rendered[voiceFx];
      buf = ctx.createBuffer(1, pcm.length, 48000); buf.copyToChannel(pcm, 0);
    }
    if (review !== r) return ctx.close?.();
    const src = ctx.createBufferSource();
    src.buffer = buf; src.connect(ctx.destination);
    src.onended = () => { if (pv && pv.src === src) stopPreview(); };
    pv = { ctx, src };
    src.start();
    $("recpv").replaceChildren(ico("pause"));
  } catch (e) { ctx.close?.(); toast("Cannot preview: " + (e.message || e)); }
}

function sendReview() {
  if (!review) return;
  const r = review;
  stopPreview(); review = null; paintRecording();
  sendVoiceBlob(r.blob, r.to, voiceFx);
}

// Sends a recording, applying the chosen effect first. "Original" sends the recording untouched.
async function sendVoiceBlob(blob, to, fx) {
  const reply_id = takeReply().reply_id;
  try {
    let res;
    if (fx === "none" || !window.VoiceFx) {
      toast("Sending voice message\u2026");
      res = await call({ cmd: "send_voice", to, data: await readAsBase64(blob), reply_id });
    } else {
      toast("Applying " + (VoiceFx.FX.find((f) => f.id === fx)?.name || "effect") + "\u2026");
      const pcm = await VoiceFx.render(await decodeRecording(blob), fx);
      const enc = await VoiceFx.encodeOpus(pcm);
      res = await call({ cmd: "send_voice_opus", to, data: bytesToBase64(VoiceFx.pack(enc.head, enc.packets)), reply_id });
    }
    if (!res.ok) return toast("Send failed: " + res.error);
    if (res.message) onMessage(res.message);
    toast("Sent");
  } catch (e) { toast("Send failed: " + (e.message || e)); }
}

$("mic").onclick = () => (rec ? finishRecording(true) : review ? sendReview() : startRecording());
$("recx").onclick = cancelRecording;
$("recstop").onclick = () => finishRecording("review");
$("recsend").onclick = sendReview;
$("recpv").onclick = togglePreview;
// ---- modal helpers --------------------------------------------------------

function h(tag, props, ...kids) {
  const e = document.createElement(tag);
  for (const [k, v] of Object.entries(props || {})) {
    if (k === "class") e.className = v;
    else if (k.startsWith("on")) e[k] = v;
    else if (v !== undefined && v !== false) e[k] = v;
  }
  for (const k of kids.flat()) if (k != null && k !== false) e.append(k);
  return e;
}
// A part of the page you can drag the window by: there is no title bar.
function dragArea(props, ...kids) {
  const e = h("div", props, ...kids);
  e.setAttribute("data-tauri-drag-region", "");
  return e;
}
function openModal(...nodes) {
  const close = h("button", { type: "button", class: "mclose", title: "Close (Esc)", ariaLabel: "Close", onclick: closeModal }, ico("close", 16));
  showModal("mbox", close, nodes);
}
// full: a page instead of a dialog. Going from page to page leaves that as it is, or the opening animation would play again.
function showModal(cls, close, nodes, full = false) {
  $("modal").classList.toggle("full", full);
  $("mbox").className = cls;
  $("mbox").replaceChildren(h("div", { class: "mscroll" }, close, ...nodes));
  $("modal").hidden = false;
}
function closeModal() { if (!$("modal").hidden) backToInput(); $("modal").hidden = true; $("modal").classList.remove("full", "leaving"); $("mbox").replaceChildren(); $("mbox").className = "mbox"; }
$("modal").onmousedown = (e) => { if (e.target === $("modal") && !$("modal").classList.contains("full")) closeModal(); };

// ---- group settings ---------------------------------------------------------

let contactCache = null; // loaded once per session, refreshed when the new-chat panel opens
async function loadContacts(force) {
  if (contactCache && !force) return contactCache;
  const r = await call({ cmd: "contacts" });
  if (r.ok) contactCache = r.contacts || [];
  return contactCache || [];
}

async function groupAction(chat, req, okText) {
  const r = await call({ chat, ...req });
  if (!r.ok) { toast("Failed: " + r.error); return null; }
  if (okText) toast(okText);
  return r;
}

// iOS-style "inset grouped" building blocks for the info panels: a card of rows with hairline dividers.
const iCard = (...rows) => h("div", { class: "icard" }, rows.flat().filter(Boolean));
const iRow = (...kids) => h("div", { class: "irow" }, kids.flat().filter(Boolean));
const iHead = (t) => h("div", { class: "ihead" }, t);
const pillBtn = (label, onclick, kind) => h("button", { type: "button", class: "ipill" + (kind ? " " + kind : ""), onclick }, label);
const copyText = async (txt, ok) => { try { await navigator.clipboard.writeText(txt); toast(ok); } catch { toast(txt); } };

// Info pages for a group or a person: the same full-window glass layout as Settings, with tabs.
const openInfoPage = (title, tabs, tab, go, page) => openPage(title, tabs, tab, go, page, "mbox wide settings ios");
const TAB_ICONS = { appearance: "palette", sound: "sound", chat: "chat", notifications: "bell", privacy: "lock", storage: "storage", app: "gear",
  overview: "info", members: "people", settings: "gear", invite: "link", media: "photo", files: "file", links: "link" };
// A page that fills the window: a list of its parts at the left, like System Settings on the Mac.
function openPage(title, tabs, tab, go, page, cls) {
  const bar = h("div", { class: "stabs", role: "tablist" }, tabs.map(([id, name]) =>
    h("button", { type: "button", class: "stab" + (id === tab ? " on" : ""), role: "tab", title: name, onclick: () => go(id) }, TAB_ICONS[id] ? ico(TAB_ICONS[id]) : null, h("span", {}, name))));
  const back = h("button", { type: "button", class: "mclose", title: "Back (Esc)", ariaLabel: "Back", onclick: closeModal }, ico("back"));
  showModal(cls + (tabs.length ? "" : " single"), back, [h("h2", {}, title), bar, h("div", { class: "spage" }, page)], true);
  for (const e of $("mbox").querySelectorAll(".mscroll,h2")) e.setAttribute("data-tauri-drag-region", ""); // there is no title bar to drag
}
const infoSec = (t) => h("div", { class: "ssec" }, t);
const infoHero = (av, name, sub, actions) => h("div", { class: "ihero" }, av,
  h("div", { class: "ihtx" }, h("h3", {}, name), h("div", { class: "dim" }, sub), actions && actions.filter(Boolean).length ? h("div", { class: "hero-actions" }, actions) : null));
const actRow = (title, sub, ...ctl) => iRow(h("span", { class: "stx" }, h("b", {}, title), sub ? h("small", {}, sub) : null), ...ctl);

// What you can do with the chat itself. Mute, pin and archive also change on your phone; the rest is for this app only.
function chatActionsCard(c) {
  const muted = isMuted(c);
  return iCard(
    actRow(muted ? mutedText(c) : "Mute chat", muted ? "New messages make no sound and show no popup." : "No sounds or popups for new messages, also on your phone.",
      pillBtn(muted ? "Unmute" : "Mute\u2026", () => { if (!muted) return askMute(c); closeModal(); setMuted(c, 0); }, "ghost")),
    c.archived ? null : actRow(c.pinned ? "Pinned" : "Pin chat", "Keeps it at the top of your chat list, also on your phone.", pillBtn(c.pinned ? "Unpin" : "Pin", () => { closeModal(); setPinned(c, !c.pinned); }, "ghost")),
    actRow(c.archived ? "Archived" : "Archive chat", c.archived ? "It is hidden from your main chat list." : "Hide it from the main list, also on your phone. New messages still arrive.",
      pillBtn(c.archived ? "Unarchive" : "Archive", async () => { await setArchived(c, !c.archived); closeModal(); }, "ghost")),
    actRow("Media, files and links", "Everything from this chat that is stored on this computer.", pillBtn("Open", () => openGallery(c), "ghost")),
    actRow("Starred messages", "The ones you starred in this chat, here or on your phone.", pillBtn("Open", () => openStarred(c), "ghost")),
    actRow("Export chat", "Save the messages to a text file or a web page.", pillBtn("Export\u2026", () => askExport(c), "ghost")),
    freakRow(),
    h("button", { type: "button", class: "irow-danger", onclick: () => askDeleteChat(c) }, "Delete chat from this app"));
}

async function openGroupPanel(tab = "overview", cached) {
  const c = current;
  if (!c || !c.jid.endsWith("@g.us")) return;
  const r = cached || await call({ cmd: "group_info", chat: c.jid });
  if (current !== c) return;
  if (!r.ok) return toast("Could not load the group: " + r.error);
  const admin = r.self_admin;
  const canEdit = admin || !r.locked; // "only admins edit info" stops members
  const reload = () => { if (current === c && !$("modal").hidden) openGroupPanel(tab); };
  const set = async (key, extra, msg) => { const x = await groupAction(c.jid, { cmd: "group_set", key, ...extra }, msg); if (x) reload(); return x; };
  const act = async (req, msg) => { if (await groupAction(c.jid, req, msg)) reload(); };
  const nm = r.name || display(c);
  const TABS = [["overview", "Overview"], ["members", "Members \u00B7 " + r.members.length], ["settings", "Settings"], ["invite", "Invite & leave"]];
  let page = [];

  if (tab === "overview") {
    const av = h("span", { class: "av hero" }); paintAvatar(av, { jid: c.jid, name: nm });
    const hero = infoHero(av, nm, `Group \u00B7 ${r.members.length} member${r.members.length === 1 ? "" : "s"}`, [
      canEdit ? pillBtn("Change photo", async () => {
        const [p] = await pickFiles({ multiple: false, filters: [{ name: "Pictures", extensions: ["jpg", "jpeg", "png", "webp", "gif"] }] });
        if (p) act({ cmd: "group_photo", path: p }, "Photo changed");
      }) : null,
      canEdit ? pillBtn("Remove photo", () => { if (confirm("Remove the group photo?")) act({ cmd: "group_photo", path: "" }, "Photo removed"); }, "ghost") : null]);
    const nameIn = h("input", { type: "text", value: r.name || "", maxLength: 25, disabled: !canEdit, class: "iinput", placeholder: "Group name" });
    const topicIn = h("textarea", { value: r.topic || "", maxLength: 2048, disabled: !canEdit, class: "iinput", placeholder: "Add a group description", rows: 3 });
    page = [hero, infoSec("Info"), iCard(
      iRow(h("span", { class: "ilabel" }, "Name"), nameIn, canEdit ? pillBtn("Save", () => set("name", { text: nameIn.value }, "Name changed")) : null),
      iRow(h("span", { class: "ilabel top" }, "About"), topicIn, canEdit ? pillBtn("Save", () => set("topic", { text: topicIn.value }, "Description saved")) : null)),
      infoSec("This chat"), chatActionsCard(c)];
  } else if (tab === "members") {
    const members = r.members.slice().sort((a, b) => (b.admin - a.admin) || (a.name || a.user).localeCompare(b.name || b.user));
    const rows = members.map((p) => {
      const mn = p.name || (p.phone ? "+" + p.phone : "Member");
      const mav = h("span", { class: "av" }); paintAvatar(mav, { jid: p.jid, name: mn });
      const tags = [];
      if (admin && !p.me) {
        tags.push(pillBtn(p.admin ? "Remove admin" : "Make admin", () => act({ cmd: "group_participants", action: p.admin ? "demote" : "promote", jids: [p.jid] }, "Saved"), "ghost"));
        if (!p.owner) tags.push(pillBtn("Remove", () => { if (confirm(`Remove ${mn} from the group?`)) act({ cmd: "group_participants", action: "remove", jids: [p.jid] }, "Removed"); }, "danger"));
      }
      return iRow(mav, h("span", { class: "iname", title: p.phone ? "+" + p.phone : "" }, mn + (p.me ? " (you)" : "")),
        p.owner ? h("span", { class: "itag" }, "owner") : p.admin ? h("span", { class: "itag" }, "admin") : null, tags);
    });
    page = [];
    if (admin) {
      const q = h("input", { type: "text", class: "iinput", placeholder: "Add people\u2026 search your contacts" });
      const res = h("div", { class: "ires" });
      const inGroup = new Set(r.members.flatMap((p) => [p.jid, p.phone && p.phone + "@s.whatsapp.net"].filter(Boolean)));
      q.oninput = async () => {
        const t = q.value.trim().toLowerCase();
        const hits = t ? (await loadContacts()).filter((x) => !inGroup.has(x.jid) && (x.name.toLowerCase().includes(t) || (x.phone || "").includes(t.replace(/\D/g, "") || "\0"))).slice(0, 8) : [];
        res.replaceChildren(...hits.map((x) => iRow(h("span", { class: "iname" }, x.name, " ", h("small", { class: "dim" }, x.phone ? "+" + x.phone : "")),
          pillBtn("Add", () => act({ cmd: "group_participants", action: "add", jids: [x.jid] }, "Added " + x.name)))));
      };
      page.push(infoSec("Add people"), iCard(iRow(q), res));
    }
    page.push(infoSec(`${r.members.length} member${r.members.length === 1 ? "" : "s"}`), iCard(rows));
  } else if (tab === "settings") {
    const dis = dropdown([[0, "Off"], [86400, "24 hours"], [604800, "7 days"], [7776000, "90 days"]], r.disappearing, (v) => set("disappearing", { seconds: +v }, "Saved"), { disabled: !canEdit });
    page = [infoSec("Messages"), iCard(
      iRow(h("span", { class: "stx" }, h("b", {}, "Disappearing messages"), h("small", {}, "New messages vanish after this time")), dis),
      switchRow("Only admins can send", "Everyone else can read but not write", r.announce, (v) => set("announce", { value: v }, "Saved").then((x) => !!x), !admin),
      switchRow("Only admins can edit info", "Name, photo, description and timer", r.locked, (v) => set("locked", { value: v }, "Saved").then((x) => !!x), !admin))];
    if (!admin) page.push(h("p", { class: "dim", style: "margin:10px 6px" }, "Only group admins can change these."));
  } else {
    page = [infoSec("Invite link"), iCard(
      actRow("Group invite link", "Anyone with the link can join.",
        pillBtn("Copy", async () => { const x = await groupAction(c.jid, { cmd: "group_invite", value: false }); if (x) copyText(x.link, "Link copied"); }, "ghost"),
        admin ? pillBtn("Reset", async () => { if (!confirm("Revoke the old invite link and create a new one?")) return; const x = await groupAction(c.jid, { cmd: "group_invite", value: true }); if (x) copyText(x.link, "New link copied"); }, "ghost") : null)),
      h("div", { class: "igap" }),
      iCard(h("button", { type: "button", class: "irow-danger", onclick: async () => { if (confirm(`Leave "${nm}"?`) && await groupAction(c.jid, { cmd: "group_leave" }, "You left the group")) closeModal(); } }, "Leave group"))];
  }
  openInfoPage(nm, TABS, tab, (id) => openGroupPanel(id, r), page);
}
$("ginfo").onclick = () => (current && isChannel(current.jid) ? openChannelPanel() : current && current.jid.endsWith("@g.us") ? openGroupPanel() : openDmPanel());

// ---- one-to-one chat settings ---------------------------------------------------

async function openDmPanel(tab = "overview", cached) {
  const c = current;
  if (!c || c.jid.endsWith("@g.us")) return;
  const r = cached || await call({ cmd: "dm_info", chat: c.jid });
  if (current !== c) return;
  if (!r.ok) return toast("Could not load this chat: " + r.error);
  const reload = () => { if (current === c && !$("modal").hidden) openDmPanel(tab); };
  const nm = r.name || c.name || (r.phone ? "+" + r.phone : c.jid.split("@")[0]);
  const TABS = [["overview", "Overview"], ["settings", "Settings"], ["privacy", "Privacy"]];
  let page = [];
  if (tab === "overview") {
    const av = h("span", { class: "av hero" }); paintAvatar(av, { jid: c.jid, name: nm });
    page = [infoHero(av, nm, r.phone ? "+" + r.phone : "", []),
      ...(r.about ? [infoSec("About"), iCard(iRow(h("span", { class: "iabout" }, r.about)))] : []),
      infoSec("This chat"), chatActionsCard(c)];
  } else if (tab === "settings") {
    const dis = dropdown([[0, "Off"], [86400, "24 hours"], [604800, "7 days"], [7776000, "90 days"]], r.disappearing, async (v) => { if (await groupAction(c.jid, { cmd: "dm_disappearing", seconds: +v }, "Saved")) reload(); });
    page = [infoSec("Messages"), iCard(iRow(h("span", { class: "stx" }, h("b", {}, "Disappearing messages"), h("small", {}, "Shows the timer last seen in this chat")), dis))];
  } else {
    page = [infoSec("Privacy"), iCard(h("button", { type: "button", class: r.blocked ? "irow-accent" : "irow-danger", onclick: async () => {
      if (!r.blocked && !confirm(`Block ${nm}? They will not be able to message or call you.`)) return;
      if (await groupAction(c.jid, { cmd: "dm_block", value: !r.blocked }, r.blocked ? "Unblocked" : "Blocked")) reload();
    } }, r.blocked ? "Unblock " + nm : "Block " + nm)),
      h("p", { class: "dim", style: "margin:10px 6px" }, r.blocked ? "They cannot message or call you." : "Blocking stops them from messaging or calling you.")];
  }
  openInfoPage(nm, TABS, tab, (id) => openDmPanel(id, r), page);
}// ---- new chat / contacts ------------------------------------------------------

async function openNewChat() {
  const q = h("input", { type: "text", placeholder: "Search contacts, or type a phone number with country code", autofocus: true });
  const res = h("div", { class: "mlist" });
  let seq = 0;
  const start = (jid, name) => {
    closeModal();
    const c = chatFor(jid);
    if (name && !c.name) c.name = name;
    renderChats();
    openChat(c);
  };
  const paint = async () => {
    const mine = ++seq, t = q.value.trim(), lt = t.toLowerCase(), digits = t.replace(/\D/g, "");
    const all = await loadContacts();
    if (mine !== seq) return;
    const hits = (lt ? all.filter((x) => x.name.toLowerCase().includes(lt) || (digits && (x.phone || "").includes(digits))) : all).slice(0, 60);
    const rows = hits.map((x) => h("div", { class: "mitem", onclick: () => start(x.jid, x.name), style: "cursor:pointer" },
      (() => { const av = h("span", { class: "av" }); paintAvatar(av, { jid: x.jid, name: x.name }); return av; })(),
      h("span", { class: "nm" }, x.name), h("small", {}, x.phone ? "+" + x.phone : "")));
    if (digits.length >= 7 && /^[+\d\s()\-.]+$/.test(t)) {
      rows.unshift(h("div", { class: "mitem", style: "cursor:pointer", onclick: async () => {
        const r = await call({ cmd: "lookup", query: t });
        if (!r.ok) return toast(r.error);
        if (!r.found) return toast("+" + r.phone + " is not on WhatsApp");
        start(r.jid, r.name);
      } }, h("span", { class: "nm" }, "Message +" + digits), h("small", {}, "check WhatsApp")));
    }
    if (!rows.length) rows.push(h("div", { class: "mitem" }, h("small", {}, all.length ? "No matches" : "No contacts synced yet. Type a full phone number to start a chat.")));
    res.replaceChildren(...rows);
  };
  q.oninput = paint;
  openModal(h("h2", {}, "New chat"), q, res);
  q.focus();
  paint();
  loadContacts(true).then(paint);
}
$("newbtn").onclick = openNewChat;

// ---- forwarding ---------------------------------------------------------------
// WhatsApp's own limits: five chats at a time, and only one for a message that has already been passed on a lot.
const FORWARD_MAX = 5, FORWARDED_OFTEN = 5;
const FORWARDABLE = ["text", "image", "video", "audio", "document", "sticker", "location", "contact"];
function canForward(m) { return FORWARDABLE.includes(m.kind) && !(m.kind === "location" && m.media?.live); }

// what: a message or several of them. after: called once you chose where to.
function openForward(what, after) {
  const ms = [].concat(what), max = ms.some((m) => m.fwd >= FORWARDED_OFTEN) ? 1 : FORWARD_MAX, picked = new Map(); // jid -> name
  const q = h("input", { type: "text", placeholder: "Search chats and contacts" });
  const list = h("div", { class: "mlist fwlist" });
  const send = h("button", { type: "button", class: "psend", disabled: true, onclick: () => { closeModal(); after?.(); forwardTo(ms, [...picked]); } }, "Forward");
  const sync = () => {
    send.disabled = !picked.size;
    send.textContent = picked.size ? "Forward to " + [...picked.values()].join(", ") : "Forward";
    for (const r of list.children) { const on = picked.has(r.dataset.jid); r.classList.toggle("on", on); r.setAttribute("aria-checked", String(on)); }
  };
  const toggle = (jid, name) => {
    if (picked.has(jid)) picked.delete(jid);
    else if (max === 1) { picked.clear(); picked.set(jid, name); }
    else if (picked.size >= max) return toast(`You can forward to ${max} chats at a time`);
    else picked.set(jid, name);
    sync();
  };
  let seq = 0;
  const paint = async () => {
    const mine = ++seq, t = q.value.trim().toLowerCase();
    const found = [...chats.values()].filter((c) => c.ts > 0 && !isChannel(c.jid) && (t ? display(c).toLowerCase().includes(t) : !c.archived)).sort(byRecent).map((c) => [c.jid, display(c)]);
    if (t) { // people you have no chat with yet
      const have = new Set(found.map(([jid]) => jid));
      for (const x of await loadContacts()) if (!have.has(x.jid) && x.name.toLowerCase().includes(t)) found.push([x.jid, x.name]);
      if (mine !== seq) return;
    }
    list.replaceChildren(...found.slice(0, 60).map(([jid, name]) => {
      const av = h("span", { class: "av" }); paintAvatar(av, { jid, name });
      const row = h("button", { type: "button", class: "mitem", onclick: () => toggle(jid, name) }, av, h("span", { class: "nm" }, name), h("span", { class: "fwchk" }, ico("check", 14)));
      row.dataset.jid = jid; row.setAttribute("role", "checkbox");
      return row;
    }));
    if (!found.length) list.replaceChildren(h("div", { class: "cnote" }, "No matches"));
    sync();
  };
  q.oninput = paint;
  openModal(h("h2", {}, "Forward to"), q, max === 1 ? h("p", { class: "dim fwnote" }, "This message has been forwarded many times, so it can only go to one chat at a time.") : null, list, send);
  q.focus();
  paint();
}

async function forwardTo(ms, targets) {
  const sent = await Promise.all(targets.map(async ([jid, name]) => {
    const c = chatFor(jid);
    if (!c.name) c.name = name;
    for (const m of ms) { // one after the other, so they arrive in order
      const r = await call({ cmd: "forward", chat: m.chat, msg_id: m.id, to: jid });
      if (!r.ok) { toast(`Could not forward to ${name}: ${r.error}`); return null; }
      onMessage(r.message);
    }
    return c;
  }));
  const ok = sent.filter(Boolean);
  if (!ok.length) return;
  playSfx("send");
  if (ok.length === targets.length) toast("Forwarded to " + ok.map(display).join(", "));
  if (targets.length === 1 && ok[0] !== current && !PhotoViewer.isOpen) openChat(ok[0]);
}
// ---- settings panel -------------------------------------------------------------

function switchRow(title, sub, on, onChange, disabled) {
  const cb = h("input", { type: "checkbox", checked: !!on, class: "tgi", disabled: !!disabled });
  const row = h("label", { class: "srow" }, h("span", { class: "stx" }, h("b", {}, title), h("small", {}, sub)), cb, h("span", { class: "tg" }));
  cb.onchange = async () => { const want = cb.checked; if ((await onChange(want)) === false) cb.checked = !want; };
  return row;
}

// Load a picture, shrink it (long side 1600 px, JPEG) so it fits in localStorage, and use it as the chat background.
function pictureToDataURL(file) {
  return new Promise((resolve, reject) => {
    const url = URL.createObjectURL(file), img = new Image();
    img.onload = () => {
      const k = Math.min(1, 1600 / Math.max(img.naturalWidth, img.naturalHeight));
      const cv = document.createElement("canvas");
      cv.width = Math.max(1, Math.round(img.naturalWidth * k)); cv.height = Math.max(1, Math.round(img.naturalHeight * k));
      cv.getContext("2d").drawImage(img, 0, 0, cv.width, cv.height);
      URL.revokeObjectURL(url);
      resolve(cv.toDataURL("image/jpeg", 0.85));
    };
    img.onerror = () => { URL.revokeObjectURL(url); reject(new Error("not a readable picture")); };
    img.src = url;
  });
}

function backgroundControls() {
  const W = WaTheme, bg = W.bg;
  const pick = (next) => { if (W.setBg(next) === false) toast("That picture is too large to save"); openSettings(); };
  const sw = (label, sel, style, onclick, title) => { const b = h("button", { type: "button", class: "bgsw" + (sel ? " sel" : ""), title: title || label, style }, label); b.onclick = onclick; return b; };
  const row = h("div", { class: "bgrow" },
    sw("None", bg.kind === "none", "", () => pick({ kind: "none", value: "" })),
    W.PRESETS.map((p) => sw("", bg.kind === "preset" && bg.value === p.id, "background:" + p.css, () => pick({ kind: "preset", value: p.id }), p.name)));
  const color = h("input", { type: "color", value: bg.kind === "color" ? bg.value : "#1f2a36", title: "Solid colour" });
  color.onchange = () => pick({ kind: "color", value: color.value });
  const file = h("input", { type: "file", accept: "image/png,image/jpeg,image/webp,image/gif", hidden: true });
  file.onchange = async () => {
    const f = file.files && file.files[0];
    if (!f) return;
    if (f.size > 25 * 1024 * 1024) return toast("Pick a picture under 25 MB");
    try { pick({ kind: "image", value: await pictureToDataURL(f) }); } catch (e) { toast("Could not use that picture: " + (e.message || e)); }
  };
  const choose = h("button", { type: "button", class: "ghost", onclick: () => file.click() }, bg.kind === "image" ? "Change picture\u2026" : "Choose picture\u2026");
  const dim = h("input", { type: "range", min: 0, max: 85, step: 1, value: Math.round(bg.dim * 100), class: "rng", disabled: bg.kind === "none" });
  dim.oninput = () => W.setBg({ dim: +dim.value / 100 });
  const bblur = h("input", { type: "range", min: 0, max: 40, step: 1, value: Math.round(bg.blur || 0), class: "rng", disabled: bg.kind === "none" });
  bblur.oninput = () => W.setBg({ blur: +bblur.value });
  return h("div", {}, row,
    h("div", { class: "bgrow", style: "margin-top:10px" }, color, choose, file),
    h("div", { class: "srow" }, h("span", { class: "stx" }, h("b", {}, "Dim background"), h("small", {}, "Darken it so text stays readable"))), dim,
    h("div", { class: "srow" }, h("span", { class: "stx" }, h("b", {}, "Blur background"), h("small", {}, "Soften the picture behind your chats"))), bblur);
}

const dndRow = () => switchRow("Do not disturb", "No popups for new messages. They still arrive and show as unread.", prefs.dnd, (v) => setPref("dnd", v));
const freakRow = () => {
  if (!current) return null; // it is a per-chat setting: only offered while a chat is open
  const jid = current.jid;
  return switchRow("Freak mode \uD83D\uDE08 for " + display(current), "Texts you send in this chat get a bold, spicy, teasing makeover. Other chats are not affected.", !!prefs.freakChats[jid], (v) => {
    if (v) prefs.freakChats[jid] = true; else delete prefs.freakChats[jid];
    setPref("freakChats", prefs.freakChats);
  });
};
const closeRow = () => switchRow("Hide to tray when closing", "Off: the close button quits WaChat completely, so you stop receiving messages.", prefs.closeHides, (v) => setPref("closeHides", v));
// Windows itself keeps this one, so ask for it instead of remembering it.
function startRow() {
  const row = switchRow("Start with Windows", "Opens WaChat in the tray when you sign in, so messages arrive right away.", false, async (v) => {
    try { await invoke("set_autostart", { on: v }); } catch (e) { toast("Could not change it: " + e); return false; }
  });
  invoke("get_autostart").then((on) => { row.querySelector("input").checked = on; }, () => {});
  return row;
}

// ---- settings: one window with tabs ----
let settingsTab = "appearance";
const SETTINGS_TABS = [
  ["appearance", "Appearance"], ["sound", "Sound"], ["chat", "Chat"],
  ["notifications", "Notifications"], ["privacy", "Privacy"], ["storage", "Storage"], ["app", "App"],
];

function testNotification() {
  const m = { kind: "text", text: "This is what a new message looks like.", is_group: false };
  const c = { jid: current ? current.jid : "", name: "WaChat" };
  if (prefs.notifStyle === "custom") showToast({ ...c, jid: c.jid }, m, { noChat: true }).catch((e) => toast("Could not show it: " + e));
  else window.__TAURI__.core.invoke("notify", { title: "WaChat", body: m.text, chat: "" }).catch((e) => toast("Could not show it: " + e));
}

// A dropdown that matches the app instead of the system look. Behaves like a <select>: .value, and onChange(value).
let ddClose = null;
function dropdown(options, value, onChange, { disabled = false } = {}) {
  let cur = value;
  const text = () => (options.find(([v]) => String(v) === String(cur)) || options[0] || ["", ""])[1];
  const label = h("span", { class: "ddl" }, text());
  const chev = h("span", { class: "ddc" });
  chev.innerHTML = '<svg viewBox="0 0 12 12" width="12" height="12" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M2.5 4.5 6 8l3.5-3.5"/></svg>';
  const btn = h("button", { type: "button", class: "dd", disabled, "aria-haspopup": "listbox", "aria-expanded": "false" }, label, chev);
  Object.defineProperty(btn, "value", { get: () => cur, set: (v) => { cur = v; label.textContent = text(); } });
  btn.choose = (v) => { cur = v; label.textContent = text(); return onChange(v); }; // what clicking an item does
  let menu = null, offs = [];
  const close = () => {
    if (!menu) return;
    const m = menu; menu = null;
    offs.forEach((f) => f()); offs = [];
    btn.setAttribute("aria-expanded", "false"); btn.classList.remove("open");
    if (ddClose === close) ddClose = null;
    m.classList.add("closing");
    setTimeout(() => m.remove(), 120);
  };
  const open = () => {
    if (ddClose) ddClose();
    const r = btn.getBoundingClientRect();
    const check = () => { const s = h("span", { class: "ddk" }); s.innerHTML = '<svg viewBox="0 0 14 14" width="14" height="14" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M2.5 7.5 5.5 10.5 11.5 3.5"/></svg>'; return s; };
    menu = h("div", { class: "ddmenu", role: "listbox" }, options.map(([v, t]) => {
      const on = String(v) === String(cur);
      return h("button", { type: "button", class: "ddi" + (on ? " on" : ""), role: "option", "aria-selected": String(on),
        onclick: () => { close(); btn.focus?.(); btn.choose(v); } }, h("span", {}, t), on ? check() : null);
    }));
    document.body.appendChild(menu);
    menu.style.minWidth = Math.max(r.width, 160) + "px";
    const mh = menu.offsetHeight, below = innerHeight - r.bottom - 14, above = r.top - 14, up = mh > below && above > below;
    menu.style.maxHeight = Math.max(140, up ? above : below) + "px";
    if (up) menu.style.bottom = innerHeight - r.top + 6 + "px"; else menu.style.top = r.bottom + 6 + "px";
    menu.style.right = Math.max(10, innerWidth - r.right) + "px";
    menu.classList.toggle("up", up);
    btn.setAttribute("aria-expanded", "true"); btn.classList.add("open");
    ddClose = close;
    const items = () => [...menu.querySelectorAll(".ddi")];
    (menu.querySelector(".ddi.on") || items()[0])?.focus?.();
    const onDown = (e) => { if (menu && !menu.contains(e.target) && !btn.contains(e.target)) close(); };
    const onKey = (e) => {
      if (!menu) return;
      if (e.key === "Escape") { e.preventDefault(); e.stopPropagation(); close(); btn.focus?.(); }
      else if (e.key === "ArrowDown" || e.key === "ArrowUp") {
        e.preventDefault(); e.stopPropagation();
        const l = items(), i = l.indexOf(document.activeElement), n = e.key === "ArrowDown" ? (i + 1) % l.length : (i <= 0 ? l.length - 1 : i - 1);
        l[n]?.focus();
      } else if (e.key === "Tab") close();
    };
    document.addEventListener("pointerdown", onDown, true);
    document.addEventListener("keydown", onKey, true);
    window.addEventListener("resize", close);
    document.addEventListener("scroll", close, true);
    offs = [() => document.removeEventListener("pointerdown", onDown, true), () => document.removeEventListener("keydown", onKey, true), () => window.removeEventListener("resize", close), () => document.removeEventListener("scroll", close, true)];
  };
  btn.onclick = () => (menu ? close() : open());
  return btn;
}
function selectRow(title, sub, options, value, onChange) {
  const sel = dropdown(options, value, onChange);
  return h("div", { class: "srow" }, h("span", { class: "stx" }, h("b", {}, title), sub ? h("small", {}, sub) : null), sel);
}
function sliderRow(title, sub, min, max, step, value, fmt, onChange) {
  const val = h("span", { class: "bv" }, fmt(value));
  const rng = h("input", { type: "range", min, max, step, value, class: "rng" });
  rng.oninput = () => { val.textContent = fmt(+rng.value); onChange(+rng.value); };
  return h("div", { class: "sslide" }, h("div", { class: "srow" }, h("span", { class: "stx" }, h("b", {}, title), sub ? h("small", {}, sub) : null), val), rng);
}

function settingsPage(tab) {
  const fx = WaTheme.fx;
  const sec = (t) => h("div", { class: "ssec" }, t);
  switch (tab) {
    case "appearance": {
      const cards = h("div", { class: "tcards" }, WaTheme.THEMES.map((t) => {
        const c = h("button", { type: "button", class: "tcard" + (t.id === WaTheme.current ? " sel" : ""), title: t.name },
          h("span", { class: "tsw", style: "background:" + t.swatch }), h("span", {}, t.name));
        c.onclick = () => { WaTheme.set(t.id); openSettings(); };
        return c;
      }));
      const blur = h("input", { type: "range", min: 6, max: 48, step: 1, value: fx.blur, class: "rng", disabled: !fx.glass });
      const blurVal = h("span", { class: "bv" }, fx.blur + " px");
      blur.oninput = () => { WaTheme.setFx("blur", +blur.value); blurVal.textContent = blur.value + " px"; };
      const ref = switchRow("Refraction", "Bends what is behind the glass at its edges. Experimental, uses more GPU.", fx.refract, (v) => WaTheme.setFx("refract", v));
      const aur = switchRow("Animated background", "Slowly drifting colour glow behind the glass. Pauses when the window is unfocused.", fx.aurora, (v) => WaTheme.setFx("aurora", v));
      const glass = switchRow("Liquid glass", "Floating controls let the chat shine through. Turn it off to save GPU.", fx.glass, (v) => { WaTheme.setFx("glass", v); openSettings(); });
      const fpsSel = dropdown([[12, "Battery saver (12 fps)"], [24, "Smooth (24 fps)"], [60, "Full (60 fps)"]], fx.fps, (v) => WaTheme.setFx("fps", +v));
      const fpsRow = h("div", { class: "srow" }, h("span", { class: "stx" }, h("b", {}, "Background frame rate"), h("small", {}, "Lower = much less GPU. The drift is slow, so 12 looks the same")), fpsSel);
      const glassOpts = h("div", { class: fx.glass ? "gopts" : "gopts off" }, ref, aur, fpsRow, h("div", { class: "srow" }, h("span", { class: "stx" }, h("b", {}, "Blur strength"), h("small", {}, "Higher looks frostier and costs more")), blurVal), blur);
      return [sec("Theme"), cards, sec("Glass"), glass, glassOpts, sec("Chat background"), backgroundControls(),
        sec("Text and spacing"),
        sliderRow("Message text size", "How big the words inside bubbles are", 12, 20, 1, prefs.msgSize, (v) => v + " px", (v) => setPref("msgSize", v)),
        switchRow("Compact messages", "Tighter spacing between bubbles, so more fits on screen.", prefs.compact, (v) => setPref("compact", v)),
        switchRow("Reduce animations", "Turns off pop-ins, springs and the send effects. Easier on the GPU and on the eyes.", prefs.reduceMotion, (v) => setPref("reduceMotion", v))];
    }
    case "sound": {
      const play = (kind) => h("button", { type: "button", class: "ghost sbtn", onclick: () => Sfx.play(kind, prefs.sfxStyle, prefs.sfxVol) }, ico("play", 13), kind === "send" ? "Send" : "Receive");
      const dndNote = prefs.dnd ? h("div", { class: "dndnote" },
        h("span", {}, "Do not disturb is on, so incoming messages are silent."),
        h("button", { type: "button", class: "ghost", onclick: () => { setPref("dnd", false); openSettings(); } }, "Turn it off")) : null;
      return [dndNote, sec("Sound effects"),
        switchRow("Message sounds", "Play a short sound when you send or receive a message.", prefs.sfx, (v) => { setPref("sfx", v); openSettings(); }),
        h("div", { class: prefs.sfx ? "gopts" : "gopts off" },
          sliderRow("Volume", "", 0, 1, 0.05, prefs.sfxVol, (v) => Math.round(v * 100) + "%", (v) => setPref("sfxVol", v)),
          selectRow("Sound style", "", Object.entries(Sfx.STYLES).map(([k, s]) => [k, s.name]), prefs.sfxStyle, (v) => { setPref("sfxStyle", v); Sfx.play("send", v, prefs.sfxVol); }),
          switchRow("When I send", "", prefs.sfxSend, (v) => setPref("sfxSend", v)),
          switchRow("When I receive", "Skipped while Do not disturb is on.", prefs.sfxRecv, (v) => setPref("sfxRecv", v)),
          h("div", { class: "srow" }, h("span", { class: "stx" }, h("b", {}, "Preview")), h("span", { class: "sbtns" }, play("send"), play("recv"))))];
    }
    case "chat":
      return [sec("Writing"),
        switchRow("Press Enter to send", "Off: Enter adds a new line and Ctrl+Enter sends.", prefs.enterSends, (v) => setPref("enterSends", v)),
        switchRow("Suggest emoji", "Type : and part of a name, such as :smi, to pick one from a list.", prefs.emojiSuggest, (v) => setPref("emojiSuggest", v)),
        sec("Display"),
        selectRow("Clock", "How times look in the chat list", [["auto", "Match Windows"], ["12", "12-hour"], ["24", "24-hour"]], prefs.clock, (v) => { setPref("clock", v); renderChats(); }),
        switchRow("Show when others are typing", "The little typing chip in the text box and \u201Ctyping\u2026\u201D in the chat list.", prefs.showTyping, (v) => { setPref("showTyping", v); renderChats(); updateTypingBar(); })];
    case "notifications":
      return [sec("Desktop notifications"),
        switchRow("Show notifications", "A popup for new messages while the app is hidden or in the background. Do not disturb is in the profile menu (your picture above the chat list).", prefs.notifs, (v) => setPref("notifs", v)),
        switchRow("Show message text", "Off: the popup only says \u201CNew message\u201D, with the chat name.", prefs.notifText, (v) => setPref("notifText", v)),
        switchRow("Incoming call alerts", "A banner, a ringing sound and a popup when someone calls you. Calls are answered on your phone; here you can only decline them.", prefs.callAlerts, (v) => setPref("callAlerts", v)),
        sec("Popup style"),
        selectRow("Style", "WaChat popups have a reply box and match your theme. Windows notifications use the system look and its notification history.", [["custom", "WaChat popup"], ["windows", "Windows notification"]], prefs.notifStyle, (v) => { setPref("notifStyle", v); openSettings(); }),
        h("div", { class: prefs.notifStyle === "custom" ? "gopts" : "gopts off" },
          selectRow("Corner", "", [["br", "Bottom right"], ["tr", "Top right"], ["bl", "Bottom left"], ["tl", "Top left"]], prefs.toastCorner, (v) => setPref("toastCorner", v)),
          sliderRow("Stays for", "Hover a popup to keep it open.", 3, 20, 1, prefs.toastSecs, (v) => v + " s", (v) => setPref("toastSecs", v))),
        h("div", { class: "srow" }, h("span", { class: "stx" }, h("b", {}, "Try it"), h("small", {}, "Sends a sample notification now.")),
          h("button", { type: "button", class: "ghost", onclick: () => testNotification() }, "Send test"))];
    case "privacy":
      return [sec("Privacy"),
        switchRow("Send read receipts", "When off, people don\u2019t see when you read their messages. Your phone\u2019s own setting is separate.", sendReceipts, (v) => setReceipts(v)),
        switchRow("Blur message previews", "Hides the last-message line in the chat list until you hover it. Handy when someone is looking over your shoulder.", prefs.blurPreviews, (v) => setPref("blurPreviews", v)),
        switchRow("Link previews", "When you type a link, WaChat opens the page from this computer to show its title and picture, and sends those along.", prefs.linkPreviews, (v) => { setPref("linkPreviews", v); noteLink(); }),
        ...AppLock.settings()];
    case "storage": return storagePage();
    case "app": {
      const keys = [["Ctrl K", "Search chats and messages"], ["Ctrl B", "Show or hide the chat list"], ["Alt \u2190 / \u2192", "Back and forward"], ["Enter", prefs.enterSends ? "Send" : "New line (Ctrl+Enter sends)"], ["Shift Enter", "New line"], ["Ctrl B / I", "Bold or italic, with text selected in the message field"], ["Ctrl Shift X", "Strike through the selected text"], ["Ctrl F", "Search in the open chat"], ["Ctrl Shift S", "Send a screenshot"], ["Ctrl L", "Lock WaChat, if the app lock is on"], ["Ctrl ,", "Settings"], ["Esc", "Close panels and dialogs"]];
      return [sec("Updates"),
        switchRow("Check for updates", "Looks at this project's GitHub releases when the app starts and every few hours. Only the version number is compared.", prefs.updateCheck, (v) => setPref("updateCheck", v)),
        updateRow(),
        sec("Window"), startRow(), closeRow(),
        sec("Keyboard shortcuts"),
        h("div", { class: "keys" }, keys.map(([k, d]) => h("div", { class: "krow" }, h("kbd", {}, k), h("span", {}, d)))),
        sec("Reset"),
        h("div", { class: "srow" }, h("span", { class: "stx" }, h("b", {}, "Reset these settings"), h("small", {}, "Sounds, chat, notification and privacy options go back to their defaults. Themes and backgrounds stay.")),
          h("button", { type: "button", class: "ghost", onclick: () => { for (const k of Object.keys(PREF_DEFAULTS)) if (!["freakChats", "dnd", "chatLists"].includes(k)) setPref(k, PREF_DEFAULTS[k]); renderChats(); openSettings(); toast("Settings reset"); } }, "Reset"))];
    }
  }
  return [];
}

// Puts the rows below each heading into a card of their own.
function cardsOf(nodes) {
  const out = [];
  let card = null;
  for (const n of nodes) {
    if (!n) continue;
    if (n.classList.contains("ssec") || n.classList.contains("dndnote") || n.classList.contains("asis")) { card = null; out.push(n); continue; }
    if (!card) out.push((card = h("div", { class: "icard" })));
    card.append(n);
  }
  return out;
}
function openSettings(tab) {
  const was = $("mbox").classList.contains("prefs") && settingsTab; // drawn again after a change: stay where you are
  const at = was ? $("mbox").querySelector(".spage").scrollTop : 0;
  if (typeof tab === "string") settingsTab = tab;
  openPage("Settings", SETTINGS_TABS, settingsTab, openSettings, cardsOf(settingsPage(settingsTab)), "mbox wide settings prefs");
  if (was === settingsTab) $("mbox").querySelector(".spage").scrollTop = at;
}
$("setbtn").onclick = openSettings;

// ---- update check: asks GitHub for the latest release of this project (no account, nothing sent but the request) ----
const REPO = "BibhasAdh/WaChat";
const upd = { state: "idle", current: "", latest: null, error: "" }; // state: idle | checking | uptodate | available | none | error
// Tags come in any style ("v1.2", "Release_1.2", "1.2.0"): use the first dotted number in them.
const verParts = (v) => (String(v).match(/\d+(?:\.\d+)*/)?.[0] || "0").split(".").map((x) => parseInt(x, 10) || 0);
function isNewer(a, b) { // is version a newer than b?
  const x = verParts(a), y = verParts(b);
  for (let i = 0; i < Math.max(x.length, y.length); i++) { const d = (x[i] || 0) - (y[i] || 0); if (d) return d > 0; }
  return false;
}
async function checkUpdates(manual) {
  if (upd.state === "checking") return;
  if (!manual && !prefs.updateCheck) return;
  upd.state = "checking"; upd.error = "";
  try {
    upd.current = upd.current || (await window.__TAURI__.app.getVersion());
    const res = await fetch(`https://api.github.com/repos/${REPO}/releases/latest`, { headers: { Accept: "application/vnd.github+json" } });
    if (res.status === 404) { upd.state = "none"; upd.latest = null; }
    else if (!res.ok) throw new Error(res.status === 403 ? "GitHub is limiting requests right now, try later" : "GitHub answered " + res.status);
    else {
      const j = await res.json();
      upd.latest = { tag: j.tag_name || "", name: j.name || j.tag_name || "", notes: j.body || "", url: j.html_url || `https://github.com/${REPO}/releases`, date: j.published_at || "" };
      upd.state = upd.latest.tag && isNewer(upd.latest.tag, upd.current) ? "available" : "uptodate";
    }
  } catch (e) { upd.state = "error"; upd.error = e.message || String(e); console.error("update check failed", e); }
  paintUpdate();
  if (document.querySelector(".settings") && settingsTab === "app") openSettings(); // refresh the status line
}
function updateWanted() { // show the badge unless that version was skipped
  return upd.state === "available" && localStorage.getItem("wachat-update-skip") !== upd.latest.tag;
}
function paintUpdate() {
  const b = $("tb-update");
  b.hidden = !updateWanted();
  if (!b.hidden) b.title = "Update available: " + upd.latest.tag;
}
function openUpdate() {
  const l = upd.latest;
  if (!l) return;
  const notes = l.notes.trim().slice(0, 900) || "No release notes.";
  const go = () => { window.__TAURI__.core.invoke("open_url", { url: l.url }).catch((e) => toast("Could not open the page: " + e)); closeModal(); };
  openModal(h("h2", {}, "Update available"),
    h("p", { class: "dim", style: "margin:0 0 10px" }, `You have ${upd.current}. The latest release is ${l.tag}${l.date ? " (" + new Date(l.date).toLocaleDateString() + ")" : ""}.`),
    h("pre", { class: "relnotes" }, notes),
    h("div", { class: "updbtns" },
      h("button", { type: "button", class: "ghost primary", onclick: go }, "Open the release page"),
      h("button", { type: "button", class: "ghost", onclick: () => { localStorage.setItem("wachat-update-skip", l.tag); paintUpdate(); closeModal(); toast("Skipped " + l.tag); } }, "Skip this version"),
      h("button", { type: "button", class: "ghost", onclick: closeModal }, "Later")));
}
$("tb-update").onclick = openUpdate;
setTimeout(() => checkUpdates(false), 6000);
setInterval(() => checkUpdates(false), 6 * 3600 * 1000);
function updateRow() {
  const s = upd.state, cur = upd.current ? "Version " + upd.current + ". " : "";
  const line = s === "checking" ? "Checking\u2026"
    : s === "available" ? `${cur}${upd.latest.tag} is available.`
    : s === "uptodate" ? `${cur}You are up to date.`
    : s === "none" ? `${cur}No releases have been published yet.`
    : s === "error" ? `${cur}Could not check: ${upd.error}`
    : cur + "Not checked yet.";
  return h("div", { class: "srow" }, h("span", { class: "stx" }, h("b", {}, "WaChat updates"), h("small", {}, line)),
    s === "available" ? h("button", { type: "button", class: "ghost", onclick: openUpdate }, "View") : h("button", { type: "button", class: "ghost", onclick: () => { localStorage.removeItem("wachat-update-skip"); checkUpdates(true); } }, "Check now"));
}
// ---- window controls (custom title bar) ----
(() => {
  const w = window.__TAURI__?.window?.getCurrentWindow?.();
  if (!w) return;
  $("tb-min").onclick = () => w.minimize();
  $("tb-max").onclick = () => w.toggleMaximize();
  $("tb-close").onclick = () => w.close();
  const RESTORE = '<rect x="3.6" y="1.8" width="6.6" height="6.6" rx="1.4"/><path d="M2 4.2v4.6A1.4 1.4 0 0 0 3.4 10.2H8"/>';
  const MAX = '<rect x="2" y="2" width="8" height="8" rx="1.6"/>';
  const sync = async () => {
    const m = await w.isMaximized();
    $("tb-maxi").innerHTML = m ? RESTORE : MAX;
    $("tb-max").title = m ? "Restore" : "Maximize";
    document.documentElement.toggleAttribute("data-maximized", m);
  };
  w.onResized?.(sync);
  sync();
})();
// ---- top bar: back / forward, menu, stories shortcut, your avatar ----
const nav = { stack: [{ t: "home" }], i: 0, busy: false };
function navPaint() {
  $("tb-back").disabled = nav.i <= 0;
  $("tb-fwd").disabled = nav.i >= nav.stack.length - 1;
}
function navNote(e) {
  if (nav.busy) return;
  const cur = nav.stack[nav.i];
  if (cur && cur.t === e.t && cur.jid === e.jid) return;
  nav.stack = nav.stack.slice(0, nav.i + 1);
  nav.stack.push(e);
  if (nav.stack.length > 60) nav.stack.shift();
  nav.i = nav.stack.length - 1;
  navPaint();
}
function navGo(d) {
  const e = nav.stack[nav.i + d];
  if (!e) return;
  nav.i += d;
  nav.busy = true;
  try { if (e.t === "home") goHome(); else openChat(chats.get(e.jid) || chatFor(e.jid)); } finally { nav.busy = false; }
  navPaint();
}
$("tb-back").onclick = () => navGo(-1);
$("tb-fwd").onclick = () => navGo(1);
$("tb-stories").onclick = () => setTab(!storyTab);
$("tb-me").onclick = (e) => { e.stopPropagation(); openMePanel(); };
function openMePanel() {
  const old = document.getElementById("mepop");
  if (old) { old.remove(); return; }
  const phone = [...selfUsers][0] || "";
  const av = h("button", { type: "button", class: "mpav", title: "Change profile picture" }, h("span", { class: "av" }), h("span", { class: "mpcam" }, ico("photo", 20)));
  const avEl = av.firstChild;
  paintAvatar(avEl, { jid: "me", name: selfNameStr || "You" });
  const src = $("tb-me").querySelector("img");
  if (src) { const i = document.createElement("img"); i.src = src.src; i.alt = ""; avEl.style.background = "none"; avEl.replaceChildren(i); }
  const hasPhoto = !!src;
  const pickPhoto = async () => {
    const sel = await window.__TAURI__.dialog.open({ multiple: false, filters: [{ name: "Pictures", extensions: ["jpg", "jpeg", "png", "webp", "gif"] }] });
    if (!sel) return;
    pop.remove();
    toast("Updating profile picture\u2026");
    const r = await call({ cmd: "my_photo", path: [].concat(sel)[0] });
    toast(r.ok ? "Profile picture updated" : "Couldn\u2019t update it: " + r.error);
  };
  av.onclick = pickPhoto;
  const act = (t, fn, cls) => h("button", { type: "button", class: "mpbtn " + (cls || ""), onclick: fn }, t);
  const pop = h("div", { id: "mepop", class: "mepop" },
    h("div", { class: "mphead" }, av, h("div", {}, h("b", {}, selfNameStr || "You"),
      h("small", {}, phone ? "+" + phone : ""),
      h("small", { class: online ? "on" : "" }, online ? "Online" : "Offline"))),
    act("Change profile picture", pickPhoto),
    hasPhoto ? act("Remove profile picture", async () => {
      pop.remove();
      const r = await call({ cmd: "my_photo", path: "" });
      toast(r.ok ? "Profile picture removed" : "Couldn\u2019t remove it: " + r.error);
    }, "danger") : null,
    phone ? act("Copy my number", () => { navigator.clipboard?.writeText("+" + phone); pop.remove(); toast("Number copied"); }) : null,
    AppLock.on ? act("Lock WaChat", () => { pop.remove(); AppLock.lock(); }) : null,
    h("div", { class: "mpsep" }),
    dndRow(), freakRow());
  document.body.appendChild(pop);
  const off = (ev) => { if (!pop.contains(ev.target)) { pop.remove(); document.removeEventListener("pointerdown", off, true); } };
  setTimeout(() => document.addEventListener("pointerdown", off, true), 0);
}
$("tb-me").classList.toggle("dnd", !!prefs.dnd);

const tbmenu = $("tbmenu");
if (document.body && tbmenu.parentNode !== document.body) document.body.appendChild(tbmenu);
$("tb-menu").onclick = (e) => { e.stopPropagation(); tbmenu.hidden = !tbmenu.hidden; };
tbmenu.onclick = (e) => {
  const a = e.target.closest("[data-a]")?.dataset.a;
  if (!a) return;
  tbmenu.hidden = true;
  if (a === "home") goHome(); else if (a === "new") openNewChat(); else if (a === "stories") setTab(true); else if (a === "starred") openStarred(); else if (a === "scheduled") openScheduledList(); else if (a === "settings") openSettings();
};
document.addEventListener("click", (e) => { if (!tbmenu.hidden && !tbmenu.contains(e.target)) tbmenu.hidden = true; });
document.addEventListener("keydown", (e) => { if (e.key === "Escape") tbmenu.hidden = true; });
// Mouse back/forward buttons and Alt+arrows navigate too.
window.addEventListener("mouseup", (e) => { if (e.button === 3) navGo(-1); else if (e.button === 4) navGo(1); });
document.addEventListener("keydown", (e) => { if (e.altKey && e.key === "ArrowLeft") { e.preventDefault(); navGo(-1); } else if (e.altKey && e.key === "ArrowRight") { e.preventDefault(); navGo(1); } });

// Your own profile picture in the corner.
let meJid = "";
async function paintMe() {
  const u = [...selfUsers][0];
  if (!u) return;
  const jid = u + "@s.whatsapp.net";
  if (meJid === jid) return;
  meJid = jid;
  const el = $("tb-me").firstChild;
  paintAvatar(el, { jid, name: selfNameStr || "You" });
  const r = await call({ cmd: "avatar", chat: jid });
  if (r.ok && r.path) { const img = document.createElement("img"); img.src = convertFileSrc(r.path); img.alt = ""; img.draggable = false; el.style.background = "none"; el.replaceChildren(img); }
  else if (r.ok) { el.replaceChildren(); el.style.background = ""; paintAvatar(el, { jid, name: selfNameStr || "You" }); } // photo was removed
}
setInterval(paintMe, 4000); // cheap: returns at once after the first success
// ---- collapsible chat list ----
let sideOpen = true;
function setSide(open, remember = true) {
  sideOpen = open;
  document.documentElement.setAttribute?.("data-side", open ? "on" : "off");
  $("tb-side").title = open ? "Collapse chat list (Ctrl+B)" : "Expand chat list (Ctrl+B)";
  $("tb-side").classList.toggle("active", !open);
  if (remember) try { localStorage.setItem("wachat-side", open ? "on" : "off"); } catch (_) { /* not persisted */ }
}
document.addEventListener("keydown", (e) => { if (e.ctrlKey && !e.shiftKey && !e.altKey && e.key.toLowerCase() === "b") { e.preventDefault(); $("tb-side").click(); } });
const sideWanted = () => (localStorage.getItem?.("wachat-side") || "on") !== "off";
// A small window leaves no room for the list, so it folds up by itself. You can still open it there.
const smallWindow = window.matchMedia("(max-width:720px)");
smallWindow.addEventListener("change", () => setSide(!smallWindow.matches && sideWanted(), false));
setSide(!smallWindow.matches && sideWanted(), false);
$("tb-side").onclick = () => setSide(!sideOpen, !smallWindow.matches);
function findChats() {
  if (!sideOpen) setSide(true, !smallWindow.matches);
  $("search").focus(); $("search").select();
}
$("sb-find").onclick = findChats;
$("hcap").onclick = () => $("ginfo").click();
paintFreak();

// ---- mute, pin, archive and delete chats ----
// The first three are shared with your phone. Deleting is for this app only: the phone keeps the conversation.
const BOX_SVG = '<svg viewBox="0 0 24 24" width="22" height="22" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><rect x="3" y="4" width="18" height="5" rx="1.6"/><path d="M5 9v9a2 2 0 0 0 2 2h10a2 2 0 0 0 2-2V9M10 13h4"/></svg>';
const BACK_SVG = '<svg viewBox="0 0 24 24" width="22" height="22" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M15 5l-7 7 7 7"/></svg>';

// Two pills above the chat list: "Read all" and "Archived" (which turns into "Back" while you are inside it).
function updateChatHead(arch, unread) {
  const ra = $("readall"), ab = $("archbtn");
  if (!ra || !ab) return;
  ra.disabled = !unread;
  ra.classList?.toggle("off", !unread);
  const hasArch = !commView && !chanView && (arch.length > 0 || showArchived);
  ab.hidden = !hasArch;
  ab.classList?.toggle("on", showArchived);
  $("archlbl").textContent = showArchived ? "Back" : "Archived";
  ab.title = showArchived ? "Back to your chats" : `Archived chats (${arch.length})`;
  const n = showArchived ? 0 : arch.reduce((s, c) => s + c.unread, 0), b = $("archbadge");
  b.hidden = !n; b.textContent = n || "";
}
function readAll() {
  let any = false;
  for (const c of chats.values()) if ((c.unread || c.marked) && isChannel(c.jid) === chanView) { any = true; markChatRead(c); }
  if (any) { renderChats(); toast(`All ${chanView ? "channels" : "chats"} marked as read`); }
}
$("readall").onclick = readAll;
$("archbtn").onclick = () => { showArchived = !showArchived; renderChats(); };

async function setArchived(c, on) {
  const r = await call({ cmd: "archive_chat", chat: c.jid, value: on });
  if (!r.ok) return toast("Could not " + (on ? "archive" : "unarchive") + ": " + r.error);
  c.archived = on;
  if (on) c.pinned = 0;
  if (!on && showArchived && !chatsArchivedLeft()) showArchived = false;
  if (on && current === c) goHome();
  renderChats();
  toast(on ? "Chat archived" : "Moved back to your chats");
}
const chatsArchivedLeft = () => [...chats.values()].some((c) => c.archived && c.ts > 0);

async function setPinned(c, on) {
  const r = await call({ cmd: "pin_chat", chat: c.jid, value: on });
  toast(!r.ok ? "Could not " + (on ? "pin" : "unpin") + " it: " + r.error : on ? "Chat pinned" : "Chat unpinned");
}

const mutedText = (c) => (c.muted < 0 ? "Muted" : "Muted until " + eventTime(c.muted));
async function setMuted(c, seconds) { // 0: unmute, negative: until you unmute it
  const r = await call({ cmd: "mute_chat", chat: c.jid, seconds });
  toast(!r.ok ? "Could not " + (seconds ? "mute" : "unmute") + " it: " + r.error : seconds ? mutedText(c) : "Unmuted"); // (the core reported the change before it answered)
}
function askMute(c) {
  const row = (text, seconds) => h("button", { type: "button", class: "irow-accent", onclick: () => { closeModal(); setMuted(c, seconds); } }, text);
  $("modal").classList.remove("full");
  openModal(h("h2", {}, `Mute \u201C${display(c)}\u201D`),
    h("p", { class: "dim", style: "margin:0 0 12px" }, "No sounds or popups for new messages, here and on your phone." + (c.jid.endsWith("@g.us") ? " You still hear about it when someone tags you." : "")),
    iCard(row("8 hours", 8 * 3600), row("1 week", 7 * 86400), row("Always", -1)),
    h("div", { class: "igap" }),
    iCard(h("button", { type: "button", class: "irow-accent", onclick: closeModal }, "Cancel")));
  $("mbox").className = "mbox ios";
}

function askDeleteChat(c) {
  const go = async () => {
    closeModal();
    const r = await call({ cmd: "delete_chat", chat: c.jid });
    if (!r.ok) return toast("Could not delete: " + r.error);
    const wasOpen = current === c;
    c.ts = 0; c.last = ""; c.unread = 0; c.archived = false;
    if (wasOpen) goHome();
    if (drafts.delete(c.jid)) storeDrafts();
    renderChats();
    toast("Chat deleted from this app");
  };
  $("modal").classList.remove("full");
  openModal(h("h2", {}, `Delete \u201C${display(c)}\u201D?`),
    h("p", { class: "dim", style: "margin:0 0 12px" }, "This only removes the chat from WaChat. Your phone keeps the conversation, and the chat comes back here if they message you again."),
    iCard(h("button", { type: "button", class: "irow-danger", onclick: go }, "Delete chat")),
    h("div", { class: "igap" }),
    iCard(h("button", { type: "button", class: "irow-accent", onclick: closeModal }, "Cancel")));
  $("mbox").className = "mbox ios";
}

// The chat's picture at full size (the list only holds small previews).
async function viewPicture(c) {
  toast("Loading picture\u2026");
  try {
    const r = await call({ cmd: "avatar_full", chat: c.jid });
    if (!r.ok) { toast("Couldn't load the picture: " + r.error); return; }
    if (!r.path) { toast("No profile picture to show"); return; }
    $("toast").hidden = true;
    PhotoViewer.open({ items: [{ load: async () => convertFileSrc(r.path), title: display(c) }] });
  } catch (e) { toast(String(e.message || e)); }
}

// Right-click a chat in the list.
let chatMenuEl = null, chatMenuOffs = [];
function closeChatMenu() {
  if (!chatMenuEl) return;
  chatMenuEl.remove(); chatMenuEl = null;
  chatMenuOffs.forEach((f) => f()); chatMenuOffs = [];
  backToInput();
}
function chatMenu(e, c) {
  closeChatMenu();
  const items = [["Media and files", () => openGallery(c)]];
  if (avatarURL.get(c.jid) !== "") items.push(["View profile picture", () => viewPicture(c)]); // "" = known to have none
  if (c.unread || c.marked) items.push(["Mark as read", () => { markChatRead(c); renderChats(); }]);
  else if (!isChannel(c.jid)) items.push(["Mark as unread", () => markUnread(c)]);
  if (isChannel(c.jid)) {
    const muted = !!channelOf(c.jid)?.muted;
    items.push([muted ? "Unmute" : "Mute", () => setChannelMuted(c.jid, !muted)]);
    items.push(["Unfollow", () => unfollowChannel(c.jid), "danger"]);
  } else {
    if (!c.archived) items.push([c.pinned ? "Unpin" : "Pin to top", () => setPinned(c, !c.pinned)]);
    items.push(isMuted(c) ? ["Unmute", () => setMuted(c, 0)] : ["Mute\u2026", () => askMute(c)]);
    items.push([c.archived ? "Unarchive" : "Archive", () => setArchived(c, !c.archived)]);
    items.push(["Lists\u2026", () => askLists(c, e.clientX, e.clientY)], ["Export\u2026", () => askExport(c)]);
    items.push(["Delete chat", () => askDeleteChat(c), "danger"]);
  }
  showMenu(items, e.clientX, e.clientY);
}
// items: [[text, function, css class]]
function showMenu(items, left, top) {
  closeChatMenu();
  const menu = h("div", { class: "cmenu", role: "menu" }, items.map(([t, fn, kind]) =>
    h("button", { type: "button", role: "menuitem", class: kind || "", onclick: () => { closeChatMenu(); fn(); } }, t)));
  document.body.appendChild(menu);
  chatMenuEl = menu;
  const w = menu.offsetWidth || 190, hgt = menu.offsetHeight || 120;
  menu.style.left = Math.max(8, Math.min(left, innerWidth - w - 8)) + "px";
  menu.style.top = Math.max(8, Math.min(top, innerHeight - hgt - 8)) + "px";
  const off = (ev) => { if (!menu.contains(ev.target)) closeChatMenu(); };
  const key = (ev) => { if (ev.key === "Escape") closeChatMenu(); };
  document.addEventListener("pointerdown", off, true);
  document.addEventListener("keydown", key, true);
  window.addEventListener("blur", closeChatMenu);
  chatMenuOffs = [() => document.removeEventListener("pointerdown", off, true), () => document.removeEventListener("keydown", key, true), () => window.removeEventListener("blur", closeChatMenu)];
}

// ---- incoming calls: WaChat cannot take the call (that needs audio and video), but it tells you and lets you decline ----
const ringing = new Map(); // call id -> { el, ring, timer, name }
function endRinging(id) {
  const r = ringing.get(id);
  if (!r) return null;
  ringing.delete(id);
  clearInterval(r.ring); clearTimeout(r.timer);
  r.el.classList.add("out");
  setTimeout(() => r.el.remove(), 220);
  return r;
}
async function onCall(m) {
  if (!prefs.callAlerts) return;
  if (m.state !== "ring") {
    const r = endRinging(m.id);
    // it stopped without being answered or declined here: you missed it
    if (r && m.reason !== "answered" && m.reason !== "rejected" && !r.declined) {
      toast("Missed " + (r.video ? "video" : "voice") + " call from " + r.name);
      if (!(await appActive())) notifyCall(m, "Missed " + (r.video ? "video" : "voice") + " call");
    }
    return;
  }
  if (ringing.has(m.id)) return;
  const c = chatFor(m.chat);
  if (m.name && !c.name) c.name = m.name;
  const name = (m.group ? display(c) : m.name || display(c));
  const kind = m.video ? "video" : "voice";
  const av = h("span", { class: "av" }); paintAvatar(av, c);
  const bar = h("div", { class: "callbar", role: "alert" }, av,
    h("div", { class: "cbtx" }, h("b", {}, (m.group ? "Group " : "Incoming ") + kind + " call"), h("span", {}, name + " \u00B7 answer on your phone")),
    h("button", { type: "button", class: "cbdecl", title: "Decline the call", onclick: async () => {
      const r = ringing.get(m.id); if (r) r.declined = true;
      endRinging(m.id);
      const x = await call({ cmd: "reject_call", to: m.from, msg_id: m.id });
      if (!x.ok) toast("Could not decline: " + x.error);
    } }, ico("hangup", 17), "Decline"),
    h("button", { type: "button", class: "cbx", title: "Dismiss", ariaLabel: "Dismiss", onclick: () => endRinging(m.id) }, ico("close", 16)));
  document.body.appendChild(bar);
  const entry = { el: bar, name, video: !!m.video, declined: false };
  if (!prefs.dnd && prefs.sfx) { Sfx.ring(prefs.sfxVol); entry.ring = setInterval(() => Sfx.ring(prefs.sfxVol), 2600); }
  entry.timer = setTimeout(() => endRinging(m.id), 60000); // a call never rings longer than that
  ringing.set(m.id, entry);
  if (!prefs.dnd && !(await appActive())) notifyCall(m, "Incoming " + kind + " call");
}
function notifyCall(m, text) {
  const c = chatFor(m.chat);
  if (AppLock.locked) return notifyText(c, text);
  const note = { kind: "text", text, is_group: false };
  try {
    if (prefs.notifStyle === "custom") showToast(c, note, { noChat: true }).catch(() => {});
    else window.__TAURI__.core.invoke("notify", { title: m.name || display(c), body: text, chat: c.jid }).catch(() => {});
  } catch (_) { /* a missing popup must not break the call banner */ }
}

// ---- reactions ---------------------------------------------------------------------------------------
const QUICK_REACTIONS = ["\u{1F44D}", "\u2764\uFE0F", "\u{1F602}", "\u{1F62E}", "\u{1F622}", "\u{1F64F}"];

// One chip per emoji with how many people used it; yours is highlighted, and clicking it takes it back.
function rxEl(m) {
  const by = new Map();
  for (const [user, emoji] of Object.entries(m.reactions || {})) {
    if (!by.has(emoji)) by.set(emoji, []);
    by.get(emoji).push(user);
  }
  if (isChannel(m.chat)) return channelRxEl(m);
  if (!by.size) return null;
  const row = h("div", { class: "rx" });
  for (const [emoji, users] of by) {
    const mine = users.includes("me");
    row.append(h("button", {
      type: "button", class: "rxc" + (mine ? " mine" : ""),
      title: users.map((u) => (u === "me" ? "You" : nameOf(u))).join(", "),
      onclick: (e) => { e.stopPropagation(); reactTo(m, mine ? "" : emoji); },
    }, emoji, users.length > 1 ? h("small", {}, String(users.length)) : null));
  }
  return row;
}

// Channels only tell how often an emoji was used, not by whom.
function channelRxEl(m) {
  const mine = m.reactions?.me || "", list = Object.entries(m.rx_counts || {}).filter(([, n]) => n > 0).sort((a, b) => b[1] - a[1]);
  if (mine && !list.some(([e]) => e === mine)) list.push([mine, 1]);
  if (!list.length) return null;
  const can = !!channelOf(m.chat)?.reactions;
  return h("div", { class: "rx" }, list.map(([emoji, n]) => h("button", {
    type: "button", class: "rxc" + (emoji === mine ? " mine" : ""), disabled: !can,
    onclick: (e) => { e.stopPropagation(); reactTo(m, emoji === mine ? "" : emoji); },
  }, emoji, h("small", {}, fmtCount(n)))));
}

// Redraw the reaction chips and poll of one message in place.
function repaintSocial(m) {
  const el = msgEls[curMsgs.indexOf(m)];
  if (!el) return;
  const box = $("msgs"), near = box.scrollHeight - box.scrollTop - box.clientHeight < 80;
  const old = el.querySelector(":scope > .rx"), now = rxEl(m);
  if (old && now) old.replaceWith(now);
  else if (old) old.remove();
  else if (now) el.insertBefore(now, el.querySelector(":scope > .mtime"));
  if (m.kind === "poll") el.querySelector(".poll")?.replaceWith(pollEl(m));
  if (near) { quietScroll(); stickBottom(); }
}

function setReactionLocal(m, user, emoji) {
  const was = m.reactions?.[user] || "";
  if (isChannel(m.chat) && was !== emoji) {
    const n = (m.rx_counts = { ...m.rx_counts });
    if (was) n[was] = Math.max(0, (n[was] || 0) - 1);
    if (emoji) n[emoji] = (n[emoji] || 0) + 1;
  }
  if (emoji) (m.reactions ||= {})[user] = emoji;
  else if (m.reactions) { delete m.reactions[user]; if (!Object.keys(m.reactions).length) delete m.reactions; }
  repaintSocial(m);
}

async function reactTo(m, emoji) {
  if (!m.id || m.pending || String(m.id).startsWith("tmp-")) return;
  const prev = m.reactions?.me || "";
  if (prev === emoji) return;
  setReactionLocal(m, "me", emoji);
  const r = await call({ cmd: "react", chat: m.chat, msg_id: m.id, text: emoji });
  if (!r.ok) { setReactionLocal(m, "me", prev); toast("Could not react: " + r.error); }
}

function onReaction(ev) {
  if (!current || ev.chat !== current.jid) return;
  const m = curMsgs.find((x) => x.id === ev.id);
  if (m) setReactionLocal(m, ev.user, ev.emoji);
}

let rxPick = null;
function closeReactPicker() { if (!rxPick) return; rxPick.remove(); rxPick = null; backToInput(); }
function openReactPicker(m, el) {
  closeReactPicker();
  const mine = m.reactions?.me || "";
  const pick = h("div", { class: "rxpick" }, QUICK_REACTIONS.map((e) => h("button", {
    type: "button", class: "rxp" + (e === mine ? " on" : ""), title: e === mine ? "Remove your reaction" : "React",
    onclick: (ev) => { ev.stopPropagation(); closeReactPicker(); reactTo(m, e === mine ? "" : e); },
  }, e)), h("button", { type: "button", class: "rxp", title: "More emoji", ariaLabel: "More emoji", onclick: (ev) => { ev.stopPropagation(); moreReactions(m, el); } }, ico("plus", 18)));
  document.body.appendChild(pick);
  const r = el.getBoundingClientRect?.() || { left: 0, right: 0, top: 60 };
  const w = pick.offsetWidth || 260, vw = typeof innerWidth === "number" ? innerWidth : 1000;
  pick.style.left = Math.max(8, Math.min(vw - w - 8, m.from_me ? r.right - w : r.left)) + "px";
  pick.style.top = Math.max(8, r.top - 50) + "px";
  rxPick = pick;
}
document.addEventListener("pointerdown", (e) => { if (rxPick && !(e.target.closest && e.target.closest(".rxpick"))) closeReactPicker(); }, true);
document.addEventListener("keydown", (e) => { if (e.key === "Escape" && rxPick) { e.stopPropagation(); closeReactPicker(); } }, true);
$("msgs").addEventListener("scroll", closeReactPicker, { passive: true });

// ---- polls -------------------------------------------------------------------------------------------
function pollEl(m) {
  const opts = m.media?.options || [], votes = m.votes || {}, mine = votes.me || [];
  const voters = Object.keys(votes).length;
  const wrap = h("div", { class: "poll" }, h("div", { class: "pq" }, ico("poll", 16), m.text || "Poll"),
    h("div", { class: "phint" }, m.media?.multi ? "Select one or more" : "Select one"));
  opts.forEach((name, i) => {
    const who = Object.entries(votes).filter(([, v]) => v.includes(i)).map(([u]) => (u === "me" ? "You" : nameOf(u)));
    const on = mine.includes(i), bar = h("b", {});
    bar.style.width = (voters ? Math.round((100 * who.length) / voters) : 0) + "%";
    wrap.append(h("button", {
      type: "button", class: "popt" + (on ? " on" : ""), title: who.join(", ") || "No votes yet",
      onclick: (e) => { e.stopPropagation(); votePoll(m, i); },
    }, h("span", { class: "pchk" }, on ? ico("check", 13) : ""), h("span", { class: "pname" }, name), h("span", { class: "pcnt" }, String(who.length)), h("i", { class: "pbar" }, bar)));
  });
  wrap.append(h("div", { class: "pfoot" }, voters === 1 ? "1 vote" : `${voters} votes`));
  return wrap;
}

function setVotesLocal(m, voter, idx) {
  if (idx.length) (m.votes ||= {})[voter] = idx;
  else if (m.votes) { delete m.votes[voter]; if (!Object.keys(m.votes).length) delete m.votes; }
  repaintSocial(m);
}

async function votePoll(m, i) {
  if (!m.id || String(m.id).startsWith("tmp-")) return;
  if (isChannel(m.chat)) return toast("Vote in channel polls on your phone");
  const mine = m.votes?.me || [];
  const next = m.media?.multi ? (mine.includes(i) ? mine.filter((x) => x !== i) : [...mine, i].sort((a, b) => a - b)) : mine.includes(i) ? [] : [i];
  setVotesLocal(m, "me", next);
  const r = await call({ cmd: "vote_poll", chat: m.chat, msg_id: m.id, options: next.map((k) => m.media.options[k]) });
  if (!r.ok) { setVotesLocal(m, "me", mine); toast("Could not vote: " + r.error); }
}

function onPollVotes(ev) {
  if (!current || ev.chat !== current.jid) return;
  const m = curMsgs.find((x) => x.id === ev.id);
  if (m) setVotesLocal(m, ev.voter, ev.options || []);
}

function openPollModal() {
  if (!current) return;
  const to = current.jid;
  const q = h("input", { class: "pin", placeholder: "Ask a question", maxLength: 255 });
  const list = h("div", { class: "popts" });
  const multi = h("input", { type: "checkbox" });
  const addRow = () => {
    if (list.children.length >= 12) return null;
    const inp = h("input", { class: "pin", placeholder: "Option " + (list.children.length + 1), maxLength: 100 });
    list.append(inp);
    return inp;
  };
  addRow(); addRow();
  const send = async () => {
    const options = [...list.children].map((i) => i.value.trim()).filter(Boolean);
    const text = q.value.trim();
    if (!text) return toast("Write the question first");
    if (new Set(options).size < 2) return toast("A poll needs at least two different options");
    closeModal();
    const r = await call({ cmd: "send_poll", to, text, options, value: multi.checked });
    if (!r.ok) return toast("Could not send the poll: " + r.error);
    playSfx("send");
    if (r.message) onMessage(r.message);
  };
  openModal(h("h2", {}, "Create poll"), q, h("div", { class: "plabel" }, "Options"), list,
    h("button", { type: "button", class: "padd", onclick: () => addRow()?.focus() }, "+ Add option"),
    h("label", { class: "pmulti" }, multi, " Allow more than one answer"),
    h("button", { type: "button", class: "psend", onclick: send }, "Send poll"));
  q.focus();
}

// The paperclip offers files and polls.
let attMenu = null;
function closeAttachMenu() { if (!attMenu) return; attMenu.remove(); attMenu = null; backToInput(); }
function toggleAttachMenu() {
  if (attMenu) return closeAttachMenu();
  const item = (icon, text, fn) => h("button", { type: "button", onclick: () => { closeAttachMenu(); fn(); } }, ico(icon), text);
  attMenu = h("div", { class: "attmenu" },
    item("photo", "Photo or file", async () => attachFiles(await pickFiles({}))),
    item("screenshot", "Screenshot", () => takeScreenshot()),
    item("video", "Video note", () => VideoNote.open()),
    item("place", "Location", openPlace),
    item("person", "Contact", openSendContact),
    item("poll", "Poll", openPollModal),
    item("clock", "Schedule message", openSchedule));
  document.body.appendChild(attMenu);
  const r = $("attach").getBoundingClientRect?.() || { left: 0, top: 0 };
  attMenu.style.left = r.left + "px";
  attMenu.style.bottom = ((typeof innerHeight === "number" ? innerHeight : 700) - r.top + 8) + "px";
}
document.addEventListener("pointerdown", (e) => { if (attMenu && !(e.target.closest && (e.target.closest(".attmenu") || e.target.closest("#attach")))) closeAttachMenu(); }, true);
document.addEventListener("keydown", (e) => { if (e.key === "Escape") closeAttachMenu(); });

// ---- search inside the open chat ---------------------------------------------------------------------
let csHits = [], csPos = -1, csQuery = "", csTimer = 0, csSeq = 0; // hits are newest first
function csCount() {
  $("cscount").textContent = !csQuery ? "" : csHits.length ? `${csPos + 1} of ${csHits.length}` : "No results";
}
function clearMarks() {
  for (const mk of [...($("msgs").querySelectorAll?.("mark.csm") || [])]) mk.replaceWith(document.createTextNode(mk.textContent));
  $("msgs").normalize?.();
}
function markText(el, q) {
  if (!document.createTreeWalker || !q) return;
  const low = q.toLowerCase(), walker = document.createTreeWalker(el, 4), nodes = [];
  while (walker.nextNode()) nodes.push(walker.currentNode);
  for (const n of nodes) {
    if (n.parentElement?.closest(".mtime,.tick,.mact,.quote,.s,.rx,.fwd,.mcbtns,.mcbtn")) continue;
    const t = n.nodeValue, lt = t.toLowerCase();
    let pos = lt.indexOf(low);
    if (pos < 0) continue;
    const frag = document.createDocumentFragment();
    let from = 0;
    while (pos >= 0) {
      frag.append(t.slice(from, pos));
      const mk = document.createElement("mark"); mk.className = "csm"; mk.textContent = t.slice(pos, pos + q.length);
      frag.append(mk);
      from = pos + q.length; pos = lt.indexOf(low, from);
    }
    frag.append(t.slice(from));
    n.replaceWith(frag);
  }
}
async function csJump(pos) {
  const hit = csHits[pos], c = current;
  if (!hit || !c) return;
  csPos = pos; csCount();
  await showMessage(c, hit.id, () => csHits[pos] === hit, (el) => { clearMarks(); markText(el, csQuery); });
}
// Scroll the open chat to a message, loading older ones until it is there.
async function showMessage(c, id, wanted = () => true, found = null) {
  for (let guard = 0; !curMsgs.some((x) => x.id === id) && !cacheDone.has(c.jid) && guard < 300 && current === c; guard++) await loadOlderCached(500);
  if (current !== c || !wanted()) return;
  const i = curMsgs.findIndex((x) => x.id === id);
  let el = msgEls[i];
  if (!el) return toast("That message is no longer in this chat");
  found?.(el);
  if (el.classList.contains("albm")) el = [...msgEls].slice(i).find((x) => x.classList.contains("album")) || el; // a photo in the grid of a later one
  const box = $("msgs"), er = el.getBoundingClientRect?.(), br = box.getBoundingClientRect?.();
  if (er && br) {
    const by = er.top - br.top - (br.height - er.height) / 2;
    // Gliding past hundreds of messages would take longer than the flash that shows which one it is.
    box.scrollTo?.({ top: Math.max(0, box.scrollTop + by), behavior: Math.abs(by) > 3 * br.height ? "auto" : "smooth" });
  }
  el.classList.remove("flash"); void el.offsetWidth; el.classList.add("flash");
}
async function csRun(target) { // target: a hit to start at, instead of the newest one
  const q = $("csq").value.trim(), c = current, seq = ++csSeq;
  csQuery = q; csHits = []; csPos = -1; clearMarks();
  if (!q || !c) return csCount();
  const r = await call({ cmd: "search_msgs", chat: c.jid, query: q });
  if (seq !== csSeq || current !== c) return;
  csHits = r.ok ? r.hits || [] : [];
  let at = target ? csHits.findIndex((x) => x.id === target.id) : 0;
  if (at < 0) at = csHits.push({ id: target.id, ts: target.ts }) - 1; // further back than the hits the core sends
  csCount();
  if (csHits.length) csJump(at);
}
function csStep(dir) { // dir 1: further back in time
  if (!csHits.length) return;
  csJump((csPos + dir + csHits.length) % csHits.length);
}
function openChatSearch() {
  if (!current) return;
  $("csbar").hidden = false;
  $("csq").focus(); $("csq").select?.();
}
function closeChatSearch() {
  if ($("csbar").hidden) return;
  $("csbar").hidden = true;
  $("csq").value = ""; csQuery = ""; csHits = []; csPos = -1; csSeq++; clearTimeout(csTimer);
  csCount(); clearMarks();
  backToInput();
}
$("csbtn").onclick = () => ($("csbar").hidden ? openChatSearch() : closeChatSearch());
$("csx").onclick = closeChatSearch;
$("csup").onclick = () => csStep(1);
$("csdown").onclick = () => csStep(-1);
$("csq").oninput = () => { clearTimeout(csTimer); csTimer = setTimeout(() => csRun(), 200); };
$("csq").onkeydown = (e) => {
  if (e.key === "Escape") { e.preventDefault(); closeChatSearch(); }
  else if (e.key === "Enter") { e.preventDefault(); if (csQuery === $("csq").value.trim()) csStep(e.shiftKey ? -1 : 1); else { clearTimeout(csTimer); csRun(); } }
};
document.addEventListener("keydown", (e) => { if (e.ctrlKey && !e.shiftKey && !e.altKey && e.key.toLowerCase() === "f" && current) { e.preventDefault(); openChatSearch(); } });