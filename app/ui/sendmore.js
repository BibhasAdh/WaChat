"use strict";
// More to send: a place, contacts, round video notes and screenshots. Also emoji as you type ":name" and skin tones.
// Uses functions of app.js, chatview.js and extras.js.

// After something was sent from a dialog.
function sentMessage(r, what = "Could not send it") {
  if (!r.ok) { toast(`${what}: ${r.error}`); return false; }
  playSfx("send"); onMessage(r.message);
  return true;
}

// ---- a place --------------------------------------------------------------------------------------------
// Coordinates from "27.7, 85.3" or from a link of a map site.
function readCoords(text) {
  const num = "(-?\\d{1,3}(?:\\.\\d+)?)", sep = "(?:,|%2C)\\s*";
  const at = [`!3d${num}!4d${num}`, `[?&](?:q|query|ll|destination|center)=(?:loc:)?${num}${sep}\\+?${num}`, `[?&]mlat=${num}&mlon=${num}`, `@${num},${num}`, `#map=\\d+/${num}/${num}`, `^\\s*${num}\\s*[,;\\s]\\s*${num}\\s*$`];
  for (const re of at) {
    const m = new RegExp(re).exec(text);
    if (m && Math.abs(m[1]) <= 90 && Math.abs(m[2]) <= 180 && (+m[1] || +m[2])) return { lat: +m[1], lng: +m[2] };
  }
  return null;
}
function openPlace() {
  const c = current;
  if (!c) return;
  let spot = null, asked = 0; // spot: { name, address, lat, lng }; asked: goes up with every question, so that late answers can tell
  const q = h("input", { type: "text", class: "pin", placeholder: "Place or address, coordinates, or a map link", autocomplete: "off" });
  const list = h("div", { class: "mlist plist" }), name = h("input", { type: "text", class: "pin", placeholder: "Name (optional)", maxLength: 100 });
  const go = h("button", { type: "button", class: "psend", disabled: true, onclick: async () => {
    const reply_id = replyIdFor(c);
    go.disabled = true;
    const r = await call({ cmd: "send_location", to: c.jid, lat: spot.lat, lng: spot.lng, text: name.value.trim(), query: spot.address || "", reply_id });
    go.disabled = false;
    if (sentMessage(r)) { clearReplyTo(reply_id); closeModal(); }
  } }, "Send location");
  const choose = (p, row) => {
    spot = p; name.value = p.name || ""; go.disabled = false;
    for (const x of list.children) x.classList.toggle("on", x === row);
  };
  const row = (p) => {
    const r = h("button", { type: "button", class: "mitem", onclick: () => choose(p, r) }, ico("place"), h("span", { class: "nm" }, p.name || `${p.lat.toFixed(5)}, ${p.lng.toFixed(5)}`, p.address ? h("small", {}, p.address) : null), h("span", { class: "fwchk" }, ico("check", 13)));
    return r;
  };
  const show = (ps) => { list.replaceChildren(...ps.map(row)); if (ps.length === 1) choose(ps[0], list.firstChild); };
  const note = (t) => list.replaceChildren(h("div", { class: "cnote" }, t));
  const search = async () => {
    const t = q.value.trim(), at = readCoords(t), mine = ++asked;
    spot = null; go.disabled = true;
    if (!t) return;
    if (at) return show([at]);
    if (/^https?:/i.test(t)) return note("There are no coordinates in that link. Open it in your browser and copy the long address from there.");
    note("Searching\u2026");
    const r = await call({ cmd: "find_places", query: t });
    if (mine !== asked) return;
    if (!r.ok) return note("Could not search: " + r.error);
    if (r.places.length) show(r.places); else note("Nothing found");
  };
  q.onkeydown = (e) => { if (e.key === "Enter") { e.preventDefault(); search(); } };
  q.oninput = () => { const at = readCoords(q.value); if (at) { asked++; show([at]); } };
  const here = () => {
    if (!navigator.geolocation) return note("This computer cannot tell where it is.");
    note("Finding out where you are\u2026");
    const mine = ++asked; spot = null; go.disabled = true;
    navigator.geolocation.getCurrentPosition((p) => mine === asked && show([{ name: "", lat: p.coords.latitude, lng: p.coords.longitude, address: "" }]),
      (e) => mine === asked && note(e.code === 1 ? "Location is not allowed. Turn it on in Windows Settings > Privacy & security > Location." : "Could not find out where you are."), { timeout: 15000, maximumAge: 60000 });
  };
  openModal(h("h2", {}, "Send a location"), q, h("div", { class: "schquick" }, pillBtn("Search", search), pillBtn("Where I am", here, "ghost")), list, name,
    h("p", { class: "dim" }, "Search asks OpenStreetMap. What you type there goes to their server; coordinates and links do not."), go);
  $("mbox").className = "mbox ios";
  q.focus();
}

