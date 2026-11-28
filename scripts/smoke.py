import json, re, sys, urllib.request, urllib.parse, http.cookiejar, uuid
import os, hashlib, time

def pow_nonce(cap):
    """Sign-up proof-of-work (server/signup_guard.go)."""
    pw = cap.get("pow") or {}
    bits, salt = pw.get("bits", 0), pw.get("salt", "")
    time.sleep(cap.get("minSeconds", 0))
    if not bits:
        return "0"
    n = 0
    while True:
        d = hashlib.sha256(f"{salt}:{n}".encode()).digest()
        if int.from_bytes(d, "big") >> (256 - bits) == 0:
            return str(n)
        n += 1
B=os.environ.get("PC_BASE","http://127.0.0.1:8090")
class C:
    def __init__(s):
        s.cj=http.cookiejar.CookieJar(); s.op=urllib.request.build_opener(urllib.request.HTTPCookieProcessor(s.cj))
    def req(s, method, path, data=None, json_body=None, raw=False):
        h={"Origin":B}
        body=None
        if json_body is not None:
            body=json.dumps(json_body).encode(); h["Content-Type"]="application/json"
        elif data is not None:
            body=urllib.parse.urlencode(data).encode(); h["Content-Type"]="application/x-www-form-urlencoded"
        r=urllib.request.Request(B+path, data=body, method=method, headers=h)
        try:
            resp=s.op.open(r); code=resp.status; txt=resp.read()
        except urllib.error.HTTPError as e:
            code=e.code; txt=e.read()
        if raw: return code, txt
        try: return code, json.loads(txt)
        except Exception: return code, txt[:200]
    def act(s, _n, **kw): return s.req("POST", "/api/actions/"+_n, data=kw)[1]
def solve(q):
    tr=str.maketrans("۰۱۲۳۴۵۶۷۸۹","0123456789"); nums=[int(x) for x in re.findall(r"\d+", q.translate(tr))]; return str(sum(nums))
fails=0
def check(label, cond, extra=""):
    global fails
    print(("OK  " if cond else "FAIL"), label, "" if cond else extra)
    if not cond: fails+=1
def register(c, u):
    code, cap = c.req("GET","/api/captcha")
    r=c.act("register", username=u, displayName=u.title(), password="password123", confirm="password123", captchaToken=cap["token"], captchaAnswer=solve(cap["question"]), powNonce=pow_nonce(cap), remember="on")
    return r, cap
