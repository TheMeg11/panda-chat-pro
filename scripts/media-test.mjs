// Attachments end-to-end: every media type the composer sends (photos, voice
// notes from Chrome/Firefox/Safari/WAV fallback, video, documents, E2EE
// ciphertext), the security envelope around downloads, Range seeking and
// guest uploads. Usage: PC_BASE=http://127.0.0.1:8090 node scripts/media-test.mjs
import { randomBytes } from "node:crypto";
import zlib from "node:zlib";
import { createHash } from "node:crypto";
/** Sign-up proof-of-work (see server/signup_guard.go): SHA-256(salt:nonce) with `bits` leading zero bits. */
const powNonce = (cap) => {
  if (!cap.pow || !cap.pow.bits) return "0";
  const lz = (b) => { let z = 0; for (const x of b) { if (x === 0) { z += 8; continue; } return z + Math.clz32(x) - 24; } return z; };
  for (let n = 0; ; n++) if (lz(createHash("sha256").update(`${cap.pow.salt}:${n}`).digest()) >= cap.pow.bits) return String(n);
};
/** Honour the server's minimum form time (REGISTER_MIN_SECONDS). */
const capWait = (cap) => new Promise((r) => setTimeout(r, (cap.minSeconds ?? 0) * 1000 + (cap.minSeconds ? 150 : 0)));


const B = process.env.PC_BASE ?? "http://127.0.0.1:8090";
let fails = 0;
const check = (l, ok, extra = "") => {
  console.log(ok ? "OK  " : "FAIL", l, ok ? "" : JSON.stringify(extra).slice(0, 300));
  if (!ok) fails++;
};

class C {
  jar = new Map();
  ck = () => [...this.jar].map(([k, v]) => `${k}=${v}`).join("; ");
  async req(method, path, body, headers = {}) {
    const r = await fetch(B + path, { method, body, redirect: "manual", headers: { origin: B, cookie: this.ck(), ...headers } });
    for (const c of r.headers.getSetCookie()) { const kv = c.split(";")[0]; this.jar.set(kv.split("=")[0], kv.slice(kv.indexOf("=") + 1)); }
    const buf = Buffer.from(await r.arrayBuffer());
    let json = null; try { json = JSON.parse(buf.toString()); } catch {}
    return { status: r.status, json, buf, h: r.headers };
  }
  act = (n, f) => this.req("POST", "/api/actions/" + n, new URLSearchParams(f), { "content-type": "application/x-www-form-urlencoded" }).then((r) => r.json);
}
const solve = (q) => String((q.match(/\d+/g) ?? []).map(Number).reduce((a, b) => a + b, 0));
async function register(c, u) {
  const cap = (await c.req("GET", "/api/captcha")).json;
  await capWait(cap);
  return c.act("register", { username: u, displayName: u, password: "password123", confirm: "password123", captchaToken: cap.token, captchaAnswer: solve(cap.question), powNonce: powNonce(cap), remember: "on" });
}
function png(w, h) {
  const t = Array.from({ length: 256 }, (_, n) => { let c = n; for (let k = 0; k < 8; k++) c = c & 1 ? 0xedb88320 ^ (c >>> 1) : c >>> 1; return c >>> 0; });
  const crc = (b) => { let c = 0xffffffff; for (const x of b) c = t[(c ^ x) & 255] ^ (c >>> 8); return (c ^ 0xffffffff) >>> 0; };
  const chunk = (ty, d) => { const l = Buffer.alloc(4); l.writeUInt32BE(d.length); const td = Buffer.concat([Buffer.from(ty), d]); const c = Buffer.alloc(4); c.writeUInt32BE(crc(td)); return Buffer.concat([l, td, c]); };
  const ih = Buffer.alloc(13); ih.writeUInt32BE(w, 0); ih.writeUInt32BE(h, 4); ih[8] = 8; ih[9] = 2;
  const raw = Buffer.alloc((w * 3 + 1) * h, 0x7f);
  for (let y = 0; y < h; y++) raw[y * (w * 3 + 1)] = 0;
  return Buffer.concat([Buffer.from([137, 80, 78, 71, 13, 10, 26, 10]), chunk("IHDR", ih), chunk("IDAT", zlib.deflateSync(raw)), chunk("IEND", Buffer.alloc(0))]);
}
const ftyp = (brand, size = 2048) => { const b = Buffer.alloc(size); b.writeUInt32BE(24, 0); b.write("ftyp", 4); b.write(brand, 8); return b; };
const pad = (head, size = 2048) => Buffer.concat([head, Buffer.alloc(Math.max(0, size - head.length), 1)]);

