// Sign-up protection (Layer 1) + VIP media policy, end to end, against a
// server started with the PRODUCTION defaults (POW_BITS=18,
// REGISTER_MIN_SECONDS=3, REGISTER_IP_HOURLY=3, MEDIA_POLICY=vip).
// Usage: PC_BASE=http://127.0.0.1:8097 node scripts/guard-test.mjs  (fresh DATA_DIR)
import { createHash } from "node:crypto";

const B = process.env.PC_BASE ?? "http://127.0.0.1:8090";
let fails = 0;
const check = (l, ok, extra = "") => {
  console.log(ok ? "OK  " : "FAIL", l, ok ? "" : JSON.stringify(extra).slice(0, 300));
  if (!ok) fails++;
};
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

class C {
  constructor(ip) {
    this.ip = ip;
  }
  jar = new Map();
  ck = () => [...this.jar].map(([k, v]) => `${k}=${v}`).join("; ");
  async req(method, path, body, headers = {}) {
    const r = await fetch(B + path, { method, body, redirect: "manual", headers: { origin: B, cookie: this.ck(), "x-forwarded-for": this.ip, ...headers } });
    for (const c of r.headers.getSetCookie()) { const kv = c.split(";")[0]; this.jar.set(kv.split("=")[0], kv.slice(kv.indexOf("=") + 1)); }
    const buf = Buffer.from(await r.arrayBuffer());
    let json = null; try { json = JSON.parse(buf.toString()); } catch {}
    return { status: r.status, json, buf };
  }
  act = (n, f) => this.req("POST", "/api/actions/" + n, new URLSearchParams(f), { "content-type": "application/x-www-form-urlencoded" }).then((r) => r.json);
}
const solve = (q) => String((q.match(/\d+/g) ?? []).map(Number).reduce((a, b) => a + b, 0));
const lz = (b) => { let z = 0; for (const x of b) { if (x === 0) { z += 8; continue; } return z + Math.clz32(x) - 24; } return z; };
const powCache = new Map();
const powNonce = (cap) => { if (powCache.has(cap.token)) return powCache.get(cap.token); for (let n = 0; ; n++) if (lz(createHash("sha256").update(`${cap.pow.salt}:${n}`).digest()) >= cap.pow.bits) { powCache.set(cap.token, String(n)); return String(n); } };
const form = (u, cap, extra = {}) => ({ username: u, displayName: u, password: "password123", confirm: "password123", captchaToken: cap.token, captchaAnswer: solve(cap.question), powNonce: powNonce(cap), ...extra });
const captcha = async (c) => (await c.req("GET", "/api/captcha")).json;
const sfx = Date.now().toString(36).slice(-5);

/* ---- 1. challenge ---- */
const a = new C("198.51.100.7");
let cap = await captcha(a);
check("captcha has pow + minSeconds", cap.pow?.bits >= 18 && cap.pow.salt && cap.minSeconds === 3 && !/a=|ans/i.test(cap.token), cap);
let t = Date.now();
const nonce = powNonce(cap);
console.log(`     (pow ${cap.pow.bits} bits solved in ${Date.now() - t} ms by Node)`);
// the cheap "too fast" check runs first and does NOT burn the token
let r = await a.act("register", form(`ga${sfx}`, cap));
check("instant submit → tooFast", r.error === "tooFast", r);
await sleep(cap.minSeconds * 1000 + 200);
r = await a.act("register", form(`ga${sfx}`, cap, { powNonce: "" }));
check("missing proof-of-work → powInvalid", r.error === "powInvalid", r);
r = await a.act("register", form(`ga${sfx}`, cap, { powNonce: String(Number(nonce) + 1) }));
check("wrong nonce → powInvalid (almost surely)", r.error === "powInvalid", r);
r = await a.act("register", form(`ga${sfx}`, cap, { website: "http://spam.example" }));
check("honeypot filled → rejected", r.error === "captchaWrong", r);
r = await a.act("register", form(`ga${sfx}`, cap));
check("same token after waiting → registered", r.ok === true, r);
r = await new C("198.51.100.8").act("register", form(`gz${sfx}`, cap));
check("token replay → captchaExpired", r.error === "captchaExpired", r);

