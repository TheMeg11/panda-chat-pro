package main

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"io/fs"
	"log"
	"mime"
	"net/http"
	"os"
	"os/signal"
	"path"
	"strconv"
	"strings"
	"syscall"
	"time"
)

//go:embed all:public
var publicFS embed.FS

const reqCacheKey ctxKey = 1

// reqCache is a per-request memo (current user, etc.).
func reqCache(r *http.Request) map[string]any {
	if m, ok := r.Context().Value(reqCacheKey).(map[string]any); ok {
		return m
	}
	return map[string]any{} // outside middleware: no memoization
}

func withCache(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := context.WithValue(r.Context(), reqCacheKey, map[string]any{})
		setSecurityHeaders(w, r)
		if strings.HasPrefix(r.URL.Path, "/api/") {
			w.Header().Set("Cache-Control", "no-store")
		}
		if ae := r.Header.Get("Accept-Encoding"); ae != "" {
			w = &aeWriter{ResponseWriter: w, ae: ae}
		}
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func main() {
	cfg = loadConfig()
	if err := openDB(); err != nil {
		log.Fatal("[panda-chat] database: ", err)
	}
	startMaintenance()

	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/actions/{name}", handleAction)
	mux.HandleFunc("GET /api/me", handleMe)
	mux.HandleFunc("GET /api/health", handleHealth)
	mux.HandleFunc("GET /api/captcha", handleCaptcha)
	mux.HandleFunc("GET /api/chats", handleChats)
	mux.HandleFunc("GET /api/account", handleAccount)
	mux.HandleFunc("GET /api/users/search", handleUserSearch)
	mux.HandleFunc("GET /api/users/{id}/avatar", handleAvatarGet)
	mux.HandleFunc("GET /api/gifs/search", handleGifSearch)
	mux.HandleFunc("GET /api/gifs/media/{id}", handleGifMedia)
	mux.HandleFunc("GET /api/rooms/{id}", handleRoomPage)
	mux.HandleFunc("/api/rooms/{id}/messages", handleRoomMessages)
	mux.HandleFunc("POST /api/rooms/{id}/files", handleRoomFiles)
	mux.HandleFunc("GET /api/rooms/{id}/e2ee", handleRoomE2ee)
	mux.HandleFunc("GET /api/r/{token}", handleInvitePage)
	mux.HandleFunc("/api/r/{token}/messages", handleGuestMessages)
	mux.HandleFunc("POST /api/r/{token}/files", handleGuestFiles)
	mux.HandleFunc("GET /api/files/{id}", handleFileGet)
	mux.HandleFunc("GET /api/admin/{view}", handleAdminAPI)
	mux.HandleFunc("/api/admin-backup", handleAdminBackup)
	mux.HandleFunc("GET /ws", handleWS)
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) { jsonErr(w, 404, "notFound") })
	mux.Handle("/", spaHandler())

	srv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           withCache(mux),
		ReadHeaderTimeout: 15 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    64 << 10,
	}
	go func() {
		log.Printf("[panda-chat] v%s listening on %s (data: %s)", AppVersion, cfg.Addr, cfg.DataDir)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatal(err)
		}
	}()
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	<-stop
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	_ = srv.Shutdown(ctx)
	_, _ = db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
	_ = db.Close()
}

/* ---------------- SPA ---------------- */

// Paths the client router knows; anything else gets index.html with a 404.
var spaRoutes = []string{"/", "/login", "/register", "/forgot-password", "/dashboard"}

func isSpaRoute(p string) bool {
	for _, r := range spaRoutes {
		if p == r {
			return true
		}
	}
	return strings.HasPrefix(p, "/dashboard/") || strings.HasPrefix(p, "/r/")
}

