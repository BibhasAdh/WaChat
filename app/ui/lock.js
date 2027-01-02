"use strict";
// The app lock: a code you have to enter to see your chats. It keeps people at your computer out of the window. It does
// not encrypt anything: somebody who can read your files can still get at the messages stored on this computer.
// Loaded before app.js, so that nothing can show before the code was entered; uses its functions later on.
const AppLock = (() => {
  const KEY = "wachat-lock", TRIES = "wachat-lock-tries";
  const MIN = 4, ROUNDS = 310000;
  const FREE_TRIES = 5, WAIT_S = 30; // after this many wrong codes every further one costs a wait
  const root = document.documentElement;
  const read = (k) => { try { return JSON.parse(localStorage.getItem(k) || "null"); } catch (_) { return null; } };
  const hex = (b) => [...new Uint8Array(b)].map((x) => x.toString(16).padStart(2, "0")).join("");
  const unhex = (s) => new Uint8Array(s.match(/../g).map((x) => parseInt(x, 16)));

  let waiting = null;  // chat to open once it is unlocked
  let lastUse = Date.now(), wasAtEnd = false;
  const isOn = () => !!read(KEY);
  const isLocked = () => root.hasAttribute("data-locked");

  async function hash(code, salt, rounds) {
    const k = await crypto.subtle.importKey("raw", new TextEncoder().encode(code), "PBKDF2", false, ["deriveBits"]);
    return hex(await crypto.subtle.deriveBits({ name: "PBKDF2", hash: "SHA-256", salt: unhex(salt), iterations: rounds }, k, 256));
  }
  async function setCode(code) {
    const salt = hex(crypto.getRandomValues(new Uint8Array(16)));
    localStorage.setItem(KEY, JSON.stringify({ salt, rounds: ROUNDS, hash: await hash(code, salt, ROUNDS) }));
    localStorage.removeItem(TRIES);
  }
  // Returns "" if the code is right, otherwise what is wrong.
  async function check(code) {
    const lock = read(KEY), tries = read(TRIES) || { n: 0, until: 0 };
    if (!lock) return "";
    const left = Math.ceil((tries.until - Date.now()) / 1000);
    if (left > 0) return `Too many wrong codes. Try again in ${Math.min(left, WAIT_S)} s.`;
    if (await hash(code, lock.salt, lock.rounds) === lock.hash) { localStorage.removeItem(TRIES); return ""; }
    const n = tries.n + 1;
    localStorage.setItem(TRIES, JSON.stringify({ n, until: n >= FREE_TRIES ? Date.now() + WAIT_S * 1000 : 0 }));
    return "That is not the right code.";
  }

  // ---- the lock screen
  function screen() {
    const code = h("input", { type: "password", class: "pin", placeholder: "Code", autocomplete: "off", ariaLabel: "Code" });
    const wrong = h("div", { class: "lkwrong", role: "alert" });
    const go = h("button", { class: "psend" }, "Unlock");
    const form = h("form", { class: "lkbox" }, h("div", { class: "lkic" }, ico("lock", 30)), h("h1", {}, "WaChat is locked"), code, wrong, go,
      h("button", { type: "button", class: "lkforgot", onclick: () => forgot(form) }, "Forgot your code?"));
    form.onsubmit = async (e) => {
      e.preventDefault();
      if (!code.value || go.disabled) return;
      go.disabled = true;
      const err = await check(code.value);
      go.disabled = false;
      code.value = ""; wrong.textContent = err;
      if (err) code.focus(); else unlock();
    };
    const box = h("div", { id: "lock" }, form);
    box.setAttribute("data-tauri-drag-region", "");
    return box;
  }
  function forgot(form) {
    const wrong = h("div", { class: "lkwrong", role: "alert" });
    const sure = h("button", { type: "button", class: "psend danger", onclick: async () => {
      sure.disabled = true; wrong.textContent = "";
      const r = await call({ cmd: "forget_everything" }).catch((e) => ({ error: String(e) }));
      sure.disabled = false;
      if (!r.ok) { wrong.textContent = "Could not do that: " + r.error; return; }
      for (const k of [KEY, TRIES, "wachat-drafts", "wachat-stories-seen"]) localStorage.removeItem(k);
      drafts.clear(); chats.clear(); goHome(); waiting = null;
      unlock();
    } }, "Unlink and delete");
    form.replaceChildren(h("div", { class: "lkic bad" }, ico("warn", 30)), h("h1", {}, "Start over?"),
      h("p", { class: "dim" }, "The code cannot be recovered. You can unlink WaChat from your phone instead: that deletes the messages, media, drafts and scheduled messages on this computer. Your phone keeps everything. Afterwards you link WaChat again with a QR code."),
      wrong, sure, h("button", { type: "button", class: "lkforgot", onclick: () => { document.getElementById("lock").replaceWith(screen()); focusCode(); } }, "Back"));
  }
  const focusCode = () => document.querySelector("#lock input")?.focus();

  function lock() {
    if (!isOn() || isLocked()) return;
    const box = $("msgs");
    wasAtEnd = box.scrollHeight - box.scrollTop - box.clientHeight < 80;
    PhotoViewer.close(); VideoNote.close(); closeStories(); cancelRecording(); playing?.stop(); ddClose?.();
    document.querySelectorAll("#msgs video").forEach((v) => v.pause());
    root.setAttribute("data-locked", "");
    document.body.appendChild(screen());
    focusCode();
  }
  function unlock() {
    root.removeAttribute("data-locked");
    document.getElementById("lock")?.remove();
    lastUse = Date.now();
    if (wasAtEnd) stickBottom();
    const c = waiting; waiting = null;
    if (c) openChat(c); else {
      const top = [...document.querySelectorAll(".lb,.batch,.ed")].pop(); // what was open before is still there, and on top
      if (top) top.focus(); else if (!$("modal").hidden) $("mbox").querySelector("input,textarea,button")?.focus(); else backToInput();
      markCurrentRead();
    }
  }
  if (isOn()) root.setAttribute("data-locked", ""); // from the very first moment; start() adds the form

  function start() {
    if (isLocked()) { document.body.appendChild(screen()); focusCode(); }
    for (const ev of ["pointerdown", "pointermove", "keydown", "wheel"]) window.addEventListener(ev, () => { lastUse = Date.now(); }, { capture: true, passive: true });
    setInterval(() => { if (prefs.lockAfter && Date.now() - lastUse > prefs.lockAfter * 60000) lock(); }, 5000);
    document.addEventListener("visibilitychange", () => { if (document.hidden && prefs.lockHidden) lock(); });
    window.addEventListener("focus", () => { if (isLocked()) focusCode(); });
  }
  // While it is locked no shortcut reaches the app. Ctrl+L locks it.
  window.addEventListener("keydown", (e) => {
    if (isLocked()) { if (!e.target.closest?.("#lock,#winbar")) { e.preventDefault(); focusCode(); } e.stopPropagation(); }
    else if (e.ctrlKey && !e.shiftKey && !e.altKey && e.key.toLowerCase() === "l" && isOn()) { e.preventDefault(); e.stopPropagation(); lock(); }
  }, true);
  for (const ev of ["paste", "mouseup"]) window.addEventListener(ev, (e) => { if (isLocked()) e.stopPropagation(); }, true);

  // ---- settings
  const field = (placeholder) => h("input", { type: "password", class: "pin", placeholder, autocomplete: "off" });
  function askNew() {
    const a = field("New code, at least 4 characters"), b = field("The same code again");
    const save = async () => {
      if (a.value.length < MIN) return toast("Use at least 4 characters");
      if (a.value !== b.value) return toast("The two codes are not the same");
      await setCode(a.value);
      openSettings("privacy");
      toast("App lock is on. Ctrl+L locks WaChat.");
    };
    b.onkeydown = (e) => { if (e.key === "Enter") save(); };
    $("modal").classList.remove("full");
    openModal(h("h2", {}, "Set a code"), h("p", { class: "dim" }, "WaChat asks for it when it starts and after it was locked. If you forget it, the only way in is to link WaChat again."), a, b,
      h("button", { type: "button", class: "psend", onclick: save }, "Turn on"));
    $("mbox").className = "mbox";
    a.focus();
  }
  function askOld(title, then) {
    const a = field("Your code");
    const go = async () => { const err = await check(a.value); if (err) { a.value = ""; return toast(err); } then(); };
    a.onkeydown = (e) => { if (e.key === "Enter") go(); };
    $("modal").classList.remove("full");
    openModal(h("h2", {}, title), a, h("button", { type: "button", class: "psend", onclick: go }, "Continue"));
    $("mbox").className = "mbox";
    a.focus();
  }
  function settings() {
    const on = isOn();
    return [infoSec("App lock"),
      switchRow("Lock WaChat with a code", "Keeps people at this computer out of your chats. Your messages are not encrypted by it.", on, () => {
        if (on) askOld("Turn off the app lock", () => { localStorage.removeItem(KEY); openSettings("privacy"); toast("App lock is off"); }); else askNew();
        return false; // the switch follows once the code was entered
      }),
      h("div", { class: on ? "gopts" : "gopts off" },
        selectRow("Lock by itself", "When you have not used WaChat for a while", [[0, "Never"], [1, "After 1 minute"], [5, "After 5 minutes"], [15, "After 15 minutes"], [60, "After 1 hour"]], prefs.lockAfter, (v) => setPref("lockAfter", +v)),
        switchRow("Lock when hidden", "As soon as WaChat is minimised or closed to the tray.", prefs.lockHidden, (v) => setPref("lockHidden", v)),
        h("div", { class: "srow" }, h("span", { class: "stx" }, h("b", {}, "Code"), h("small", {}, "While locked, popups do not say who wrote or what.")),
          h("button", { type: "button", class: "ghost", onclick: () => askOld("Change the code", askNew) }, "Change\u2026")))];
  }

  return { start, lock, settings, get on() { return isOn(); }, get locked() { return isLocked(); }, openLater: (c) => { waiting = c; } };
})();
