"use strict";
// Reading a chat: text formatting, day lines and the "unread" line, the button to the newest message, pinned messages,
// and the emoji picker. Loaded after app.js and uses its functions.

// ---- text formatting, the way WhatsApp writes it: *bold* _italic_ ~strike~ `code` ```block``` "> quote" "- list" --------
// A web address is matched first, so that the _ and * inside one stay what they are.
const INLINE = /(\bhttps?:\/\/\S+|\bwww\.\S+)|`([^`\n]+)`|(?<![\p{L}\p{N}])([*_~])(?=\S)((?!\3).*?\S|(?!\3)\S)\3(?![\p{L}\p{N}])/gu;
const FORMAT_TAG = { "*": "b", _: "i", "~": "s" };
const mayFormat = (t) => /[*_~`]|^\s*(>|[-*]) /m.test(t);

// leaf(frag, text) puts plain text into frag (with its links and tags).
function inlineInto(frag, text, leaf) {
  let last = 0;
  for (const x of text.matchAll(INLINE)) {
    if (x[1]) continue;
    if (x.index > last) leaf(frag, text.slice(last, x.index));
    const e = document.createElement(x[2] ? "code" : FORMAT_TAG[x[3]]);
    if (x[2]) e.textContent = x[2]; else inlineInto(e, x[4], leaf);
    frag.append(e);
    last = x.index + x[0].length;
  }
  if (last < text.length) leaf(frag, text.slice(last));
}
function formatInto(frag, text, leaf) {
  if (!mayFormat(text)) return leaf(frag, text);
  const parts = text.split(/```([\s\S]+?)```/); // odd ones are code blocks
  parts.forEach((part, i) => {
    if (i % 2) return frag.append(h("pre", {}, part.replace(/^\n|\n$/g, "")));
    if (i) part = part.replace(/^\n/, "");
    if (i < parts.length - 1) part = part.replace(/\n$/, "");
    let block = true, quote = null, first = true; // block: what is before this line ends the line by itself
    if (!part) return;
    for (const line of part.split("\n")) {
      const q = /^> ?(?=\S)(.*)$/.exec(line), li = /^\s*[-*] (?=\S)(.*)$/.exec(line);
      if (q) {
        if (quote) quote.append("\n"); else frag.append(quote = h("blockquote", {}));
        inlineInto(quote, q[1], leaf);
        block = true;
      } else if (li) {
        const e = h("div", { class: "fli" }); inlineInto(e, li[1], leaf); frag.append(e);
        block = true;
      } else {
        if (!block && !first) frag.append("\n");
        inlineInto(frag, line, leaf);
        block = false;
      }
      if (!q) quote = null;
      first = false;
    }
  });
}
// The same text without the signs, for one-line previews.
function plainText(text) {
  if (!mayFormat(text)) return text;
  const bare = (t) => t.replace(INLINE, (all, url, code, sign, inner) => (url ? all : code || bare(inner)));
  return bare(text.replace(/```([\s\S]+?)```/g, "$1").replace(/^> ?(?=\S)/gm, "").replace(/^(\s*)[-*] (?=\S)/gm, "$1\u2022 "));
}
// Ctrl+B, Ctrl+I and Ctrl+Shift+X put the signs around selected text. Without a selection Ctrl+B folds the chat list, as ever.
$("input").addEventListener("keydown", (e) => {
  const sign = !e.ctrlKey || e.altKey ? "" : e.shiftKey ? { x: "~" }[e.key.toLowerCase()] : { b: "*", i: "_" }[e.key.toLowerCase()];
  const i = $("input"), from = i.selectionStart, to = i.selectionEnd;
  if (!sign || from === to) return;
  e.preventDefault(); e.stopPropagation();
  const text = i.value.slice(from, to), inner = text.trim(), lead = text.length - text.trimStart().length;
  if (!inner) return;
  const on = inner.length > 2 && inner[0] === sign && inner.at(-1) === sign; // already has them: take them away
  const next = on ? inner.slice(1, -1) : sign + inner + sign;
  i.setRangeText(next, from + lead, from + lead + inner.length);
  i.setSelectionRange(from + lead, from + lead + next.length);
  i.dispatchEvent(new Event("input", { bubbles: true }));
});