func spaHandler() http.Handler {
	sub, err := fs.Sub(publicFS, "public")
	if err != nil {
		log.Fatal(err)
	}
	index, err := fs.ReadFile(sub, "index.html")
	if err != nil {
		log.Printf("web: public/index.html missing — run `npm run build` in web/ before `go build`")
		index = []byte(`<!doctype html><html lang="en" dir="ltr"><head><meta charset="utf-8"><title>Panda Chat</title><!--BOOT--></head><body style="font-family:system-ui;padding:3rem">The web app is not built. Run <code>cd web &amp;&amp; npm ci &amp;&amp; npm run build</code>, then rebuild the server.</body></html>`)
	}
	files := http.FileServer(http.FS(sub))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.WriteHeader(405)
			return
		}
		p := path.Clean(r.URL.Path)
		adminHost := isAdminHost(r)
		// static assets
		if p != "/" {
			if f, err := sub.Open(strings.TrimPrefix(p, "/")); err == nil {
				st, _ := f.Stat()
				f.Close()
				if st != nil && !st.IsDir() && p != "/index.html" {
					if strings.HasPrefix(p, "/assets/") {
						w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
					} else if p == "/sw.js" {
						w.Header().Set("Cache-Control", "no-cache")
						w.Header().Set("Service-Worker-Allowed", "/")
					} else {
						w.Header().Set("Cache-Control", "public, max-age=3600")
					}
					if servePrecompressed(w, r, sub, strings.TrimPrefix(p, "/")) {
						return
					}
					files.ServeHTTP(w, r)
					return
				}
			}
		}
		status := 200
		adminBase := ""
		isAdmin := false
		switch {
		case adminHost:
			isAdmin = true
		case cfg.AdminEnabled && (p == "/"+cfg.AdminPath || strings.HasPrefix(p, "/"+cfg.AdminPath+"/")):
			isAdmin, adminBase = true, "/"+cfg.AdminPath
		case !isSpaRoute(p):
			status = 404
		}
		// "Don't remember me" sessions die on every full page load (privacy).
		if !isAdmin {
			if v := cookieVal(r, sessionCookie); strings.HasPrefix(v, "e.") {
				_, _ = db.Exec(`DELETE FROM sessions WHERE id=?`, sha256Hex(v[2:]))
				clearCookie(w, sessionCookie)
				reqCache(r)["user"] = nil
			}
		}
		lang := langFor(r)
		boot := map[string]any{"lang": lang, "status": status}
		if isAdmin {
			boot["admin"] = map[string]any{"base": adminBase, "authed": adminSession(r)}
		}
		bj, _ := json.Marshal(boot)
		dir := "ltr"
		if lang == "fa" {
			dir = "rtl"
		}
		html := bytes.Replace(index, []byte(`<html lang="en" dir="ltr">`), []byte(`<html lang="`+lang+`" dir="`+dir+`">`), 1)
		html = bytes.Replace(html, []byte(`<!--BOOT-->`), []byte(`<script>window.__PC_BOOT=`+string(bj)+`</script>`), 1)
		html = bytes.Replace(html, []byte(`<!--OG-->`), ogTags(r, lang), 1)
		nonce := randomToken(18)
		html = withNonce(html, nonce)
		h := w.Header()
		h.Set("Content-Type", "text/html; charset=utf-8")
		h.Set("Cache-Control", "no-store")
		h.Set("X-Frame-Options", "SAMEORIGIN")
		if cfg.CSPReportOnly {
			h.Del("Content-Security-Policy")
			h.Set("Content-Security-Policy-Report-Only", appCSP(r, nonce))
		} else {
			h.Set("Content-Security-Policy", appCSP(r, nonce))
		}
		if isAdmin || strings.HasPrefix(p, "/r/") || strings.HasPrefix(p, "/dashboard") {
			h.Set("X-Robots-Tag", "noindex, nofollow")
		}
		writeMaybeGzip(w, status, html)
	})
}

// servePrecompressed sends the build-time .br / .gz twin of an asset when
// the browser accepts it. Returns false to fall back to the plain file.
func servePrecompressed(w http.ResponseWriter, r *http.Request, sub fs.FS, name string) bool {
	if _, err := fs.Stat(sub, name+".gz"); err == nil {
		// every variant of a compressible asset must carry Vary, including the
		// identity one, or a shared cache could hand it to the wrong client
		w.Header().Set("Vary", "Accept-Encoding")
	}
	for _, enc := range [...]struct{ name, ext string }{{"br", ".br"}, {"gzip", ".gz"}} {
		if !acceptsEncoding(w, enc.name) {
			continue
		}
		data, err := fs.ReadFile(sub, name+enc.ext)
		if err != nil {
			continue
		}
		h := w.Header()
		ct := mime.TypeByExtension(path.Ext(name))
		if ct == "" {
			ct = "application/octet-stream"
		}
		h.Set("Content-Type", ct)
		h.Set("Content-Encoding", enc.name)
		h.Set("Content-Length", strconv.Itoa(len(data)))
		if r.Method == http.MethodHead {
			w.WriteHeader(200)
			return true
		}
		_, _ = w.Write(data)
		return true
	}
	return false
}
