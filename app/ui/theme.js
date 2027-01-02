"use strict";
// Theme registry. The CSS lives in style.css under [data-theme="<id>"]; "system" has no attribute and
// follows the OS light/dark setting.
(function () {
  const KEY = "wachat-theme";
  const THEMES = [
    { id: "system",   name: "System",   swatch: "linear-gradient(135deg,#1c1c1e 50%,#fff 50%)" },
    { id: "dark",     name: "Dark",     swatch: "linear-gradient(135deg,#1c1c1e 50%,#0a6fe0 50%)" },
    { id: "light",    name: "Light",    swatch: "linear-gradient(135deg,#fff 50%,#0a6fe0 50%)" },
    { id: "midnight", name: "Midnight", swatch: "linear-gradient(135deg,#000000 50%,#25d366 50%)" },
    { id: "ocean",    name: "Ocean",    swatch: "linear-gradient(135deg,#0b1622 50%,#3fb6ff 50%)" },
    { id: "forest",   name: "Forest",   swatch: "linear-gradient(135deg,#0f1a14 50%,#6bd98a 50%)" },
    { id: "rose",     name: "Rose",     swatch: "linear-gradient(135deg,#1c1218 50%,#ff6fa3 50%)" },
  ];
  function apply(id) {
    if (!THEMES.some((t) => t.id === id)) id = "system";
    const root = document.documentElement;
    if (id === "system") root.removeAttribute("data-theme"); else root.setAttribute("data-theme", id);
    return id;
  }
  let saved = "system";
  try { saved = localStorage.getItem(KEY) || "system"; } catch (_) { /* storage unavailable: keep default */ }
  // Glass is on by default and limited to small floating controls. Refraction and animation cost more
  // GPU time, so those are opt-in. Each option maps to an attribute / variable on <html> that style.css reads.
  const OKEY = "wachat-fx";
  const DEFAULTS = { glass: true, refract: false, aurora: false, blur: 22, fps: 12 };
  const FPS = [12, 24, 60]; // how often the drifting background is redrawn: every redraw re-blurs every glass panel
  const root = document.documentElement;
  function applyFx(o) {
    const flag = (n, on) => (on ? root.setAttribute(n, "1") : root.removeAttribute(n));
    flag("data-glass", o.glass);
    flag("data-refract", o.glass && o.refract); // refraction and the aurora only exist on top of glass
    flag("data-aurora", o.glass && o.aurora);
    root.style.setProperty("--blur", o.blur + "px");
    root.style.setProperty("--steps1", String(28 * o.fps)); // animation length (s) x frames per second
    root.style.setProperty("--steps2", String(34 * o.fps));
  }
  let fx = { ...DEFAULTS };
  try { fx = { ...DEFAULTS, ...JSON.parse(localStorage.getItem(OKEY) || "{}") }; } catch (_) { /* defaults */ }
  fx.blur = Math.max(6, Math.min(48, Number(fx.blur) || DEFAULTS.blur));
  if (!FPS.includes(fx.fps)) fx.fps = DEFAULTS.fps;
  applyFx(fx);
  // Do not animate the background while the window is not being looked at.
  const rest = () => root.setAttribute("data-paused", "1"), wake = () => root.removeAttribute("data-paused");
  window.addEventListener("blur", rest); window.addEventListener("focus", wake);
  // Chat background: nothing, a built-in gradient, a solid colour, or the user's own picture
  // (downscaled by the settings panel before it gets here, so it fits in localStorage).
  const BGKEY = "wachat-bg";
  const PRESETS = [
    { id: "aurora", name: "Aurora", css: "radial-gradient(70% 60% at 20% 15%,#2dd4bf88,transparent 70%),radial-gradient(60% 55% at 85% 80%,#6366f1aa,transparent 70%),linear-gradient(160deg,#0b1020,#10243a)" },
    { id: "sunset", name: "Sunset", css: "radial-gradient(70% 60% at 80% 10%,#fb923cbb,transparent 70%),radial-gradient(60% 55% at 15% 85%,#ec4899aa,transparent 70%),linear-gradient(160deg,#1e1033,#3b1d4a)" },
    { id: "ocean", name: "Ocean", css: "radial-gradient(70% 60% at 10% 90%,#22d3eeaa,transparent 70%),linear-gradient(180deg,#0c4a6e,#082f49 60%,#020617)" },
    { id: "graphite", name: "Graphite", css: "linear-gradient(160deg,#2b2f36,#16181d)" },
  ];
  let bg = { kind: "none", value: "", dim: 0.3, blur: 0 };
  try { bg = { ...bg, ...JSON.parse(localStorage.getItem(BGKEY) || "{}") }; } catch (_) { /* default */ }
  function applyBg(b) {
    let img = "";
    if (b.kind === "preset") img = (PRESETS.find((p) => p.id === b.value) || {}).css || "";
    else if (b.kind === "color" && /^#[0-9a-fA-F]{6}$/.test(b.value)) img = `linear-gradient(${b.value},${b.value})`;
    else if (b.kind === "image" && /^data:image\/(jpeg|png|webp);base64,[A-Za-z0-9+\/=]+$/.test(b.value)) img = `url("${b.value}")`;
    if (!img) { root.removeAttribute("data-bg"); return; }
    root.style.setProperty("--bg-img", img);
    root.style.setProperty("--bg-dim", String(Math.max(0, Math.min(0.85, Number(b.dim) || 0))));
    root.style.setProperty("--bg-blur", Math.max(0, Math.min(40, Number(b.blur) || 0)) + "px");
    root.setAttribute("data-bg", "1");
  }
  applyBg(bg);
  window.WaTheme = {
    fx, bg, PRESETS,
    // returns false when the browser refuses to store it (picture too large for localStorage)
    setBg(next) {
      const merged = { ...this.bg, ...next };
      try { localStorage.setItem(BGKEY, JSON.stringify(merged)); } catch (_) { return false; }
      this.bg = merged; applyBg(merged);
      return true;
    },
    setFx(key, value) {
      if (!(key in DEFAULTS)) return;
      if (key === "fps") { if (!FPS.includes(Number(value))) return; this.fx.fps = Number(value); }
      else this.fx[key] = key === "blur" ? Math.max(6, Math.min(48, Number(value) || DEFAULTS.blur)) : !!value;
      applyFx(this.fx);
      try { localStorage.setItem(OKEY, JSON.stringify(this.fx)); } catch (_) { /* not persisted */ }
    },
    THEMES,
    current: apply(saved),    set(id) {
      this.current = apply(id);
      try { localStorage.setItem(KEY, this.current); } catch (_) { /* not persisted */ }
    },
  };
})();