// ---- contacts -------------------------------------------------------------------------------------------
function openSendContact() {
  const c = current, MAX = 20, chosen = new Map(); // jid -> name
  if (!c) return;
  const q = h("input", { type: "text", placeholder: "Search contacts", autocomplete: "off" }), list = h("div", { class: "mlist fwlist" });
  const go = h("button", { type: "button", class: "psend", disabled: true, onclick: async () => {
    const reply_id = replyIdFor(c);
    go.disabled = true;
    const r = await call({ cmd: "send_contacts", to: c.jid, jids: [...chosen.keys()], reply_id });
    go.disabled = false;
    if (sentMessage(r)) { clearReplyTo(reply_id); closeModal(); }
  } }, "Send contact");
  const sync = () => {
    go.disabled = !chosen.size; go.textContent = chosen.size > 1 ? `Send ${chosen.size} contacts` : "Send contact";
    for (const r of list.children) { const on = chosen.has(r.dataset.jid); r.classList.toggle("on", on); r.setAttribute("aria-checked", String(on)); }
  };
  const paint = async () => {
    const t = q.value.trim().toLowerCase(), digits = t.replace(/\D/g, "");
    const all = (await loadContacts()).filter((x) => x.phone && (!t || x.name.toLowerCase().includes(t) || (digits && x.phone.includes(digits)))).slice(0, 80);
    list.replaceChildren(...(all.length ? all.map((x) => {
      const av = h("span", { class: "av" }); paintAvatar(av, { jid: x.jid, name: x.name });
      const r = h("button", { type: "button", class: "mitem", onclick: () => { if (!chosen.delete(x.jid)) { if (chosen.size >= MAX) return toast(`You can send up to ${MAX} at a time`); chosen.set(x.jid, x.name); } sync(); } },
        av, h("span", { class: "nm" }, x.name, h("small", {}, "+" + x.phone)), h("span", { class: "fwchk" }, ico("check", 13)));
      r.dataset.jid = x.jid; r.setAttribute("role", "checkbox");
      return r;
    }) : [h("div", { class: "cnote" }, "No contacts found")]));
    sync();
  };
  q.oninput = paint;
  openModal(h("h2", {}, "Send a contact"), q, list, go);
  q.focus(); paint();
}

// ---- screenshot: take a picture of a screen, then pick the part to send ------------------------------------
let shooting = false; // the picture is being taken
async function takeScreenshot(anchor) {
  const c = current;
  if (!c || shooting || VideoNote.isOpen || isChannel(c.jid) || PhotoEditor.isOpen || PhotoBatch.isOpen || AppLock.locked) return;
  const take = async (index) => {
    shooting = true;
    try {
      const data = await invoke("capture_screen", { index });
      shooting = false;
      if (current !== c || PhotoEditor.isOpen || AppLock.locked) return;
      const r = await PhotoEditor.open(new Blob([data], { type: "image/bmp" }), { action: "Use", tool: "crop", always: true });
      if (r && current === c) stagePicture(r.blob);
    } catch (e) { toast("Could not take the screenshot: " + (e.message || e)); } finally { shooting = false; }
  };
  let list, here;
  shooting = true;
  try { [list, here] = await invoke("screens"); } catch (e) { return toast("Could not take the screenshot: " + (e.message || e)); } finally { shooting = false; }
  if (list.length < 2) return take(0);
  popMenu(anchor || $("attach"), list.map(([w, hh], i) => [`Screen ${i + 1} \u00B7 ${w} \u00D7 ${hh}${i === here ? " (this one)" : ""}`, () => take(i)]));
}
document.addEventListener("keydown", (e) => { if (e.ctrlKey && e.shiftKey && !e.altKey && e.key.toLowerCase() === "s" && current) { e.preventDefault(); takeScreenshot(); } });

