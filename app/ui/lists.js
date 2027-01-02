"use strict";
// The chat list: filters (Unread, Groups and lists of your own), and exporting a chat to a file. The lists are kept on
// this computer only. Uses functions of app.js and extras.js.

// ---- filters ----------------------------------------------------------------------------------------------
let chatFilter = "all"; // "all", "unread", "groups" or the id of a list
const myLists = () => prefs.chatLists; // [{ id, name, jids }]
const inFilter = (c) => chatFilter === "all" || (chatFilter === "unread" ? c.unread > 0 || c.marked || c === current // (the one you are reading does not vanish under your hands)
  : chatFilter === "groups" ? c.jid.endsWith("@g.us") : !!myLists().find((l) => l.id === chatFilter)?.jids.includes(c.jid));

function setFilter(id) {
  chatFilter = chatFilter === id ? "all" : id;
  renderChats();
  $("chats").scrollTop = 0;
}
function paintFilters(shown) {
  const bar = $("filters");
  bar.hidden = !shown;
  if (!shown) return;
  if (!["all", "unread", "groups"].includes(chatFilter) && !myLists().some((l) => l.id === chatFilter)) chatFilter = "all";
  const key = JSON.stringify([chatFilter, myLists().map((l) => [l.id, l.name])]);
  if (bar.dataset.key === key) return; // nothing to redraw: the list itself is drawn a lot
  bar.dataset.key = key;
  const chip = (id, name, menu) => h("button", { type: "button", class: "fchip" + (id === chatFilter ? " on" : ""), title: menu ? name + " (right-click to change)" : name, onclick: () => setFilter(id), oncontextmenu: menu || null }, name);
  bar.replaceChildren(chip("all", "All"), chip("unread", "Unread"), chip("groups", "Groups"),
    ...myLists().map((l) => chip(l.id, l.name, (e) => { e.preventDefault(); showMenu([["Choose chats\u2026", () => editList(l)], ["Delete list", () => deleteList(l), "danger"]], e.clientX, e.clientY); })),
    h("button", { type: "button", class: "fchip", title: "New list", ariaLabel: "New list", onclick: () => editList(null) }, ico("plus", 14)));
}
// What an empty result says, or nothing.
const filterNote = () => (chatFilter === "unread" ? "Nothing unread. Well done." : chatFilter === "groups" ? "No groups here." : chatFilter === "all" ? "" : "No chats in this list yet. Right-click its name to choose some.");

const saveLists = (next) => { setPref("chatLists", next); renderChats(); };
function deleteList(l) {
  if (confirm(`Delete the list \u201C${l.name}\u201D? The chats in it stay.`)) saveLists(myLists().filter((x) => x.id !== l.id));
}
// Name a list and choose its chats. first: a chat to start a new list with.
function editList(l, first) {
  if (l) l = myLists().find((x) => x.id === l.id) || l; // as it is now: every change makes a new one
  const jids = new Set(l ? l.jids : first ? [first.jid] : []);
  const name = h("input", { type: "text", class: "pin", placeholder: "Name, such as Family or Work", maxLength: 24, value: l?.name || "" });
  const q = h("input", { type: "text", class: "pin", placeholder: "Search chats", autocomplete: "off" }), list = h("div", { class: "mlist fwlist" });
  const paint = () => {
    const t = q.value.trim().toLowerCase();
    const found = [...chats.values()].filter((c) => !isChannel(c.jid) && (c.ts > 0 || jids.has(c.jid)) && (!t || display(c).toLowerCase().includes(t))).sort((a, b) => jids.has(b.jid) - jids.has(a.jid) || byRecent(a, b)).slice(0, 80);
    list.replaceChildren(...found.map((c) => {
      const av = h("span", { class: "av" }); paintAvatar(av, c);
      const row = h("button", { type: "button", class: "mitem" + (jids.has(c.jid) ? " on" : ""), onclick: () => { if (!jids.delete(c.jid)) jids.add(c.jid); row.classList.toggle("on", jids.has(c.jid)); } }, av, h("span", { class: "nm" }, display(c)), h("span", { class: "fwchk" }, ico("check", 13)));
      return row;
    }));
  };
  q.oninput = paint;
  const save = () => {
    const n = name.value.trim();
    if (!n) { name.focus(); return toast("Give the list a name"); }
    if (myLists().some((x) => x.id !== l?.id && x.name.toLowerCase() === n.toLowerCase())) return toast("There is a list with that name already");
    const next = { id: l?.id || "l" + Date.now(), name: n, jids: [...jids] };
    closeModal();
    if (!l) chatFilter = next.id;
    saveLists(l ? myLists().map((x) => (x.id === l.id ? next : x)) : [...myLists(), next]);
  };
  name.onkeydown = (e) => { if (e.key === "Enter") save(); };
  openModal(h("h2", {}, l ? "Change list" : "New list"), name, q, list, h("button", { type: "button", class: "psend", onclick: save }, "Save"));
  paint(); name.focus();
}
// From the menu of a chat: put it in lists or take it out.
function askLists(c, x, y) {
  if (!myLists().length) return editList(null, c);
  showMenu([...myLists().map((l) => [l.jids.includes(c.jid) ? `Remove from ${l.name}` : `Add to ${l.name}`, () => {
    saveLists(myLists().map((k) => (k.id !== l.id ? k : { ...k, jids: k.jids.includes(c.jid) ? k.jids.filter((j) => j !== c.jid) : [...k.jids, c.jid] })));
  }]), ["New list\u2026", () => editList(null, c)]], x, y);
}
// A chat got another address (see chats_merged).
function moveInLists(from, to) {
  if (myLists().some((l) => l.jids.includes(from))) saveLists(myLists().map((l) => ({ ...l, jids: [...new Set(l.jids.map((j) => (j === from ? to : j)))] })));
}

// ---- export -------------------------------------------------------------------------------------------------
function askExport(c) {
  const go = async (format) => {
    closeModal();
    const name = display(c).replace(/[<>:"/\\|?*\u0000-\u001F]/g, " ").replace(/\s+/g, " ").trim().replace(/[. ]+$/, "").slice(0, 80) || "chat";
    const path = await window.__TAURI__.dialog.save({ defaultPath: `WaChat - ${name}.${format}`, filters: [format === "html" ? { name: "Web page", extensions: ["html"] } : { name: "Text", extensions: ["txt"] }] });
    if (!path) return;
    toast("Exporting\u2026");
    const r = await call({ cmd: "export_chat", chat: c.jid, path, key: format });
    if (!r.ok) return toast("Could not export it: " + r.error);
    const { messages, files, missing } = r.result, n = (k, w) => `${k} ${w}${k === 1 ? "" : "s"}`;
    toast(`Exported ${n(messages, "message")}${files ? ` and ${n(files, "file")}` : ""}${format === "html" && missing ? `. ${n(missing, "file")} not on this computer ${missing === 1 ? "was" : "were"} left out` : ""}`);
  };
  const row = (t, format) => h("button", { type: "button", class: "irow-accent", onclick: () => go(format) }, t);
  openModal(h("h2", {}, `Export \u201C${display(c)}\u201D`),
    h("p", { class: "dim", style: "margin:0 0 12px" }, "Saves the messages that are on this computer. A web page also gets the downloaded photos and files, in a folder beside it. The export is not protected: anyone with the file can read it."),
    iCard(row("Web page with photos", "html"), row("Text only", "txt")), h("div", { class: "igap" }), iCard(h("button", { type: "button", class: "irow-accent", onclick: closeModal }, "Cancel")));
  $("mbox").className = "mbox ios";
}
