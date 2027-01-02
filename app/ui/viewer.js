"use strict";
// The full-window viewer for photos and videos. Wheel, pinch, double-click, buttons and keys zoom, dragging moves the
// photo; arrows and the strip below step through the others. Live photos play their clip on top of the still.
// Uses h() and toast() from app.js.
//
// An item: { load: () => promise of its address, id, video, loop, thumb, w, h, clip: () => promise of the clip of a live
// photo, title, sub, text, actions: () => [[title, icon, run(button)]], reply: (text) => promise }. Only load is needed.
const PhotoViewer = (() => {
  const STEP = 1.4;  // per press of a zoom button or key
  const DOUBLE = 2.5; // zoom after a double-click
  const NEAR = 4;    // this close to the oldest item that is loaded, older ones are fetched
  let close = null;  // closes the viewer that is open

  const icon = (d) => {
    const s = h("span", { class: "lbi" });
    s.innerHTML = `<svg viewBox="0 0 24 24" width="19" height="19" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">${d}</svg>`;
    return s;
  };
  const LIVE = '<circle cx="12" cy="12" r="2.6" fill="currentColor"/><circle cx="12" cy="12" r="5.8"/><circle cx="12" cy="12" r="9.3" stroke-dasharray="1 2.9"/>';
  const clamp = (v, lo, up) => Math.max(lo, Math.min(up, v));

  // items: oldest first. more: returns a promise of items older than those, [] when there are none left.
  function open({ items, index = 0, more = null, autoplay = true }) {
    close?.();
    items = [...items];
    const before = document.activeElement;
    const btn = (title, face, onclick, cls = "") => h("button", { type: "button", class: "lbb " + cls, title, ariaLabel: title, onclick }, face);

    let at = index, turn = 0; // turn: goes up with every change of item, so that late answers can tell they are late
    let img = null, video = null;
    const pic = h("div", { class: "lbpic" });
    const stage = h("div", { class: "lbstage" }, pic);
    const percent = btn("Fit to window (0)", "100%", () => zoomTo(1), "lbpc");
    const minus = btn("Zoom out (-)", icon('<path d="M6 12h12"/>'), () => zoomTo(scale / STEP));
    const plus = btn("Zoom in (+)", icon('<path d="M6 12h12M12 6v12"/>'), () => zoomTo(scale * STEP));
    const live = btn("Play live photo (Space)", [icon(LIVE), "Live"], () => toggleLive(), "lblive");
    const title = h("b", {}), sub = h("small", {}), acts = h("div", { class: "lbacts" });
    const zoom = h("div", { class: "lbzoom" }, minus, percent, plus);
    const older = btn("Previous (\u2190)", icon('<path d="M14.5 5l-7 7 7 7"/>'), () => go(at - 1), "lbnav l");
    const newer = btn("Next (\u2192)", icon('<path d="M9.5 5l7 7-7 7"/>'), () => go(at + 1), "lbnav r");
    const cap = h("div", { class: "lbcap" }), strip = h("div", { class: "lbstrip" }), note = h("div", { class: "toast lbnote", hidden: true });
    const answer = h("input", { type: "text", placeholder: "Reply\u2026", maxLength: 4000 });
    const replyRow = h("form", { class: "lbreply", hidden: true }, answer, h("button", { class: "lbb", title: "Send", ariaLabel: "Send" }, ico("send", 16)));
    const root = h("div", { class: "lb", tabIndex: -1 },
      dragArea({ class: "lbbar" }, h("div", { class: "lbwho" }, title, sub), h("div", { class: "lbmid" }, live, zoom),
        h("div", { class: "lbright" }, acts, h("div", { class: "lbend" }, btn("Close (Esc)", ico("close", 20), () => close())))),
      h("div", { class: "lbview" }, stage, older, newer, note), replyRow, cap, strip);

    // ---- zoom and position. scale 1 fits the window; x and y move the middle of the photo away from the middle of the stage.
    let scale = 1, x = 0, y = 0, w = 0, hi = 0, max = 8, full = false; // full: the photo itself, not its small preview
    function paint(smooth) {
      const mx = Math.max(0, (w * scale - stage.clientWidth) / 2), my = Math.max(0, (hi * scale - stage.clientHeight) / 2);
      x = clamp(x, -mx, mx); y = clamp(y, -my, my);
      pic.classList.toggle("smooth", !!smooth);
      pic.style.transform = `translate(-50%,-50%) translate(${x}px,${y}px) scale(${scale})`;
      stage.classList.toggle("zoomed", scale > 1);
      percent.textContent = Math.round(scale * 100) + "%";
      minus.disabled = scale <= 1; plus.disabled = scale >= max;
    }
    // The point (cx, cy) of the window stays where it is on the photo; without one, the middle does.
    function zoomTo(next, cx, cy, smooth = true) {
      if (!img) return;
      next = clamp(next, 1, max);
      const r = stage.getBoundingClientRect(), k = next / scale;
      const px = cx === undefined ? 0 : cx - r.left - r.width / 2, py = cy === undefined ? 0 : cy - r.top - r.height / 2;
      x = px - (px - x) * k; y = py - (py - y) * k;
      scale = next;
      paint(smooth);
    }
    function layout() {
      if (!img?.naturalWidth) return;
      const it = items[at], W = stage.clientWidth - 32, H = stage.clientHeight - 24;
      let nw = img.naturalWidth, nh = img.naturalHeight;
      if (!full) { // the preview takes the place of the photo; if its size is not known, it fills the window
        const k = it.w && it.h ? Math.max(it.w, it.h) / Math.max(nw, nh) : Math.min(W / nw, H / nh);
        nw *= k; nh *= k;
      }
      const fit = Math.min(1, W / nw, H / nh);
      w = Math.max(1, nw * fit); hi = Math.max(1, nh * fit);
      max = Math.max(8, 3 / fit); // large photos can always be seen pixel by pixel
      pic.style.width = w + "px"; pic.style.height = hi + "px";
      paint(false);
    }
    const sizes = new ResizeObserver(layout);

    // ---- stepping through the items
    async function show(n) {
      const mine = ++turn, it = items[n];
      at = n;
      stopLive(); vid = null; loading = false;
      video?.pause(); video?.remove(); video = img = null;
      pic.replaceChildren(); pic.style.width = pic.style.height = "0";
      scale = 1; x = y = 0; full = false;
      title.textContent = it.title || ""; sub.textContent = it.sub || "";
      cap.textContent = it.text || ""; cap.hidden = !it.text;
      zoom.hidden = !!it.video; live.hidden = !it.clip; live.classList.remove("on");
      stage.classList.toggle("video", !!it.video);
      replyRow.hidden = true;
      acts.replaceChildren(...(it.actions?.() || []).map(([t, d, run]) => btn(t, icon(d), (e) => run(e.currentTarget))),
        ...(it.reply ? [btn("Reply", icon('<path d="M9 7l-5 5 5 5M4 12h10a6 6 0 0 1 6 6"/>'), () => { replyRow.hidden = !replyRow.hidden; if (!replyRow.hidden) answer.focus(); })] : []));
      paintNav();
      paint(false);
      if (it.video) {
        video = h("video", { class: "lbvid", controls: !it.loop, loop: !!it.loop, muted: !!it.loop, autoplay: true, playsInline: true, poster: it.thumb || "" });
        stage.append(video);
        try {
          const src = await it.load();
          if (mine !== turn) return;
          video.onerror = () => toast("Could not play this video");
          video.src = src;
        } catch (e) { if (mine === turn) toast("Download failed: " + (e.message || e)); }
        return;
      }
      img = h("img", { alt: "" });
      img.onload = layout;
      if (it.thumb) img.src = it.thumb;
      pic.append(img);
      try {
        const src = await it.load();
        if (mine !== turn) return;
        const real = new Image();
        real.onload = () => { if (mine === turn) { full = true; img.src = src; } }; // (already decoded, so it replaces the preview without a flash)
        real.onerror = () => { if (mine === turn) toast("Could not show this photo"); };
        real.src = src;
      } catch (e) { if (mine === turn) toast("Download failed: " + (e.message || e)); }
      if (it.clip && autoplay && mine === turn) playLive(false);
    }
    function go(n) { if (n >= 0 && n < items.length && n !== at) show(n); }

    const seen = new IntersectionObserver((es) => {
      for (const e of es) if (e.isIntersecting) { seen.unobserve(e.target); e.target._load(); }
    }, { root: strip, rootMargin: "0px 300px" });
    function tile(it) {
      const b = h("button", { type: "button", class: "lbt" + (it.video ? " v" : ""), title: it.sub || "", tabIndex: -1, onclick: () => go(items.indexOf(it)) });
      const put = (src) => b.replaceChildren(h("img", { src, alt: "" }));
      if (it.thumb) put(it.thumb);
      else if (!it.video) { b._load = () => it.load().then(put, () => {}); seen.observe(b); }
      return b;
    }
    function paintNav() {
      older.hidden = at <= 0; newer.hidden = at >= items.length - 1;
      strip.hidden = items.length < 2;
      [...strip.children].forEach((t, i) => t.classList.toggle("on", i === at));
      const t = strip.children[at];
      if (t) strip.scrollLeft = t.offsetLeft - (strip.clientWidth - t.offsetWidth) / 2;
      fetchOlder();
    }
    let fetching = false;
    async function fetchOlder() {
      if (!more || fetching || at >= NEAR) return;
      fetching = true;
      let page = [];
      try { page = await more(); } catch (_) { /* the ones we have can still be seen */ }
      fetching = false;
      if (!root.isConnected) return;
      if (!page.length) { more = null; return; }
      const have = new Set(items.map((i) => i.id)), fresh = page.filter((i) => !have.has(i.id));
      items.unshift(...fresh); at += fresh.length;
      strip.prepend(...fresh.map(tile));
      paintNav();
    }
    strip.addEventListener("wheel", (e) => { e.preventDefault(); strip.scrollLeft += e.deltaY || e.deltaX; }, { passive: false });

    // ---- mouse and fingers
    stage.addEventListener("dragstart", (e) => e.preventDefault()); // dragging moves the photo, it does not pick up the file
    stage.addEventListener("wheel", (e) => {
      e.preventDefault();
      const d = e.deltaY * (e.deltaMode === 1 ? 30 : e.deltaMode === 2 ? 400 : 1);
      zoomTo(scale * Math.exp(-clamp(d, -300, 300) * (e.ctrlKey ? 0.01 : 0.002)), e.clientX, e.clientY, false); // ctrl: a pinch on a touchpad
    }, { passive: false });

    const fingers = new Map(); // pointers that are down
    let moved = false, onPic = false;
    const spread = () => {
      const [a, b] = [...fingers.values()];
      return { d: Math.hypot(a.x - b.x, a.y - b.y) || 1, x: (a.x + b.x) / 2, y: (a.y + b.y) / 2 };
    };
    stage.addEventListener("pointerdown", (e) => {
      if (e.button !== 0) return;
      if (!fingers.size) { moved = false; onPic = e.target !== stage; } // capturing hides the real target from click
      if (video) return; // its controls need the mouse
      fingers.set(e.pointerId, { x: e.clientX, y: e.clientY, x0: e.clientX, y0: e.clientY });
      stage.setPointerCapture(e.pointerId);
    });
    stage.addEventListener("pointermove", (e) => {
      const f = fingers.get(e.pointerId);
      if (!f) return;
      if (fingers.size === 2) {
        const was = spread();
        f.x = e.clientX; f.y = e.clientY;
        const now = spread();
        moved = true;
        x += now.x - was.x; y += now.y - was.y;
        zoomTo(scale * now.d / was.d, now.x, now.y, false);
        return;
      }
      if (!moved && Math.hypot(e.clientX - f.x0, e.clientY - f.y0) < 4) return; // a click with a shaky hand
      moved = true;
      x += e.clientX - f.x; y += e.clientY - f.y;
      f.x = e.clientX; f.y = e.clientY;
      if (scale > 1) { stage.classList.add("drag"); paint(false); } else x = y = 0;
    });
    const lift = (e) => { fingers.delete(e.pointerId); if (!fingers.size) stage.classList.remove("drag"); };
    stage.addEventListener("pointerup", lift);
    stage.addEventListener("pointercancel", lift);
    stage.addEventListener("click", () => { if (!moved && !onPic) close(); });
    stage.addEventListener("dblclick", (e) => { if (onPic && !moved) zoomTo(scale > 1 ? 1 : DOUBLE, e.clientX, e.clientY); });

    // ---- live photo
    let vid = null, loading = false;
    function stopLive() { vid?.pause(); pic.classList.remove("playing"); live.classList.remove("on"); }
    async function playLive(sound) {
      if (loading) return;
      const mine = turn;
      loading = true; live.classList.add("on");
      try {
        if (!vid) {
          const src = await items[at].clip();
          if (!root.isConnected || mine !== turn) return;
          vid = h("video", { src, playsInline: true, preload: "auto" });
          vid.onplaying = () => pic.classList.add("playing"); // the still stays until there is a picture to show
          vid.onended = stopLive;
          pic.append(vid);
        }
        vid.muted = !sound; vid.currentTime = 0;
        await vid.play();
      } catch (e) {
        if (mine !== turn || !root.isConnected) return;
        vid?.remove(); vid = null;
        stopLive();
        toast("Could not play the live photo: " + (e.message || e));
      } finally { if (mine === turn) loading = false; }
    }
    const toggleLive = () => (vid && !vid.paused && !vid.muted ? stopLive() : playLive(true)); // while it plays silently: start over with sound

    replyRow.onsubmit = async (e) => {
      e.preventDefault();
      const text = answer.value.trim();
      if (!text) return;
      answer.value = ""; replyRow.hidden = true; root.focus();
      await items[at].reply(text);
    };

    function onKey(e) {
      if (!document.getElementById("modal").hidden || document.querySelector(".cmenu")) return; // opened from here, and on top
      if (e.target === answer) {
        if (e.key === "Escape") { replyRow.hidden = true; root.focus(); }
        return e.stopPropagation();
      }
      const it = items[at], pan = { ArrowLeft: [1, 0], ArrowRight: [-1, 0], ArrowUp: [0, 1], ArrowDown: [0, -1] }[e.key];
      if (e.altKey || (e.ctrlKey && !["+", "-", "=", "0"].includes(e.key))) { e.stopPropagation(); return; }
      if (e.key === "Escape") close();
      else if (e.key === "+" || e.key === "=") zoomTo(scale * STEP);
      else if (e.key === "-" || e.key === "_") zoomTo(scale / STEP);
      else if (e.key === "0") zoomTo(1);
      else if (pan && scale > 1) { x += pan[0] * 80; y += pan[1] * 80; paint(true); }
      else if (pan) { if (pan[0]) go(at - pan[0]); }
      else if (e.key === " " && it.clip) { if (!e.repeat) toggleLive(); }
      else if (e.key === " " && video && document.activeElement !== video) video.paused ? video.play() : video.pause();
      else { e.stopPropagation(); return; } // Tab, Enter and the like are for the buttons
      e.preventDefault(); e.stopPropagation(); // the chat behind has keys of its own
    }

    close = () => {
      close = null; turn++;
      vid?.pause(); video?.pause(); sizes.disconnect(); seen.disconnect(); root.remove();
      document.documentElement.removeAttribute("data-viewer");
      document.removeEventListener("keydown", onKey, true);
      if (before?.isConnected) before.focus?.({ preventScroll: true });
    };
    document.addEventListener("keydown", onKey, true);
    document.documentElement.setAttribute("data-viewer", "");
    document.body.appendChild(root);
    root.focus({ preventScroll: true });
    strip.append(...items.map(tile));
    sizes.observe(stage);
    show(at);
  }

  return { open, close: () => close?.(), get isOpen() { return !!close; } };
})();