// ---- round video notes ------------------------------------------------------------------------------------
const VideoNote = (() => {
  const SIDE = 400, MAX_S = 60, FPS = 30; // the core expects the same size
  const TYPES = ["video/mp4;codecs=avc1.42E01E,mp4a.40.2", "video/mp4;codecs=avc1,mp4a.40.2", "video/mp4;codecs=avc1.42E01E,opus", "video/mp4"]; // WhatsApp plays only MP4
  let close = null;

  async function open() {
    const chat = current;
    if (!chat || close || isChannel(chat.jid)) return;
    const type = window.MediaRecorder && TYPES.find((t) => MediaRecorder.isTypeSupported(t));
    if (!type) return toast("This system cannot record MP4 video");
    let stream = null, mr = null, chunks = [], blob = null, thumb = "", secs = 0, started = 0, frame = 0, tick = 0, gone = false, playUrl = "";
    const cam = h("video", { muted: true, playsInline: true }), face = document.createElement("canvas"); face.width = face.height = SIDE;
    const again = h("video", { playsInline: true, loop: true, hidden: true });
    const time = h("b", {}, "0:00"), ring = h("div", { class: "vnring" }, face, again);
    const main = h("button", { type: "button", class: "vnrec", title: "Record", ariaLabel: "Record", disabled: true }), send = h("button", { type: "button", class: "ipill", hidden: true, onclick: deliver }, "Send");
    const redo = h("button", { type: "button", class: "ipill ghost", hidden: true, onclick: () => { reset(); } }, "Record again");
    const hint = h("p", { class: "dim" }, "Waiting for the camera\u2026");
    const root = h("div", { class: "batch vnote", tabIndex: -1 }, dragArea({ class: "babar" }, h("button", { type: "button", class: "ipill ghost", onclick: () => close() }, "Cancel"), h("b", {}, "Video note"), h("span", {})),
      h("div", { class: "vnstage" }, ring, time, hint), h("div", { class: "vnfoot" }, redo, main, send), h("div", { class: "toast lbnote", hidden: true }));

    const draw = () => { // the middle of the picture, as a square
      const w = cam.videoWidth, hh = cam.videoHeight, s = Math.min(w, hh);
      if (s) face.getContext("2d").drawImage(cam, (w - s) / 2, (hh - s) / 2, s, s, 0, 0, SIDE, SIDE);
    };
    function reset() {
      blob = null; chunks = []; secs = 0;
      if (playUrl) URL.revokeObjectURL(playUrl);
      playUrl = ""; again.pause(); again.removeAttribute("src"); again.hidden = true; face.hidden = false;
      time.textContent = "0:00"; ring.style.setProperty("--p", 0);
      main.hidden = false; main.classList.remove("on"); main.title = main.ariaLabel = "Record"; send.hidden = redo.hidden = true;
      hint.textContent = `Up to ${MAX_S} seconds`;
    }
    function start() {
      draw();
      thumb = face.toDataURL("image/jpeg", 0.6).split(",")[1];
      const out = new MediaStream([...face.captureStream(FPS).getVideoTracks(), ...stream.getAudioTracks()]);
      chunks = [];
      mr = new MediaRecorder(out, { mimeType: type, videoBitsPerSecond: 1_000_000, audioBitsPerSecond: 64_000 }); // a full minute stays below the size limit
      mr.ondataavailable = (e) => { if (e.data.size) chunks.push(e.data); };
      mr.onstop = () => {
        clearInterval(tick); out.getVideoTracks().forEach((t) => t.stop());
        mr = null;
        if (gone) return;
        if (secs < 1) { reset(); return toast("Recording too short"); }
        blob = new Blob(chunks, { type: "video/mp4" });
        playUrl = URL.createObjectURL(blob);
        again.src = playUrl; again.hidden = false; face.hidden = true; again.play().catch(() => {});
        main.hidden = true; send.hidden = redo.hidden = false; hint.textContent = "Happy with it?"; send.focus();
      };
      mr.start(); // (in one piece: a file made of slices does not say how long it is)
      started = performance.now();
      main.classList.add("on"); main.title = main.ariaLabel = "Stop"; hint.textContent = "Recording";
      tick = setInterval(() => {
        secs = (performance.now() - started) / 1000;
        time.textContent = fmtDur(Math.floor(secs)); ring.style.setProperty("--p", Math.min(1, secs / MAX_S));
        if (secs >= MAX_S) stop();
      }, 100);
    }
    function stop() { if (mr?.state === "recording") { secs = (performance.now() - started) / 1000; mr.stop(); } }
    main.onclick = () => (mr ? stop() : start());
    async function deliver() {
      if (!blob) return;
      send.disabled = true;
      const data = await readAsBase64(blob), n = Math.max(1, Math.round(secs)), reply_id = replyIdFor(chat);
      hint.textContent = "Sending\u2026"; redo.disabled = true;
      const r = await call({ cmd: "send_video_note", to: chat.jid, data, thumb, seconds: n, reply_id }).catch((e) => ({ ok: false, error: String(e) }));
      send.disabled = redo.disabled = false;
      if (sentMessage(r, "Could not send the video note")) { clearReplyTo(reply_id); if (!gone) close(); } else hint.textContent = "It was not sent. Try again?"; // the recording stays
    }
    function onKey(e) {
      if (e.key === "Escape") { e.preventDefault(); close(); }
      else if (e.key === " " && e.target === root && !main.disabled && !main.hidden) { e.preventDefault(); main.onclick(); }
      e.stopPropagation();
    }
    close = () => {
      close = null; gone = true;
      clearInterval(frame); clearInterval(tick);
      if (mr?.state === "recording") mr.stop();
      stream?.getTracks().forEach((t) => t.stop());
      if (playUrl) URL.revokeObjectURL(playUrl);
      root.remove(); document.removeEventListener("keydown", onKey, true);
      $("input").focus();
    };
    document.addEventListener("keydown", onKey, true);
    document.body.appendChild(root); root.focus();
    try {
      const got = await navigator.mediaDevices.getUserMedia({ video: { width: { ideal: 1280 }, height: { ideal: 720 }, frameRate: { ideal: FPS } }, audio: { channelCount: 1, echoCancellation: true, noiseSuppression: true } });
      if (gone) return got.getTracks().forEach((t) => t.stop());
      stream = got; cam.srcObject = stream; await cam.play();
      frame = setInterval(draw, 1000 / FPS); // (not requestAnimationFrame: that stops when the window is covered)
      main.disabled = false; reset();
    } catch (e) { if (!gone) { hint.textContent = "The camera or microphone is not available: " + (e.message || e.name); } }
  }
  return { open, close: () => close?.(), get isOpen() { return !!close; } };
})();