// ---- day lines and the "unread" line -------------------------------------------------------------------
let unreadSeen = false; // you have looked at the chat since: the next message that waits starts a new line
let unreadFrom = null, unreadN = 0; // id of the first message that was unread when you opened the chat, and how many there were
function dayName(ts) {
  const d = new Date(ts * 1000), now = new Date(), y = new Date(); y.setDate(now.getDate() - 1);
  if (d.toDateString() === now.toDateString()) return "Today";
  if (d.toDateString() === y.toDateString()) return "Yesterday";
  const days = (now - d) / 86400e3;
  return d.toLocaleDateString([], days > 0 && days < 6 ? { weekday: "long" } : { weekday: "short", day: "numeric", month: "long", ...(d.getFullYear() === now.getFullYear() ? {} : { year: "numeric" }) });
}
// Puts the lines where they belong. They are not messages: msgEls does not count them.
function paintMarks() {
  const box = $("msgs"), old = new Map([...box.querySelectorAll(":scope > .mark")].map((e) => [e.dataset.k, e]));
  let day = "";
  const put = (key, text, cls, before) => {
    const e = old.get(key) || h("div", { class: "mark " + cls }, h("span", {}));
    old.delete(key);
    e.dataset.k = key;
    if (e.firstChild.textContent !== text) e.firstChild.textContent = text;
    return e.nextSibling === before ? e : (box.insertBefore(e, before), e);
  };
  for (let i = curMsgs.length - 1; i >= 0; i--) { // from below, so that what a line goes in front of is in place already
    const m = curMsgs[i], el = msgEls[i];
    if (!el || !m.ts) continue;
    let at = el;
    if (m.id && m.id === unreadFrom) at = put("unread", unreadN === 1 ? "1 unread message" : `${unreadN} unread messages`, "unread", el);
    day = m._day ||= new Date(m.ts * 1000).toDateString();
    const prev = curMsgs[i - 1];
    if (prev && (prev._day ||= new Date(prev.ts * 1000).toDateString()) === day) continue;
    put("d" + day, dayName(m.ts), "day", at);
  }
  for (const e of old.values()) e.remove();
}
// Called when a chat was opened with n unread messages.
function markUnreadFrom(n) {
  unreadFrom = null; unreadN = n;
  for (let i = curMsgs.length - 1, left = n; i >= 0 && left > 0; i--) if (!curMsgs[i].from_me) { unreadFrom = curMsgs[i].id; left--; }
}
// Show the first unread message, unless all of them fit on the screen anyway.
function scrollToUnread() {
  const line = $("msgs").querySelector(":scope > .mark.unread"), box = $("msgs");
  if (!line) return;
  const top = line.getBoundingClientRect().top - box.getBoundingClientRect().top - 76; // clear of the header
  if (top < 0) box.scrollTop += top;
  belowSeen();
}
setInterval(() => { if (current && !document.hidden) paintMarks(); }, 60000); // "Today" becomes "Yesterday" at midnight

// ---- the button to the newest message ------------------------------------------------------------------
let newBelow = 0; // messages that came in while you were reading further up
function belowSeen() {
  const box = $("msgs"), far = box.scrollHeight - box.scrollTop - box.clientHeight;
  if (far < 40) newBelow = 0;
  const b = $("jump"), on = far > 300 || (newBelow > 0 && far > 40);
  if (b.hidden === on) b.hidden = !on;
  const n = $("jumpn"); n.hidden = !newBelow; n.textContent = newBelow > 99 ? "99+" : newBelow || "";
}
$("msgs").addEventListener("scroll", belowSeen, { passive: true });
$("jump").onclick = () => {
  const box = $("msgs"), far = box.scrollHeight - box.scrollTop - box.clientHeight;
  box.scrollTo({ top: box.scrollHeight, behavior: calm() || far > 4 * box.clientHeight ? "auto" : "smooth" });
  $("input").focus();
};

