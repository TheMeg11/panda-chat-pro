package main

import (
	"crypto/sha256"
	"fmt"
	"math/bits"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
)

func guardTestConfig(minSeconds, powBitsCfg int) {
	testConfig()
	cfg.RegisterMinSeconds = minSeconds
	cfg.PowBits = powBitsCfg
}

func leadingZeroBits(sum [32]byte) int {
	z := 0
	for _, b := range sum {
		if b == 0 {
			z += 8
			continue
		}
		return z + bits.LeadingZeros8(b)
	}
	return z
}

func solveTestPow(salt string, need int) string {
	for n := 0; ; n++ {
		s := strconv.Itoa(n)
		if leadingZeroBits(sha256.Sum256([]byte(salt+":"+s))) >= need {
			return s
		}
	}
}

func signupCtx(form url.Values) *actionCtx {
	r := httptest.NewRequest("POST", "/api/actions/register", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return &actionCtx{w: httptest.NewRecorder(), r: r}
}

// answerOf opens our own token — tests only; real clients can't (AES-GCM).
func answerOf(t *testing.T, token string) int {
	cl, ok := openCaptcha(token)
	if !ok {
		t.Fatal("token does not open")
	}
	return cl.Ans
}

func TestPowValid(t *testing.T) {
	salt := "abcDEF_-0123456x"
	n := solveTestPow(salt, 12)
	if !powValid(salt, n, 12) {
		t.Fatal("valid nonce rejected")
	}
	if powValid(salt, n, 40) {
		t.Fatal("nonce accepted for a much harder target")
	}
	for _, bad := range []string{"", "12a", "-1", "1234567890123", " 1"} {
		if powValid(salt, bad, 0) {
			t.Fatalf("malformed nonce %q accepted", bad)
		}
	}
	if !powValid(salt, "0", 0) {
		t.Fatal("bits=0 must accept any well-formed nonce")
	}
}

func TestCaptchaTokenIsOpaqueAndTamperProof(t *testing.T) {
	guardTestConfig(0, 4)
	ch := makeCaptcha(false)
	ans := answerOf(t, ch.Token)
	if strings.Contains(ch.Token, strconv.Itoa(ans)) && len(strconv.Itoa(ans)) > 1 {
		// not a proof of anything on its own, but the old format leaked "a=13"
		t.Log("token happens to contain the answer digits (random base64) — fine")
	}
	raw := []byte(ch.Token)
	raw[len(raw)/2] ^= 1
	if _, ok := openCaptcha(string(raw)); ok {
		t.Fatal("tampered token opened")
	}
	if ch.Pow.Bits < 4 || ch.Pow.Salt == "" {
		t.Fatalf("bad pow params %+v", ch.Pow)
	}
}

func TestSignupChallengeFlow(t *testing.T) {
	guardTestConfig(0, 6)
	ch := makeCaptcha(false)
	ans := answerOf(t, ch.Token)
	nonce := solveTestPow(ch.Pow.Salt, ch.Pow.Bits)
	form := func(mod func(url.Values)) url.Values {
		v := url.Values{"captchaToken": {ch.Token}, "captchaAnswer": {strconv.Itoa(ans)}, "powNonce": {nonce}}
		if mod != nil {
			mod(v)
		}
		return v
	}

	if code := checkSignupChallenge(signupCtx(form(func(v url.Values) { v.Set("website", "http://spam") }))); code != "captchaWrong" {
		t.Fatalf("honeypot: got %q", code)
	}
	if code := checkSignupChallenge(signupCtx(form(func(v url.Values) { v.Set("powNonce", "") }))); code != "powInvalid" {
		t.Fatalf("missing pow: got %q", code)
	}
	// rejected-before-consume attempts must not burn the token …
	if code := checkSignupChallenge(signupCtx(form(nil))); code != "" {
		t.Fatalf("valid attempt rejected: %q", code)
	}
	// … but a successful one does: replay is refused
	if code := checkSignupChallenge(signupCtx(form(nil))); code != "captchaExpired" {
		t.Fatalf("replay: got %q", code)
	}

	// wrong answer burns the token too (no answer brute-forcing per token)
	ch2 := makeCaptcha(true)
	n2 := solveTestPow(ch2.Pow.Salt, ch2.Pow.Bits)
	wrong := url.Values{"captchaToken": {ch2.Token}, "captchaAnswer": {fmt.Sprint(answerOf(t, ch2.Token) + 1)}, "powNonce": {n2}}
	if code := checkSignupChallenge(signupCtx(wrong)); code != "captchaWrong" {
		t.Fatalf("wrong answer: got %q", code)
	}
	right := url.Values{"captchaToken": {ch2.Token}, "captchaAnswer": {toFaDigits(strconv.Itoa(answerOf(t, ch2.Token)))}, "powNonce": {n2}}
	if code := checkSignupChallenge(signupCtx(right)); code != "captchaExpired" {
		t.Fatalf("token reused after wrong answer: got %q", code)
	}
}

func TestSignupChallengeTooFast(t *testing.T) {
	guardTestConfig(30, 0)
	ch := makeCaptcha(false)
	v := url.Values{"captchaToken": {ch.Token}, "captchaAnswer": {strconv.Itoa(answerOf(t, ch.Token))}, "powNonce": {"0"}}
	for i := 0; i < 2; i++ { // retryable: the token survives
		if code := checkSignupChallenge(signupCtx(v)); code != "tooFast" {
			t.Fatalf("attempt %d: got %q", i, code)
		}
	}
}

func TestSubnetKey(t *testing.T) {
	cases := map[string]string{
		"203.0.113.77":            "203.0.113.0/24",
		" 203.0.113.1 ":           "203.0.113.0/24",
		"2001:db8:abcd:12::1":     "2001:db8:abcd::/48",
		"2001:db8:abcd:ffff::abc": "2001:db8:abcd::/48",
		"not-an-ip":               "not-an-ip",
	}
	for in, want := range cases {
		if got := subnetKey(in); got != want {
			t.Errorf("subnetKey(%q) = %q, want %q", in, got, want)
		}
	}
}
