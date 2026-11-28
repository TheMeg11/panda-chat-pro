package main

import (
	"encoding/json"
	"log"
	"math"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

type Meta struct {
	IP        string
	UserAgent string
	Secure    bool
	Host      string
	Origin    string
}

// trusted takes the LAST hop of a forwarded header — the one added by the
// platform proxy (Railway), which a client cannot spoof.
func trusted(v string) string {
	if v == "" {
		return ""
	}
	parts := strings.Split(v, ",")
	for i := len(parts) - 1; i >= 0; i-- {
		if p := strings.TrimSpace(parts[i]); p != "" {
			return p
		}
	}
	return ""
}

func trunc(s string, n int) string {
	if len(s) <= n {
		return s
	}
	// avoid cutting inside a UTF-8 sequence
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

func runeLen(s string) int { return len([]rune(s)) }

func reqMeta(r *http.Request) Meta {
	host := trusted(r.Header.Get("X-Forwarded-Host"))
	if host == "" {
		host = r.Host
	}
	proto := trusted(r.Header.Get("X-Forwarded-Proto"))
	if proto == "" {
		if r.TLS != nil {
			proto = "https"
		} else {
			proto = "http"
		}
	}
	ip := trusted(r.Header.Get("X-Forwarded-For"))
	if ip == "" {
		ip = r.Header.Get("X-Real-Ip")
	}
	if ip == "" {
		ip = r.RemoteAddr
		if i := strings.LastIndex(ip, ":"); i > 0 {
			ip = ip[:i]
		}
	}
	return Meta{
		IP:        trunc(ip, 64),
		UserAgent: trunc(r.UserAgent(), 250),
		Secure:    proto == "https",
		Host:      host,
		Origin:    proto + "://" + host,
	}
}

func baseURL(r *http.Request) string {
	if s := getSettings().PublicURL; s != "" {
		return strings.TrimRight(s, "/")
	}
	if cfg.AppURL != "" {
		return cfg.AppURL
	}
	return reqMeta(r).Origin
}

func stripDefaultPort(host, scheme string) string {
	h, p, ok := strings.Cut(host, ":")
	if !ok {
		return host
	}
	if (scheme == "https" && p == "443") || (scheme != "https" && p == "80") {
		return h
	}
	return host
}

func originMatchesHost(origin string, r *http.Request) bool {
	host := trusted(r.Header.Get("X-Forwarded-Host"))
	if host == "" {
		host = r.Host
	}
	if host == "" {
		return false
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return false
	}
	oh := strings.ToLower(u.Host)
	rh := strings.ToLower(host)
	return oh == rh || stripDefaultPort(oh, u.Scheme) == stripDefaultPort(rh, u.Scheme)
}

// sameOrigin is the CSRF guard for every state-changing request.
func sameOrigin(r *http.Request) bool {
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" {
		if site == "same-origin" || site == "none" {
			o := r.Header.Get("Origin")
			return o == "" || originMatchesHost(o, r)
		}
		return false
	}
	o := r.Header.Get("Origin")
	if o == "" {
		return true
	}
	if o == "null" {
		return false
	}
	return originMatchesHost(o, r)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		log.Println("[panda-chat] json encode:", err)
	}
}

func jsonErr(w http.ResponseWriter, status int, code string) {
	writeJSON(w, status, map[string]any{"error": code})
}

func setCookie(w http.ResponseWriter, r *http.Request, name, value string, maxAge int, sameSite http.SameSite) {
	c := &http.Cookie{
		Name:     name,
		Value:    value,
		Path:     "/",
		HttpOnly: true,
		Secure:   reqMeta(r).Secure,
		SameSite: sameSite,
	}
	if maxAge > 0 {
		c.MaxAge = maxAge
		c.Expires = time.Now().Add(time.Duration(maxAge) * time.Second)
	}
	http.SetCookie(w, c)
}

func clearCookie(w http.ResponseWriter, name string) {
	http.SetCookie(w, &http.Cookie{Name: name, Value: "", Path: "/", MaxAge: -1, Expires: time.Unix(0, 0)})
}

func cookieVal(r *http.Request, name string) string {
	c, err := r.Cookie(name)
	if err != nil {
		return ""
	}
	return c.Value
}

/* ---------------- rate limiting (in-memory, single instance) ---------------- */

type bucket struct {
	count int
	reset int64
}

var (
	rlMu    sync.Mutex
	rlStore = map[string]*bucket{}
)

// rateLimit allows `limit` hits per window. Returns ok and retry-after seconds.
func rateLimit(key string, limit int, window time.Duration) (bool, int) {
	now := time.Now().UnixMilli()
	rlMu.Lock()
	defer rlMu.Unlock()
	if len(rlStore) > 5000 {
		for k, b := range rlStore {
			if b.reset < now {
				delete(rlStore, k)
			}
		}
	}
	b := rlStore[key]
	if b == nil || b.reset < now {
		rlStore[key] = &bucket{count: 1, reset: now + window.Milliseconds()}
		return true, 0
	}
	b.count++
	if b.count > limit {
		return false, int(math.Ceil(float64(b.reset-now) / 1000))
	}
	return true, 0
}

func clearRateLimit(key string) {
	rlMu.Lock()
	delete(rlStore, key)
	rlMu.Unlock()
}

func sweepRateLimits() {
	now := time.Now().UnixMilli()
	rlMu.Lock()
	for k, b := range rlStore {
		if b.reset < now {
			delete(rlStore, k)
		}
	}
	rlMu.Unlock()
}