// ---- messages pinned in the chat -----------------------------------------------------------------------
let pins = [], pinAt = 0; // last pinned first
const isPinned = (m) => pins.some((p) => p.id === m.id);
async function loadPins(c) {
  const r = isChannel(c.jid) ? { ok: true, messages: [] } : await call({ cmd: "pinned_msgs", chat: c.jid });
  if (current !== c || !r.ok) return;
  pins = r.messages || []; pinAt = 0;
  paintPins();
}
function paintPins() {
  const bar = $("pinbar"), p = pins[pinAt];
  bar.hidden = !p;
  for (const m of curMsgs) { const s = msgEls[curMsgs.indexOf(m)]?.querySelector(".a-pin span"); if (s) s.textContent = isPinned(m) ? "Unpin" : "Pin"; }
  if (!p) return;
  $("pintext").replaceChildren(h("b", {}, pins.length > 1 ? `Pinned ${pinAt + 1} of ${pins.length}` : "Pinned"), h("span", {}, previewLine(label(p) || "Message")));
}
// A click goes to the message; the next one goes to the one pinned before it.
$("pintext").onclick = () => {
  const p = pins[pinAt];
  if (!p || !current) return;
  showMessage(current, p.id);
  if (pins.length > 1) { pinAt = (pinAt + 1) % pins.length; paintPins(); }
};
$("pinx").onclick = (e) => { const p = pins[pinAt]; if (p) popMenu(e.currentTarget, [["Unpin for everyone", () => setPin(p, 0)]]); };
async function setPin(m, seconds) {
  const r = await call({ cmd: "pin_msg", chat: m.chat, msg_id: m.id, seconds });
  toast(r.ok ? (seconds ? "Pinned for everyone in this chat" : "Unpinned") : "Could not change the pin: " + r.error);
}
function togglePin(m) {
  if (isPinned(m)) return setPin(m, 0);
  const row = (text, days) => h("button", { type: "button", class: "irow-accent", onclick: () => { closeModal(); setPin(m, days * 86400); } }, text);
  openModal(h("h2", {}, "Pin this message"), h("p", { class: "dim", style: "margin:0 0 12px" }, "Everyone in the chat sees it at the top." + (pins.length > 2 ? " It takes the place of the one pinned longest ago." : "")),
    iCard(row("24 hours", 1), row("7 days", 7), row("30 days", 30)), h("div", { class: "igap" }), iCard(h("button", { type: "button", class: "irow-accent", onclick: closeModal }, "Cancel")));
  $("mbox").className = "mbox ios";
}

// ---- marking a chat as unread: a reminder, also on your phone ------------------------------------------
async function markUnread(c) {
  if (current === c) goHome(); // looking at it would mark it read again
  const r = await call({ cmd: "mark_unread", chat: c.jid });
  if (!r.ok) return toast("Could not mark it: " + r.error);
  c.marked = true; renderChats();
}
function markChatRead(c) {
  const any = c.unread || c.marked;
  c.unread = 0; c.marked = false;
  call({ cmd: "read", chat: c.jid });
  return any;
}

// ---- emoji ---------------------------------------------------------------------------------------------
const RECENT_KEY = "wachat-emoji", RECENT_MAX = 32;
let recentEmoji = [];
try { recentEmoji = JSON.parse(localStorage.getItem(RECENT_KEY) || "[]").filter((x) => typeof x === "string"); } catch (_) { /* none yet */ }
function usedEmoji(e) {
  recentEmoji = [e, ...recentEmoji.filter((x) => x !== e)].slice(0, RECENT_MAX);
  try { localStorage.setItem(RECENT_KEY, JSON.stringify(recentEmoji)); } catch (_) { /* not persisted */ }
}
let emojiList = null; // [[group, [[emoji, name], ...]], ...], read from emojidata.js when first needed
const emojiGroups = () => emojiList ||= Object.entries(EMOJI).map(([g, text]) => [g, text.split("\n").map((l) => { const i = l.indexOf(" "); return [l.slice(0, i), l.slice(i + 1)]; })]);