const FIX = {
  jpeg:     { bytes: pad(Buffer.from([0xff, 0xd8, 0xff, 0xe0, 0, 16, 0x4a, 0x46, 0x49, 0x46, 0, 1])), name: "photo.jpg", type: "image/jpeg", want: "image/jpeg", inline: true },
  png:      { bytes: png(64, 48), name: "screenshot.png", type: "image/png", want: "image/png", inline: true },
  webp:     { bytes: pad(Buffer.concat([Buffer.from("RIFF"), Buffer.alloc(4), Buffer.from("WEBPVP8 ")])), name: "sticker.webp", type: "image/webp", want: "image/webp", inline: true },
  gif:      { bytes: pad(Buffer.from("GIF89a\x01\x00\x01\x00\x00\x00\x00")), name: "anim.gif", type: "image/gif", want: "image/gif", inline: true },
  voiceWebm:{ bytes: pad(Buffer.from([0x1a, 0x45, 0xdf, 0xa3, 0x9f, 0x42, 0x86, 0x81, 1, 0x42, 0xf7, 0x81])), name: "voice-7s-abc.webm", type: "audio/webm;codecs=opus", want: "audio/webm", inline: true },
  voiceSafari:{ bytes: ftyp("iso5"), name: "voice-4s-abc.mp4", type: "audio/mp4", want: "audio/mp4", inline: true },
  voiceOgg: { bytes: pad(Buffer.from("OggS\x00\x02\x00\x00\x00\x00\x00\x00")), name: "voice-3s-abc.ogg", type: "audio/ogg", want: "audio/ogg", inline: true },
  voiceWav: { bytes: pad(Buffer.concat([Buffer.from("RIFF"), Buffer.alloc(4), Buffer.from("WAVEfmt ")])), name: "voice-2s-abc.wav", type: "audio/wav", want: "audio/wav", inline: true },
  mp3:      { bytes: pad(Buffer.from("ID3\x04\x00\x00\x00\x00\x00\x00\x00\x00")), name: "song.mp3", type: "audio/mpeg", want: "audio/mpeg", inline: true },
  video:    { bytes: ftyp("isom"), name: "clip.mp4", type: "video/mp4", want: "video/mp4", inline: true },
  videoWebm:{ bytes: pad(Buffer.from([0x1a, 0x45, 0xdf, 0xa3, 0x9f, 0x42, 0x86, 0x81, 1, 0x42, 0xf7, 0x81])), name: "screen.webm", type: "video/webm", want: "video/webm", inline: true },
  heic:     { bytes: ftyp("heic"), name: "IMG_0001.HEIC", type: "image/heic", want: "application/octet-stream", inline: false },
  pdf:      { bytes: pad(Buffer.from("%PDF-1.7\n%âãÏÓ\n")), name: "invoice.pdf", type: "application/pdf", want: "application/octet-stream", inline: false },
  docx:     { bytes: pad(Buffer.from([0x50, 0x4b, 0x03, 0x04, 20, 0, 6, 0, 8, 0, 0, 0])), name: "report.docx", type: "application/vnd.openxmlformats-officedocument.wordprocessingml.document", want: "application/octet-stream", inline: false },
  rar:      { bytes: pad(Buffer.from("Rar!\x1a\x07\x01\x00\x00\x00\x00\x00")), name: "archive.rar", type: "application/x-rar", want: "application/octet-stream", inline: false },
  e2ee:     { bytes: randomBytes(4096), name: "encrypted.bin", type: "application/octet-stream", want: "application/octet-stream", inline: false },
  tinyText: { bytes: Buffer.from("hi"), name: "note.txt", type: "text/plain", want: "application/octet-stream", inline: false },
  // hostile: must never render inline
  svg:      { bytes: Buffer.from('<svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)"><script>alert(2)</script></svg>'), name: "x.svg", type: "image/svg+xml", want: "application/octet-stream", inline: false },
  html:     { bytes: Buffer.from("<!doctype html><script>alert(document.cookie)</script>"), name: "x.html", type: "text/html", want: "application/octet-stream", inline: false },
  fakeJpeg: { bytes: Buffer.from("<script>alert(1)</script>".repeat(10)), name: "evil.jpg", type: "image/jpeg", want: "application/octet-stream", inline: false },
};

const sfx = Date.now().toString(36).slice(-5);
const a = new C(), b = new C();
check("register sender", (await register(a, `ma${sfx}`))?.ok);
check("register peer", (await register(b, `mb${sfx}`))?.ok);
const me = (await a.req("GET", "/api/me")).json;
check("/api/me exposes fileMaxMB", me?.features?.fileMaxMB === 15, me?.features);
const dm = (await a.act("startDm", { username: `mb${sfx}` })).redirect.split("/").pop();

