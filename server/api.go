package main

import (
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
)

func langFor(r *http.Request) string {
	if v := cookieVal(r, "pc_lang"); v == "fa" || v == "en" {
		return v
	}
	al := strings.ToLower(r.Header.Get("Accept-Language"))
	if strings.HasPrefix(al, "fa") || strings.Contains(al, ",fa") {
		return "fa"
	}
	return "en"
}

func userJSON(u *User) A {
	return A{"id": u.ID, "username": u.Username, "displayName": u.DisplayName, "bio": nullStr(u.Bio),
		"avatarVersion": u.AvatarVersion, "createdAt": isoMs(u.CreatedAt), "persistent": u.Persistent, "vip": u.IsVIP}
}

func onboardingState(u *User) any {
	if !cfg.TutorialEnabled {
		return nil
	}
	var status string
	var ver int
	if db.QueryRow(`SELECT status, tutorial_version FROM user_onboarding WHERE user_id=?`, u.ID).Scan(&status, &ver) != nil {
		_, _ = db.Exec(`INSERT INTO user_onboarding(user_id, tutorial_version, status, updated_at) VALUES(?,1,'pending',?) ON CONFLICT DO NOTHING`, u.ID, nowMs())
		return A{"status": "pending", "tutorialVersion": 1, "outdated": false}
	}
	if status != "pending" && status != "completed" && status != "skipped" {
		status = "pending"
	}
	return A{"status": status, "tutorialVersion": ver, "outdated": ver < 1}
}

// GET /api/me — the SPA bootstrap payload.
func handleMe(w http.ResponseWriter, r *http.Request) {
	s := getSettings()
	out := A{
		"lang":    langFor(r),
		"version": AppVersion,
		"settings": A{"registrationOpen": s.RegistrationOpen, "maintenanceMode": s.MaintenanceMode, "announcement": s.Announcement,
			"maxMessageLength": s.MaxMessageLength},
		"features": A{"e2ee": cfg.E2EEEnabled, "tutorial": cfg.TutorialEnabled, "fileMaxMB": cfg.FileMaxBytes >> 20,
			"voiceMaxMB": cfg.VoiceMaxBytes >> 20, "mediaPolicy": s.MediaPolicy, "canSendMedia": mediaAllowed(r)},
		"user":      nil,
		"adminHost": isAdminHost(r),
	}
	if u := currentUser(r); u != nil {
		out["user"] = userJSON(u)
		out["roomLimit"] = roomLimitFor(u)
		out["onboarding"] = onboardingState(u)
	}
	writeJSON(w, 200, out)
}

func requireAPIUser(w http.ResponseWriter, r *http.Request) *User {
	u := currentUser(r)
	if u == nil {
		jsonErr(w, 401, "unauthorized")
		return nil
	}
	return u
}

func handleChats(w http.ResponseWriter, r *http.Request) {
	u := requireAPIUser(w, r)
	if u == nil {
		return
	}
	if getSettings().MaintenanceMode {
		jsonErr(w, 503, "maintenance")
		return
	}
	chats := listDashboardChats(r, u, readDeviceHash(r), false, false)
	total := countQ(`SELECT COUNT(*) FROM rooms WHERE owner_id=? AND type<>'dm'`, u.ID)
	writeJSON(w, 200, A{"chats": chats, "totalRooms": total, "roomLimit": roomLimitFor(u)})
}

// dashboardRoom resolves the viewer + DM override for /api/rooms/{id}/*.
func dashboardRoom(w http.ResponseWriter, r *http.Request) (*User, *Room, Viewer, *RoomOverride, bool) {
	u := requireAPIUser(w, r)
	if u == nil {
		return nil, nil, Viewer{}, nil, false
	}
	if getSettings().MaintenanceMode {
		jsonErr(w, 503, "maintenance")
		return nil, nil, Viewer{}, nil, false
	}
	device := readDeviceHash(r)
	room := getAccessibleRoom(u.ID, r.PathValue("id"), device)
	if room == nil {
		jsonErr(w, 404, "gone")
		return nil, nil, Viewer{}, nil, false
	}
	if room.IsDisabled {
		jsonErr(w, 403, "disabled")
		return nil, nil, Viewer{}, nil, false
	}
	m := getEffectiveMember(room, u, device)
	nick := m.Nickname.String
	if nick == "" {
		nick = u.DisplayName
	}
	role := "guest"
	if m.Role == "owner" {
		role = "owner"
	}
	v := Viewer{MemberID: m.ID, Nickname: nick, Role: role, MarkRead: true, AuthorName: nick, UserID: u.ID}
	var ov *RoomOverride
	if room.Type == "dm" {
		ov = &RoomOverride{Name: room.Name, Direct: true}
		var un, dn, pid string
		var av int64
		if db.QueryRow(`SELECT u.username, u.display_name, u.id, u.avatar_version FROM room_members m JOIN users u ON u.id=m.user_id
			WHERE m.room_id=? AND m.role='owner' AND m.user_id<>? LIMIT 1`, room.ID, u.ID).Scan(&un, &dn, &pid, &av) == nil {
			ov.Name, ov.Subtitle, ov.PeerID, ov.PeerAvatar = dn, "@"+un, pid, av
		}
	}
	return u, room, v, ov, true
}