a=C(); b=C(); g=C()
code,h=a.req("GET","/api/health"); check("health", code==200 and h["ok"], h)
r,cap=register(a,"alice"); check("register alice", r.get("ok"), (r,cap))
r,_=register(b,"bob"); check("register bob", r.get("ok"), r)
r,_=register(C(),"alice"); check("dup username rejected", r.get("error"), r)
code,me=a.req("GET","/api/me"); check("me", me.get("user",{}) and me["user"]["username"]=="alice", me)
r=a.act("createRoom", name="Test room", description="d"); check("createRoom", r.get("ok") and "/dashboard/rooms/" in r.get("redirect",""), r)
rid=r["redirect"].rsplit("/",1)[1]
code,page=a.req("GET","/api/rooms/"+rid); check("room page", code==200 and page["type"]=="room" and page["room"]["inviteUrl"], (code,page))
code,m=a.req("POST","/api/rooms/%s/messages"%rid, json_body={"body":"hello world","clientId":"c-0001"}); check("post msg", code==200, (code,m))
code,sn=a.req("GET","/api/rooms/%s/messages?after=0"%rid); 
msgs=sn.get("messages",[]) if isinstance(sn,dict) else []
check("get msgs has clientId", any(x.get("clientId")=="c-0001" for x in msgs), (code,sn))
# guest flow
token=page["room"]["inviteUrl"].rsplit("/",1)[1]
code,inv=g.req("GET","/api/r/"+token); check("invite join state", inv.get("state")=="join", inv)
r=g.act("joinRoom", token=token, nickname="Gus"); check("guest join", r.get("ok"), r)
code,inv=g.req("GET","/api/r/"+token); check("invite chat state", inv.get("state")=="chat", inv)
code,m=g.req("POST","/api/r/%s/messages"%token, json_body={"body":"hi from guest","clientId":"g-0001"}); check("guest post", code==200, (code,m))
# lock
r=a.act("room", roomId=rid, op="lock"); check("lock room", r.get("ok"), r)
code,m=g.req("POST","/api/r/%s/messages"%token, json_body={"body":"locked?"}); check("guest blocked when locked", code==403, (code,m))
a.act("room", roomId=rid, op="unlock")
# password
r=a.act("room", roomId=rid, op="password", password="pw1234"); check("set room pw", r.get("ok"), r)
code,inv=g.req("GET","/api/r/"+token); check("guest needs password", inv.get("state")=="password", inv)
r=g.act("unlockRoom", token=token, password="nope"); check("wrong room pw", r.get("error")=="wrongPassword", r)
r=g.act("unlockRoom", token=token, password="pw1234"); check("unlock room", r.get("ok"), r)
code,inv=g.req("GET","/api/r/"+token); check("guest chat after unlock", inv.get("state")=="chat", inv)
# DM
r=a.act("startDm", username="@Bob"); check("startDm", r.get("ok"), r)
dm=r["redirect"].rsplit("/",1)[1]
code,m=a.req("POST","/api/rooms/%s/messages"%dm, json_body={"body":"hey bob","clientId":"d-0001"}); check("dm post", code==200, (code,m))
# --- QA report 2026-11-28 regressions (F4 / F5 / F6) ---
dup={"body":"dup test","clientId":"dup-cid-1"}
c1,_=a.req("POST","/api/rooms/%s/messages"%rid, json_body=dup)
c2,_=a.req("POST","/api/rooms/%s/messages"%rid, json_body=dup)
code,sn=a.req("GET","/api/rooms/%s/messages?after=0"%rid)
check("F4 same clientId stored once", c1==200 and c2==200 and sum(1 for x in sn.get("messages",[]) if x.get("clientId")=="dup-cid-1")==1, sn)
code,ch=b.req("GET","/api/chats"); 
check("bob sees dm unread w/ peerId", any(c["id"]==dm and c.get("hasUnread") and c.get("peerId") for c in ch.get("chats",[])), ch)
code,pg=b.req("GET","/api/rooms/"+dm); check("bob dm page", pg.get("type")=="dm" and pg["peer"]["username"]=="alice", pg)
r=b.act("blockPeer", roomId=dm, op="block"); check("block", r.get("ok"), r)
code,m=a.req("POST","/api/rooms/%s/messages"%dm, json_body={"body":"blocked?"}); check("blocked post 403", code==403, (code,m))
b.act("blockPeer", roomId=dm, op="unblock")
code,sn=b.req("GET","/api/rooms/%s/messages?after=0"%dm)
sysm=[x for x in sn.get("messages",[]) if x.get("authorRole")=="system"]
check("dm has a system notice", bool(sysm), sn)
if sysm:
    sid=sysm[0]["id"]
    code,x=b.req("DELETE","/api/rooms/%s/messages?id=%d"%(dm,sid)); check("F5 system notice not deletable", code==404, (code,x))
    code,x=b.req("POST","/api/rooms/%s/messages"%dm, json_body={"body":"reply to system","replyToId":sid,"clientId":"r-sys-001"})
    mine=[mm for mm in (x.get("messages",[]) if isinstance(x,dict) else []) if mm.get("clientId")=="r-sys-001"]
    check("F6 reply to system notice dropped", code==200 and mine and not mine[0].get("replyTo"), (code,x))