const upload = async (c, path, f) => {
  const fd = new FormData();
  fd.set("file", new Blob([f.bytes], { type: f.type }), f.name);
  return c.req("POST", path, fd);
};
let n = 0;
for (const [label, f] of Object.entries(FIX)) {
  // the file-upload rate limit is 8/min per member; spread the fixtures over two rooms' members
  const up = await upload(a, `/api/rooms/${dm}/files`, f);
  if (up.status === 429) { console.log("     (rate limited — waiting 60s)"); await new Promise((r) => setTimeout(r, 61_000)); }
  const res = up.status === 429 ? await upload(a, `/api/rooms/${dm}/files`, f) : up;
  check(`upload ${label} → ${f.want}`, res.status === 201 && res.json?.mime === f.want, [res.status, res.json]);
  if (res.status !== 201) continue;
  const post = await a.req("POST", `/api/rooms/${dm}/messages`, JSON.stringify({ body: label === "voiceWebm" ? "" : label, fileId: res.json.id, clientId: `media-${String(++n).padStart(4, "0")}` }), { "content-type": "application/json" });
  check(`  message with ${label}`, post.status === 200, post.json);
  const get = await b.req("GET", `/api/files/${res.json.id}`);
  const disp = get.h.get("content-disposition") ?? "";
  check(`  peer downloads ${label} (${f.inline ? "inline" : "attachment"}, nosniff)`,
    get.status === 200 && get.buf.equals(f.bytes) && get.h.get("content-type") === f.want &&
    disp.startsWith(f.inline ? "inline" : "attachment") && get.h.get("x-content-type-options") === "nosniff" &&
    /sandbox/.test(get.h.get("content-security-policy") ?? ""),
    [get.status, get.h.get("content-type"), disp, get.buf.length]);
  if (label === "voiceSafari") {
    const range = await b.req("GET", `/api/files/${res.json.id}`, undefined, { range: "bytes=0-99" });
    check("  Range request (iOS voice seeking) → 206", range.status === 206 && range.buf.length === 100, [range.status, range.buf.length]);
  }
}

const hist = (await b.req("GET", `/api/rooms/${dm}/messages?after=0`)).json;
const voice = hist?.messages?.find((m) => m.file?.name?.startsWith("voice-7s"));
check("peer sees voice note with audio mime", voice?.file?.mime === "audio/webm", voice);
check("peer sees all attachment messages", (hist?.messages ?? []).filter((m) => m.file).length === Object.keys(FIX).length, (hist?.messages ?? []).length);

await new Promise((r) => setTimeout(r, 61_000)); // fresh rate-limit window for the edge cases
const empty = await upload(a, `/api/rooms/${dm}/files`, { bytes: Buffer.alloc(0), name: "empty.txt", type: "text/plain" });
check("empty file rejected", empty.status === 400, [empty.status, empty.json]);
const huge = await upload(a, `/api/rooms/${dm}/files`, { bytes: Buffer.alloc(16 * 1024 * 1024, 7), name: "big.bin", type: "application/octet-stream" });
check("over the 15 MB cap → 413 fileTooBig", huge.status === 413 && huge.json?.error === "fileTooBig", [huge.status, huge.json]);
const outsider = new C();
await register(outsider, `mc${sfx}`);
const steal = await outsider.req("GET", `/api/files/${voice?.file?.id}`);
check("non-member cannot download", steal.status === 403 || steal.status === 404, steal.status);
const noOrigin = await fetch(`${B}/api/rooms/${dm}/files`, { method: "POST", body: (() => { const fd = new FormData(); fd.set("file", new Blob([FIX.png.bytes]), "a.png"); return fd; })(), headers: { cookie: a.ck(), origin: "https://evil.example" } });
check("cross-origin upload blocked (CSRF)", noOrigin.status === 403, noOrigin.status);

// guests upload through the invite link
const room = await a.act("createRoom", { name: "Media room", description: "" });
const rid = room.redirect.split("/").pop();
const info = (await a.req("GET", `/api/rooms/${rid}`)).json;
const token = (info.room?.inviteUrl ?? info.inviteUrl ?? "").split("/r/")[1];
const g = new C();
const join = await g.act("joinRoom", { token, nickname: "Guest" });
check("guest joins", join?.ok, join);
const gup = await upload(g, `/api/r/${token}/files`, FIX.png);
check("guest uploads a photo", gup.status === 201 && gup.json?.mime === "image/png", [gup.status, gup.json]);
const gpost = await g.req("POST", `/api/r/${token}/messages`, JSON.stringify({ body: "", fileId: gup.json?.id, clientId: "guest-media-01" }), { "content-type": "application/json" });
check("guest sends the photo", gpost.status === 200, gpost.json);

console.log(fails ? `FAILS: ${fails}` : "ALL OK");
process.exit(fails ? 1 : 0);