/* ---- 2. per-IP hourly limit (3) ---- */
const ip = new C("198.51.100.7");
const results = [];
for (let i = 0; i < 3; i++) {
  const c2 = await captcha(ip);
  await sleep(c2.minSeconds * 1000 + 150);
  results.push((await ip.act("register", form(`gi${i}${sfx}`, c2))).error ?? "ok");
}
check("same IP: accounts 2–3 ok, 4th rateLimited", results.join(",") === "ok,ok,rateLimited", results);

/* ---- 3. VIP media policy ---- */
const me = (await a.req("GET", "/api/me")).json;
check("/api/me: policy vip, canSendMedia=false", me.features?.mediaPolicy === "vip" && me.features?.canSendMedia === false && me.user?.vip === false, me.features);
const room = (await a.act("createRoom", { name: "Policy room", description: "" })).redirect.split("/").pop();
const PNG = Buffer.from("89504e470d0a1a0a0000000d49484452000000010000000108060000001f15c4890000000d4944415478da63f8ffff3f0005fe02fea7d6a4b30000000049454e44ae426082", "hex");
const wav = (() => { const n = 8000, b = Buffer.alloc(44 + n); b.write("RIFF", 0); b.writeUInt32LE(36 + n, 4); b.write("WAVEfmt ", 8); b.writeUInt32LE(16, 16); b.writeUInt16LE(1, 20); b.writeUInt16LE(1, 22); b.writeUInt32LE(8000, 24); b.writeUInt32LE(8000, 28); b.writeUInt16LE(1, 32); b.writeUInt16LE(8, 34); b.write("data", 36); b.writeUInt32LE(n, 40); return b; })();
const upload = (c, bytes, name, type) => { const fd = new FormData(); fd.set("file", new Blob([bytes], { type }), name); return c.req("POST", `/api/rooms/${room}/files`, fd); };
let up = await upload(a, PNG, "a.png", "image/png");
check("non-VIP photo → 403 mediaVipOnly", up.status === 403 && up.json?.error === "mediaVipOnly", up.json);
up = await upload(a, wav, "voice.wav", "audio/wav");
check("non-VIP voice note → accepted", up.status === 201 && up.json?.mime?.startsWith("audio/"), up.json);
const big = Buffer.concat([wav, Buffer.alloc(4 * 1048576)]);
up = await upload(a, big, "long.wav", "audio/wav");
check("non-VIP voice over VOICE_MAX_MB → 413", up.status === 413, up.json);
const gif = await a.req("GET", "/api/gifs/search?q=cat");
check("non-VIP GIF search → 403", gif.status === 403 && gif.json?.error === "mediaVipOnly", gif.json);
const txt = await a.req("POST", `/api/rooms/${room}/messages`, JSON.stringify({ body: "text always works", clientId: "guard-0001" }), { "content-type": "application/json" });
check("non-VIP text → ok", txt.status === 200 || txt.status === 201, txt.json);

/* ---- 4. admin grants VIP ---- */
const ad = new C("192.0.2.1");
r = await ad.act("adminLogin", { username: "admin", password: process.env.PC_ADMIN_PASSWORD ?? "admin-pass-123" });
check("admin login", r?.ok, r);
const users = (await ad.req("GET", `/api/admin/users?q=ga${sfx}`)).json?.users ?? [];
const target = users.find((u) => u.username === `ga${sfx}`);
r = await ad.act("admin", { op: "user.update", id: target?.id, status: "active", maxRooms: "", vip: "on" });
check("admin sets VIP", r?.ok, r);
const ov = (await ad.req("GET", "/api/admin/overview")).json;
check("overview counts VIP users", ov?.vipUsers === 1, ov?.vipUsers);
up = await upload(a, PNG, "a.png", "image/png");
check("VIP photo → accepted", up.status === 201 && up.json?.mime === "image/png", up.json);
const me2 = (await a.req("GET", "/api/me")).json;
check("/api/me: canSendMedia=true for VIP", me2.features?.canSendMedia === true && me2.user?.vip === true, me2.features);
const st = (await ad.req("GET", "/api/admin/settings")).json;
check("admin settings expose guard + policy", st?.guard?.powBits === 18 && st?.settings?.mediaPolicy === "vip" && st?.voiceMaxMB === 3, st);

console.log(fails ? `${fails} FAILED` : "ALL GUARD TESTS PASSED");
process.exit(fails ? 1 : 0);
