"use strict";
// Voice effects. A recording is decoded, run through a Web Audio graph offline (much faster than real
// time), encoded back to Opus with the browser's own encoder and handed to the core, which wraps it in
// Ogg for WhatsApp. "none" never goes through here: the original recording is sent untouched.
(function () {
  const RATE = 48000;

  // Each effect builds a graph between `src` and `ctx.destination` and returns the output length factor
  // (speed changes shorten or lengthen the clip) plus any extra tail in seconds (echo, reverb).
  const FX = [
    { id: "none", name: "Original", emoji: "\u{1F399}" },
    { id: "chipmunk", name: "Chipmunk", emoji: "\u{1F43F}", rate: 1.45 },
    { id: "deep", name: "Deep", emoji: "\u{1F9CC}", rate: 0.76 },
    { id: "robot", name: "Robot", emoji: "\u{1F916}", build: robot, tail: 0.1 },
    { id: "alien", name: "Alien", emoji: "\u{1F47D}", rate: 1.18, build: alien, tail: 0.1 },
    { id: "girl", name: "Girl", emoji: "\u{1F469}", pitch: 1.3, build: girl },
    { id: "echo", name: "Echo", emoji: "\u{1F5E3}", build: echo, tail: 1.6 },
    { id: "cave", name: "Cave", emoji: "\u{1F573}", build: cave, tail: 2.4 },
    { id: "radio", name: "Radio", emoji: "\u{1F4FB}", build: radio, tail: 0.05 },
  ];

  function robot(ctx, src, dst) { // ring modulation: multiply the voice by a low-frequency tone
    const g = ctx.createGain(); g.gain.value = 0;
    const osc = ctx.createOscillator(); osc.frequency.value = 55; osc.connect(g.gain); osc.start();
    src.connect(g); g.connect(dst);
  }
  function alien(ctx, src, dst) { // wobbling pitch: a delay whose time is swept by a slow oscillator
    const d = ctx.createDelay(0.1); d.delayTime.value = 0.03;
    const lfo = ctx.createOscillator(), depth = ctx.createGain();
    lfo.frequency.value = 7; depth.gain.value = 0.012; lfo.connect(depth); depth.connect(d.delayTime); lfo.start();
    const g = ctx.createGain(); g.gain.value = 0; // plus a fast ring-mod layer for the metallic edge
    const osc = ctx.createOscillator(); osc.frequency.value = 160; osc.connect(g.gain); osc.start();
    const mix = ctx.createGain(); mix.gain.value = 0.55;
    src.connect(d); d.connect(dst); src.connect(g); g.connect(mix); mix.connect(dst);
  }
  function girl(ctx, src, dst) { // a little air and brightness on top of the pitch/formant shift
    const shelf = ctx.createBiquadFilter(); shelf.type = "highshelf"; shelf.frequency.value = 2800; shelf.gain.value = 4;
    const low = ctx.createBiquadFilter(); low.type = "highpass"; low.frequency.value = 140; // drop the chesty rumble
    src.connect(low); low.connect(shelf); shelf.connect(dst);
  }
  function echo(ctx, src, dst) {
    const dry = ctx.createGain(), d = ctx.createDelay(1), fb = ctx.createGain(), wet = ctx.createGain();
    d.delayTime.value = 0.28; fb.gain.value = 0.45; wet.gain.value = 0.7;
    src.connect(dry); dry.connect(dst);
    src.connect(d); d.connect(fb); fb.connect(d); d.connect(wet); wet.connect(dst);
  }
  function cave(ctx, src, dst) { // convolution with a generated decaying-noise "room"
    const len = Math.floor(RATE * 2.2), ir = ctx.createBuffer(2, len, RATE);
    for (let c = 0; c < 2; c++) {
      const d = ir.getChannelData(c);
      for (let i = 0; i < len; i++) d[i] = (Math.random() * 2 - 1) * Math.pow(1 - i / len, 3.2);
    }
    const conv = ctx.createConvolver(); conv.buffer = ir;
    const dry = ctx.createGain(), wet = ctx.createGain(); dry.gain.value = 0.7; wet.gain.value = 0.9;
    src.connect(dry); dry.connect(dst); src.connect(conv); conv.connect(wet); wet.connect(dst);
  }
  function radio(ctx, src, dst) { // narrow band + light clipping: a walkie-talkie
    const hp = ctx.createBiquadFilter(); hp.type = "highpass"; hp.frequency.value = 600;
    const lp = ctx.createBiquadFilter(); lp.type = "lowpass"; lp.frequency.value = 3200;
    const shaper = ctx.createWaveShaper(), curve = new Float32Array(1024);
    for (let i = 0; i < curve.length; i++) { const x = (i / 512) - 1; curve[i] = Math.tanh(x * 4) * 0.8; }
    shaper.curve = curve;
    const boost = ctx.createGain(); boost.gain.value = 1.5;
    src.connect(hp); hp.connect(lp); lp.connect(boost); boost.connect(shaper); shaper.connect(dst);
  }

  // ---- pitch shifting that keeps the speed ----
  // Reading the samples `ratio` times faster raises pitch AND formants by `ratio` (which is what makes a
  // voice sound higher/smaller) but also shortens the clip. WSOLA time-stretching then puts the length
  // back: it overlap-adds short windows, each nudged to the offset where it lines up best with the
  // previous one, so the waveform stays smooth.
  function resample(x, ratio) {
    const n = Math.floor((x.length - 1) / ratio), y = new Float32Array(Math.max(1, n));
    for (let i = 0; i < n; i++) {
      const p = i * ratio, k = Math.floor(p), f = p - k;
      y[i] = x[k] * (1 - f) + x[k + 1] * f;
    }
    return y;
  }

  function wsola(x, stretch) {
    const N = 1024, Hs = N / 2, Ha = Hs / stretch, tol = 256, len = x.length;
    const outLen = Math.round(len * stretch);
    const out = new Float32Array(outLen + N * 2), norm = new Float32Array(outLen + N * 2);
    const win = new Float32Array(N);
    for (let i = 0; i < N; i++) win[i] = 0.5 - 0.5 * Math.cos((2 * Math.PI * i) / N);
    const at = (i) => (i >= 0 && i < len ? x[i] : 0);
    let prev = 0;
    for (let k = 0; ; k++) {
      const nominal = Math.round(k * Ha);
      if (nominal >= len) break;
      let pos = nominal;
      if (k > 0) {
        const want = prev + Hs; // where the previous window's natural continuation sits
        let best = -Infinity;
        for (let c = Math.max(0, nominal - tol); c <= Math.min(len - 1, nominal + tol); c += 2) {
          let s = 0;
          for (let i = 0; i < N; i += 8) s += at(c + i) * at(want + i);
          if (s > best) { best = s; pos = c; }
        }
      }
      const o = k * Hs;
      for (let i = 0; i < N; i++) { const w = win[i]; out[o + i] += at(pos + i) * w; norm[o + i] += w; }
      prev = pos;
    }
    const res = new Float32Array(outLen);
    for (let i = 0; i < outLen; i++) res[i] = norm[i] > 1e-3 ? out[i] / norm[i] : 0;
    return res;
  }

  function pitchShift(x, ratio) { return wsola(resample(x, ratio), ratio); }

  // Renders `decoded` (an AudioBuffer) through effect `id`; resolves to a mono Float32Array at 48 kHz.
  async function render(decoded, id) {
    const fx = FX.find((f) => f.id === id);
    if (!fx || id === "none") throw new Error("unknown effect");
    if (fx.pitch) { // same length, higher pitch + formants
      const shifted = pitchShift(decoded.getChannelData(0), fx.pitch);
      const nb = new AudioBuffer({ length: shifted.length, sampleRate: decoded.sampleRate, numberOfChannels: 1 });
      nb.copyToChannel(shifted, 0);
      decoded = nb;
    }
    const rate = fx.rate || 1;
    const secs = decoded.duration / rate + (fx.tail || 0);
    const ctx = new OfflineAudioContext(1, Math.max(1, Math.ceil(secs * RATE)), RATE);
    const src = ctx.createBufferSource();
    src.buffer = decoded; src.playbackRate.value = rate;
    const out = ctx.createGain(); out.connect(ctx.destination);
    (fx.build || ((c, s, d) => s.connect(d)))(ctx, src, out);
    src.start();
    const buf = await ctx.startRendering();
    const pcm = buf.getChannelData(0);
    let peak = 0;
    for (let i = 0; i < pcm.length; i++) peak = Math.max(peak, Math.abs(pcm[i]));
    if (peak > 0.92 || (peak > 0 && peak < 0.3)) { // keep every effect at a comfortable, non-clipping level
      const k = 0.89 / peak;
      for (let i = 0; i < pcm.length; i++) pcm[i] *= k;
    }
    return pcm;
  }

  // Opus-encodes mono 48 kHz PCM with WebCodecs. Resolves to { head: Uint8Array, packets: Uint8Array[] }.
  async function encodeOpus(pcm) {
    if (typeof AudioEncoder === "undefined") throw new Error("this system cannot encode voice effects");
    const packets = []; let head = new Uint8Array(0), failure = null;
    const enc = new AudioEncoder({
      output: (chunk, meta) => {
        const b = new Uint8Array(chunk.byteLength); chunk.copyTo(b); packets.push(b);
        const d = meta && meta.decoderConfig && meta.decoderConfig.description;
        if (d && !head.length) head = ArrayBuffer.isView(d) ? new Uint8Array(d.buffer.slice(d.byteOffset, d.byteOffset + d.byteLength)) : new Uint8Array(d.slice(0));
      },
      error: (e) => { failure = e; },
    });
    const cfg = { codec: "opus", sampleRate: RATE, numberOfChannels: 1, bitrate: 32000, opus: { application: "voip", frameDuration: 20000 } };
    const sup = await AudioEncoder.isConfigSupported(cfg);
    if (!sup.supported) throw new Error("Opus encoding is not available");
    enc.configure(cfg);
    const FRAME = 960;
    for (let off = 0; off < pcm.length && !failure; off += FRAME) {
      const frame = new Float32Array(FRAME); // the last frame is padded with silence
      frame.set(pcm.subarray(off, Math.min(off + FRAME, pcm.length)));
      const ad = new AudioData({ format: "f32", sampleRate: RATE, numberOfFrames: FRAME, numberOfChannels: 1, timestamp: Math.round((off / RATE) * 1e6), data: frame });
      enc.encode(ad); ad.close();
      if (enc.encodeQueueSize > 50) await new Promise((r) => setTimeout(r, 0));
    }
    await enc.flush(); enc.close();
    if (failure) throw failure;
    if (!packets.length) throw new Error("nothing was encoded");
    return { head, packets };
  }

  // Wire format read by the core's unpackOpus: u16 head length, head, then u16 length + bytes per packet.
  function pack(head, packets) {
    let n = 2 + head.length;
    for (const p of packets) n += 2 + p.length;
    const out = new Uint8Array(n), v = new DataView(out.buffer);
    let o = 0;
    v.setUint16(o, head.length); o += 2; out.set(head, o); o += head.length;
    for (const p of packets) { v.setUint16(o, p.length); o += 2; out.set(p, o); o += p.length; }
    return out;
  }

  window.VoiceFx = { FX, render, encodeOpus, pack, pitchShift };
})();
