// Realtime + avatar end-to-end test (Node 22+: global fetch + WebSocket).
// Usage: PC_BASE=http://127.0.0.1:8090 node scripts/realtime-test.mjs  (fresh DATA_DIR)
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
const check = (label, ok, extra = "") => {
  console.log(ok ? "OK  " : "FAIL", label, ok ? "" : JSON.stringify(extra).slice(0, 300));
  if (!ok) fails++;
};
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

class Client {
  jar = new Map();
  cookie() {
    return [...this.jar].map(([k, v]) => `${k}=${v}`).join("; ");
  }
  async req(method, path, body, headers = {}) {
    const res = await fetch(B + path, { method, body, headers: { origin: B, cookie: this.cookie(), ...headers }, redirect: "manual" });
    for (const c of res.headers.getSetCookie?.() ?? []) {
      const [kv] = c.split(";");
      const i = kv.indexOf("=");
      this.jar.set(kv.slice(0, i), kv.slice(i + 1));
    }
    const text = await res.text();
    let json = null;
    try {
      json = JSON.parse(text);
    } catch {}
    return { status: res.status, json, text };
  }
  act(name, fields) {
    return this.req("POST", `/api/actions/${name}`, new URLSearchParams(fields), { "content-type": "application/x-www-form-urlencoded" }).then((r) => r.json);
  }
  ws() {
    const ws = new WebSocket(B.replace(/^http/, "ws") + "/ws", { headers: { cookie: this.cookie(), origin: B } });
    const inbox = [];
    ws.onmessage = (e) => inbox.push(JSON.parse(e.data));
    const opened = new Promise((r, j) => {
      ws.onopen = r;
      ws.onerror = j;
    });
    const waitFor = async (pred, ms = 3000) => {
      const end = Date.now() + ms;
      while (Date.now() < end) {
        const i = inbox.findIndex(pred);
        if (i >= 0) return inbox.splice(i, 1)[0];
        await sleep(25);
      }
      return null;
    };
    return { ws, inbox, opened, waitFor, send: (v) => ws.send(JSON.stringify(v)) };
  }
}

const solve = (q) => String((q.match(/\d+/g) ?? []).map(Number).reduce((a, b) => a + b, 0));
async function register(c, u) {
  const cap = (await c.req("GET", "/api/captcha")).json;
  await capWait(cap);
  return c.act("register", { username: u, displayName: u, password: "password123", confirm: "password123", captchaToken: cap.token, captchaAnswer: solve(cap.question), powNonce: powNonce(cap), remember: "on" });
}

// tiny PNG encoder (RGB, no filter) for a non-square test picture
function png(w, h) {
  const crcT = Array.from({ length: 256 }, (_, n) => {
    let c = n;
    for (let k = 0; k < 8; k++) c = c & 1 ? 0xedb88320 ^ (c >>> 1) : c >>> 1;
    return c >>> 0;
  });
  const crc = (buf) => {
    let c = 0xffffffff;
    for (const b of buf) c = crcT[(c ^ b) & 0xff] ^ (c >>> 8);
    return (c ^ 0xffffffff) >>> 0;
  };
  const chunk = (type, data) => {
    const len = Buffer.alloc(4);
    len.writeUInt32BE(data.length);
    const td = Buffer.concat([Buffer.from(type), data]);
    const c = Buffer.alloc(4);
    c.writeUInt32BE(crc(td));
    return Buffer.concat([len, td, c]);
  };
  const ihdr = Buffer.alloc(13);
  ihdr.writeUInt32BE(w, 0);
  ihdr.writeUInt32BE(h, 4);
  ihdr[8] = 8;
  ihdr[9] = 2;
  const raw = Buffer.alloc((w * 3 + 1) * h);
  for (let y = 0; y < h; y++)
    for (let x = 0; x < w; x++) {
      const o = y * (w * 3 + 1) + 1 + x * 3;
      raw[o] = (x * 7) & 255;
      raw[o + 1] = (y * 3) & 255;
      raw[o + 2] = ((x ^ y) * 5) & 255;
    }
  return Buffer.concat([Buffer.from([137, 80, 78, 71, 13, 10, 26, 10]), chunk("IHDR", ihdr), chunk("IDAT", zlib.deflateSync(raw)), chunk("IEND", Buffer.alloc(0))]);
}
function jpegSize(buf) {
  for (let i = 2; i < buf.length; ) {
    if (buf[i] !== 0xff) return null;
    const m = buf[i + 1];
    const len = buf.readUInt16BE(i + 2);
    if (m >= 0xc0 && m <= 0xc3) return { h: buf.readUInt16BE(i + 5), w: buf.readUInt16BE(i + 7) };
    i += 2 + len;
  }
  return null;
}

