package main

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"log"
	"math"
	"net"
	"net/http"
	"net/url"
	"strconv"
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
	h := w.Header()
	h.Set("Content-Type", "application/json; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	buf := jsonBufPool.Get().(*bytes.Buffer)
	buf.Reset()
	defer jsonBufPool.Put(buf)
	if err := json.NewEncoder(buf).Encode(v); err != nil {
		log.Println("[panda-chat] json encode:", err)
	}
	writeMaybeGzip(w, status, buf.Bytes())
}

var jsonBufPool = sync.Pool{New: func() any { return new(bytes.Buffer) }}
var gzipPool = sync.Pool{New: func() any { w, _ := gzip.NewWriterLevel(io.Discard, gzip.BestSpeed); return w }}

// writeMaybeGzip compresses bodies over ~1 KB when the client accepts gzip
// (BestSpeed: chat JSON shrinks 4–6× for a few µs of CPU — egress is billed).
func writeMaybeGzip(w http.ResponseWriter, status int, body []byte) {
	h := w.Header()
	h.Add("Vary", "Accept-Encoding")
	if len(body) < 1024 || !acceptsEncoding(w, "gzip") {
		h.Set("Content-Length", strconv.Itoa(len(body)))
		w.WriteHeader(status)
		_, _ = w.Write(body)
		return
	}
	h.Set("Content-Encoding", "gzip")
	h.Del("Content-Length")
	w.WriteHeader(status)
	gz := gzipPool.Get().(*gzip.Writer)
	gz.Reset(w)
	_, _ = gz.Write(body)
	_ = gz.Close()
	gzipPool.Put(gz)
}

// acceptsEncoding reads the request's Accept-Encoding stashed by withCache.
func acceptsEncoding(w http.ResponseWriter, enc string) bool {
	ae, _ := w.(interface{ acceptEncoding() string })
	if ae == nil {
		return false
	}
	for _, part := range strings.Split(ae.acceptEncoding(), ",") {
		name, q, _ := strings.Cut(strings.TrimSpace(part), ";")
		if strings.EqualFold(strings.TrimSpace(name), enc) && !strings.Contains(strings.ReplaceAll(q, " ", ""), "q=0") {
			return true
		}
	}
	return false
}

// aeWriter carries the request's Accept-Encoding to writeJSON without
// changing every handler's signature. Unwrap keeps Hijack/Flush working
// through http.ResponseController (WebSocket upgrades).
type aeWriter struct {
	http.ResponseWriter
	ae string
}

func (a *aeWriter) acceptEncoding() string      { return a.ae }
func (a *aeWriter) Unwrap() http.ResponseWriter { return a.ResponseWriter }
func (a *aeWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	return http.NewResponseController(a.ResponseWriter).Hijack()
}
func (a *aeWriter) Flush() { _ = http.NewResponseController(a.ResponseWriter).Flush() }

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
