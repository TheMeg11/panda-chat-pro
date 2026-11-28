// v2 → v3 migration test: builds a backup exactly like v2.6.x did (drizzle
// JSON rows, gzip, PCENC1/AES-256-GCM, HMAC-derived key), restores it through
// the admin endpoint, then signs in as a migrated user and reads the history.
// Usage: PC_BASE=… PC_ADMIN_PATH=… PC_ADMIN_PASSWORD=… [APP_SECRET=…] node scripts/v2-import-test.mjs
import { createCipheriv, createHmac, randomBytes, randomUUID, scryptSync } from "node:crypto";
import { gzipSync } from "node:zlib";

const B = process.env.PC_BASE ?? "http://127.0.0.1:8090";
const ADMIN_PATH = process.env.PC_ADMIN_PATH ?? "control-panel-9x";
const ADMIN_PASSWORD = process.env.PC_ADMIN_PASSWORD ?? "admin-pass-123";
const SECRET = (process.env.BACKUP_ENCRYPTION_KEY || process.env.APP_SECRET || "panda-chat-dev-secret").trim();
let fails = 0;
const check = (l, ok, extra = "") => {
  console.log(ok ? "OK  " : "FAIL", l, ok ? "" : JSON.stringify(extra).slice(0, 400));
  if (!ok) fails++;
};

// --- v2 primitives (copied from src/lib/crypto.ts + backup-crypto.ts) ---
const hashPassword = (pw) => {
  const salt = randomBytes(16);
  const key = scryptSync(pw, salt, 64, { N: 16384, r: 8, p: 1 });
  return `scrypt$16384$8$1$${salt.toString("base64")}$${key.toString("base64")}`;
};
const key = createHmac("sha256", Buffer.from("panda-chat:backup:v1")).update(SECRET).digest();
const encrypt = (gz) => {
  const magic = Buffer.from("PCENC1"), ver = Buffer.from([1]), iv = randomBytes(12);
  const c = createCipheriv("aes-256-gcm", key, iv);
  c.setAAD(Buffer.concat([magic, ver]));
  const ct = Buffer.concat([c.update(gz), c.final()]);
  return Buffer.concat([magic, ver, iv, ct, c.getAuthTag()]);
};

// --- a small v2 world ---
const iso = (minAgo) => new Date(Date.now() - minAgo * 60_000).toISOString();
const sara = randomUUID(), omid = randomUUID(), gone = randomUUID();
const room = randomUUID(), dm = randomUUID();
const mSara = randomUUID(), mOmid = randomUUID(), mGuest = randomUUID(), dSara = randomUUID(), dOmid = randomUUID();
const fileId = randomUUID();
const user = (id, username, displayName) => ({ id, username, displayName, passwordHash: hashPassword("password123"), bio: null, status: "active", maxRooms: null, hiddenPinHash: null, decoyPinHash: null, panicMode: false, createdAt: iso(5000), lastLoginAt: iso(60) });
const member = (id, roomId, userId, role, nickname = null) => ({ id, roomId, deviceHash: userId ? `u:${userId}` : "g:" + randomUUID(), userId, nickname, role, status: "active", passwordVersion: 0, lastReadAt: iso(30), createdAt: iso(4000), lastSeenAt: iso(20) });
const msg = (id, roomId, memberId, authorName, body, extra = {}) => ({ id, roomId, memberId, authorName, authorRole: "member", source: "web", body, gifId: null, fileId: null, fileName: null, fileMime: null, fileSize: null, replyToId: null, deletedAt: null, expiresAt: null, encrypted: false, createdAt: iso(100 - id), ...extra });
const payload = {
  app: "panda-chat-backup", version: 4, createdAt: new Date().toISOString(), counts: {},
  tables: {
    users: [user(sara, "sara", "Sara"), user(omid, "omid", "Omid"), user(gone, "gone", "Deleted Person")],
    rooms: [
      { id: room, ownerId: sara, type: "room", name: "Family", description: "v2 room", inviteToken: "v2tok-" + randomBytes(16).toString("hex"), passwordHash: null, passwordVersion: 0, isLocked: false, isDisabled: false, stateVersion: 3, e2eeEnabled: false, defaultTtl: null, createdAt: iso(4000), updatedAt: iso(50), lastActivityAt: iso(10) },
      { id: dm, ownerId: sara, type: "dm", name: "Omid", description: "", inviteToken: "v2dm-" + randomBytes(16).toString("hex"), passwordHash: null, passwordVersion: 0, isLocked: false, isDisabled: false, stateVersion: 0, e2eeEnabled: false, defaultTtl: null, createdAt: iso(4000), updatedAt: iso(50), lastActivityAt: iso(5) },
    ],
    roomMembers: [member(mSara, room, sara, "owner"), member(mOmid, room, omid, "member"), member(mGuest, room, null, "guest", "Guesty"), member(dSara, dm, sara, "owner"), member(dOmid, dm, omid, "member")],
    files: [{ id: fileId, roomId: room, memberId: mSara, name: "hello.txt", mime: "text/plain", size: 11, data: Buffer.from("hello world").toString("base64"), __b64: true, createdAt: iso(30), expiresAt: new Date(Date.now() + 3600_000).toISOString() }],
    messages: [
      msg(1, room, mSara, "Sara", "welcome to the family room"),
      msg(2, room, mOmid, "Omid", "thanks!", { replyToId: 1 }),
      msg(3, room, mGuest, "Guesty", "hi from a guest"),
      msg(4, room, mSara, "Sara", "", { fileId, fileName: "hello.txt", fileMime: "text/plain", fileSize: 11 }),
      msg(5, dm, dOmid, "Omid", "private hello"),
    ],
    platformSettings: [{ key: "announcement", value: "Migrated from v2", updatedAt: iso(100) }, { key: "defaultMaxRooms", value: 7, updatedAt: iso(100) }],
    auditLogs: [{ id: 41, actor: "admin", action: "settings.update", targetType: null, targetId: null, details: "v2 audit row", createdAt: iso(200) }],
    deletedAccounts: [{ userId: gone, username: "gone", deletedAt: iso(150) }],
  },
};
const archive = encrypt(gzipSync(Buffer.from(JSON.stringify(payload))));

