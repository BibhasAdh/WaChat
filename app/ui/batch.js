"use strict";
// Several photos and videos at once: look through them, put them in order, edit them and write captions before they go
// out. Uses functions of app.js and extras.js.
const PhotoBatch = (() => {
  const MAX = 30;
  const PLAYABLE = /\.(mp4|mov|webm|m4v)$/i, PICTURE = /\.(jpe?g|png|webp|gif)$/i;
  const fits = (path) => PICTURE.test(path) || PLAYABLE.test(path);
  let add = null; // adds files to the one that is open

  // again: items that could not be sent, with what you did to them.
  function open(paths, chat, again = []) {
    if (add) return add(paths);
    let items = [], at = 0, held = null; // item: { path, name, video, blob, url, edited, caption, tile }
    const btn = (text, onclick, cls = "", title = "") => h("button", { type: "button", class: "ipill " + cls, title, onclick }, text);
    const title = h("b", {}), go = btn("Send", send);
    const stage = h("div", { class: "bastage" }), strip = h("div", { class: "bastrip" });
    const cap = h("input", { type: "text", class: "pin", placeholder: "Add a caption to this one", maxLength: 1000, oninput: () => { if (items[at]) items[at].caption = cap.value; } });
    const edit = btn("Edit", editOne, "ghost", "Crop, draw or write on it");
    const once = btn([ico("once", 16), "Once"], () => { const it = items[at]; it.once = !it.once; paint(); }, "ghost", "For one-time viewing");
    const more = h("button", { type: "button", class: "batile badd", title: "Add more", ariaLabel: "Add more", onclick: async () => add?.(await pickFiles({ filters: [{ name: "Photos and videos", extensions: ["jpg", "jpeg", "png", "webp", "gif", "mp4", "mov", "webm", "m4v"] }] })) }, ico("plus"));
    const note = h("div", { class: "toast lbnote", hidden: true });
    const root = h("div", { class: "batch", tabIndex: -1 },
      dragArea({ class: "babar" }, btn("Cancel", cancel, "ghost"), title, go), stage,
      h("div", { class: "bafoot" }, cap, once, edit, btn("Remove", () => remove(items[at]), "ghost")), strip, note);

    function paint() {
      if (!items.length) return leave();
      at = Math.max(0, Math.min(at, items.length - 1));
      const it = items[at];
      title.textContent = `${at + 1} of ${items.length}` + (current === chat ? "" : " \u00B7 " + display(chat));
      go.textContent = items.length === 1 ? "Send" : `Send ${items.length}`;
      stage.replaceChildren(it.url ? h("img", { src: it.url, alt: it.name }) : h("div", { class: "bafile" }, ico(it.video ? "video" : "photo", 44), h("b", {}, it.name), h("small", {}, it.loading ? "Loading\u2026" : "No preview here; it is sent as it is")));
      if (cap.value !== it.caption) cap.value = it.caption;
      edit.disabled = !it.blob;
      once.classList.toggle("on", it.once); once.setAttribute("aria-pressed", String(it.once));
      items.forEach((x) => x.tile.classList.toggle("once", x.once));
      strip.replaceChildren(...items.map((x) => x.tile), more);
      items.forEach((x, i) => x.tile.classList.toggle("on", i === at));
      it.tile.scrollIntoView({ block: "nearest", inline: "nearest" });
    }
    const show = (i) => { at = i; paint(); };
    const face = (it) => it.tile.replaceChildren(it.url ? h("img", { src: it.url, alt: "", ondragstart: () => false }) : ico(it.video ? "video" : "photo", 20));
    function setBlob(it, blob, edited) {
      if (it.url) URL.revokeObjectURL(it.url);
      it.blob = blob; it.url = URL.createObjectURL(blob); it.edited ||= edited;
      face(it);
    }

    function tileFor(it) {
      it.tile = h("button", { type: "button", class: "batile", title: it.name, onclick: () => show(items.indexOf(it)) });
      it.tile.onpointerdown = (e) => grab(e, it);
      face(it);
      return it;
    }
    add = async (list) => {
      const ok = (list || []).filter(fits), room = MAX - items.length;
      if (ok.length < (list || []).length) toast("Only photos and videos can be added here");
      if (ok.length > room) toast(`You can send up to ${MAX} at a time`);
      const fresh = ok.slice(0, room).map((path) => {
        const it = { path, name: path.split(/[\\/]/).pop(), video: PLAYABLE.test(path), blob: null, url: "", edited: false, once: false, caption: "", loading: EDITABLE.test(path) };
        return tileFor(it);
      });
      items.push(...fresh);
      paint();
      for (const it of fresh) { // one after the other: they can be large
        if (!it.loading || !items.includes(it)) continue;
        const blob = await readPicture(it.path);
        it.loading = false;
        if (!add || !items.includes(it)) continue;
        if (blob) setBlob(it, blob, false);
        if (items[at] === it) paint();
      }
    };
    function remove(it) {
      const i = items.indexOf(it);
      if (i < 0) return;
      if (it.url) URL.revokeObjectURL(it.url);
      items.splice(i, 1);
      if (i < at) at--;
      paint();
    }
    async function editOne() {
      const it = items[at];
      if (!it?.blob || PhotoEditor.isOpen) return;
      try {
        const r = await PhotoEditor.open(it.blob);
        if (r?.edited && items.includes(it)) { setBlob(it, r.blob, true); paint(); }
      } catch (e) { toast("Could not open that picture: " + (e.message || e)); }
    }
    function move(it, to) {
      const from = items.indexOf(it), cur = items[at];
      to = Math.max(0, Math.min(items.length - 1, to));
      if (from === to) return;
      items.splice(from, 1); items.splice(to, 0, it);
      at = items.indexOf(cur);
      paint();
    }
    // Drag a tile to another place. (The browser's own drag and drop is taken by dropping files into the window.)
    function grab(e, it) {
      if (e.button !== 0) return;
      held = { it, x: e.clientX, moved: false };
      const drag = (ev) => {
        if (!held || (!held.moved && Math.abs(ev.clientX - held.x) < 6)) return;
        held.moved = true; it.tile.classList.add("held");
        const over = items.findIndex((x) => { const r = x.tile.getBoundingClientRect(); return x !== it && ev.clientX > r.left && ev.clientX < r.right; });
        if (over >= 0) move(it, over);
      };
      const drop = () => {
        window.removeEventListener("pointermove", drag); window.removeEventListener("pointerup", drop); window.removeEventListener("pointercancel", drop);
        it.tile.classList.remove("held");
        const moved = held?.moved;
        held = null;
        if (moved) show(items.indexOf(it)); // (a plain click is left alone: redrawing the tile here would swallow it)
      };
      window.addEventListener("pointermove", drag); window.addEventListener("pointerup", drop); window.addEventListener("pointercancel", drop);
    }

    async function send() {
      const list = items, failed = [], lost = [];
      if (!list.length) return;
      const reply = replyIdFor(chat); // only the first carries the quote
      let reply_id = reply;
      items = []; leave(list);
      for (const it of list) {
        let r, id = 0;
        try {
          const text = it.caption.trim(), data = it.edited ? await readAsBase64(it.blob) : "";
          id = nextId; // the one call() is about to use: the core tags its progress with it
          uploadProgress(id, 0, 0, it.name);
          r = await call(it.edited ? { cmd: "send_image_data", to: chat.jid, data, text, reply_id, value: it.once } : { cmd: "send_file", to: chat.jid, path: it.path, text, reply_id, value: it.once });
        } catch (e) { r = { ok: false, error: String(e.message || e) }; }
        uploadDone(id, r.ok);
        if (!r.ok) { failed.push(`${it.name}: ${r.error}`); lost.push(it); continue; }
        if (it.url) URL.revokeObjectURL(it.url);
        clearReplyTo(reply_id); reply_id = undefined;
        onMessage(r.message);
      }
      if (failed.length < list.length) playSfx("send");
      if (lost.length && !add && !AppLock.locked && !covered()) open([], chat, lost); // nothing of your work is lost: try again
      else for (const it of lost) if (it.url) URL.revokeObjectURL(it.url);
      if (failed.length) toast(`${failed.length} of ${list.length} could not be sent. ${failed[0]}`);
    }
    function cancel() { if (!items.some((x) => x.edited || x.caption.trim()) || confirm("Discard these photos, with your captions and edits?")) leave(); }
    function leave(keep = []) {
      add = null;
      for (const it of items) if (it.url && !keep.includes(it)) URL.revokeObjectURL(it.url);
      items = []; // (one that is still loading sees that nobody waits for it)
      root.remove();
      document.removeEventListener("keydown", onKey, true);
      $("input").focus();
    }
    function onKey(e) {
      if (PhotoEditor.isOpen) return; // it is on top
      e.stopPropagation(); // the chat behind has keys of its own
      const d = { ArrowLeft: -1, ArrowRight: 1 }[e.key];
      if (e.isComposing) return;
      if (e.key === "Escape") cancel();
      else if (e.key === "Enter" && e.target === cap) { e.preventDefault(); send(); }
      else if (d && e.ctrlKey && e.target !== cap) { e.preventDefault(); move(items[at], at + d); }
      else if (d && e.target !== cap) { e.preventDefault(); show(at + d); }
      else if (e.key === "Delete" && e.target !== cap) remove(items[at]);
    }
    document.addEventListener("keydown", onKey, true);
    document.body.appendChild(root);
    root.focus({ preventScroll: true });
    items.push(...again.map(tileFor));
    return add(paths);
  }
  return { open, fits, get isOpen() { return !!add; } };
})();
