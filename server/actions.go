package main

import (
	"database/sql"
	"io"
	"log"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// A is the ActionState sent back to the SPA: {ok, error, message, data, redirect, reload}.
type A map[string]any

func fail(code string) A { return A{"error": code} }
func okMsg(msg string) A { return A{"ok": true, "message": msg} }

type actionCtx struct {
	w http.ResponseWriter
	r *http.Request
}

func (c *actionCtx) val(name string) string { return c.r.FormValue(name) }
func (c *actionCtx) user() *User            { return currentUser(c.r) }

type actionFn func(c *actionCtx) A

var actions = map[string]actionFn{}

func handleAction(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	fn, ok := actions[name]
	if !ok {
		jsonErr(w, 404, "notFound")
		return
	}
	if !sameOrigin(r) {
		jsonErr(w, 403, "unauthorized")
		return
	}
	limit := int64(2 << 20)
	if name == "uploadAvatar" {
		limit = 6 << 20
	}
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	ct := r.Header.Get("Content-Type")
	var err error
	if strings.HasPrefix(ct, "multipart/form-data") {
		err = r.ParseMultipartForm(1 << 20)
		if r.MultipartForm != nil {
			defer r.MultipartForm.RemoveAll()
		}
	} else {
		err = r.ParseForm()
	}
	if err != nil {
		if strings.Contains(err.Error(), "too large") {
			writeJSON(w, 200, fail("fileTooBig"))
			return
		}
		writeJSON(w, 200, fail("invalidInput"))
		return
	}
	res := fn(&actionCtx{w: w, r: r})
	if res == nil {
		res = A{"ok": true}
	}
	writeJSON(w, 200, res)
}

func maintenanceBlocked() bool { return getSettings().MaintenanceMode }

var usernameRe = regexp.MustCompile(`^[a-z0-9_.]{3,24}$`)
var spaceRe = regexp.MustCompile(`\s+`)

func collapse(s string) string { return strings.TrimSpace(spaceRe.ReplaceAllString(s, " ")) }

func init() {
	/* ================= auth ================= */
	actions["login"] = func(c *actionCtx) A {
		username := strings.ToLower(strings.TrimSpace(c.val("username")))
		password := c.val("password")
		remember := c.val("remember") == "on"
		if username == "" || password == "" {
			return fail("invalidCredentials")
		}
		if maintenanceBlocked() {
			return fail("maintenance")
		}
		meta := reqMeta(c.r)
		key := "login:" + meta.IP + ":" + username
		if ok, _ := rateLimit(key, 8, 10*time.Minute); !ok {
			return fail("rateLimited")
		}
		u := getUserByUsername(username)
		valid := false
		if u != nil {
			valid = verifyPassword(password, u.PasswordHash)
		} else {
			verifyDummyPassword(password)
		}
		if u == nil || !valid {
			return fail("invalidCredentials")
		}
		if u.Status != "active" {
			return fail("accountSuspended")
		}
		clearRateLimit(key)
		if twoFactorEnabled(u.ID) {
			return A{"ok": true, "data": A{"require2fa": true, "preAuthToken": issuePreAuthToken(u.ID), "username": username}}
		}
		finalizeLogin(c, u.ID, remember)
		return A{"ok": true, "redirect": "/dashboard", "reload": true}
	}
	actions["login2fa"] = func(c *actionCtx) A {
		token := c.val("preAuthToken")
		code := strings.TrimSpace(c.val("code"))
		remember := c.val("remember") == "on"
		if token == "" || code == "" {
			return fail("invalidCredentials")
		}
		uid := verifyPreAuthToken(token)
		if uid == "" {
			return fail("preAuthExpired")
		}
		key := "2fa:" + reqMeta(c.r).IP + ":" + uid
		if ok, _ := rateLimit(key, 6, 10*time.Minute); !ok {
			return fail("rateLimited")
		}
		if !verifyLogin2fa(uid, code) {
			return fail("invalid2faCode")
		}
		clearRateLimit(key)
		finalizeLogin(c, uid, remember)
		return A{"ok": true, "redirect": "/dashboard", "reload": true}
	}
	actions["register"] = func(c *actionCtx) A {
		s := getSettings()
		if !s.RegistrationOpen {
			return fail("registrationClosed")
		}
		if s.MaintenanceMode {
			return fail("maintenance")
		}
		display := collapse(c.val("displayName"))
		username := strings.ToLower(strings.TrimSpace(c.val("username")))
		password := c.val("password")
		if n := runeLen(display); n < 1 || n > 40 {
			return fail("displayNameInvalid")
		}
		if !usernameRe.MatchString(username) {
			return fail("usernameInvalid")
		}
		if l := runeLen(password); l < 8 || l > 200 {
			return fail("passwordShort")
		}
		if password != c.val("confirm") {
			return fail("passwordMismatch")
		}
		if ok, expired := verifyCaptcha(c.val("captchaToken"), c.val("captchaAnswer")); !ok {
			if expired {
				return fail("captchaExpired")
			}
			return fail("captchaWrong")
		}
		if ok, _ := rateLimit("register:"+reqMeta(c.r).IP, 10, time.Hour); !ok {
			return fail("rateLimited")
		}
		if getUserByUsername(username) != nil {
			return fail("usernameTaken")
		}
		id := newUUID()
		now := nowMs()
		codes := generateRecoveryCodes(10)
		// Hash BEFORE opening the write transaction: scrypt takes ~50–100 ms and
		// must never run while holding SQLite's single write lock.
		pwHash := hashPassword(password)
		err := tx(func(t *sql.Tx) error {
			if _, err := t.Exec(`INSERT INTO users(id, username, display_name, password_hash, created_at, last_login_at) VALUES(?,?,?,?,?,?)`,
				id, username, display, pwHash, now, now); err != nil {
				return err
			}
			return storeRecoveryCodes(t, id, codes)
		})
		if err != nil {
			if isUniqueViolation(err) {
				return fail("usernameTaken")
			}
			log.Printf("[panda-chat] register %q failed: %v", username, err)
			return fail("unknown")
		}
		createUserSession(c.w, c.r, id, c.val("remember") == "on")
		// Codes travel in the response body (never in a URL / browser history).
		return A{"ok": true, "data": A{"recoveryCodes": codes}, "redirect": "/dashboard?welcome=1", "reload": true}
	}
	actions["logout"] = func(c *actionCtx) A {
		destroyCurrentSession(c.w, c.r)
		return A{"ok": true, "redirect": "/login", "reload": true}
	}
	actions["confirmPasswordReset"] = func(c *actionCtx) A {
		username := strings.ToLower(strings.TrimSpace(c.val("username")))
		code := strings.TrimSpace(c.val("code"))
		np := c.val("newPassword")
		if ok, _ := rateLimit("pwreset-confirm:"+reqMeta(c.r).IP, 20, time.Hour); !ok {
			return fail("rateLimited")
		}
		if !regexp.MustCompile(`^[a-z0-9_.]{3,32}$`).MatchString(username) || len(normalizeRecoveryCode(code)) < 8 {
			return fail("resetCodeInvalid")
		}
		if l := runeLen(np); l < 8 || l > 200 {
			return fail("passwordShort")
		}
		if np != c.val("confirm") {
			return fail("passwordMismatch")
		}
		u := getUserByUsername(username)
		if u == nil || !useRecoveryCode(u.ID, code) {
			return fail("resetCodeInvalid")
		}
		_, _ = db.Exec(`UPDATE users SET password_hash=? WHERE id=?`, hashPassword(np), u.ID)
		_, _ = db.Exec(`DELETE FROM sessions WHERE user_id=?`, u.ID)
		audit("auth.password_reset", username, "user", u.ID, "password reset via recovery code")
		return okMsg("auth.resetDone")
	}

	/* ================= account ================= */
	actions["updateProfile"] = func(c *actionCtx) A {
		u := c.user()
		if u == nil {
			return fail("unauthorized")
		}
		display := collapse(c.val("displayName"))
		if n := runeLen(display); n < 1 || n > 40 {
			return fail("displayNameInvalid")
		}
		bio := strings.TrimSpace(c.val("bio"))
		if runeLen(bio) > 280 {
			return fail("bioTooLong")
		}
		var b any
		if bio != "" {
			b = bio
		}
		_, _ = db.Exec(`UPDATE users SET display_name=?, bio=? WHERE id=?`, display, b, u.ID)
		_, _ = db.Exec(`UPDATE room_members SET nickname=? WHERE device_hash=?`, trunc(display, 32), dmDeviceHash(u.ID))
		hub.chatsChanged(dmPeers(u.ID)...)
		return A{"ok": true, "message": "account.profileSaved", "refresh": true, "reload": true}
	}
	actions["uploadAvatar"] = func(c *actionCtx) A {
		u := c.user()
		if u == nil {
			return fail("unauthorized")
		}
		if ok, _ := rateLimit("avatar:"+u.ID, 10, 10*time.Minute); !ok {
			return fail("rateLimited")
		}
		f, _, err := c.r.FormFile("avatar")
		if err != nil {
			return fail("avatarInvalid")
		}
		defer f.Close()
		data, err := io.ReadAll(io.LimitReader(f, 4<<20+1))
		if err != nil || len(data) == 0 {
			return fail("avatarInvalid")
		}
		if len(data) < 64 {
			return fail("avatarTooSmall")
		}
		if len(data) > 4<<20 {
			return fail("fileTooBig")
		}
		mime := sniffMime(data)
		if mime != "image/png" && mime != "image/jpeg" && mime != "image/webp" {
			return fail("avatarInvalid")
		}
		data, err = normalizeAvatar(data)
		if err != nil {
			return fail("avatarInvalid")
		}
		if err := saveAvatar(u.ID, data); err != nil {
			log.Println("[panda-chat] avatar save:", err)
			return fail("uploadFailed")
		}
		v := time.Now().Unix()
		if v <= u.AvatarVersion {
			v = u.AvatarVersion + 1
		}
		_, _ = db.Exec(`UPDATE users SET avatar_version=? WHERE id=?`, v, u.ID)
		hub.chatsChanged(append(dmPeers(u.ID), u.ID)...)
		return A{"ok": true, "message": "account.avatarSaved", "refresh": true, "reload": true, "data": A{"avatarVersion": v}}
	}
	actions["removeAvatar"] = func(c *actionCtx) A {
		u := c.user()
		if u == nil {
			return fail("unauthorized")
		}
		if ok, _ := rateLimit("avatar-del:"+u.ID, 10, 10*time.Minute); !ok {
			return fail("rateLimited")
		}
		removeAvatar(u.ID)
		_, _ = db.Exec(`UPDATE users SET avatar_version=0 WHERE id=?`, u.ID)
		hub.chatsChanged(append(dmPeers(u.ID), u.ID)...)
		return A{"ok": true, "message": "account.avatarRemoved", "refresh": true, "reload": true}
	}
	actions["changePassword"] = func(c *actionCtx) A {
		u := c.user()
		if u == nil {
			return fail("unauthorized")
		}
		if ok, _ := rateLimit("pw:"+u.ID, 6, 10*time.Minute); !ok {
			return fail("rateLimited")
		}
		if !verifyPassword(c.val("current"), u.PasswordHash) {
			return fail("currentPasswordWrong")
		}
		next := c.val("password")
		if l := runeLen(next); l < 8 || l > 200 {
			return fail("passwordShort")
		}
		if next != c.val("confirm") {
			return fail("passwordMismatch")
		}
		_, _ = db.Exec(`UPDATE users SET password_hash=? WHERE id=?`, hashPassword(next), u.ID)
		_, _ = db.Exec(`DELETE FROM sessions WHERE user_id=? AND id<>?`, u.ID, u.SessionID)
		return A{"ok": true, "message": "account.passwordChanged", "refresh": true}
	}
	actions["signOutOthers"] = func(c *actionCtx) A {
		u := c.user()
		if u == nil {
			return fail("unauthorized")
		}
		_, _ = db.Exec(`DELETE FROM sessions WHERE user_id=? AND id<>?`, u.ID, u.SessionID)
		return A{"ok": true, "message": "account.signedOutOthers", "refresh": true}
	}
	actions["revokeSession"] = func(c *actionCtx) A {
		u := c.user()
		if u == nil {
			return fail("unauthorized")
		}
		sid := c.val("sessionId")
		if !regexp.MustCompile(`^[a-f0-9]{64}$`).MatchString(sid) {
			return fail("notFound")
		}
		res, _ := db.Exec(`DELETE FROM sessions WHERE id=? AND user_id=?`, sid, u.ID)
		if n, _ := res.RowsAffected(); n == 0 {
			return fail("notFound")
		}
		return A{"ok": true, "message": "account.sessionRevoked", "refresh": true}
	}
	actions["twoFactorStart"] = func(c *actionCtx) A {
		u := c.user()
		if u == nil {
			return fail("unauthorized")
		}
		if ok, _ := rateLimit("2fa-start:"+u.ID, 5, 10*time.Minute); !ok {
			return fail("rateLimited")
		}
		if twoFactorEnabled(u.ID) {
			return fail("alreadyEnabled")
		}
		secret := beginEnrollment(u.ID)
		// The QR image is rendered client-side from otpauthUrl (no server QR lib needed).
		return A{"ok": true, "data": A{"secret": secret, "otpauthUrl": otpauthURL(secret, u.Username)}}
	}
	actions["twoFactorConfirm"] = func(c *actionCtx) A {
		u := c.user()
		if u == nil {
			return fail("unauthorized")
		}
		if ok, _ := rateLimit("2fa-confirm:"+u.ID, 8, 10*time.Minute); !ok {
			return fail("rateLimited")
		}
		code := strings.TrimSpace(c.val("code"))
		if !sixDigits.MatchString(code) {
			return fail("invalid2faCode")
		}
		codes, ok := confirmEnrollment(u.ID, code)
		if !ok {
			return fail("invalid2faCode")
		}
		return A{"ok": true, "data": A{"recoveryCodes": codes}, "message": "twofactor.enabled", "refresh": true}
	}
	actions["twoFactorDisable"] = func(c *actionCtx) A {
		u := c.user()
		if u == nil {
			return fail("unauthorized")
		}
		if ok, _ := rateLimit("2fa-disable:"+u.ID, 5, 10*time.Minute); !ok {
			return fail("rateLimited")
		}
		code := strings.TrimSpace(c.val("code"))
		if code == "" || !disable2fa(u.ID, code) {
			return fail("invalid2faCode")
		}
		return A{"ok": true, "message": "twofactor.disabled", "refresh": true}
	}
	actions["deleteAccount"] = func(c *actionCtx) A {
		u := c.user()
		if u == nil {
			return fail("unauthorized")
		}
		if ok, _ := rateLimit("del:"+u.ID, 5, 10*time.Minute); !ok {
			return fail("rateLimited")
		}
		if !verifyPassword(c.val("password"), u.PasswordHash) {
			return fail("currentPasswordWrong")
		}
		deleteUser(u.ID, u.Username, true)
		clearCookie(c.w, sessionCookie)
		return A{"ok": true, "redirect": "/", "reload": true}
	}

	/* ================= onboarding ================= */
	setTutorial := func(status string) actionFn {
		return func(c *actionCtx) A {
			u := c.user()
			if u == nil {
				return fail("unauthorized")
			}
			var completed any
			if status == "completed" {
				completed = nowMs()
			}
			_, _ = db.Exec(`INSERT INTO user_onboarding(user_id, tutorial_version, status, completed_at, updated_at) VALUES(?,1,?,?,?)
				ON CONFLICT(user_id) DO UPDATE SET tutorial_version=1, status=excluded.status, completed_at=excluded.completed_at, updated_at=excluded.updated_at`,
				u.ID, status, completed, nowMs())
			if status == "pending" {
				return A{"ok": true, "message": "tutorial.restarted"}
			}
			return A{"ok": true}
		}
	}
	actions["completeTutorial"] = setTutorial("completed")
	actions["skipTutorial"] = setTutorial("skipped")
	actions["resetTutorial"] = setTutorial("pending")
}

func finalizeLogin(c *actionCtx, userID string, remember bool) {
	notifyLoginDevice(c.r, userID)
	createUserSession(c.w, c.r, userID, remember)
	_, _ = db.Exec(`UPDATE users SET last_login_at=? WHERE id=?`, nowMs(), userID)
}

func deviceFingerprint(ua string) string {
	if ua == "" {
		return "unknown"
	}
	l := strings.ToLower(ua)
	has := func(s ...string) bool {
		for _, x := range s {
			if strings.Contains(l, x) {
				return true
			}
		}
		return false
	}
	os := "Other OS"
	switch {
	case has("windows"):
		os = "Windows"
	case has("iphone", "ipad", "ipod"):
		os = "iOS"
	case has("android"):
		os = "Android"
	case has("mac os x", "macintosh"):
		os = "macOS"
	case has("cros"):
		os = "ChromeOS"
	case has("linux"):
		os = "Linux"
	}
	br := "Other"
	switch {
	case has("edg/"):
		br = "Edge"
	case has("firefox", "fxios"):
		br = "Firefox"
	case has("samsungbrowser"):
		br = "Samsung Internet"
	case has("chrome", "crios"):
		br = "Chrome"
	case has("safari"):
		br = "Safari"
	}
	return os + " · " + br
}

func notifyLoginDevice(r *http.Request, userID string) {
	meta := reqMeta(r)
	u := getUserByID(userID)
	if u == nil {
		return
	}
	rows, err := db.Query(`SELECT COALESCE(user_agent,'') FROM sessions WHERE user_id=? LIMIT 100`, userID)
	if err != nil {
		return
	}
	var known []string
	for rows.Next() {
		var ua string
		if rows.Scan(&ua) == nil {
			known = append(known, ua)
		}
	}
	rows.Close()
	if !u.LastLoginAt.Valid && len(known) == 0 {
		return
	}
	fp := deviceFingerprint(meta.UserAgent)
	for _, k := range known {
		if deviceFingerprint(k) == fp {
			return
		}
	}
	audit("auth.new_device", "", "user", userID, `device="`+fp+`" ip=`+trunc(meta.IP, 45))
}

// deleteUser anonymizes the user's messages in other people's rooms, writes a
// tombstone and removes the account (rooms/members/sessions cascade).
func deleteUser(userID, username string, tombstone bool) {
	_, _ = db.Exec(`UPDATE messages SET author_name='Deleted user' WHERE member_id IN (
		SELECT m.id FROM room_members m JOIN rooms r ON r.id=m.room_id WHERE m.user_id=? AND r.owner_id<>?)`, userID, userID)
	if tombstone {
		_, _ = db.Exec(`INSERT INTO deleted_accounts(user_id, username, deleted_at) VALUES(?,?,?) ON CONFLICT DO NOTHING`, userID, username, nowMs())
	}
	peers := dmPeers(userID)
	rows, err := db.Query(`SELECT id FROM rooms WHERE owner_id=?`, userID)
	if err == nil {
		var ids []string
		for rows.Next() {
			var id string
			if rows.Scan(&id) == nil {
				ids = append(ids, id)
			}
		}
		rows.Close()
		for _, id := range ids {
			deleteRoomFiles(id)
		}
	}
	_, _ = db.Exec(`DELETE FROM users WHERE id=?`, userID)
	removeAvatar(userID)
	hub.chatsChanged(peers...)
}

func dmPeers(userID string) []string {
	rows, err := db.Query(`SELECT DISTINCT p.user_id FROM room_members me JOIN rooms r ON r.id=me.room_id AND r.type='dm'
		JOIN room_members p ON p.room_id=me.room_id AND p.user_id IS NOT NULL AND p.user_id<>me.user_id WHERE me.user_id=?`, userID)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			out = append(out, id)
		}
	}
	return out
}

func intOrNull(raw string, min, max int) *int {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return nil
	}
	if n < min {
		n = min
	}
	if n > max {
		n = max
	}
	return &n
}