const a = new Client();
const b = new Client();
const suffix = Date.now().toString(36).slice(-5);
check("register a", (await register(a, `rta${suffix}`))?.ok);
check("register b", (await register(b, `rtb${suffix}`))?.ok);
const dm = await a.act("startDm", { username: `rtb${suffix}` });
check("start dm", dm?.ok && dm.redirect, dm);
const roomId = dm.redirect.split("/").pop();

const wa = a.ws();
const wb = b.ws();
await Promise.all([wa.opened, wb.opened]);
check("ws open", true);
wa.send({ t: "sub", room: roomId });
wb.send({ t: "sub", room: roomId });
const subA = await wa.waitFor((h) => h.t === "subbed");
const subB = await wb.waitFor((h) => h.t === "subbed");
check("subbed both", subA?.room === roomId && subB?.room === roomId, [subA, subB]);

wb.send({ t: "typing", on: true });
const typ = await wa.waitFor((h) => h.t === "typing" && h.on === true);
check("typing hint reaches peer", typ && typ.member === subB.member && typ.name, typ);

const post = await b.req("POST", `/api/rooms/${roomId}/messages`, JSON.stringify({ body: "realtime hello", clientId: "rt-000001" }), { "content-type": "application/json" });
check("post", post.status === 200, post.json);
const mine = post.json.messages.find((m) => m.clientId === "rt-000001");
check("post echoes clientId", Boolean(mine), post.json.messages);
const hint = await wa.waitFor((h) => h.t === "msg" && h.room === roomId);
check("msg hint reaches peer", Boolean(hint), wa.inbox);
const off = await wa.waitFor((h) => h.t === "typing" && h.on === false);
check("typing cleared on send", Boolean(off), wa.inbox);
const chats = await wa.waitFor((h) => h.t === "chats", 2000);
check("chats hint for list", Boolean(chats), wa.inbox);
const pullA = await a.req("GET", `/api/rooms/${roomId}/messages?after=0&read=1`);
check("peer pulls message", pullA.json?.messages?.some((m) => m.body === "realtime hello" && !m.clientId), pullA.json);
const read = await wb.waitFor((h) => h.t === "read" && h.member === subA.member);
check("read receipt hint", Boolean(read), wb.inbox);
const after = await b.req("GET", `/api/rooms/${roomId}/messages?after=${mine.id}`);
check("peerLastReadAt set", Boolean(after.json?.room?.peerLastReadAt), after.json?.room);

// presence: b's socket closes → a gets presence offline
wb.ws.close();
const pres = await wa.waitFor((h) => h.t === "presence" && h.online === false, 7000);
check("presence offline", Boolean(pres), wa.inbox);

// avatar: non-square 900x600 PNG → stored as 256x256 JPEG
const fd = new FormData();
fd.set("avatar", new Blob([png(900, 600)], { type: "image/png" }), "a.png");
const up = await a.req("POST", "/api/actions/uploadAvatar", fd);
check("avatar upload", up.json?.ok && up.json?.data?.avatarVersion > 0, up.json);
const me = (await a.req("GET", "/api/me")).json;
const av = await fetch(`${B}/api/users/${me.user.id}/avatar?v=${me.user.avatarVersion}`, { headers: { cookie: a.cookie() } });
const bytes = Buffer.from(await av.arrayBuffer());
const dim = jpegSize(bytes);
check("avatar normalized 256x256 jpeg", av.status === 200 && dim?.w === 256 && dim?.h === 256, { status: av.status, dim, len: bytes.length });
check("avatar small", bytes.length < 40_000, bytes.length);
check("avatar immutable cache", /immutable/.test(av.headers.get("cache-control") ?? ""), av.headers.get("cache-control"));
const chatsB = (await b.req("GET", "/api/chats")).json;
check("peer list carries avatarVersion", chatsB.chats?.some((c) => c.avatarVersion === me.user.avatarVersion), chatsB.chats);

wa.ws.close();
console.log(fails ? `FAILS: ${fails}` : "ALL OK");
process.exit(fails ? 1 : 0);
