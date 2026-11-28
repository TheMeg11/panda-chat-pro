package main

/*
Sign-up guard ("layer 1") — everything runs in-process, no third-party
service (reCAPTCHA/Turnstile are unreliable for users in Iran).

  1. Math captcha v2: the answer travels ENCRYPTED (AES-256-GCM) inside the
     token, so a bot can no longer read it from the token; every token is
     single-use (consumed on the first verification attempt).
  2. Proof-of-work (ALTCHA-style): the client must find a nonce such that
     SHA-256(salt ":" nonce) starts with `bits` zero bits. The browser solves
     it in a Web Worker while the user is typing (~0.1–1 s); a bot pays that
     CPU for EVERY attempt. Difficulty rises automatically during a surge.
  3. Honeypot field: a hidden input humans never fill.
  4. Minimum form time: a token younger than REGISTER_MIN_SECONDS is refused.
  5. Rate limits: per IP (hour + day), per /24 (IPv4) or /48 (IPv6) subnet,
     and a global hourly cap that auto-closes registration and raises an
     admin alert when exceeded.
*/

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log"
	"math/bits"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"
)

const captchaTTL = 15 * time.Minute

type captchaClaims struct {
	ID   string `json:"i"` // also the PoW salt
	Ans  int    `json:"a"`
	Iat  int64  `json:"t"`
	Exp  int64  `json:"e"`
	Bits int    `json:"b"`
}

var (
	captchaAEADOnce sync.Once
	captchaAEAD     cipher.AEAD
)

func captchaCipher() cipher.AEAD {
	captchaAEADOnce.Do(func() {
		block, _ := aes.NewCipher(deriveKey(cfg.AppSecret, "panda-chat:captcha:v2"))
		captchaAEAD, _ = cipher.NewGCM(block)
	})
	return captchaAEAD
}

/* ---- adaptive proof-of-work difficulty ---- */

var powWindow struct {
	sync.Mutex
	start  int64
	issued int
}

// powBits returns the current difficulty: the configured base, +1 bit for
// every doubling of challenge requests above 100 per 10 minutes (max +4).
func powBits() int {
	now := nowMs()
	powWindow.Lock()
	if now-powWindow.start > 10*60_000 {
		powWindow.start, powWindow.issued = now, 0
	}
	powWindow.issued++
	n := powWindow.issued
	powWindow.Unlock()
	extra := 0
	for t := 100; n > t && extra < 4; t *= 2 {
		extra++
	}
	return min(cfg.PowBits+extra, 26)
}

/* ---- single-use registry ---- */

var usedCaptchas = struct {
	sync.Mutex
	m map[string]int64
}{m: map[string]int64{}}

// consumeCaptcha marks the token id as used; false when it was used before.
func consumeCaptcha(id string, exp int64) bool {
	usedCaptchas.Lock()
	defer usedCaptchas.Unlock()
	now := nowMs()
	if len(usedCaptchas.m) > 20000 {
		for k, e := range usedCaptchas.m {
			if e < now {
				delete(usedCaptchas.m, k)
			}
		}
	}
	if _, seen := usedCaptchas.m[id]; seen {
		return false
	}
	usedCaptchas.m[id] = exp
	return true
}

func sweepUsedCaptchas() {
	usedCaptchas.Lock()
	now := nowMs()
	for k, e := range usedCaptchas.m {
		if e < now {
			delete(usedCaptchas.m, k)
		}
	}
	usedCaptchas.Unlock()
}

/* ---- issue / verify ---- */

type captchaChallenge struct {
	Question string `json:"question"`
	Token    string `json:"token"`
	Pow      struct {
		Salt string `json:"salt"`
		Bits int    `json:"bits"`
	} `json:"pow"`
	MinSeconds int `json:"minSeconds"`
}

func makeCaptcha(fa bool) captchaChallenge {
	a := 2 + int(randomBytes(1)[0])%11
	b := 2 + int(randomBytes(1)[0])%11
	now := nowMs()
	cl := captchaClaims{ID: randomToken(12), Ans: a + b, Iat: now, Exp: now + captchaTTL.Milliseconds(), Bits: powBits()}
	plain, _ := json.Marshal(cl)
	aead := captchaCipher()
	nonce := randomBytes(aead.NonceSize())
	sealed := aead.Seal(nonce, nonce, plain, nil)
	q := fmt.Sprintf("%d + %d", a, b)
	if fa {
		q = toFaDigits(q)
	}
	out := captchaChallenge{Question: q, Token: base64.RawURLEncoding.EncodeToString(sealed), MinSeconds: cfg.RegisterMinSeconds}
	out.Pow.Salt, out.Pow.Bits = cl.ID, cl.Bits
	return out
}