// --- restore through the admin panel ---
class C {
  jar = new Map();
  ck = () => [...this.jar].map(([k, v]) => `${k}=${v}`).join("; ");
  async req(method, path, body, headers = {}) {
    const r = await fetch(B + path, { method, body, redirect: "manual", headers: { origin: B, cookie: this.ck(), ...headers } });
    for (const c of r.headers.getSetCookie()) { const kv = c.split(";")[0]; this.jar.set(kv.split("=")[0], kv.slice(kv.indexOf("=") + 1)); }
    const text = await r.text();
    let json = null; try { json = JSON.parse(text); } catch {}
    return { status: r.status, json, text, location: r.headers.get("location") };
  }
  act = (n, f) => this.req("POST", "/api/actions/" + n, new URLSearchParams(f), { "content-type": "application/x-www-form-urlencoded" }).then((r) => r.json);
}
const ad = new C();
check("admin login", (await ad.act("adminLogin", { username: "admin", password: ADMIN_PASSWORD }))?.ok);
const fd = new FormData();
fd.set("file", new Blob([archive]), "panda-v2.pcbak.enc");
const res = await ad.req("POST", "/api/admin-backup", fd);
check("restore accepted (303 ok)", res.status === 303 && /restore=ok/.test(res.location ?? ""), res.location);
check("restore counts", /users=2&rooms=2/.test(res.location ?? ""), res.location);

const sys = (await ad.req("GET", "/api/admin/settings")).json;
check("settings migrated", sys?.settings?.announcement === "Migrated from v2" && sys.settings.defaultMaxRooms === 7, sys?.settings);

// --- sign in as a migrated user (v2 scrypt hash) ---
const s = new C();
const login = await s.act("login", { username: "sara", password: "password123", remember: "on" });
check("v2 password works", login?.ok, login);
check("deleted account not resurrected", !(await new C().act("login", { username: "gone", password: "password123" }))?.ok);
const chats = (await s.req("GET", "/api/chats")).json;
check("chat list has room + dm", chats?.chats?.length === 2, chats);
const me = (await s.req("GET", "/api/me")).json;
check("tour marked completed", me?.onboarding?.status === "completed", me?.onboarding);
const hist = (await s.req("GET", `/api/rooms/${room}/messages?after=0`)).json;
const bodies = (hist?.messages ?? []).map((m) => m.body);
check("room history", ["welcome to the family room", "thanks!", "hi from a guest"].every((b) => bodies.includes(b)), bodies);
const withFile = hist?.messages?.find((m) => m.file?.id === fileId || m.fileId === fileId);
check("file message linked", Boolean(withFile), hist?.messages);
const f = await s.req("GET", `/api/files/${fileId}`);
check("file bytes restored", f.status === 200 && f.text === "hello world", [f.status, f.text.slice(0, 40)]);
const dmHist = (await s.req("GET", `/api/rooms/${dm}/messages?after=0`)).json;
check("dm history", dmHist?.messages?.some((m) => m.body === "private hello"), dmHist);
// the DM must be found again (dm_key derived) instead of creating a duplicate
const again = await s.act("startDm", { username: "omid" });
check("startDm reuses migrated DM", again?.redirect?.endsWith(dm), again);
// new messages continue after the imported ids
const post = await s.req("POST", `/api/rooms/${room}/messages`, JSON.stringify({ body: "first v3 message", clientId: "v3-000001" }), { "content-type": "application/json" });
const newId = post.json?.messages?.find((m) => m.clientId === "v3-000001")?.id;
check("new ids continue after v2 ids", newId > 4, post.json);

console.log(fails ? `FAILS: ${fails}` : "ALL OK");
process.exit(fails ? 1 : 0);