func handleRoomMessages(w http.ResponseWriter, r *http.Request) {
	_, room, v, ov, ok := dashboardRoom(w, r)
	if !ok {
		return
	}
	switch r.Method {
	case http.MethodGet:
		chatGet(w, r, room, v, ov)
	case http.MethodPost:
		chatPost(w, r, room, v, ov)
	case http.MethodDelete:
		chatDelete(w, r, room, v)
	default:
		w.WriteHeader(405)
	}
}

func handleRoomFiles(w http.ResponseWriter, r *http.Request) {
	_, room, v, _, ok := dashboardRoom(w, r)
	if !ok {
		return
	}
	filePost(w, r, room, v)
}

// GET /api/rooms/{id} — everything the room page needs in one round trip.
func handleRoomPage(w http.ResponseWriter, r *http.Request) {
	u, room, v, ov, ok := dashboardRoom(w, r)
	if !ok {
		return
	}
	s := getSettings()
	snap := buildSnapshot(room, v, 0, nil, ov)
	if room.Type == "dm" {
		var peerID, un, dn string
		var bio sql.NullString
		var lastSeen, av int64
		found := db.QueryRow(`SELECT u.id, u.username, u.display_name, u.bio, m.last_seen_at, u.avatar_version FROM room_members m JOIN users u ON u.id=m.user_id
			WHERE m.room_id=? AND m.role='owner' AND m.user_id<>? LIMIT 1`, room.ID, u.ID).Scan(&peerID, &un, &dn, &bio, &lastSeen, &av) == nil
		blocked := false
		blockedByMe := false
		meKey := countQ(`SELECT COUNT(*) FROM e2ee_keys WHERE user_id=?`, u.ID) > 0
		peerKey := false
		peer := A{"displayName": room.Name, "username": "", "bio": nil, "lastSeenAt": nil, "avatarSrc": nil, "id": nil, "online": false}
		if found {
			blocked = countQ(`SELECT COUNT(*) FROM user_blocks WHERE (blocker_id=? AND blocked_id=?) OR (blocker_id=? AND blocked_id=?)`, u.ID, peerID, peerID, u.ID) > 0
			blockedByMe = countQ(`SELECT COUNT(*) FROM user_blocks WHERE blocker_id=? AND blocked_id=?`, u.ID, peerID) > 0
			peerKey = countQ(`SELECT COUNT(*) FROM e2ee_keys WHERE user_id=?`, peerID) > 0
			var src any
			if av > 0 {
				src = "/api/users/" + peerID + "/avatar?v=" + itoa(av)
			}
			online := hub.userOnline(peerID)
			ls := isoMs(lastSeen)
			if online {
				ls = isoMs(nowMs())
			}
			peer = A{"displayName": dn, "username": un, "bio": nullStr(bio), "lastSeenAt": ls, "avatarSrc": src, "id": peerID, "online": online}
		}
		writeJSON(w, 200, A{
			"type": "dm", "roomId": room.ID, "peer": peer, "blocked": blocked, "blockedByMe": blockedByMe, "snapshot": snap,
			"maxLength": s.MaxMessageLength,
			"e2ee":      A{"enabled": room.E2EEEnabled, "meHasKey": meKey, "peerHasKey": peerKey, "featureEnabled": cfg.E2EEEnabled},
		})
		return
	}
	isOwner := room.OwnerID == u.ID
	invite := ""
	if isOwner {
		invite = baseURL(r) + "/r/" + room.InviteToken
	}
	rows, err := db.Query(`SELECT `+memberCols+` FROM room_members m WHERE m.room_id=? AND m.nickname IS NOT NULL AND m.role='guest' ORDER BY m.last_seen_at DESC LIMIT 500`, room.ID)
	members := []A{}
	if err == nil {
		for rows.Next() {
			m, err := scanMember(rows)
			if err != nil {
				continue
			}
			members = append(members, A{"id": m.ID, "shortId": strings.ReplaceAll(m.ID, "-", "")[:8], "nickname": m.Nickname.String,
				"status": m.Status, "lastSeenAt": isoMs(m.LastSeenAt)})
		}
		rows.Close()
	}
	var ttl any
	if room.DefaultTTL.Valid {
		ttl = room.DefaultTTL.Int64
	}
	ownerName := u.DisplayName
	if !isOwner {
		if o := getUserByID(room.OwnerID); o != nil {
			ownerName = o.DisplayName
		}
	}
	writeJSON(w, 200, A{
		"type": "room",
		"room": A{"id": room.ID, "name": room.Name, "description": room.Description, "inviteUrl": invite, "hasPassword": room.PasswordHash.Valid,
			"isLocked": room.IsLocked, "isDisabled": room.IsDisabled, "defaultTtl": ttl},
		"isOwner": isOwner, "snapshot": snap, "owner": A{"nickname": ownerName}, "members": members, "maxLength": s.MaxMessageLength,
	})
}