// ---- skin tones ----------------------------------------------------------------------------------------------
const TONES = ["", "\u{1F3FB}", "\u{1F3FC}", "\u{1F3FD}", "\u{1F3FE}", "\u{1F3FF}"]; // "" is yellow
const TONE_RE = /[\u{1F3FB}-\u{1F3FF}]/gu;
const bareEmoji = (e) => e.replace(TONE_RE, "").replaceAll("\uFE0F", "");
let tonedOf = null; // emoji without tone -> its light form
// The emoji in the skin tone you chose, if it has any.
function toned(e, tone = prefs.emojiTone) {
  if (!tone) return e;
  tonedOf ||= new Map(EMOJI_TONED.split(" ").map((x) => [bareEmoji(x), x]));
  return tonedOf.get(bareEmoji(e))?.replaceAll(TONES[1], TONES[tone]) || e;
}

// ---- emoji as you type :name ----------------------------------------------------------------------------------
// What people call an emoji where its official name says something else.
const EMOJI_ALIAS = { smile: "grinning face with smiling eyes", happy: "smiling face with smiling eyes", lol: "face with tears of joy", joy: "face with tears of joy", rofl: "rolling on the floor laughing", heart: "red heart", love: "smiling face with hearts",
  thumbsup: "thumbs up", yes: "thumbs up", thumbsdown: "thumbs down", no: "thumbs down", ok: "OK hand", pray: "folded hands", thanks: "folded hands", please: "folded hands", tada: "party popper", party: "partying face", lit: "fire", cry: "crying face",
  sob: "loudly crying face", sad: "pensive face", angry: "enraged face", wow: "face with open mouth", think: "thinking face", hmm: "thinking face", shrug: "person shrugging", facepalm: "person facepalming", poop: "pile of poo", "100": "hundred points",
  cool: "smiling face with sunglasses", wink: "winking face", kiss: "face blowing a kiss", hi: "waving hand", wave: "waving hand", bye: "waving hand", clap: "clapping hands", muscle: "flexed biceps", strong: "flexed biceps", eyes: "eyes", idea: "light bulb",
  check: "check mark button", x: "cross mark", warning: "warning", sick: "face with thermometer", sleep: "sleeping face", tired: "tired face", coffee: "hot beverage", beer: "beer mug", cake: "birthday cake", birthday: "birthday cake", car: "automobile" };
