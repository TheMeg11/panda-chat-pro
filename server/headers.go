package main

import (
	"bytes"
	"html"
	"net/http"
	"regexp"
	"strconv"
	"strings"
)

// Security headers (QA report 2026-11-28: F1 CSP, F2 HSTS, F12 COOP/CORP).
//
// Every response gets HSTS (over HTTPS), COOP and — except the few public
// images that link previews may hotlink — CORP. API responses additionally
// get a "nothing may load" CSP; the SPA document gets the real app policy
// with a per-request nonce for its two inline <script> blocks (theme boot +
// window.__PC_BOOT), so script-src never needs 'unsafe-inline'.

// apiCSP: JSON and other API bodies are never rendered as documents.
const apiCSP = "default-src 'none'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'"

// swCSP governs what the service worker itself may fetch (same origin only).
const swCSP = "default-src 'self'; object-src 'none'; base-uri 'none'"

var hostRe = regexp.MustCompile(`^[A-Za-z0-9.-]+(:[0-9]{1,5})?$|^\[[0-9A-Fa-f:.]+\](:[0-9]{1,5})?$`)

// appCSP is the policy of the SPA document.
//   - style-src keeps 'unsafe-inline': React style={…} props and a few
//     component-level <style> tags. Script execution stays nonce/self-only.
//   - img/media allow blob: (voice previews, avatar crop, E2EE files) and
//     data: (QR codes for 2FA, inline SVG patterns in the CSS).
//   - worker-src blob: — the sign-up proof-of-work runs in a Blob worker.
//   - connect-src names the WebSocket origin explicitly: older WebKit does
//     not treat ws(s):// as matching 'self'.
func appCSP(r *http.Request, nonce string) string {
	m := reqMeta(r)
	connect := "'self'"
	if hostRe.MatchString(m.Host) {
		if m.Secure {
			connect += " wss://" + m.Host
		} else {
			connect += " ws://" + m.Host
		}
	}
	return "default-src 'self'; " +
		"script-src 'self' 'nonce-" + nonce + "'; " +
		"style-src 'self' 'unsafe-inline'; " +
		"img-src 'self' data: blob:; " +
		"media-src 'self' blob:; " +
		"font-src 'self' data:; " +
		"connect-src " + connect + "; " +
		"worker-src 'self' blob:; " +
		"manifest-src 'self'; " +
		"object-src 'none'; " +
		"frame-ancestors 'self'; " +
		"base-uri 'self'; " +
		"form-action 'self'"
}

// hstsValue is "" when HSTS is disabled (HSTS_MAX_AGE=0).
func hstsValue() string {
	if cfg == nil || cfg.HSTSMaxAge <= 0 {
		return ""
	}
	v := "max-age=" + strconv.Itoa(cfg.HSTSMaxAge)
	if cfg.HSTSSubdomains {
		v += "; includeSubDomains"
	}
	return v
}

// hotlinkable: public images a link-preview card or another site may embed.
func hotlinkable(p string) bool {
	return strings.HasPrefix(p, "/icons/") || strings.HasPrefix(p, "/panda-hero.") || p == "/favicon.ico"
}

// setSecurityHeaders applies the per-response baseline; handlers that serve
// documents or user files override Content-Security-Policy as needed.
func setSecurityHeaders(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "same-origin")
	h.Set("Permissions-Policy", "camera=(), geolocation=(), microphone=(self)")
	h.Set("Cross-Origin-Opener-Policy", "same-origin")
	if !hotlinkable(r.URL.Path) {
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
	}
	if reqMeta(r).Secure {
		if v := hstsValue(); v != "" {
			h.Set("Strict-Transport-Security", v)
		}
	}
	switch p := r.URL.Path; {
	case strings.HasPrefix(p, "/api/"), p == "/ws":
		h.Set("Content-Security-Policy", apiCSP)
	case p == "/sw.js":
		h.Set("Content-Security-Policy", swCSP)
	}
}

// withNonce stamps the CSP nonce on every inline <script> of the document.
// External module scripts (src=…) are covered by 'self' but get it too —
// harmless, and it keeps the replacement trivially correct.
func withNonce(html []byte, nonce string) []byte {
	return bytes.ReplaceAll(html, []byte("<script"), []byte(`<script nonce="`+nonce+`"`))
}

// ogTags renders the Open Graph / Twitter card block for link previews
// (QA report F9). URLs are absolute — Telegram and WhatsApp ignore relative
// og:image values — and derived from the configured public URL.
func ogTags(r *http.Request, lang string) []byte {
	base := baseURL(r)
	title, desc, locale := "Panda Chat", "Private, realtime chat rooms and direct messages — end-to-end encryption, self-destructing messages, no phone number.", "en_US"
	if lang == "fa" {
		title, desc, locale = "پاندا چت", "اتاق‌های گفتگوی خصوصی و پیام مستقیم بلادرنگ — رمزنگاری سرتاسری، پیام خودمحو، بدون شماره تلفن.", "fa_IR"
	}
	e := html.EscapeString
	img := e(base + "/icons/icon-512.png")
	var b strings.Builder
	b.WriteString(`<meta property="og:type" content="website" />`)
	b.WriteString(`<meta property="og:site_name" content="Panda Chat" />`)
	b.WriteString(`<meta property="og:title" content="` + e(title) + `" />`)
	b.WriteString(`<meta property="og:description" content="` + e(desc) + `" />`)
	b.WriteString(`<meta property="og:url" content="` + e(base+"/") + `" />`)
	b.WriteString(`<meta property="og:image" content="` + img + `" />`)
	b.WriteString(`<meta property="og:image:width" content="512" /><meta property="og:image:height" content="512" />`)
	b.WriteString(`<meta property="og:image:alt" content="` + e(title) + `" />`)
	b.WriteString(`<meta property="og:locale" content="` + locale + `" />`)
	b.WriteString(`<meta name="twitter:card" content="summary" />`)
	b.WriteString(`<meta name="twitter:title" content="` + e(title) + `" />`)
	b.WriteString(`<meta name="twitter:description" content="` + e(desc) + `" />`)
	b.WriteString(`<meta name="twitter:image" content="` + img + `" />`)
	return []byte(b.String())
}
