package main

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"

	"golang.org/x/crypto/scrypt"
	"golang.org/x/text/unicode/norm"
)

func randomBytes(n int) []byte {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return b
}

// randomToken returns n random bytes encoded as base64url without padding.
func randomToken(n int) string { return base64.RawURLEncoding.EncodeToString(randomBytes(n)) }

func sha256Hex(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

func safeEqual(a, b string) bool {
	ha := sha256.Sum256([]byte(a))
	hb := sha256.Sum256([]byte(b))
	return subtle.ConstantTimeCompare(ha[:], hb[:]) == 1
}

func newUUID() string {
	b := randomBytes(16)
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

func isUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, c := range s {
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
				return false
			}
		}
	}
	return true
}

// scrypt is memory hungry (16 MB per hash at N=16384). Bound concurrency so
// a burst of logins cannot balloon RSS on a small container.
var scryptSem = make(chan struct{}, 2)

func scryptLimited(password string, salt []byte, N, r, p, keyLen int) ([]byte, error) {
	scryptSem <- struct{}{}
	defer func() { <-scryptSem }()
	if N <= 1 || N > 1<<20 || r <= 0 || r > 32 || p <= 0 || p > 16 {
		return nil, errors.New("scrypt: parameters out of range")
	}
	return scrypt.Key([]byte(norm.NFKC.String(password)), salt, N, r, p, keyLen)
}

func hashPassword(password string) string {
	salt := randomBytes(16)
	key, _ := scryptLimited(password, salt, 16384, 8, 1, 64)
	return fmt.Sprintf("scrypt$16384$8$1$%s$%s", base64.StdEncoding.EncodeToString(salt), base64.StdEncoding.EncodeToString(key))
}

func verifyPassword(password, stored string) bool {
	parts := strings.Split(stored, "$")
	if len(parts) != 6 || parts[0] != "scrypt" {
		return false
	}
	N, e1 := strconv.Atoi(parts[1])
	r, e2 := strconv.Atoi(parts[2])
	p, e3 := strconv.Atoi(parts[3])
	salt, e4 := base64.StdEncoding.DecodeString(parts[4])
	expected, e5 := base64.StdEncoding.DecodeString(parts[5])
	if e1 != nil || e2 != nil || e3 != nil || e4 != nil || e5 != nil || len(expected) == 0 {
		return false
	}
	key, err := scryptLimited(password, salt, N, r, p, len(expected))
	if err != nil {
		return false
	}
	return subtle.ConstantTimeCompare(key, expected) == 1
}

var (
	dummyOnce sync.Once
	dummyHash string
)

// verifyDummyPassword burns the same time as a real verify (user enumeration guard).
func verifyDummyPassword(password string) bool {
	dummyOnce.Do(func() { dummyHash = hashPassword("panda-chat-timing-equalizer") })
	verifyPassword(password, dummyHash)
	return false
}

/* ---------------- secretbox (AES-256-GCM) ---------------- */

func secretKey() []byte { return deriveKey(cfg.AppSecret, "panda-chat:secretbox:v1") }

func encryptSecret(plain string) string {
	block, _ := aes.NewCipher(secretKey())
	gcm, _ := cipher.NewGCM(block)
	iv := randomBytes(12)
	sealed := gcm.Seal(nil, iv, []byte(plain), nil)
	ct, tag := sealed[:len(sealed)-16], sealed[len(sealed)-16:]
	enc := base64.RawURLEncoding
	return "v1." + enc.EncodeToString(iv) + "." + enc.EncodeToString(tag) + "." + enc.EncodeToString(ct)
}

func decryptSecret(payload string) (string, error) {
	parts := strings.Split(payload, ".")
	if len(parts) != 4 || parts[0] != "v1" {
		return "", errors.New("invalid secret payload")
	}
	enc := base64.RawURLEncoding
	iv, e1 := enc.DecodeString(parts[1])
	tag, e2 := enc.DecodeString(parts[2])
	ct, e3 := enc.DecodeString(parts[3])
	if e1 != nil || e2 != nil || e3 != nil {
		return "", errors.New("invalid secret payload")
	}
	block, _ := aes.NewCipher(secretKey())
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	plain, err := gcm.Open(nil, iv, append(ct, tag...), nil)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

func hmacB64(key []byte, msg string) string {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(msg))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}