func handleRoomE2ee(w http.ResponseWriter, r *http.Request) {
	u := requireAPIUser(w, r)
	if u == nil {
		return
	}
	room := getAccessibleRoom(u.ID, r.PathValue("id"), "")
	if room == nil || room.Type != "dm" {
		jsonErr(w, 404, "notFound")
		return
	}
	key := func(uid string) any {
		var pub, wrapped, salt string
		var it, ver int
		if db.QueryRow(`SELECT public_key_jwk, wrapped_private_key, kdf_salt, kdf_iterations, key_version FROM e2ee_keys WHERE user_id=?`, uid).Scan(&pub, &wrapped, &salt, &it, &ver) != nil {
			return nil
		}
		if uid == u.ID {
			return A{"publicKeyJwk": pub, "wrappedPrivateKey": wrapped, "kdfSalt": salt, "kdfIterations": it, "keyVersion": ver}
		}
		return A{"publicKeyJwk": pub, "keyVersion": ver}
	}
	var peerID string
	_ = db.QueryRow(`SELECT user_id FROM room_members WHERE room_id=? AND role='owner' AND user_id IS NOT NULL AND user_id<>? LIMIT 1`, room.ID, u.ID).Scan(&peerID)
	var peer any
	if peerID != "" {
		peer = key(peerID)
	}
	writeJSON(w, 200, A{"roomId": room.ID, "e2eeEnabled": room.E2EEEnabled, "me": key(u.ID), "peer": peer})
}

/* ---------------- guest invite routes ---------------- */

// GET /api/r/{token} — invite page state machine.
func handleInvitePage(w http.ResponseWriter, r *http.Request) {
	token := r.PathValue("token")
	if getSettings().MaintenanceMode {
		writeJSON(w, 200, A{"state": "maintenance"})
		return
	}
	room := getRoomByToken(token)
	if room == nil {
		writeJSON(w, 200, A{"state": "invalid"})
		return
	}
	if room.IsDisabled {
		writeJSON(w, 200, A{"state": "disabled"})
		return
	}
	device := readDeviceHash(r)
	if u := currentUser(r); u != nil {
		if u.ID == room.OwnerID || getAccessibleRoom(u.ID, room.ID, device) != nil {
			writeJSON(w, 200, A{"state": "redirect", "to": "/dashboard/rooms/" + room.ID})
			return
		}
	}
	acc := resolveGuestAccess(room, device)
	switch acc.State {
	case "banned", "password":
		writeJSON(w, 200, A{"state": acc.State})
		return
	case "join":
		n := countQ(`SELECT COUNT(*) FROM room_members WHERE room_id=? AND status='active' AND nickname IS NOT NULL`, room.ID)
		writeJSON(w, 200, A{"state": "join", "roomName": room.Name, "description": room.Description, "memberCount": n, "loggedIn": currentUser(r) != nil})
		return
	}
	nick := acc.Member.Nickname.String
	v := Viewer{MemberID: acc.Member.ID, Nickname: nick, Role: "guest", AuthorName: nick}
	writeJSON(w, 200, A{"state": "chat", "nickname": nick, "snapshot": buildSnapshot(room, v, 0, nil, nil), "maxLength": getSettings().MaxMessageLength})
}

