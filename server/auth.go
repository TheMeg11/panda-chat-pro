package main

import (
	"database/sql"
	"net/http"
	"regexp"
	"time"
)

const (
	sessionCookie  = "pc_session"
	deviceCookie   = "pc_device"
	adminCookie    = "pc_admin"
	persistentDays = 30
	ephemeralHours = 12
	adminHours     = 8
)

type User struct {
	ID            string
	Username      string
	DisplayName   string
	PasswordHash  string
	Bio           sql.NullString
	Status        string
	MaxRooms      sql.NullInt64
	HiddenPinHash sql.NullString
	DecoyPinHash  sql.NullString
	PanicMode     bool
	AvatarVersion int64
	IsVIP         bool
	CreatedAt     int64
	LastLoginAt   sql.NullInt64
	// session info (only for the current user)
	SessionID  string
	Persistent bool
}

const userCols = `u.id, u.username, u.display_name, u.password_hash, u.bio, u.status, u.max_rooms,
	u.hidden_pin_hash, u.decoy_pin_hash, u.panic_mode, u.avatar_version, u.is_vip, u.created_at, u.last_login_at`

func scanUser(sc interface{ Scan(...any) error }, extra ...any) (*User, error) {
	u := &User{}
	dest := []any{&u.ID, &u.Username, &u.DisplayName, &u.PasswordHash, &u.Bio, &u.Status, &u.MaxRooms,
		&u.HiddenPinHash, &u.DecoyPinHash, &u.PanicMode, &u.AvatarVersion, &u.IsVIP, &u.CreatedAt, &u.LastLoginAt}
	if err := sc.Scan(append(dest, extra...)...); err != nil {
		return nil, err
	}
	return u, nil
}

func getUserByID(id string) *User {
	if !isUUID(id) {
		return nil
	}
	u, err := scanUser(db.QueryRow(`SELECT `+userCols+` FROM users u WHERE u.id=?`, id))
	if err != nil {
		return nil
	}
	return u
}

func getUserByUsername(name string) *User {
	u, err := scanUser(db.QueryRow(`SELECT `+userCols+` FROM users u WHERE u.username=? COLLATE NOCASE`, name))
	if err != nil {
		return nil
	}
	return u
}

var sessionRe = regexp.MustCompile(`^([pe])\.([A-Za-z0-9_-]{32,128})$`)

type parsedSession struct {
	persistent bool
	raw        string
}

func parseSessionCookie(v string) *parsedSession {
	m := sessionRe.FindStringSubmatch(v)
	if m == nil {
		return nil
	}
	return &parsedSession{persistent: m[1] == "p", raw: m[2]}
}

func createUserSession(w http.ResponseWriter, r *http.Request, userID string, remember bool) {
	raw := randomToken(32)
	meta := reqMeta(r)
	now := nowMs()
	ttl := int64(ephemeralHours * 3600_000)
	if remember {
		ttl = persistentDays * 86400_000
	}
	_, _ = db.Exec(`INSERT INTO sessions(id, user_id, persistent, expires_at, created_at, last_seen_at, user_agent, ip) VALUES(?,?,?,?,?,?,?,?)`,
		sha256Hex(raw), userID, boolInt(remember), now+ttl, now, now, meta.UserAgent, meta.IP)
	prefix := "e."
	maxAge := 0
	if remember {
		prefix = "p."
		maxAge = persistentDays * 86400
	}
	setCookie(w, r, sessionCookie, prefix+raw, maxAge, http.SameSiteLaxMode)
}

type ctxKey int

// currentUser resolves (and memoizes per request) the signed-in user.
func currentUser(r *http.Request) *User {
	if v, ok := reqCache(r)["user"]; ok {
		if v == nil {
			return nil
		}
		return v.(*User)
	}
	u := loadCurrentUser(r)
	if u == nil {
		reqCache(r)["user"] = nil
	} else {
		reqCache(r)["user"] = u
	}
	return u
}

func loadCurrentUser(r *http.Request) *User {
	p := parseSessionCookie(cookieVal(r, sessionCookie))
	if p == nil {
		return nil
	}
	id := sha256Hex(p.raw)
	var persistent bool
	var expires, lastSeen int64
	u, err := scanUser(db.QueryRow(`SELECT `+userCols+`, s.persistent, s.expires_at, s.last_seen_at
		FROM sessions s JOIN users u ON u.id = s.user_id WHERE s.id=?`, id), &persistent, &expires, &lastSeen)
	if err != nil {
		return nil
	}
	if persistent != p.persistent || expires < nowMs() || u.Status != "active" {
		return nil
	}
	if nowMs()-lastSeen > 5*60_000 {
		go db.Exec(`UPDATE sessions SET last_seen_at=? WHERE id=?`, nowMs(), id)
	}
	u.SessionID = id
	u.Persistent = persistent
	return u
}