func openCaptcha(token string) (*captchaClaims, bool) {
	raw, err := base64.RawURLEncoding.DecodeString(token)
	aead := captchaCipher()
	if err != nil || len(raw) < aead.NonceSize()+aead.Overhead() || len(raw) > 512 {
		return nil, false
	}
	plain, err := aead.Open(nil, raw[:aead.NonceSize()], raw[aead.NonceSize():], nil)
	if err != nil {
		return nil, false
	}
	var cl captchaClaims
	if json.Unmarshal(plain, &cl) != nil || cl.ID == "" {
		return nil, false
	}
	return &cl, true
}

// powValid: SHA-256(salt ":" nonce) has at least `need` leading zero bits.
func powValid(salt, nonce string, need int) bool {
	if nonce == "" || len(nonce) > 12 {
		return false
	}
	for _, r := range nonce {
		if r < '0' || r > '9' {
			return false
		}
	}
	sum := sha256.Sum256([]byte(salt + ":" + nonce))
	zero := 0
	for _, b := range sum {
		if b == 0 {
			zero += 8
			continue
		}
		zero += bits.LeadingZeros8(b)
		break
	}
	return zero >= need
}

// checkSignupChallenge validates honeypot, captcha, form time and PoW.
// Returns "" when the request may proceed, otherwise an error code.
// Cheap checks that do not reveal the answer run BEFORE the token is
// consumed, so "tooFast" can simply be retried with the same token.
func checkSignupChallenge(c *actionCtx) string {
	if strings.TrimSpace(c.val("website")) != "" { // honeypot
		return "captchaWrong"
	}
	cl, ok := openCaptcha(c.val("captchaToken"))
	if !ok {
		return "captchaWrong"
	}
	now := nowMs()
	if now > cl.Exp {
		return "captchaExpired"
	}
	if now-cl.Iat < int64(cfg.RegisterMinSeconds)*1000 {
		return "tooFast"
	}
	if !powValid(cl.ID, strings.TrimSpace(c.val("powNonce")), cl.Bits) {
		return "powInvalid"
	}
	if !consumeCaptcha(cl.ID, cl.Exp) {
		return "captchaExpired"
	}
	n, err := strconv.Atoi(strings.TrimSpace(normalizeDigits(c.val("captchaAnswer"))))
	if err != nil || n != cl.Ans {
		return "captchaWrong"
	}
	return ""
}

/* ---- rate limits & surge breaker ---- */

// subnetKey groups an address by /24 (IPv4) or /48 (IPv6).
func subnetKey(ip string) string {
	p := net.ParseIP(strings.TrimSpace(ip))
	if p == nil {
		return ip
	}
	if v4 := p.To4(); v4 != nil {
		return fmt.Sprintf("%d.%d.%d.0/24", v4[0], v4[1], v4[2])
	}
	return p.Mask(net.CIDRMask(48, 128)).String() + "/48"
}

// checkSignupRate applies the per-IP / per-subnet limits and the global
// hourly breaker. Called only after the challenge passed.
func checkSignupRate(ip string) string {
	if ok, _ := rateLimit("register:h:"+ip, cfg.RegisterIPHourly, time.Hour); !ok {
		return "rateLimited"
	}
	if ok, _ := rateLimit("register:d:"+ip, cfg.RegisterIPDaily, 24*time.Hour); !ok {
		return "rateLimited"
	}
	if ok, _ := rateLimit("register:s:"+subnetKey(ip), cfg.RegisterSubnetHourly, time.Hour); !ok {
		return "rateLimited"
	}
	if cfg.RegisterGlobalHourly > 0 {
		recent := countQ(`SELECT COUNT(*) FROM users WHERE created_at>?`, nowMs()-3600_000)
		if recent >= cfg.RegisterGlobalHourly {
			autoCloseRegistration(recent)
			return "registrationClosed"
		}
	}
	return ""
}

var autoCloseMu sync.Mutex

// autoCloseRegistration flips registration off, records an admin alert and
// an audit entry. The admin re-opens it from the panel (Platform settings).
func autoCloseRegistration(recent int) {
	autoCloseMu.Lock()
	defer autoCloseMu.Unlock()
	if !getSettings().RegistrationOpen {
		return
	}
	putSetting("registrationOpen", false)
	putSetting(alertKey, A{"kind": "registrationSurge", "at": isoMs(nowMs()), "count": recent, "limit": cfg.RegisterGlobalHourly})
	audit("registration.autoclosed", "system", "settings", "", fmt.Sprintf("%d sign-ups in the last hour (limit %d)", recent, cfg.RegisterGlobalHourly))
	log.Printf("[panda-chat] ALERT: registration auto-closed — %d sign-ups in the last hour (limit %d)", recent, cfg.RegisterGlobalHourly)
	hub.toAll(map[string]any{"t": "settings"})
}

const alertKey = "pc_admin_alert"

// adminAlert returns the pending admin alert (nil when none).
func adminAlert() any {
	raw := getSettingJSON(alertKey)
	if raw == "" || raw == "null" {
		return nil
	}
	var v any
	if json.Unmarshal([]byte(raw), &v) != nil {
		return nil
	}
	return v
}