func guestRoom(w http.ResponseWriter, r *http.Request) (*Room, Viewer, bool) {
	if getSettings().MaintenanceMode {
		jsonErr(w, 503, "maintenance")
		return nil, Viewer{}, false
	}
	room := getRoomByToken(r.PathValue("token"))
	if room == nil {
		jsonErr(w, 404, "gone")
		return nil, Viewer{}, false
	}
	if room.IsDisabled {
		jsonErr(w, 403, "disabled")
		return nil, Viewer{}, false
	}
	acc := resolveGuestAccess(room, readDeviceHash(r))
	if acc.State != "chat" {
		jsonErr(w, 403, acc.State)
		return nil, Viewer{}, false
	}
	nick := acc.Member.Nickname.String
	if nick == "" {
		nick = "Guest"
	}
	return room, Viewer{MemberID: acc.Member.ID, Nickname: nick, Role: "guest", AuthorName: nick}, true
}

func handleGuestMessages(w http.ResponseWriter, r *http.Request) {
	room, v, ok := guestRoom(w, r)
	if !ok {
		return
	}
	switch r.Method {
	case http.MethodGet:
		chatGet(w, r, room, v, nil)
	case http.MethodPost:
		chatPost(w, r, room, v, nil)
	case http.MethodDelete:
		chatDelete(w, r, room, v)
	default:
		w.WriteHeader(405)
	}
}

func handleGuestFiles(w http.ResponseWriter, r *http.Request) {
	room, v, ok := guestRoom(w, r)
	if !ok {
		return
	}
	filePost(w, r, room, v)
}

/* ---------------- misc ---------------- */

var searchUserRe = regexp.MustCompile(`^[a-zA-Z0-9._]{2,32}$`)

func handleUserSearch(w http.ResponseWriter, r *http.Request) {
	u := requireAPIUser(w, r)
	if u == nil {
		return
	}
	if getSettings().MaintenanceMode {
		jsonErr(w, 503, "maintenance")
		return
	}
	if ok, _ := rateLimit("usearch:"+u.ID, 20, 30*time.Second); !ok {
		jsonErr(w, 429, "rateLimited")
		return
	}
	q := strings.TrimLeft(strings.TrimSpace(r.URL.Query().Get("q")), "@")
	if !searchUserRe.MatchString(q) {
		writeJSON(w, 200, A{"user": nil})
		return
	}
	f := getUserByUsername(q)
	if f == nil || f.Status != "active" || f.ID == u.ID {
		writeJSON(w, 200, A{"user": nil})
		return
	}
	writeJSON(w, 200, A{"user": A{"username": f.Username, "displayName": f.DisplayName, "id": f.ID, "avatarVersion": f.AvatarVersion}})
}

func handleCaptcha(w http.ResponseWriter, r *http.Request) {
	if ok, _ := rateLimit("captcha:"+reqMeta(r).IP, 40, 10*time.Minute); !ok {
		jsonErr(w, 429, "rateLimited")
		return
	}
	writeJSON(w, 200, makeCaptcha(langFor(r) == "fa"))
}

func handleHealth(w http.ResponseWriter, r *http.Request) {
	if err := db.Ping(); err != nil {
		writeJSON(w, 503, A{"ok": false, "db": "down"})
		return
	}
	// No version here: the health check is unauthenticated (QA report F13).
	writeJSON(w, 200, A{"ok": true, "db": "ready"})
}

// GET /api/account — settings page: sessions + 2FA state.
func handleAccount(w http.ResponseWriter, r *http.Request) {
	u := requireAPIUser(w, r)
	if u == nil {
		return
	}
	rows, err := db.Query(`SELECT id, persistent, created_at, last_seen_at, COALESCE(user_agent,''), COALESCE(ip,'') FROM sessions WHERE user_id=? AND expires_at>? ORDER BY last_seen_at DESC`, u.ID, nowMs())
	list := []A{}
	if err == nil {
		for rows.Next() {
			var id, ua, ip string
			var p bool
			var c, l int64
			if rows.Scan(&id, &p, &c, &l, &ua, &ip) == nil {
				list = append(list, A{"id": id, "persistent": p, "createdAt": isoMs(c), "lastSeenAt": isoMs(l), "userAgent": ua, "ip": ip, "current": id == u.SessionID})
			}
		}
		rows.Close()
	}
	var hp sql.NullString
	var panic bool
	_ = db.QueryRow(`SELECT hidden_pin_hash, panic_mode FROM users WHERE id=?`, u.ID).Scan(&hp, &panic)
	writeJSON(w, 200, A{"sessions": list, "twofa": twoFactorEnabled(u.ID), "vault": A{"hasPin": hp.Valid, "panicMode": panic}})
}

