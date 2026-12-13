"use strict";
// Turns a picture or a short looping clip into a 512x512 WebP sticker, entirely in the webview:
// the browser encodes each frame as WebP, and for clips we join the frames into an animated WebP ourselves.
(() => {
  const SIZE = 512;
  const MAX_BYTES = 950 * 1024;      // WhatsApp wants animated stickers under 1 MB
  const MAX_SECONDS = 6;
  // From best to smallest: frames per second and WebP quality. The first one that fits is used.
  const TIERS = [{ fps: 12, q: 0.8 }, { fps: 10, q: 0.65 }, { fps: 8, q: 0.5 }, { fps: 6, q: 0.4 }];

  const canvas = () => { const c = document.createElement("canvas"); c.width = c.height = SIZE; return c; };
  const toWebp = (c, q) => new Promise((res, rej) => c.toBlob((b) => (b && b.type === "image/webp" ? b.arrayBuffer().then((x) => res(new Uint8Array(x))) : rej(new Error("This computer cannot encode WebP"))), "image/webp", q));

  // Draw src (image or video) centred and fully visible inside the square, on a transparent background.
  function draw(c, src, w, h) {
    const g = c.getContext("2d");
    g.clearRect(0, 0, SIZE, SIZE);
    const s = Math.min(SIZE / w, SIZE / h), dw = Math.round(w * s), dh = Math.round(h * s);
    g.drawImage(src, Math.round((SIZE - dw) / 2), Math.round((SIZE - dh) / 2), dw, dh);
  }

  function loadImage(url) {
    return new Promise((res, rej) => { const i = new Image(); i.onload = () => res(i); i.onerror = () => rej(new Error("Could not read the picture")); i.src = url; });
  }

  async function fromImage(url) {
    const img = await loadImage(url);
    const c = canvas();
    draw(c, img, img.naturalWidth, img.naturalHeight);
    return toWebp(c, 0.92);
  }

  // The image data chunks (ALPH, VP8, VP8L) of a single-frame WebP file.
  function frameChunks(buf) {
    const v = new DataView(buf.buffer, buf.byteOffset, buf.byteLength), out = [];
    for (let p = 12; p + 8 <= buf.length;) {
      const tag = String.fromCharCode(buf[p], buf[p + 1], buf[p + 2], buf[p + 3]), len = v.getUint32(p + 4, true), end = p + 8 + len + (len & 1);
      if (tag === "ALPH" || tag === "VP8 " || tag === "VP8L") out.push(buf.subarray(p, Math.min(end, buf.length)));
      p = end;
    }
    return out;
  }

  const u24 = (v, o, n) => { v[o] = n & 255; v[o + 1] = (n >> 8) & 255; v[o + 2] = (n >> 16) & 255; };
  const tag4 = (v, o, s) => { for (let i = 0; i < 4; i++) v[o + i] = s.charCodeAt(i); };
  const le32 = (v, o, n) => { v[o] = n & 255; v[o + 1] = (n >>> 8) & 255; v[o + 2] = (n >>> 16) & 255; v[o + 3] = (n >>> 24) & 255; };

  // Join single-frame WebP files into one animated WebP.
  function mux(frames, durMs) {
    const parts = [];
    const head = new Uint8Array(12 + 18 + 14); // RIFF header + VP8X + ANIM
    tag4(head, 0, "RIFF"); tag4(head, 8, "WEBP");
    tag4(head, 12, "VP8X"); le32(head, 16, 10);
    head[20] = 0x02 | 0x10; // animation + alpha
    u24(head, 24, SIZE - 1); u24(head, 27, SIZE - 1);
    tag4(head, 30, "ANIM"); le32(head, 34, 6); // background colour 0, loop forever (0)
    parts.push(head);
    for (const f of frames) {
      const chunks = frameChunks(f);
      const dataLen = chunks.reduce((n, c) => n + c.length, 0);
      const h = new Uint8Array(8 + 16);
      tag4(h, 0, "ANMF"); le32(h, 4, 16 + dataLen);
      // x, y = 0; width-1, height-1; duration; flags: do not blend, do not dispose
      u24(h, 14, SIZE - 1); u24(h, 17, SIZE - 1); u24(h, 20, durMs); h[23] = 0x02;
      parts.push(h, ...chunks);
      if (dataLen & 1) parts.push(new Uint8Array(1));
    }
    const total = parts.reduce((n, p) => n + p.length, 0), out = new Uint8Array(total);
    let o = 0;
    for (const p of parts) { out.set(p, o); o += p.length; }
    le32(out, 4, total - 8);
    return out;
  }

  function loadVideo(url) {
    return new Promise((res, rej) => {
      const v = document.createElement("video");
      v.muted = true; v.preload = "auto"; v.playsInline = true;
      v.onloadeddata = () => res(v);
      v.onerror = () => rej(new Error("Could not read the clip"));
      v.src = url;
    });
  }
  const seek = (v, t) => new Promise((res) => { const done = () => { v.removeEventListener("seeked", done); res(); }; v.addEventListener("seeked", done); v.currentTime = t; });

  async function fromVideo(url, onProgress) {
    const v = await loadVideo(url);
    const dur = Math.min(isFinite(v.duration) && v.duration > 0 ? v.duration : MAX_SECONDS, MAX_SECONDS);
    const c = canvas();
    let last = null;
    for (const [ti, t] of TIERS.entries()) {
      const n = Math.max(2, Math.round(dur * t.fps)), frames = [];
      for (let i = 0; i < n; i++) {
        await seek(v, Math.min((i / n) * dur, Math.max(0, v.duration - 0.01 || 0)));
        draw(c, v, v.videoWidth, v.videoHeight);
        frames.push(await toWebp(c, t.q));
        if (onProgress) onProgress((ti * n + i + 1) / (TIERS.length * n));
      }
      last = mux(frames, Math.round(1000 / t.fps));
      if (last.length <= MAX_BYTES) return last;
    }
    return last; // smallest attempt; the core refuses it if it is over its own limit
  }

  window.StickerMaker = { fromImage, fromVideo, mux, frameChunks, SIZE };
})();