const SUGGEST_MAX = 8;
let allEmoji = null; // [emoji, name] of all of them
function findEmoji(query) {
  allEmoji ||= emojiGroups().flatMap(([, l]) => l);
  const q = query.toLowerCase().replaceAll("_", " ").trim();
  const recent = recentEmoji.map(bareEmoji), score = ([e, name]) => {
    const n = name.toLowerCase();
    let s = Object.entries(EMOJI_ALIAS).some(([a, full]) => a === q && full.toLowerCase() === n) ? 0 : n === q ? 1 : Object.entries(EMOJI_ALIAS).some(([a, full]) => a.startsWith(q) && full.toLowerCase() === n) ? 2 : n.startsWith(q) ? 3 : n.includes(" " + q) ? 4 : q.length > 2 && n.includes(q) ? 6 : 99;
    if (s < 99 && recent.includes(bareEmoji(e))) s -= 2.5; // ones you use come first
    return s;
  };
  return allEmoji.map((x, i) => [score(x), i, x]).filter(([s]) => s < 90).sort((a, b) => a[0] - b[0] || a[1] - b[1]).slice(0, SUGGEST_MAX).map(([, , x]) => x);
}
let sug = [], sugAt = 0, sugFrom = -1; // what is offered, which one is chosen, where its ":" is
function closeSuggest() { sug = []; $("emojisug").hidden = true; }
function paintSuggest() {
  const box = $("emojisug");
  box.replaceChildren(...sug.map(([e, name], i) => h("div", { class: "mi" + (i === sugAt ? " sel" : ""), onmousedown: (ev) => { ev.preventDefault(); takeSuggest(i); } }, h("span", {}, toned(e) + "  " + name))));
  box.hidden = !sug.length;
  box.children[sugAt]?.scrollIntoView({ block: "nearest" });
}
function suggestEmoji() {
  const i = $("input"), to = i.selectionStart;
  if (!prefs.emojiSuggest || to !== i.selectionEnd) return closeSuggest();
  const m = /(?:^|[\s(])(:([a-z0-9_+-]{2,24})(:?))$/i.exec(i.value.slice(0, to)); // not in 10:30, https:// or :)
  if (!m || !/[a-z]|100/i.test(m[2])) return closeSuggest();
  sugFrom = to - m[1].length;
  const found = findEmoji(m[2]);
  if (m[3]) { // ":smile:" is complete: put it in, if that is the name of one
    const q = m[2].toLowerCase().replaceAll("_", " "), e = found.find(([, n]) => n.toLowerCase() === q || n.toLowerCase() === EMOJI_ALIAS[q]?.toLowerCase());
    if (e) { sug = [e]; return takeSuggest(0); }
    return closeSuggest();
  }
  sug = found; sugAt = 0;
  paintSuggest();
}
function takeSuggest(n) {
  const i = $("input"), e = sug[n] && toned(sug[n][0]);
  if (!e) return;
  closeSuggest(); usedEmoji(e);
  i.setRangeText(e, sugFrom, i.selectionStart, "end");
  i.dispatchEvent(new Event("input", { bubbles: true }));
}
$("input").addEventListener("input", suggestEmoji);
$("input").addEventListener("click", suggestEmoji);
$("input").addEventListener("keyup", (e) => { if (["ArrowLeft", "ArrowRight", "Home", "End"].includes(e.key)) suggestEmoji(); }); // the cursor left the word
$("input").addEventListener("blur", closeSuggest);
$("input").addEventListener("keydown", (e) => { // before the other keys of the message field: Enter must not send while the list is open
  if (!sug.length || e.isComposing) return;
  if (e.key === "ArrowDown" || e.key === "ArrowUp") { sugAt = (sugAt + (e.key === "ArrowDown" ? 1 : -1) + sug.length) % sug.length; paintSuggest(); }
  else if ((e.key === "Enter" && !e.shiftKey && !e.ctrlKey) || e.key === "Tab") takeSuggest(sugAt);
  else if (e.key === "Escape") closeSuggest();
  else return;
  e.preventDefault(); e.stopImmediatePropagation();
}, true);
