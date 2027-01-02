"use strict";
// The app's own line icons: 24 x 24, round ends, one stroke width. ico("star") makes one; in the HTML, data-i="star" does.
const ICONS = {
  reply: '<path d="M9 7 4 12l5 5M4.5 12H14a6 6 0 0 1 6 6"/>',
  forward: '<path d="m15 7 5 5-5 5M19.500 12H10a6 6 0 0 0-6 6"/>',
  smile: '<circle cx="12" cy="12" r="8.500"/><path d="M8.500 14c.8 1.300 2 2 3.500 2s2.700-.7 3.500-2M9 9.700v.3M15 9.700v.3"/>',
  save: '<path d="M12 4v11M7.500 10.800 12 15.300l4.500-4.500M5 19.500h14"/>',
  star: '<path d="m12 4 2.450 5 5.550.8-4 3.900.95 5.500L12 16.600l-4.950 2.600.95-5.500-4-3.900 5.550-.8z"/>',
  check: '<path d="m5.500 12.500 4.200 4.200L18.500 8"/>',
  select: '<circle cx="12" cy="12" r="8.500"/><path d="m8.300 12.300 2.500 2.500 4.900-5.200"/>',
  sticker: '<path d="M20.500 12.500V8A4.500 4.500 0 0 0 16 3.500H8A4.500 4.500 0 0 0 3.500 8v8A4.500 4.500 0 0 0 8 20.500h4.500zM20.500 12.500h-3a4 4 0 0 0-4 4v4"/>',
  edit: '<path d="M4.500 19.500l.9-4L16 4.900a1.900 1.900 0 0 1 2.700 0l.4.400a1.900 1.900 0 0 1 0 2.700L8.500 18.600zM14 7l3 3"/>',
  trash: '<path d="M4.500 6.500h15M9.500 6.500V4.800c0-.7.6-1.300 1.300-1.300h2.400c.7 0 1.300.6 1.300 1.300v1.700M6.500 6.500l.8 12c.1 1.100 1 2 2.100 2h5.200c1.100 0 2-.9 2.100-2l.8-12M10 10.500v6M14 10.500v6"/>',
  close: '<path d="m6.500 6.500 11 11M17.500 6.500l-11 11"/>',
  up: '<path d="m6 14.500 6-6 6 6"/>', down: '<path d="m6 9.500 6 6 6-6"/>',
  send: '<path d="M12 19.500v-15M5.500 11 12 4.500l6.500 6.500"/>',
  clock: '<circle cx="12" cy="12" r="8.500"/><path d="M12 7.500V12l3 2"/>',
  warn: '<path d="M12 4.500 3.500 19.500h17zM12 10v4.500M12 17v.1"/>',
  clip: '<path d="M21 11.500l-8.600 8.600a5.500 5.500 0 0 1-7.800-7.800l9-9a3.700 3.700 0 0 1 5.200 5.200l-9 9a1.900 1.900 0 0 1-2.600-2.600l8.200-8.200"/>',
  poll: '<path d="M6 19.500v-7M12 19.500v-15M18 19.500v-10"/>',
  people: '<circle cx="9" cy="8.500" r="3.200"/><path d="M3 19c0-3.300 2.700-5.500 6-5.500s6 2.200 6 5.500M16 5.500a3.200 3.200 0 0 1 0 6M17.500 14c2.100.6 3.500 2.400 3.500 5"/>',
  person: '<circle cx="12" cy="8.500" r="3.700"/><path d="M5 19.500c0-3.600 3-6 7-6s7 2.400 7 6"/>',
  place: '<path d="M12 20.500s-6.500-5.700-6.500-10.600a6.500 6.500 0 0 1 13 0c0 4.900-6.500 10.600-6.500 10.600z"/><circle cx="12" cy="10" r="2.300"/>',
  mail: '<rect x="3.500" y="5.500" width="17" height="13" rx="3"/><path d="m4.500 8 7.500 5.500L19.500 8"/>',
  calendar: '<rect x="4" y="5.500" width="16" height="14.500" rx="3"/><path d="M4 10h16M8.500 3.500v4M15.500 3.500v4"/>',
  photo: '<rect x="3.500" y="4.500" width="17" height="15" rx="3.500"/><circle cx="9" cy="9.700" r="1.600"/><path d="m5 17.500 4.500-4 3 2.500 3.500-3.500 4 4"/>',
  video: '<rect x="3.500" y="6" width="12" height="12" rx="3.200"/><path d="m15.500 11 5-3v8l-5-3"/>',
  mic: '<rect x="9" y="3.500" width="6" height="10.500" rx="3"/><path d="M5.500 11a6.500 6.500 0 0 0 13 0M12 17.500v3"/>',
  file: '<path d="M13.500 3.500H8a2.500 2.500 0 0 0-2.500 2.500v12A2.500 2.500 0 0 0 8 20.500h8a2.500 2.500 0 0 0 2.500-2.500V8.500zM13.500 3.500v5h5"/>',
  once: '<circle cx="12" cy="12" r="8.500" stroke-dasharray="3.200 2.800"/><path d="m10.500 9.600 2-1.300v7.400"/>',
  phone: '<rect x="7" y="3.500" width="10" height="17" rx="2.800"/><path d="M11 17.500h2"/>',
  lock: '<rect x="5.500" y="10.500" width="13" height="10" rx="3"/><path d="M8.500 10.500V8a3.500 3.500 0 0 1 7 0v2.500"/>',
  gear: '<path d="M4 7.500h9M17.500 7.500H20M4 16.500h2.500M11 16.500h9"/><circle cx="15.200" cy="7.500" r="2.300"/><circle cx="8.800" cy="16.500" r="2.300"/>',
  play: '<path d="M8 5.800v12.400c0 .8.9 1.300 1.600.9l9.400-6.200c.6-.4.6-1.300 0-1.700L9.600 4.900C8.900 4.500 8 5 8 5.800z" fill="currentColor"/>',
  pause: '<path d="M8.500 6v12M15.500 6v12" stroke-width="3.400"/>',
  stop: '<rect x="6.500" y="6.500" width="11" height="11" rx="2.500" fill="currentColor"/>',
  nuke: '<circle cx="12" cy="12" r="1.500" fill="currentColor"/><path d="M10.200 8.900 7.700 4.500a8.600 8.600 0 0 1 8.600 0l-2.500 4.400M15.600 12h5a8.600 8.600 0 0 1-4.300 7.500l-2.500-4.400M10.200 15.100l-2.500 4.400A8.600 8.600 0 0 1 3.400 12h5"/>',
};
function ico(name, size = 18) {
  const s = document.createElement("span");
  s.className = "ico";
  s.innerHTML = `<svg viewBox="0 0 24 24" width="${size}" height="${size}" fill="none" stroke="currentColor" stroke-width="1.800" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">${ICONS[name]}</svg>`;
  return s;
}
for (const el of document.querySelectorAll("[data-i]")) el.replaceChildren(ico(el.dataset.i));

// The one-line previews (made by the core and by label()) start with an emoji or a [kind]. Show an icon there instead.
const PREVIEW_ICONS = [["\u{1F4CA} ", "poll"], ["\u{1F4CD} ", "place"], ["\u{1F464} ", "person"], ["\u2709\uFE0F ", "mail"], ["\u{1F4C5} ", "calendar"],
  ["[image]", "photo", "Photo"], ["[video]", "video", "Video"], ["[video note]", "video", "Video note"], ["[voice message]", "mic", "Voice message"],
  ["[sticker]", "sticker", "Sticker"], ["[file]", "file", "File"]];
function previewLine(text) {
  for (const [start, name, word] of PREVIEW_ICONS) if (word ? text === start : text.startsWith(start)) return [ico(name, 15), word || text.slice(start.length)];
  const once = /^\[one-time (.+)\]$/.exec(text);
  return once ? [ico("once", 15), "One-time " + once[1]] : [text];
}