func itoa(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}

/* ---------------- giphy proxy ---------------- */

type gifThumb struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

var (
	gifMu    sync.Mutex
	gifCache = map[string]struct {
		at   time.Time
		gifs []gifThumb
	}{}
	httpClient = &http.Client{Timeout: 10 * time.Second}
)

func giphyKey() string {
	if cfg.GiphyKey != "" {
		return cfg.GiphyKey
	}
	var v string
	_ = db.QueryRow(`SELECT value FROM platform_settings WHERE key='pc_giphy_key'`).Scan(&v)
	var s string
	if json.Unmarshal([]byte(v), &s) == nil && s != "" {
		return strings.TrimSpace(s)
	}
	var o struct {
		Key string `json:"key"`
	}
	if json.Unmarshal([]byte(v), &o) == nil {
		return strings.TrimSpace(o.Key)
	}
	return ""
}

func handleGifSearch(w http.ResponseWriter, r *http.Request) {
	u := requireAPIUser(w, r)
	if u == nil {
		return
	}
	if !mediaAllowed(r) {
		jsonErr(w, 403, "mediaVipOnly")
		return
	}
	if ok, _ := rateLimit("gifsearch:"+u.ID, 20, time.Minute); !ok {
		jsonErr(w, 429, "rateLimited")
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if n := runeLen(q); n < 1 || n > 60 {
		jsonErr(w, 400, "invalidInput")
		return
	}
	gifMu.Lock()
	hit, ok := gifCache[q]
	gifMu.Unlock()
	if ok && time.Since(hit.at) < time.Minute {
		writeJSON(w, 200, A{"gifs": hit.gifs})
		return
	}
	key := giphyKey()
	if key == "" {
		writeJSON(w, 200, A{"gifs": []any{}, "error": "unconfigured"})
		return
	}
	res, err := httpClient.Get("https://api.giphy.com/v1/gifs/search?api_key=" + url.QueryEscape(key) + "&q=" + url.QueryEscape(q) + "&limit=16&rating=pg&lang=fa")
	if err != nil {
		writeJSON(w, 200, A{"gifs": []any{}, "error": "network"})
		return
	}
	defer res.Body.Close()
	if res.StatusCode == 401 || res.StatusCode == 403 {
		writeJSON(w, 200, A{"gifs": []any{}, "error": "invalid-key"})
		return
	}
	var data struct {
		Data []struct {
			ID    string `json:"id"`
			Title string `json:"title"`
		} `json:"data"`
	}
	if res.StatusCode != 200 || json.NewDecoder(io.LimitReader(res.Body, 2<<20)).Decode(&data) != nil {
		writeJSON(w, 200, A{"gifs": []any{}, "error": "network"})
		return
	}
	gifs := []gifThumb{}
	for _, d := range data.Data {
		if gifIDRe.MatchString(d.ID) {
			gifs = append(gifs, gifThumb{ID: d.ID, Title: trunc(d.Title, 200)})
		}
	}
	gifMu.Lock()
	if len(gifCache) >= 100 {
		gifCache = map[string]struct {
			at   time.Time
			gifs []gifThumb
		}{}
	}
	gifCache[q] = struct {
		at   time.Time
		gifs []gifThumb
	}{time.Now(), gifs}
	gifMu.Unlock()
	writeJSON(w, 200, A{"gifs": gifs})
}

func handleGifMedia(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !gifIDRe.MatchString(id) {
		http.Error(w, "Bad request", 400)
		return
	}
	if ok, _ := rateLimit("gifmedia:"+reqMeta(r).IP, 60, time.Minute); !ok {
		http.Error(w, "Too many requests", 429)
		return
	}
	file := "giphy.gif"
	if r.URL.Query().Get("variant") == "small" {
		file = "giphy-downsized.gif"
	}
	res, err := httpClient.Get("https://media.giphy.com/media/" + url.PathEscape(id) + "/" + file)
	if err != nil {
		http.Error(w, "Not found", 404)
		return
	}
	defer res.Body.Close()
	if res.StatusCode != 200 || !strings.HasPrefix(strings.ToLower(res.Header.Get("Content-Type")), "image/gif") || res.ContentLength > 10<<20 {
		http.Error(w, "Not found", 404)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "image/gif")
	h.Set("Cache-Control", "public, max-age=86400, immutable")
	h.Set("X-Content-Type-Options", "nosniff")
	_, _ = io.Copy(w, io.LimitReader(res.Body, 10<<20))
}
