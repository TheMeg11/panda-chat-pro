// Seeds a demo world on a running server: two accounts with a DM, a group room
// with a guest, a photo, a real playable voice note, a document and an avatar.
// Usage: PC_BASE=http://127.0.0.1:8090 node scripts/seed-demo.mjs [avatar.png] [photo.webp]
import { readFileSync, existsSync } from "node:fs";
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
const [avatarPath, photoPath = "web/public/panda-hero.webp"] = process.argv.slice(2);

class C {
  jar = new Map();
  ck = () => [...this.jar].map(([k, v]) => `${k}=${v}`).join("; ");
  async req(method, path, body, headers = {}) {
    const r = await fetch(B + path, { method, body, redirect: "manual", headers: { origin: B, cookie: this.ck(), ...headers } });
    for (const c of r.headers.getSetCookie()) { const kv = c.split(";")[0]; this.jar.set(kv.split("=")[0], kv.slice(kv.indexOf("=") + 1)); }
    const t = await r.text(); try { return JSON.parse(t); } catch { return { status: r.status, text: t }; }
  }
  act = (n, f) => this.req("POST", "/api/actions/" + n, f instanceof FormData ? f : new URLSearchParams(f), f instanceof FormData ? {} : { "content-type": "application/x-www-form-urlencoded" });
  say = (endpoint, body, extra = {}) => this.req("POST", endpoint, JSON.stringify({ body, clientId: "seed-" + Math.random().toString(36).slice(2, 12), ...extra }), { "content-type": "application/json" });
  async upload(endpoint, bytes, name, type) {
    const fd = new FormData();
    fd.set("file", new Blob([bytes], { type }), name);
    const r = await this.req("POST", endpoint.replace(/\/messages$/, "/files"), fd);
    if (!r.id) throw new Error("upload failed: " + JSON.stringify(r));
    return r.id;
  }
}
const solve = (q) => String((q.replace(/[۰-۹]/g, (c) => "۰۱۲۳۴۵۶۷۸۹".indexOf(c)).match(/\d+/g) ?? []).map(Number).reduce((a, b) => a + b, 0));
async function account(username, displayName, password) {
  const c = new C();
  const cap = await c.req("GET", "/api/captcha");
  await capWait(cap);
  let r = await c.act("register", { username, displayName, password, confirm: password, captchaToken: cap.token, captchaAnswer: solve(cap.question), powNonce: powNonce(cap), remember: "on" });
  if (!r.ok) r = await c.act("login", { username, password, remember: "on" }); // re-running the seed
  if (!r.ok) throw new Error(`${username}: ${JSON.stringify(r)}`);
  return c;
}

// a real, playable 4-second voice note: a soft three-note chime (16 kHz mono WAV)
function chimeWav(seconds = 4, rate = 16000) {
  const n = seconds * rate, data = Buffer.alloc(n * 2);
  const notes = [[0, 659.25], [0.45, 783.99], [0.9, 987.77], [2.0, 783.99], [2.4, 1046.5]];
  for (let i = 0; i < n; i++) {
    const t = i / rate; let v = 0;
    for (const [start, f] of notes) if (t >= start) { const k = t - start; v += Math.sin(2 * Math.PI * f * k) * Math.exp(-3.2 * k) * 0.28; }
    data.writeInt16LE(Math.max(-1, Math.min(1, v)) * 32767 | 0, i * 2);
  }
  const h = Buffer.alloc(44);
  h.write("RIFF", 0); h.writeUInt32LE(36 + data.length, 4); h.write("WAVE", 8); h.write("fmt ", 12);
  h.writeUInt32LE(16, 16); h.writeUInt16LE(1, 20); h.writeUInt16LE(1, 22); h.writeUInt32LE(rate, 24);
  h.writeUInt32LE(rate * 2, 28); h.writeUInt16LE(2, 32); h.writeUInt16LE(16, 34); h.write("data", 36); h.writeUInt32LE(data.length, 40);
  return Buffer.concat([h, data]);
}
function tinyPdf(text) {
  const objs = ["<< /Type /Catalog /Pages 2 0 R >>", "<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
    "<< /Type /Page /Parent 2 0 R /MediaBox [0 0 420 200] /Contents 4 0 R /Resources << /Font << /F1 5 0 R >> >> >>",
    null, "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>"];
  const stream = `BT /F1 20 Tf 30 110 Td (${text}) Tj ET`;
  objs[3] = `<< /Length ${stream.length} >>\nstream\n${stream}\nendstream`;
  let out = "%PDF-1.4\n"; const offs = [];
  objs.forEach((o, i) => { offs.push(out.length); out += `${i + 1} 0 obj\n${o}\nendobj\n`; });
  const xref = out.length;
  out += `xref\n0 ${objs.length + 1}\n0000000000 65535 f \n` + offs.map((o) => String(o).padStart(10, "0") + " 00000 n \n").join("");
  out += `trailer\n<< /Size ${objs.length + 1} /Root 1 0 R >>\nstartxref\n${xref}\n%%EOF\n`;
  return Buffer.from(out, "latin1");
}
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

