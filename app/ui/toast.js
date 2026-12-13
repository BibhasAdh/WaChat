"use strict";
// The popup window: stacks notification cards in the corner. The main window sends us {chat, name, text, ...}
// with the "toast-add" event; clicks go back to it through the toast_action command.
(() => {
  const { listen } = window.__TAURI__.event;
  const invoke = window.__TAURI__.core.invoke;
  const stack = document.getElementById("stack");
  const cards = new Map(); // chat jid -> { el, n, ...parts }
  const COLORS = ["#e57373", "#f06292", "#ba68c8", "#7986cb", "#4fc3f7", "#4db6ac", "#81c784", "#ffb74d", "#a1887f", "#90a4ae"];
  const colorOf = (s) => { let h = 0; for (const c of String(s)) h = (h * 31 + c.charCodeAt(0)) >>> 0; return COLORS[h % COLORS.length]; };
  const MAX = 4;

  const el = (tag, cls, text) => { const e = document.createElement(tag); if (cls) e.className = cls; if (text != null) e.textContent = text; return e; };
  const action = (kind, chat, text) => invoke("toast_action", { kind, chat: chat || "", text: text || "" }).catch(() => {});

  function paintAvatar(av, n) {
    av.replaceChildren();
    av.style.background = colorOf(n.chat || n.name);
    const letter = () => { av.replaceChildren(); av.textContent = (n.name || "?").trim().charAt(0).toUpperCase() || "?"; };
    if (n.avatar) {
      const i = new Image();
      i.alt = ""; i.draggable = false; i.src = n.avatar;
      i.onload = () => { av.style.background = "none"; };
      i.onerror = letter;
      av.append(i);
    } else letter();
  }

  function startBar(c, secs) {
    c.bar.remove();
    c.bar = el("i", "bar");
    c.bar.style.animationDuration = Math.max(2, secs) + "s";
    c.bar.addEventListener("animationend", () => dismiss(c.chat));
    c.el.append(c.bar);
  }

  function build(n) {
    const card = el("div", "card");
    if (n.freak) card.dataset.freak = "1";
    const av = el("div", "av");
    const body = el("div", "body");
    const nm = el("div", "nm"), nmText = el("span", "", n.name), cnt = el("span", "cnt"); cnt.hidden = true;
    nm.append(nmText, cnt);
    const tx = el("div", "tx");
    body.append(nm, tx);
    const x = el("button", "x", "\u2715"); x.type = "button"; x.title = "Dismiss";
    card.append(av, body, x);
    const c = { chat: n.chat, el: card, av, nmText, cnt, tx, count: 0, bar: el("i", "bar") };
    if (n.chat && n.canReply !== false) {
      const acts = el("div", "acts");
      const reply = el("button", "tbtn main", "Reply"); reply.type = "button";
      const read = el("button", "tbtn", "Mark as read"); read.type = "button";
      acts.append(reply, read);
      const form = el("form", "rrow"); form.hidden = true;
      const input = el("input"); input.type = "text"; input.placeholder = "Type a reply\u2026"; input.maxLength = 4000;
      const send = el("button", "tbtn main", "Send"); send.type = "submit";
      form.append(input, send);
      card.append(acts, form);
      reply.onclick = (e) => { e.stopPropagation(); acts.hidden = true; form.hidden = false; card.classList.add("hold"); input.focus(); };
      read.onclick = (e) => { e.stopPropagation(); action("read", n.chat); dismiss(n.chat); };
      form.onsubmit = (e) => {
        e.preventDefault();
        const text = input.value.trim();
        if (!text) return;
        action("reply", n.chat, text);
        form.hidden = true; c.tx.textContent = "Sent \u2713"; card.classList.add("sent", "hold");
        setTimeout(() => dismiss(n.chat), 900);
      };
      form.onclick = (e) => e.stopPropagation();
      input.onkeydown = (e) => { if (e.key === "Escape") { form.hidden = true; acts.hidden = false; card.classList.remove("hold"); } };
    }
    x.onclick = (e) => { e.stopPropagation(); dismiss(n.chat); };
    card.onclick = () => { action("open", n.chat); dismiss(n.chat); };
    return c;
  }

  function add(n) {
    const key = n.chat || "_" + Date.now();
    n.chat = n.chat || "";
    let c = cards.get(key);
    if (!c) {
      while (cards.size >= MAX) dismiss(cards.keys().next().value, true); // oldest makes room
      c = build(n); c.chat = key;
      cards.set(key, c);
      if (n.corner && n.corner[0] === "t") stack.prepend(c.el); else stack.append(c.el);
    }
    c.count++;
    paintAvatar(c.av, n);
    c.nmText.textContent = n.name;
    c.cnt.hidden = c.count < 2; c.cnt.textContent = c.count;
    c.tx.textContent = (n.who ? n.who + ": " : "") + n.text;
    c.el.classList.remove("sent", "hold");
    startBar(c, n.secs || 7);
  }

  function dismiss(key, instant) {
    const c = cards.get(key);
    if (!c) return;
    cards.delete(key);
    const done = () => { c.el.remove(); if (!cards.size) invoke("toast_close").catch(() => {}); };
    if (instant) return done();
    c.el.classList.add("out");
    setTimeout(done, 230);
  }

  // Keep the OS window exactly as tall as the cards.
  new ResizeObserver(() => {
    const h = Math.ceil(stack.getBoundingClientRect().height);
    if (h > 0) invoke("toast_resize", { height: h }).catch(() => {});
  }).observe(stack);

  listen("toast-add", (e) => { try { add(JSON.parse(e.payload)); } catch (err) { console.error(err); } });
  invoke("toast_ready").catch(() => {});
})();