code,sn=b.req("GET","/api/rooms/%s/messages?after=0"%dm)
amsg=[x for x in sn.get("messages",[]) if x.get("authorRole")!="system" and not x.get("mine")]
check("dm peer message still deletable (shared DM ownership)", amsg and b.req("DELETE","/api/rooms/%s/messages?id=%d"%(dm,amsg[0]["id"]))[0]==200, sn)
# vault
r=a.act("setVaultPin", pin="1234", pin2="1234"); check("set pin", r.get("ok"), r)
r=a.act("hideChat", roomId=dm); check("hide", r.get("ok"), r)
code,ch=a.req("GET","/api/chats"); check("hidden not listed", all(c["id"]!=dm for c in ch["chats"]), ch)
r=a.act("verifyVault", pin="1234"); check("vault verify", r.get("ok") and any(c["id"]==dm for c in r["data"]["chats"]), r)
r=a.act("verifyVault", pin="9999"); check("vault wrong pin", r.get("error")=="wrongPin", r)
a.act("unhideChat", roomId=dm)
# ttl & search
r=a.act("setRoomTtl", roomId=dm, ttl="3600"); check("ttl", r.get("ok"), r)
code,s=a.req("GET","/api/users/search?q=bob"); check("user search", s.get("user",{}) and s["user"]["username"]=="bob", s)
# account / 2fa
code,acc=a.req("GET","/api/account"); check("account", len(acc.get("sessions",[]))>=1, acc)
r=a.act("twoFactorStart"); check("2fa start", r.get("ok") or r.get("data"), r)
# profile & password
r=a.act("updateProfile", displayName="Alice A", bio="hi"); check("profile", r.get("ok"), r)
r=a.act("changePassword", current="password123", password="password456", confirm="password456"); check("change pw", r.get("ok"), r)
# logout/login
r=a.act("logout"); check("logout", r.get("ok"), r)
code,me=a.req("GET","/api/me"); check("logged out", me.get("user") is None, me)
r=a.act("login", username="alice", password="password456", remember="on"); check("login", r.get("ok"), r)
# admin
ad=C()
code,x=ad.req("GET","/api/admin/overview"); check("admin unauth", code==401, code)
r=ad.act("adminLogin", username="admin", password=os.environ.get("PC_ADMIN_PASSWORD","admin-pass-123")); check("admin login", r.get("ok"), r)
code,x=ad.req("GET","/api/admin/overview"); check("admin overview", code==200 and x["users"]["total"]==2, x)
code,x=ad.req("GET","/api/admin/rooms"); check("admin rooms", code==200 and len(x["rooms"])>=1, x)
code,x=ad.req("GET","/api/admin/system"); check("admin system", code==200, x)
r=ad.act("admin", op="settings.update", registrationOpen="on", announcement="Hello", defaultMaxRooms="20", maxMessageLength="2000", publicUrl=""); check("admin settings", r.get("ok"), r)
code,bk=ad.req("GET","/api-admin-backup".replace("-","/",1), raw=True) if False else ad.req("GET","/api/admin-backup", raw=True)
check("backup download", code==200 and bk[:6]==b"PCENC1", (code,bk[:40]))
open("/tmp/smoke/bk.enc","wb").write(bk)
# GET SPA
code,html=C().req("GET","/dashboard", raw=True); check("spa index", code==200 and b"__PC_BOOT" in html, (code, html[:100]))
code,html=C().req("GET","/nope", raw=True); check("spa 404", code==404, code)
code,html=C().req("GET","/"+os.environ.get("PC_ADMIN_PATH","control-panel-9x"), raw=True); check("admin boot", b'"admin"' in html, html[:200])
# delete room
r=a.act("room", roomId=rid, op="delete"); check("delete room", r.get("ok"), r)

# --- QA report 2026-11-28: security headers, SEO (F1 F2 F8 F9 F12 F13) ---
def fetch(path, hdrs=None):
    r=urllib.request.Request(B+path, headers=hdrs or {})
    try:
        resp=urllib.request.urlopen(r); return resp.status, resp.headers, resp.read()
    except urllib.error.HTTPError as e:
        return e.code, e.headers, e.read()
code,hh,body=fetch("/", {"X-Forwarded-Proto":"https"})
csp=hh.get("Content-Security-Policy","")
nm=re.search(r"'nonce-([A-Za-z0-9_-]+)'", csp)
inline=re.findall(rb"<script([^>]*)>", body)
check("F1 document CSP", code==200 and "default-src 'self'" in csp and "script-src 'self' 'nonce-" in csp and "unsafe" not in csp.split("script-src",1)[1].split(";",1)[0] and "frame-ancestors 'self'" in csp and "wss://" in csp, csp)
check("F1 every <script> carries the nonce", nm and inline and all(('nonce="%s"'%nm.group(1)).encode() in a_ for a_ in inline), (csp, inline))
check("F2 HSTS over https", hh.get("Strict-Transport-Security","").startswith("max-age=31536000"), dict(hh))
code,hh2,_=fetch("/")
check("F2 no HSTS over plain http", "Strict-Transport-Security" not in hh2, dict(hh2))
code2,hh3,_=fetch("/")
n2=re.search(r"'nonce-([A-Za-z0-9_-]+)'", hh3.get("Content-Security-Policy",""))
check("F1 nonce is per request", nm and n2 and nm.group(1)!=n2.group(1))
check("F12 COOP/CORP", hh.get("Cross-Origin-Opener-Policy")=="same-origin" and hh.get("Cross-Origin-Resource-Policy")=="same-origin", dict(hh))
code,hh,hb=fetch("/api/health")
check("F1 API CSP", "default-src 'none'" in hh.get("Content-Security-Policy",""), dict(hh))
check("F13 health hides version", b'"ver"' not in hb, hb)
code,hh,rb=fetch("/robots.txt")
check("F8 robots.txt", code==200 and b"Disallow: /dashboard" in rb and b"Disallow: /api/" in rb, (code, rb[:200]))
check("F9 Open Graph tags", re.search(rb'<meta property="og:image" content="https?://[^"]+/icons/icon-512.png"', body) and b'og:title' in body and b'twitter:card' in body, body[:600])
code,hh,_=fetch("/icons/icon-512.png")
check("link-preview icon is hotlinkable", code==200 and "Cross-Origin-Resource-Policy" not in hh, dict(hh))
code,hh,_=fetch("/sw.js")
check("service worker CSP", code==200 and "default-src 'self'" in hh.get("Content-Security-Policy",""), dict(hh))
print("FAILS:", fails); sys.exit(1 if fails else 0)