// A search field, the groups and the emoji themselves. pick(emoji) is called for every one you choose.
function emojiPanel(pick) {
  const q = h("input", { type: "search", class: "emq", placeholder: "Search emoji", autocomplete: "off", spellcheck: false });
  const grid = h("div", { class: "emgrid" }), tabs = h("div", { class: "emtabs" });
  const tile = ([e, name]) => h("button", { type: "button", class: "em", title: name }, toned(e));
  const hand = h("button", { type: "button", class: "em emtone", title: "Skin tone", ariaLabel: "Skin tone", onclick: () => {
    tabs.hidden = false;
    tabs.replaceChildren(...TONES.map((_, i) => h("button", { type: "button", class: "em", onclick: () => { setPref("emojiTone", i); fill(); } }, toned("\u270B", i))));
  } });
  const fill = () => {
    const words = q.value.trim().toLowerCase().split(/\s+/).filter(Boolean), groups = emojiGroups();
    tabs.hidden = !!words.length; hand.textContent = toned("\u270B");
    if (words.length) {
      const hits = groups.flatMap(([, l]) => l).filter(([, n]) => words.every((w) => n.includes(w))).slice(0, 200);
      return grid.replaceChildren(...(hits.length ? hits.map(tile) : [h("div", { class: "cnote" }, "No emoji found")]));
    }
    const names = new Map(groups.flatMap(([, l]) => l)), all = recentEmoji.length ? [["Recent", recentEmoji.map((e) => [e, names.get(e) || ""])], ...groups] : groups;
    grid.replaceChildren(...all.map(([g, l]) => h("section", {}, h("h4", {}, g), l.map(tile)))); // (sections off screen are not laid out, see .emgrid)
    tabs.replaceChildren(...all.map(([g, l], i) => h("button", { type: "button", class: "em", title: g, onclick: () => grid.children[i].scrollIntoView({ block: "start" }) }, g === "Recent" ? ico("clock", 16) : l[0][0])));
  };
  grid.onclick = (e) => { const b = e.target.closest(".em"); if (b) { usedEmoji(b.textContent); pick(b.textContent); } };
  q.oninput = fill;
  q.onkeydown = (e) => { if (e.key === "Enter") { e.preventDefault(); grid.querySelector(".em")?.click(); } };
  fill();
  const el = h("div", { class: "empanel" }, h("div", { class: "emtop" }, q, hand), tabs, grid);
  el.refresh = fill; el.focusSearch = () => q.focus({ preventScroll: true });
  return el;
}
// In the panel beside the message field: puts the emoji where the cursor is, and stays open for more.
function insertEmoji(e) {
  const i = $("input");
  if (i.disabled) return;
  i.setRangeText(e, i.selectionStart, i.selectionEnd, "end");
  i.dispatchEvent(new Event("input", { bubbles: true }));
}
let composerEmoji = null;
function openEmojiTab() {
  setPanelTab("emoji");
  if (composerEmoji) composerEmoji.refresh(); else $("emojipane").replaceChildren(composerEmoji = emojiPanel(insertEmoji));
  composerEmoji.focusSearch();
}
$("tabemoji").onclick = openEmojiTab;
// Any emoji as a reaction: takes the place of the short row.
function moreReactions(m, near) {
  closeReactPicker();
  const panel = emojiPanel((e) => { closeReactPicker(); reactTo(m, e); });
  const pop = h("div", { class: "rxpick rxmore" }, panel);
  document.body.appendChild(pop);
  const r = near.getBoundingClientRect(), w = pop.offsetWidth, hh = pop.offsetHeight;
  pop.style.left = Math.max(8, Math.min(innerWidth - w - 8, m.from_me ? r.right - w : r.left)) + "px";
  pop.style.top = Math.max(8, Math.min(innerHeight - hh - 8, Math.max(54, r.top - 50))) + "px"; // (54: clear of the window buttons, if there is room)
  rxPick = pop;
  panel.focusSearch();
}