const demo = await account("demo", "کاربر دمو", "demo12345");
const sara = await account("sara", "سارا", "sara12345");
const reza = await account("reza", "رضا", "reza12345");

if (avatarPath && existsSync(avatarPath)) {
  const fd = new FormData();
  fd.set("avatar", new Blob([readFileSync(avatarPath)], { type: "image/png" }), "avatar.png");
  const r = await sara.act("uploadAvatar", fd);
  console.log("sara avatar:", r.ok ? "ok" : r);
}

// --- DM demo ↔ sara ---
const dm = (await sara.act("startDm", { username: "demo" })).redirect.split("/").pop();
const dmEp = `/api/rooms/${dm}/messages`;
await demo.act("startDm", { username: "sara" });
await sara.say(dmEp, "سلام! به Panda Chat خوش اومدی 🐼");
await sleep(150);
await demo.say(dmEp, "سلام سارا! ممنون، چه سریع پیام‌ها می‌رسه 😍");
await sleep(150);
await sara.say(dmEp, "آره، الان همه‌چیز realtime هست. یه عکس هم برات می‌فرستم:");
const photo = await sara.upload(dmEp, readFileSync(photoPath), "panda.webp", "image/webp");
await sara.say(dmEp, "", { fileId: photo });
await sleep(150);
const voice = await sara.upload(dmEp, chimeWav(), "voice-4s-demo.wav", "audio/wav");
await sara.say(dmEp, "", { fileId: voice });
await sleep(150);
await demo.say(dmEp, "عالیه! فایل‌ها رو هم می‌شه با کشیدن و رها کردن (drag & drop) فرستاد؟");
await sleep(150);
await sara.say(dmEp, "بله 👌 فقط فایل رو بکش روی صفحه‌ی چت. یا Ctrl+V برای اسکرین‌شات.");

// --- group room owned by demo ---
const room = (await demo.act("createRoom", { name: "تیم پروژه", description: "اتاق نمونه برای تست" })).redirect.split("/").pop();
const info = await demo.req("GET", `/api/rooms/${room}`);
const token = (info.room?.inviteUrl ?? info.inviteUrl ?? "").split("/r/")[1];
const roomEp = `/api/rooms/${room}/messages`;
await reza.act("joinRoom", { token, nickname: "رضا" });
await sara.act("joinRoom", { token, nickname: "سارا" });
const guest = new C();
await guest.act("joinRoom", { token, nickname: "مهمان" });
await demo.say(roomEp, "به اتاق تیم پروژه خوش اومدید! 👋");
await sleep(150);
await reza.say(roomEp, "سلام به همه. گزارش این هفته رو آپلود می‌کنم.");
const pdf = await reza.upload(roomEp, tinyPdf("Panda Chat - weekly report"), "گزارش-هفتگی.pdf", "application/pdf");
await reza.say(roomEp, "", { fileId: pdf });
await sleep(150);
await guest.say(`/api/r/${token}/messages`, "سلام، من از طریق لینک دعوت به‌عنوان مهمان اومدم 🙂");
await sleep(150);
await sara.say(roomEp, "ممنون رضا 🙏");

console.log("demo world ready");
console.log("  login: demo / demo12345   (peers: sara / sara12345, reza / reza12345)");
console.log("  invite link: " + (info.room?.inviteUrl ?? info.inviteUrl));
