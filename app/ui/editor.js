"use strict";
// Edit a picture before it is sent: crop, turn, draw and write on it. Uses h() and toast() from app.js.
//
// PhotoEditor.open(blob, { action, caption }) returns a promise of { blob, edited, caption }, or of null if you cancel.
// action: text of the button that finishes. caption: a text to start the caption box with, or null for no box. tool: the one to start with. always: give a new
// picture back even if nothing was changed.
const PhotoEditor = (() => {
  const MAX_SIDE = 4096, MAX_BYTES = 10 * 1024 * 1024; // the core takes up to 11 MB
  const COLORS = ["#ffffff", "#111111", "#ff3b30", "#ffcc00", "#34c759", "#0a84ff", "#bf5af2"];
  const MIN_CROP = 24;

  const canvasOf = (w, hh) => { const c = document.createElement("canvas"); c.width = Math.max(1, Math.round(w)); c.height = Math.max(1, Math.round(hh)); return c; };
  const clamp = (v, lo, up) => Math.max(lo, Math.min(up, v));
  const fontOf = (t) => `600 ${t.size}px "Segoe UI",system-ui,sans-serif`;

  function drawItem(g, it) {
    g.save();
    if (it.points) {
      g.strokeStyle = g.fillStyle = it.color; g.lineWidth = it.size; g.lineCap = g.lineJoin = "round";
      const p = it.points;
      g.beginPath();
      if (p.length === 1) { g.arc(p[0].x, p[0].y, it.size / 2, 0, 7); g.fill(); }
      else {
        g.moveTo(p[0].x, p[0].y);
        for (let i = 1; i < p.length - 1; i++) g.quadraticCurveTo(p[i].x, p[i].y, (p[i].x + p[i + 1].x) / 2, (p[i].y + p[i + 1].y) / 2);
        g.lineTo(p[p.length - 1].x, p[p.length - 1].y);
        g.stroke();
      }
    } else {
      g.font = fontOf(it); g.textBaseline = "top"; g.lineJoin = "round";
      g.lineWidth = it.size / 9; g.strokeStyle = it.color === "#111111" ? "#ffffffcc" : "#000000b0"; // readable on any picture
      g.strokeText(it.text, it.x, it.y);
      g.fillStyle = it.color; g.fillText(it.text, it.x, it.y);
    }
    g.restore();
  }

  async function open(blob, { action = "Done", caption = null, tool: first = "draw", always = false } = {}) {
    const bmp = await createImageBitmap(blob); // (turned the way the camera was held)
    const k0 = Math.min(1, MAX_SIDE / Math.max(bmp.width, bmp.height));
    let base = canvasOf(bmp.width * k0, bmp.height * k0), items = [];
    base.getContext("2d").drawImage(bmp, 0, 0, base.width, base.height);
    bmp.close();

    return new Promise((resolve) => {
      const before = document.activeElement, history = []; // history: what undo goes back to
      let tool = "draw", color = COLORS[2], thick = 8, crop = null, field = null, drag = null;
      const view = document.createElement("canvas"); // what you see
      const frame = h("div", { class: "edcrop", hidden: true }, ["nw", "n", "ne", "e", "se", "s", "sw", "w"].map((d) => { const s = h("i", { class: d }); s.dataset.d = d; return s; }));
      const wrap = h("div", { class: "edwrap" }, view, frame), stage = h("div", { class: "edstage" }, wrap);
      const btn = (text, onclick, cls = "", title = "") => h("button", { type: "button", class: "edb " + cls, title, onclick }, text);
      const toolBtn = (icon, text, onclick, title = text) => btn([ico(icon, 20), h("span", { class: "hid" }, text)], onclick, "", title);
      const tools = { crop: toolBtn("crop", "Crop", () => setTool("crop")), draw: toolBtn("edit", "Draw", () => setTool("draw")), text: toolBtn("text", "Text", () => setTool("text"), "Text: click on the picture to write. Drag a text to move it.") };
      const undoBtn = toolBtn("undo", "Undo", undo, "Undo (Ctrl+Z)");
      const applyCrop = btn("Apply crop", () => setTool("draw"), "main");
      const range = h("input", { type: "range", min: 2, max: 40, value: thick, class: "rng", title: "Size", oninput: () => { thick = +range.value; paintSize(); } });
      const dot = h("i", {}), paintSize = () => { dot.style.width = dot.style.height = 4 + thick * 0.45 + "px"; }; // how thick the line will be
      const swatches = COLORS.map((c) => h("button", { type: "button", class: "edsw", title: "Colour", style: "background:" + c, onclick: () => { color = c; paintBar(); } }));
      const ink = h("div", { class: "edink" }, swatches, range, h("span", { class: "edsize" }, dot));
      const cap = caption === null ? null : h("input", { type: "text", class: "edcap", value: caption, placeholder: "Add a caption", maxLength: 1000 });
      const note = h("div", { class: "toast lbnote", hidden: true });
      const done = btn(action, finish, "main");
      const root = h("div", { class: "ed", tabIndex: -1 },
        dragArea({ class: "edbar" }, btn("Cancel", cancel, "plain"), h("div", { class: "edtools" }, tools.crop, toolBtn("rotate", "Rotate", rotate), tools.draw, tools.text, undoBtn), done),
        stage, h("div", { class: "edfoot" }, ink, applyCrop), cap ? h("div", { class: "edfoot" }, cap) : null, note);

      const unit = () => Math.max(base.width, base.height) / 1000; // sizes look the same on small and large pictures
      const shown = () => view.clientWidth / base.width || 1;      // screen pixels per picture pixel
      function redraw() {
        const g = view.getContext("2d");
        g.clearRect(0, 0, view.width, view.height);
        g.drawImage(base, 0, 0);
        for (const it of items) drawItem(g, it);
      }
      function layout() {
        if (view.width !== base.width || view.height !== base.height) { view.width = base.width; view.height = base.height; }
        const k = Math.min(2, (stage.clientWidth - 32) / base.width, (stage.clientHeight - 24) / base.height);
        wrap.style.width = Math.max(1, base.width * k) + "px"; wrap.style.height = Math.max(1, base.height * k) + "px";
        redraw();
      }
      function paintBar() {
        for (const [name, b] of Object.entries(tools)) b.classList.toggle("on", name === tool);
        swatches.forEach((s, i) => s.classList.toggle("on", COLORS[i] === color));
        undoBtn.disabled = !history.length;
        ink.hidden = tool === "crop"; applyCrop.hidden = frame.hidden = tool !== "crop";
        view.style.cursor = tool === "text" ? "text" : "crosshair";
      }
      const remember = () => { history.push({ base, items }); if (history.length > 30) history.splice(1, 1); };
      function undo() {
        dropField();
        if (tool === "crop") { crop = null; tool = "draw"; }
        const was = history.pop();
        if (was) ({ base, items } = was);
        layout(); paintBar();
      }
      // The picture with everything on it, as a new one: w by h, after turn() has moved the drawing into place.
      function bake(w, hh, turn) {
        const c = canvasOf(w, hh), g = c.getContext("2d");
        turn(g);
        g.drawImage(base, 0, 0);
        for (const it of items) drawItem(g, it);
        return c;
      }
      function replaceBase(c) { remember(); base = c; items = []; layout(); }
      function rotate() {
        commitField(); takeCrop();
        replaceBase(bake(base.height, base.width, (g) => { g.translate(base.height, 0); g.rotate(Math.PI / 2); }));
        if (tool === "crop") startCrop();
        paintBar();
      }

      // ---- crop: crop is the part to keep, in picture pixels
      function startCrop() { crop = { x: 0, y: 0, w: base.width, h: base.height }; paintCrop(); }
      function paintCrop() {
        frame.style.left = (100 * crop.x) / base.width + "%"; frame.style.top = (100 * crop.y) / base.height + "%";
        frame.style.width = (100 * crop.w) / base.width + "%"; frame.style.height = (100 * crop.h) / base.height + "%";
      }
      function takeCrop() {
        const c = crop;
        crop = null;
        if (c && (c.w < base.width - 1 || c.h < base.height - 1)) replaceBase(bake(c.w, c.h, (g) => g.translate(-Math.round(c.x), -Math.round(c.y))));
      }
      function setTool(t) {
        commitField();
        if (tool === "crop" && t !== "crop") takeCrop();
        if (t === "crop" && tool !== "crop") startCrop();
        tool = t;
        paintBar();
      }
      function moveCrop(d, x0, y0, r, px, py) {
        const dx = px - x0, dy = py - y0, min = Math.min(MIN_CROP / shown(), base.width, base.height);
        let l = r.x, t = r.y, R = r.x + r.w, b = r.y + r.h;
        if (!d) { l = clamp(l + dx, 0, base.width - r.w); t = clamp(t + dy, 0, base.height - r.h); R = l + r.w; b = t + r.h; }
        else {
          if (d.includes("w")) l = clamp(l + dx, 0, R - min);
          if (d.includes("e")) R = clamp(R + dx, l + min, base.width);
          if (d.includes("n")) t = clamp(t + dy, 0, b - min);
          if (d.includes("s")) b = clamp(b + dy, t + min, base.height);
        }
        crop = { x: l, y: t, w: R - l, h: b - t };
        paintCrop();
      }

      // ---- text
      const measure = (t) => { const g = view.getContext("2d"); g.save(); g.font = fontOf(t); const w = g.measureText(t.text).width; g.restore(); return w; };
      const textAt = (p) => items.findLast((t) => t.text && p.x >= t.x && p.x <= t.x + measure(t) && p.y >= t.y && p.y <= t.y + t.size * 1.25);
      function openField(p, old) {
        const t = old || { x: p.x, y: p.y, size: (14 + thick * 2.2) * unit(), color, text: "" };
        field = { t, old, el: h("input", { type: "text", class: "edtext", value: t.text, maxLength: 200 }) };
        const k = shown();
        field.el.style.cssText = `left:${t.x * k}px;top:${t.y * k}px;font-size:${t.size * k}px;color:${t.color}`;
        if (old) { items = items.filter((i) => i !== old); redraw(); }
        wrap.append(field.el);
        field.el.onblur = commitField;
        field.el.focus();
      }
      function dropField() { // without keeping what was typed
        if (!field) return;
        const f = field; field = null;
        if (f.old) items = [...items, f.old];
        f.el.onblur = null; f.el.remove(); redraw();
      }
      function commitField() {
        if (!field) return;
        const f = field, text = f.el.value.trim();
        dropField();
        if (text === (f.old?.text || "")) return;
        remember();
        items = items.filter((i) => i !== f.old);
        if (text) items = [...items, { ...f.t, text }];
        redraw(); paintBar();
      }

      // ---- mouse and pen
      const posOf = (e) => { const r = view.getBoundingClientRect(); return { x: ((e.clientX - r.left) / r.width) * base.width, y: ((e.clientY - r.top) / r.height) * base.height }; };
      wrap.addEventListener("pointerdown", (e) => {
        if (e.button !== 0 || drag || e.target === field?.el) return;
        const p = posOf(e);
        e.preventDefault(); // (keeps the focus, so leaving the text box is up to us)
        if (tool === "crop") {
          const d = e.target.dataset.d || "", whole = crop.w >= base.width - 1 && crop.h >= base.height - 1;
          drag = d || (!whole && frame.contains(e.target)) ? { kind: "crop", d, p, r: crop } : { kind: "pick", p, r: crop }; // pick: pull up a new frame
        } else if (tool === "text") {
          if (field) return commitField();
          const t = textAt(p);
          drag = { kind: "text", t, p, moved: false };
        } else {
          remember();
          drag = { kind: "draw", s: { points: [p], color, size: thick * unit() } };
          items = [...items, drag.s];
          redraw();
        }
        if (drag) { drag.id = e.pointerId; wrap.setPointerCapture(e.pointerId); }
      });
      wrap.addEventListener("pointermove", (e) => {
        if (!drag || e.pointerId !== drag.id) return;
        const p = posOf(e);
        if (drag.kind === "crop") return moveCrop(drag.d, drag.p.x, drag.p.y, drag.r, p.x, p.y);
        if (drag.kind === "pick") {
          const a = { x: clamp(drag.p.x, 0, base.width), y: clamp(drag.p.y, 0, base.height) }, z = { x: clamp(p.x, 0, base.width), y: clamp(p.y, 0, base.height) };
          crop = { x: Math.min(a.x, z.x), y: Math.min(a.y, z.y), w: Math.abs(a.x - z.x), h: Math.abs(a.y - z.y) };
          return paintCrop();
        }
        if (drag.kind === "draw") { drag.s.points.push(p); return redraw(); }
        if (!drag.t || (!drag.moved && Math.hypot(p.x - drag.p.x, p.y - drag.p.y) * shown() < 4)) return;
        if (!drag.moved) { remember(); drag.moved = true; drag.now = drag.t; }
        const next = { ...drag.t, x: drag.t.x + p.x - drag.p.x, y: drag.t.y + p.y - drag.p.y };
        items = items.map((i) => (i === drag.now ? next : i)); drag.now = next;
        redraw();
      });
      const lift = (e) => {
        if (!drag || e.pointerId !== drag.id) return;
        const d = drag; drag = null;
        if (d.kind === "pick" && Math.min(crop.w, crop.h) * shown() < MIN_CROP) { crop = d.r; paintCrop(); } // only a click
        if (d.kind === "text" && !d.moved && e.type === "pointerup") openField(d.p, d.t);
        paintBar();
      };
      wrap.addEventListener("pointerup", lift);
      wrap.addEventListener("pointercancel", lift);

      function onKey(e) {
        e.stopPropagation(); // the chat behind has keys of its own
        if (e.isComposing) return;
        if (e.target === field?.el) {
          if (e.key === "Enter") { e.preventDefault(); commitField(); root.focus(); }
          else if (e.key === "Escape") { dropField(); root.focus(); }
        } else if (e.key === "Enter" && e.target === cap) { e.preventDefault(); finish(); }
        else if (e.key === "Escape") { if (tool === "crop") { crop = null; tool = "draw"; paintBar(); } else cancel(); }
        else if (e.ctrlKey && e.key.toLowerCase() === "z" && e.target !== cap) { e.preventDefault(); undo(); }
      }
      const sizes = new ResizeObserver(() => { commitField(); layout(); });
      function leave(result) {
        sizes.disconnect(); root.remove();
        document.removeEventListener("keydown", onKey, true);
        if (before?.isConnected) before.focus?.({ preventScroll: true });
        resolve(result);
      }
      function cancel() {
        commitField();
        if (!history.length || confirm("Discard your changes to this picture?")) leave(null);
      }
      async function finish() {
        commitField(); takeCrop();
        const text = cap ? cap.value.trim() : "";
        if (!history.length && !always) return leave({ blob, edited: false, caption: text });
        done.disabled = true;
        try {
          let out = bake(base.width, base.height, (g) => { g.fillStyle = "#fff"; g.fillRect(0, 0, base.width, base.height); }); // JPEG has no transparency
          for (let q = 0.92, n = 0; n < 8; n++) {
            const jpg = await new Promise((r) => out.toBlob(r, "image/jpeg", q));
            if (jpg && jpg.size <= MAX_BYTES) return leave({ blob: jpg, edited: true, caption: text });
            if (q > 0.8) { q = 0.8; continue; }
            const small = canvasOf(out.width * 0.8, out.height * 0.8);
            small.getContext("2d").drawImage(out, 0, 0, small.width, small.height);
            out = small;
          }
          throw new Error("it is too large");
        } catch (e) { done.disabled = false; toast("Could not save the picture: " + (e.message || e)); }
      }

      document.addEventListener("keydown", onKey, true);
      document.body.appendChild(root);
      root.focus({ preventScroll: true });
      sizes.observe(stage);
      layout(); paintBar(); paintSize();
      if (first !== tool) setTool(first);
    });
  }

  return { open, get isOpen() { return !!document.querySelector(".ed"); } };
})();