// ---- storage: what downloaded media takes up, chat by chat (a tab of the settings) -----------------------
function storagePage() {
  const box = h("div", { class: "asis" }, h("div", { class: "cnote" }, "Counting\u2026"));
  const clear = async (req, what) => {
    if (!confirm(`Delete the downloaded media of ${what} from this computer?\n\nMessages and starred media stay. WhatsApp keeps files only for a while, so older ones may not download again.`)) return;
    const r = await call({ cmd: "clear_storage", ...req });
    if (!r.ok) return toast("Could not clear it: " + r.error);
    for (const k of [...mediaCache.keys()]) if (req.value || k.split("|")[1] === req.chat) mediaCache.delete(k); // their files are gone
    toast(`Freed ${fmtBytes(r.bytes)}`);
    refreshHomeStats(); load();
  };
  const load = async () => {
    const r = await call({ cmd: "storage" });
    if (!box.isConnected) return;
    if (!r.ok) return box.replaceChildren(h("div", { class: "cnote" }, "Could not read the storage: " + r.error));
    const list = r.chats || [], total = list.reduce((n, x) => n + x.bytes, 0), files = list.reduce((n, x) => n + x.files, 0);
    const count = (n) => `${n} file${n === 1 ? "" : "s"}`;
    const name = (x) => (!x.chat ? "Other files" : x.chat === STATUS ? "Stories" : isChannel(x.chat) ? channelOf(x.chat)?.name || "Channel" : display(chatFor(x.chat)));
    box.replaceChildren(infoSec("Downloaded media"),
      iCard(actRow(fmtBytes(total), `${count(files)} on this computer. At 1 GB the oldest are removed by themselves.`, total ? pillBtn("Clear all\u2026", () => clear({ value: true }, "all chats"), "danger") : null)),
      ...(list.length ? [infoSec("By chat"), iCard(list.map((x) => {
        const bar = h("i", {}); bar.style.width = Math.max(1, Math.round((100 * x.bytes) / list[0].bytes)) + "%";
        return h("div", { class: "irow strow" }, h("span", { class: "stx" }, h("b", {}, name(x)), h("small", {}, `${fmtBytes(x.bytes)} \u00B7 ${count(x.files)}`), h("span", { class: "stbar" }, bar)),
          x.chat && x.chat !== STATUS && !isChannel(x.chat) ? pillBtn("Show", () => openGallery(chatFor(x.chat)), "ghost") : null, pillBtn("Clear\u2026", () => clear({ chat: x.chat }, `\u201C${name(x)}\u201D`), "ghost"));
      }))] : []));
  };
  setTimeout(load, 0); // (the page is put on the screen after this returns)
  return [box];
}

// ---- the message field is where you type ----------------------------------------------------------------
const TYPING_IN = "input:not([type=checkbox],[type=range],[type=color],[type=file]),textarea,select,[contenteditable]";
// Something that has the keyboard for itself is open.
const covered = () => AppLock.locked || !$("modal").hidden || !$("rcpt").hidden || !$("stickers").hidden || storyTab || !!document.querySelector(".lb,.ed,.batch,.sview,.cmenu,.attmenu,.rxpick,#mepop,#tbmenu:not([hidden])");
// Called when a panel, page or menu closes: the cursor goes back to the message field, unless you went to another field.
let backTimer = 0;
function backToInput() {
  clearTimeout(backTimer);
  backTimer = setTimeout(() => {
    const at = document.activeElement, i = $("input");
    if (!current || i.disabled || i.hidden || covered() || at === i || (at?.matches(TYPING_IN) && at.offsetWidth)) return;
    i.focus({ preventScroll: true });
  }, 0);
}
// And if the cursor is nowhere, typing starts a message anyway.
document.addEventListener("keydown", (e) => {
  const at = document.activeElement, i = $("input");
  if (e.key.length !== 1 || e.ctrlKey || e.altKey || e.metaKey || e.isComposing || e.defaultPrevented || !current || i.disabled || covered()) return;
  if (at?.matches(TYPING_IN) || (e.key === " " && at?.matches("button,a,[role=button]"))) return;
  i.focus({ preventScroll: true }); // the character itself lands there
});