func destroyCurrentSession(w http.ResponseWriter, r *http.Request) {
	if p := parseSessionCookie(cookieVal(r, sessionCookie)); p != nil {
		_, _ = db.Exec(`DELETE FROM sessions WHERE id=?`, sha256Hex(p.raw))
	}
	clearCookie(w, sessionCookie)
}

/* ---------------- guest device identity ---------------- */

var deviceRe = regexp.MustCompile(`^[A-Za-z0-9_-]{32,96}$`)

func readDeviceHash(r *http.Request) string {
	raw := cookieVal(r, deviceCookie)
	if raw == "" || !deviceRe.MatchString(raw) {
		return ""
	}
	return sha256Hex(raw)
}

func ensureDeviceHash(w http.ResponseWriter, r *http.Request) string {
	if h := readDeviceHash(r); h != "" {
		return h
	}
	if v, ok := reqCache(r)["device"]; ok {
		return v.(string)
	}
	raw := randomToken(32)
	setCookie(w, r, deviceCookie, raw, 365*86400, http.SameSiteLaxMode)
	h := sha256Hex(raw)
	reqCache(r)["device"] = h
	return h
}

/* ---------------- admin ---------------- */

func isAdminSlug(slug string) bool { return cfg.AdminEnabled && safeEqual(slug, cfg.AdminPath) }

func verifyAdminCredentials(username, password string) bool {
	if !cfg.AdminEnabled {
		return false
	}
	userOK := safeEqual(username, cfg.AdminUsername)
	var passOK bool
	if cfg.AdminPasswordHash != "" {
		passOK = verifyPassword(password, cfg.AdminPasswordHash)
	} else {
		passOK = safeEqual(password, cfg.AdminPassword)
	}
	return userOK && passOK
}

func createAdminSession(w http.ResponseWriter, r *http.Request) {
	raw := randomToken(32)
	meta := reqMeta(r)
	now := nowMs()
	_, _ = db.Exec(`INSERT INTO admin_sessions(id, expires_at, created_at, user_agent, ip) VALUES(?,?,?,?,?)`,
		sha256Hex(raw), now+adminHours*3600_000, now, meta.UserAgent, meta.IP)
	setCookie(w, r, adminCookie, raw, adminHours*3600, http.SameSiteStrictMode)
}

var tokenRe = regexp.MustCompile(`^[A-Za-z0-9_-]{32,128}$`)

func adminSession(r *http.Request) bool {
	if !cfg.AdminEnabled {
		return false
	}
	raw := cookieVal(r, adminCookie)
	if !tokenRe.MatchString(raw) {
		return false
	}
	var exp int64
	if err := db.QueryRow(`SELECT expires_at FROM admin_sessions WHERE id=?`, sha256Hex(raw)).Scan(&exp); err != nil {
		return false
	}
	return exp >= nowMs()
}

func destroyAdminSession(w http.ResponseWriter, r *http.Request) {
	if raw := cookieVal(r, adminCookie); raw != "" {
		_, _ = db.Exec(`DELETE FROM admin_sessions WHERE id=?`, sha256Hex(raw))
	}
	clearCookie(w, adminCookie)
}

func isAdminHost(r *http.Request) bool {
	if cfg.AdminHost == "" {
		return false
	}
	h := trusted(r.Header.Get("X-Forwarded-Host"))
	if h == "" {
		h = r.Host
	}
	h = splitHost(h)
	return h != "" && h == cfg.AdminHost
}

func splitHost(h string) string {
	for i := 0; i < len(h); i++ {
		if h[i] == ':' {
			return toLower(h[:i])
		}
	}
	return toLower(h)
}

func toLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 32
		}
	}
	return string(b)
}

// adminBase is "" on the dedicated admin host, otherwise "/<ADMIN_PATH>".
func adminBase(r *http.Request) string {
	if isAdminHost(r) {
		return ""
	}
	return "/" + cfg.AdminPath
}

var _ = time.Second
