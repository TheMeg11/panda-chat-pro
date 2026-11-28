package main

import (
	"crypto/hmac"
	"crypto/sha1"
	"crypto/subtle"
	"database/sql"
	"encoding/base32"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var b32 = base32.StdEncoding.WithPadding(base32.NoPadding)

func generateTotpSecret() string { return b32.EncodeToString(randomBytes(20)) }

func hotp(secret []byte, counter uint64) string {
	var buf [8]byte
	binary.BigEndian.PutUint64(buf[:], counter)
	m := hmac.New(sha1.New, secret)
	m.Write(buf[:])
	d := m.Sum(nil)
	off := d[len(d)-1] & 0x0f
	code := (uint32(d[off]&0x7f) << 24) | uint32(d[off+1])<<16 | uint32(d[off+2])<<8 | uint32(d[off+3])
	return fmt.Sprintf("%06d", code%1000000)
}

var sixDigits = regexp.MustCompile(`^\d{6}$`)

// verifyTotp returns the matched step (or -1) within ±window steps.
func verifyTotp(secretB32, code string, window int, now time.Time) int64 {
	if !sixDigits.MatchString(code) {
		return -1
	}
	secret, err := b32.DecodeString(strings.ToUpper(strings.TrimRight(strings.ReplaceAll(secretB32, " ", ""), "=")))
	if err != nil {
		return -1
	}
	step := now.Unix() / 30
	for d := -window; d <= window; d++ {
		cand := hotp(secret, uint64(step+int64(d)))
		if subtle.ConstantTimeCompare([]byte(cand), []byte(code)) == 1 {
			return step + int64(d)
		}
	}
	return -1
}

func otpauthURL(secret, account string) string {
	issuer := "Panda Chat"
	label := url.PathEscape(issuer + ":" + account)
	q := url.Values{"secret": {secret}, "issuer": {issuer}, "algorithm": {"SHA1"}, "digits": {"6"}, "period": {"30"}}
	return "otpauth://totp/" + label + "?" + q.Encode()
}

const recoveryAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"

func generateRecoveryCodes(n int) []string {
	out := make([]string, n)
	for i := range out {
		b := randomBytes(10)
		raw := make([]byte, 10)
		for j, x := range b {
			raw[j] = recoveryAlphabet[int(x)%len(recoveryAlphabet)]
		}
		out[i] = string(raw[:5]) + "-" + string(raw[5:])
	}
	return out
}

var nonAlnum = regexp.MustCompile(`[^A-Z0-9]`)

func normalizeRecoveryCode(s string) string { return nonAlnum.ReplaceAllString(strings.ToUpper(s), "") }

// recoveryHash ALWAYS hashes the normalized form. (v2 stored the dashed form
// but looked codes up by the normalized form, so recovery never matched.)
func recoveryHash(code string) string { return sha256Hex(normalizeRecoveryCode(code)) }

func storeRecoveryCodes(t *sql.Tx, userID string, codes []string) error {
	if _, err := t.Exec(`DELETE FROM recovery_codes WHERE user_id=?`, userID); err != nil {
		return err
	}
	now := nowMs()
	for _, c := range codes {
		if _, err := t.Exec(`INSERT INTO recovery_codes(id, user_id, code_hash, created_at) VALUES(?,?,?,?)`, newUUID(), userID, recoveryHash(c), now); err != nil {
			return err
		}
	}
	return nil
}

func useRecoveryCode(userID, code string) bool {
	n := normalizeRecoveryCode(code)
	if len(n) < 8 {
		return false
	}
	res, err := db.Exec(`UPDATE recovery_codes SET used_at=? WHERE id = (SELECT id FROM recovery_codes WHERE user_id=? AND code_hash=? AND used_at IS NULL LIMIT 1)`,
		nowMs(), userID, sha256Hex(n))
	if err != nil {
		return false
	}
	k, _ := res.RowsAffected()
	return k > 0
}

func twoFactorEnabled(userID string) bool {
	return countQ(`SELECT COUNT(*) FROM two_factor WHERE user_id=? AND enabled_at IS NOT NULL`, userID) > 0
}

func twoFactorSecret(userID string) (string, bool, int64) {
	var enc string
	var enabled sql.NullInt64
	var last int64
	if db.QueryRow(`SELECT secret_encrypted, enabled_at, last_step FROM two_factor WHERE user_id=?`, userID).Scan(&enc, &enabled, &last) != nil {
		return "", false, 0
	}
	s, err := decryptSecret(enc)
	if err != nil {
		return "", false, 0
	}
	return s, enabled.Valid, last
}

func beginEnrollment(userID string) string {
	secret := generateTotpSecret()
	now := nowMs()
	_, _ = db.Exec(`INSERT INTO two_factor(user_id, secret_encrypted, enabled_at, created_at, updated_at) VALUES(?,?,NULL,?,?)
		ON CONFLICT(user_id) DO UPDATE SET secret_encrypted=excluded.secret_encrypted, enabled_at=NULL, updated_at=excluded.updated_at`,
		userID, encryptSecret(secret), now, now)
	return secret
}

func confirmEnrollment(userID, code string) ([]string, bool) {
	secret, _, _ := twoFactorSecret(userID)
	if secret == "" {
		return nil, false
	}
	step := verifyTotp(secret, code, 1, time.Now())
	if step < 0 {
		return nil, false
	}
	codes := generateRecoveryCodes(10)
	err := tx(func(t *sql.Tx) error {
		if _, err := t.Exec(`UPDATE two_factor SET enabled_at=?, updated_at=?, last_step=? WHERE user_id=?`, nowMs(), nowMs(), step, userID); err != nil {
			return err
		}
		return storeRecoveryCodes(t, userID, codes)
	})
	return codes, err == nil
}

func disable2fa(userID, code string) bool {
	secret, _, _ := twoFactorSecret(userID)
	if secret == "" {
		return false
	}
	if verifyTotp(secret, strings.TrimSpace(code), 1, time.Now()) < 0 && !useRecoveryCode(userID, code) {
		return false
	}
	_, _ = db.Exec(`DELETE FROM two_factor WHERE user_id=?`, userID)
	return true
}

// verifyLogin2fa accepts a TOTP code (single use per step, persisted) or a recovery code.
func verifyLogin2fa(userID, code string) bool {
	secret, enabled, last := twoFactorSecret(userID)
	if secret == "" || !enabled {
		return false
	}
	code = strings.TrimSpace(code)
	if sixDigits.MatchString(code) {
		step := verifyTotp(secret, code, 1, time.Now())
		if step < 0 || step <= last {
			return false
		}
		res, err := db.Exec(`UPDATE two_factor SET last_step=? WHERE user_id=? AND last_step<?`, step, userID, step)
		if err != nil {
			return false
		}
		n, _ := res.RowsAffected()
		return n > 0
	}
	return useRecoveryCode(userID, code)
}

/* ---------------- pre-auth token (password ok, waiting for 2FA) ---------------- */

func preauthKey() []byte { return deriveKey(cfg.AppSecret, "panda-chat:preauth:v1") }

func issuePreAuthToken(userID string) string {
	payload, _ := json.Marshal(map[string]any{"u": userID, "e": nowMs() + 5*60_000, "n": randomToken(8)})
	return base64.RawURLEncoding.EncodeToString(payload) + "." + hmacB64(preauthKey(), string(payload))
}

func verifyPreAuthToken(token string) string {
	p, sig, ok := strings.Cut(token, ".")
	if !ok {
		return ""
	}
	payload, err := base64.RawURLEncoding.DecodeString(p)
	if err != nil {
		return ""
	}
	if !hmac.Equal([]byte(sig), []byte(hmacB64(preauthKey(), string(payload)))) {
		return ""
	}
	var d struct {
		U string  `json:"u"`
		E float64 `json:"e"`
	}
	if json.Unmarshal(payload, &d) != nil || d.U == "" || int64(d.E) < nowMs() {
		return ""
	}
	return d.U
}

/* ---------------- captcha ---------------- */

func captchaKey() []byte { return deriveKey(cfg.AppSecret, "panda-chat:captcha:v1") }

var faDigits = []rune("۰۱۲۳۴۵۶۷۸۹")
var arDigits = []rune("٠١٢٣٤٥٦٧٨٩")

func toFaDigits(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			b.WriteRune(faDigits[r-'0'])
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func normalizeDigits(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= faDigits[0] && r <= faDigits[9]:
			b.WriteRune('0' + (r - faDigits[0]))
		case r >= arDigits[0] && r <= arDigits[9]:
			b.WriteRune('0' + (r - arDigits[0]))
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func makeCaptcha(fa bool) (string, string) {
	a := 2 + int(randomBytes(1)[0])%11
	b := 2 + int(randomBytes(1)[0])%11
	payload := fmt.Sprintf("%d+%d.%d", a, b, nowMs()+15*60_000)
	q := fmt.Sprintf("%d + %d", a, b)
	if fa {
		q = toFaDigits(q)
	}
	return q, payload + "." + hmacB64(captchaKey(), payload)
}

var sumRe = regexp.MustCompile(`^(\d+)\+(\d+)$`)

// verifyCaptcha returns (ok, expired).
func verifyCaptcha(token, answer string) (bool, bool) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return false, false
	}
	exp, err := strconv.ParseInt(parts[1], 10, 64)
	m := sumRe.FindStringSubmatch(parts[0])
	if err != nil || m == nil {
		return false, false
	}
	if nowMs() > exp {
		return false, true
	}
	if !hmac.Equal([]byte(parts[2]), []byte(hmacB64(captchaKey(), parts[0]+"."+parts[1]))) {
		return false, false
	}
	n, err := strconv.Atoi(strings.TrimSpace(normalizeDigits(answer)))
	if err != nil {
		return false, false
	}
	a, _ := strconv.Atoi(m[1])
	b, _ := strconv.Atoi(m[2])
	return n == a+b, false
}
