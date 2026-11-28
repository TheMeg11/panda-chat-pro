package main

import (
	"database/sql"
	"encoding/json"
	"regexp"
	"strings"
	"time"
)

func init() {
	/* ================= rooms ================= */
	actions["createRoom"] = func(c *actionCtx) A {
		u := c.user()
		if u == nil {
			return fail("unauthorized")
		}
		if maintenanceBlocked() {
			return fail("maintenance")
		}
		name := cleanText(c.val("name"), 60)
		desc := cleanText(c.val("description"), 280)
		password := c.val("password")
		if name == "" {
			return fail("roomNameInvalid")
		}
		if password != "" && (runeLen(password) < 4 || runeLen(password) > 128) {
			return fail("roomPasswordShort")
		}
		if countQ(`SELECT COUNT(*) FROM rooms WHERE owner_id=? AND type<>'dm'`, u.ID) >= roomLimitFor(u) {
			return fail("roomLimit")
		}
		id := newUUID()
		now := nowMs()
		var ph any
		pv := 0
		if password != "" {
			ph = hashPassword(password)
			pv = 1
		}
		if _, err := db.Exec(`INSERT INTO rooms(id, owner_id, type, name, description, invite_token, password_hash, password_version, created_at, updated_at, last_activity_at)
			VALUES(?,?,'room',?,?,?,?,?,?,?,?)`, id, u.ID, name, desc, newInviteToken(), ph, pv, now, now, now); err != nil {
			return fail("unknown")
		}
		room := getRoomByID(id)
		getOwnerMember(room, u)
		hub.chatsChanged(u.ID)
		return A{"ok": true, "redirect": "/dashboard/rooms/" + id}
	}
	actions["room"] = func(c *actionCtx) A {
		u := c.user()
		if u == nil {
			return fail("unauthorized")
		}
		if maintenanceBlocked() {
			return fail("maintenance")
		}
		room := getOwnedRoom(u.ID, c.val("roomId"))
		if room == nil {
			return fail("notFound")
		}
		op := c.val("op")
		if room.IsDisabled && op != "delete" {
			return fail("roomDisabled")
		}
		if room.Type == "dm" && op != "delete" && op != "clear" {
			return fail("invalidInput")
		}
		done := func(msg string) A {
			hub.roomChanged(room.ID)
			return A{"ok": true, "message": msg, "refresh": true}
		}
		switch op {
		case "update":
			name := cleanText(c.val("name"), 60)
			if name == "" {
				return fail("roomNameInvalid")
			}
			_, _ = db.Exec(`UPDATE rooms SET name=?, description=?, updated_at=? WHERE id=?`, name, cleanText(c.val("description"), 280), nowMs(), room.ID)
			return done("room.saved")
		case "rotate":
			rotateInvite(room.ID)
			return done("room.rotated")
		case "password":
			p := c.val("password")
			if runeLen(p) < 4 || runeLen(p) > 128 {
				return fail("roomPasswordShort")
			}
			setRoomPassword(room.ID, p)
			return done("room.passwordSaved")
		case "removePassword":
			setRoomPassword(room.ID, "")
			return done("room.passwordRemoved")
		case "lock":
			setRoomLocked(room.ID, true)
			return done("room.lockedNow")
		case "unlock":
			setRoomLocked(room.ID, false)
			return done("room.unlockedNow")
		case "clear":
			clearRoom(room.ID)
			return done("room.cleared")
		case "kick", "unban":
			st := "active"
			if op == "kick" {
				st = "banned"
			}
			if setMemberStatus(room.ID, c.val("memberId"), st) == nil {
				return fail("notFound")
			}
			if op == "kick" {
				return done("room.memberRemoved")
			}
			return done("room.memberRestored")
		case "delete":
			deleteRoom(room.ID)
			return A{"ok": true, "redirect": "/dashboard"}
		}
		return fail("invalidInput")
	}
	actions["deleteChat"] = func(c *actionCtx) A {
		u := c.user()
		if u == nil {
			return fail("unauthorized")
		}
		if maintenanceBlocked() {
			return fail("maintenance")
		}
		room := getAccessibleRoom(u.ID, c.val("roomId"), readDeviceHash(c.r))
		if room == nil {
			return fail("notFound")
		}
		if room.Type == "dm" || room.OwnerID == u.ID {
			deleteRoom(room.ID)
		} else {
			// A joined member must never be able to delete someone else's room:
			// "delete" for them means leaving it.
			leaveJoinedRoom(room, u, readDeviceHash(c.r))
		}
		return A{"ok": true, "redirect": "/dashboard"}
	}
	actions["blockPeer"] = func(c *actionCtx) A {
		u := c.user()
		if u == nil {
			return fail("unauthorized")
		}
		if maintenanceBlocked() {
			return fail("maintenance")
		}
		op := c.val("op")
		if op != "block" && op != "unblock" {
			return fail("invalidInput")
		}
		room := getAccessibleRoom(u.ID, c.val("roomId"), "")
		if room == nil || room.Type != "dm" {
			return fail("notFound")
		}
		var peer string
		if db.QueryRow(`SELECT user_id FROM room_members WHERE room_id=? AND role='owner' AND user_id IS NOT NULL AND user_id<>? LIMIT 1`, room.ID, u.ID).Scan(&peer) != nil {
			return fail("notFound")
		}
		if op == "block" {
			_, _ = db.Exec(`INSERT INTO user_blocks(blocker_id, blocked_id, created_at) VALUES(?,?,?) ON CONFLICT DO NOTHING`, u.ID, peer, nowMs())
		} else {
			_, _ = db.Exec(`DELETE FROM user_blocks WHERE blocker_id=? AND blocked_id=?`, u.ID, peer)
		}
		hub.roomChanged(room.ID)
		hub.toUsers([]string{u.ID, peer}, map[string]any{"t": "block", "room": room.ID})
		return A{"ok": true, "refresh": true}
	}
	actions["clearChat"] = func(c *actionCtx) A {
		u := c.user()
		if u == nil {
			return fail("unauthorized")
		}
		if maintenanceBlocked() {
			return fail("maintenance")
		}
		room := getAccessibleRoom(u.ID, c.val("roomId"), readDeviceHash(c.r))
		if room == nil || (room.Type != "dm" && room.OwnerID != u.ID) {
			return fail("notFound")
		}
		clearRoom(room.ID)
		return A{"ok": true, "refresh": true}
	}

	/* ================= DMs ================= */
	dmRe := regexp.MustCompile(`^[a-zA-Z0-9._]{2,32}$`)
	actions["startDm"] = func(c *actionCtx) A {
		u := c.user()
		if u == nil {
			return fail("unauthorized")
		}
		if maintenanceBlocked() {
			return fail("maintenance")
		}
		raw := strings.TrimLeft(strings.TrimSpace(c.val("username")), "@")
		if !dmRe.MatchString(raw) {
			return fail("unknownUser")
		}
		peer := getUserByUsername(raw)
		if peer == nil || peer.Status != "active" {
			return fail("unknownUser")
		}
		if peer.ID == u.ID {
			return fail("dmSelf")
		}
		if countQ(`SELECT COUNT(*) FROM room_members m JOIN rooms r ON r.id=m.room_id WHERE r.type='dm' AND m.device_hash=? AND m.role='owner'`, dmDeviceHash(u.ID)) >= DMLimit {
			return fail("dmLimit")
		}
		room, err := findOrCreateDm(u, peer)
		if err != nil || room == nil {
			return fail("unknown")
		}
		// re-opening a hidden DM brings it back to the list for the starter
		hub.chatsChanged(u.ID, peer.ID)
		return A{"ok": true, "redirect": "/dashboard/rooms/" + room.ID}
	}

	/* ================= guests (invite links) ================= */
	loadRoom := func(c *actionCtx) (*Room, A) {
		if maintenanceBlocked() {
			return nil, fail("maintenance")
		}
		room := getRoomByToken(c.val("token"))
		if room == nil {
			return nil, fail("notFound")
		}
		if room.IsDisabled {
			return nil, fail("roomDisabled")
		}
		return room, nil
	}
	actions["unlockRoom"] = func(c *actionCtx) A {
		room, e := loadRoom(c)
		if e != nil {
			return e
		}
		if !room.PasswordHash.Valid {
			return A{"ok": true, "refresh": true}
		}
		key := "unlock:" + reqMeta(c.r).IP + ":" + room.ID
		if ok, _ := rateLimit(key, 8, 10*time.Minute); !ok {
			return fail("rateLimited")
		}
		if !verifyPassword(c.val("password"), room.PasswordHash.String) {
			return fail("wrongPassword")
		}
		clearRateLimit(key)
		device := ensureDeviceHash(c.w, c.r)
		u := c.user()
		var byAccount string
		if u != nil {
			_ = db.QueryRow(`SELECT id FROM room_members WHERE room_id=? AND user_id=? LIMIT 1`, room.ID, u.ID).Scan(&byAccount)
		}
		if byAccount != "" {
			_, _ = db.Exec(`UPDATE room_members SET password_version=? WHERE id=?`, room.PasswordVersion, byAccount)
		} else {
			var uid any
			if u != nil {
				uid = u.ID
			}
			now := nowMs()
			_, _ = db.Exec(`INSERT INTO room_members(id, room_id, device_hash, user_id, role, password_version, created_at, last_seen_at) VALUES(?,?,?,?,'guest',?,?,?)
				ON CONFLICT(room_id, device_hash) DO UPDATE SET password_version=excluded.password_version, user_id=COALESCE(excluded.user_id, room_members.user_id)`,
				newUUID(), room.ID, device, uid, room.PasswordVersion, now, now)
		}
		return A{"ok": true, "refresh": true}
	}
	actions["joinRoom"] = func(c *actionCtx) A {
		nick := collapse(c.val("nickname"))
		if n := runeLen(nick); n < 1 || n > 24 {
			return fail("nicknameInvalid")
		}
		room, e := loadRoom(c)
		if e != nil {
			return e
		}
		if ok, _ := rateLimit("join:"+reqMeta(c.r).IP, 10, time.Hour); !ok {
			return fail("rateLimited")
		}
		device := ensureDeviceHash(c.w, c.r)
		if ok, _ := rateLimit("join-dev:"+device, 6, 10*time.Minute); !ok {
			return fail("rateLimited")
		}
		acc := resolveGuestAccess(room, device)
		if acc.State == "banned" {
			return fail("unauthorized")
		}
		if acc.State == "password" {
			return fail("wrongPassword")
		}
		u := c.user()
		target := acc.Member
		if u != nil {
			if m := getMember(`m.room_id=? AND m.user_id=?`, room.ID, u.ID); m != nil {
				target = m
			}
		}
		var uid any
		if u != nil {
			uid = u.ID
		}
		wasMember := target != nil && target.Nickname.Valid && target.Nickname.String != ""
		now := nowMs()
		if target != nil {
			_, _ = db.Exec(`UPDATE room_members SET nickname=?, user_id=?, last_seen_at=?, password_version=? WHERE id=?`, nick, uid, now, room.PasswordVersion, target.ID)
		} else {
			_, _ = db.Exec(`INSERT INTO room_members(id, room_id, device_hash, user_id, nickname, role, password_version, created_at, last_seen_at) VALUES(?,?,?,?,?,'guest',?,?,?)`,
				newUUID(), room.ID, device, uid, nick, room.PasswordVersion, now, now)
		}
		if !wasMember {
			addSystemMessage(room.ID, "joined", nick)
		}
		if u != nil {
			hub.chatsChanged(u.ID)
			return A{"ok": true, "redirect": "/dashboard/rooms/" + room.ID}
		}
		return A{"ok": true, "refresh": true}
	}
	actions["leaveRoom"] = func(c *actionCtx) A {
		room, e := loadRoom(c)
		if e != nil {
			return e
		}
		if d := readDeviceHash(c.r); d != "" {
			m := getMember(`m.room_id=? AND m.device_hash=?`, room.ID, d)
			if m != nil && m.Role == "guest" && m.Status == "active" && m.Nickname.Valid {
				_, _ = db.Exec(`UPDATE room_members SET nickname=NULL, password_version=-1 WHERE id=?`, m.ID)
				addSystemMessage(room.ID, "left", m.Nickname.String)
			}
		}
		return A{"ok": true, "redirect": "/"}
	}

	/* ================= vault ================= */
	vaultPin := func(u *User) string {
		var h sql.NullString
		_ = db.QueryRow(`SELECT hidden_pin_hash FROM users WHERE id=?`, u.ID).Scan(&h)
		return h.String
	}
	checkPin := func(c *actionCtx, u *User) A {
		stored := vaultPin(u)
		if stored == "" {
			return fail("noPin")
		}
		if ok, _ := rateLimit("vault:"+u.ID, 8, 10*time.Minute); !ok {
			return fail("rateLimited")
		}
		if !verifyPassword(c.val("pin"), stored) {
			return fail("wrongPin")
		}
		return nil
	}
	actions["hideChat"] = func(c *actionCtx) A {
		u := c.user()
		if u == nil {
			return fail("unauthorized")
		}
		if maintenanceBlocked() {
			return fail("maintenance")
		}
		room := getAccessibleRoom(u.ID, c.val("roomId"), readDeviceHash(c.r))
		if room == nil {
			return fail("notFound")
		}
		_, _ = db.Exec(`INSERT INTO hidden_rooms(user_id, room_id, hidden_at) VALUES(?,?,?) ON CONFLICT DO NOTHING`, u.ID, room.ID, nowMs())
		hub.chatsChanged(u.ID)
		return A{"ok": true, "redirect": "/dashboard"}
	}
	actions["unhideChat"] = func(c *actionCtx) A {
		u := c.user()
		if u == nil {
			return fail("unauthorized")
		}
		id := c.val("roomId")
		if id == "" {
			return fail("notFound")
		}
		_, _ = db.Exec(`DELETE FROM hidden_rooms WHERE user_id=? AND room_id=?`, u.ID, id)
		hub.chatsChanged(u.ID)
		return A{"ok": true, "refresh": true}
	}
	actions["setVaultPin"] = func(c *actionCtx) A {
		u := c.user()
		if u == nil {
			return fail("unauthorized")
		}
		if vaultPin(u) != "" {
			return fail("pinExists")
		}
		pin := c.val("pin")
		if runeLen(pin) < 4 {
			return fail("pinShort")
		}
		if pin != c.val("pin2") {
			return fail("pinMismatch")
		}
		_, _ = db.Exec(`UPDATE users SET hidden_pin_hash=? WHERE id=?`, hashPassword(pin), u.ID)
		return A{"ok": true, "refresh": true}
	}
	actions["changeVaultPin"] = func(c *actionCtx) A {
		u := c.user()
		if u == nil {
			return fail("unauthorized")
		}
		cur := vaultPin(u)
		if cur == "" {
			return fail("noPin")
		}
		if ok, _ := rateLimit("vault:"+u.ID, 8, 10*time.Minute); !ok {
			return fail("rateLimited")
		}
		if !verifyPassword(c.val("oldPin"), cur) {
			return fail("wrongPin")
		}
		pin := c.val("pin")
		if runeLen(pin) < 4 {
			return fail("pinShort")
		}
		if pin != c.val("pin2") {
			return fail("pinMismatch")
		}
		_, _ = db.Exec(`UPDATE users SET hidden_pin_hash=? WHERE id=?`, hashPassword(pin), u.ID)
		return A{"ok": true, "refresh": true}
	}
	actions["verifyVault"] = func(c *actionCtx) A {
		u := c.user()
		if u == nil {
			return fail("unauthorized")
		}
		var hp, dp sql.NullString
		var panic bool
		_ = db.QueryRow(`SELECT hidden_pin_hash, decoy_pin_hash, panic_mode FROM users WHERE id=?`, u.ID).Scan(&hp, &dp, &panic)
		if !hp.Valid {
			return fail("noPin")
		}
		if ok, _ := rateLimit("vault:"+u.ID, 8, 10*time.Minute); !ok {
			return fail("rateLimited")
		}
		pin := c.val("pin")
		if verifyPassword(pin, hp.String) {
			clearRateLimit("vault:" + u.ID)
			return A{"ok": true, "data": A{"chats": vaultChats(c, u)}}
		}
		if dp.Valid && verifyPassword(pin, dp.String) {
			if panic {
				_, _ = db.Exec(`DELETE FROM hidden_rooms WHERE user_id=?`, u.ID)
				destroyCurrentSession(c.w, c.r)
				return A{"ok": true, "redirect": "/login", "reload": true}
			}
			return A{"ok": true, "data": A{"chats": []any{}}}
		}
		return fail("wrongPin")
	}
	actions["setDecoyPin"] = func(c *actionCtx) A {
		u := c.user()
		if u == nil {
			return fail("unauthorized")
		}
		if e := checkPin(c, u); e != nil {
			return e
		}
		clear := c.val("clear") == "1"
		decoy := c.val("decoyPin")
		if !clear {
			if runeLen(decoy) < 4 {
				return fail("pinShort")
			}
			if decoy == c.val("pin") {
				return fail("pinMatchesReal")
			}
			_, _ = db.Exec(`UPDATE users SET decoy_pin_hash=? WHERE id=?`, hashPassword(decoy), u.ID)
		} else {
			_, _ = db.Exec(`UPDATE users SET decoy_pin_hash=NULL WHERE id=?`, u.ID)
		}
		return A{"ok": true, "refresh": true}
	}
	actions["setPanicMode"] = func(c *actionCtx) A {
		u := c.user()
		if u == nil {
			return fail("unauthorized")
		}
		if e := checkPin(c, u); e != nil {
			return e
		}
		_, _ = db.Exec(`UPDATE users SET panic_mode=? WHERE id=?`, boolInt(c.val("enable") == "1"), u.ID)
		return A{"ok": true, "refresh": true}
	}
	actions["panicWipe"] = func(c *actionCtx) A {
		u := c.user()
		if u == nil {
			return fail("unauthorized")
		}
		if e := checkPin(c, u); e != nil {
			return e
		}
		_, _ = db.Exec(`DELETE FROM hidden_rooms WHERE user_id=?`, u.ID)
		destroyCurrentSession(c.w, c.r)
		return A{"ok": true, "redirect": "/login", "reload": true}
	}
	actions["vaultStatus"] = func(c *actionCtx) A {
		u := c.user()
		if u == nil {
			return A{"hasPin": false, "panicMode": false}
		}
		var hp sql.NullString
		var panic bool
		_ = db.QueryRow(`SELECT hidden_pin_hash, panic_mode FROM users WHERE id=?`, u.ID).Scan(&hp, &panic)
		return A{"hasPin": hp.Valid, "panicMode": panic}
	}

	/* ================= E2EE & TTL ================= */
	b64pair := regexp.MustCompile(`^[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+$`)
	saltRe := regexp.MustCompile(`^[A-Za-z0-9_-]{16,64}$`)
	actions["publishE2eeKey"] = func(c *actionCtx) A {
		u := c.user()
		if u == nil {
			return fail("unauthorized")
		}
		if !cfg.E2EEEnabled {
			return fail("featureDisabled")
		}
		if ok, _ := rateLimit("e2ee-key:"+u.ID, 4, 10*time.Minute); !ok {
			return fail("rateLimited")
		}
		pub := c.val("publicKeyJwk")
		wrapped := c.val("wrappedPrivateKey")
		salt := c.val("kdfSalt")
		var jwk map[string]any
		if json.Unmarshal([]byte(pub), &jwk) != nil {
			return fail("e2eeInvalidKey")
		}
		if jwk["kty"] != "EC" || jwk["crv"] != "P-256" || asString(jwk["x"]) == "" || asString(jwk["y"]) == "" || jwk["d"] != nil {
			return fail("e2eeInvalidKey")
		}
		if !b64pair.MatchString(wrapped) || !saltRe.MatchString(salt) || len(pub) > 2048 || len(wrapped) > 4096 {
			return fail("e2eeInvalidKey")
		}
		it := 310000
		if n := intOrNull(c.val("kdfIterations"), 100000, 2000000); n != nil {
			it = *n
		}
		now := nowMs()
		_, _ = db.Exec(`INSERT INTO e2ee_keys(user_id, public_key_jwk, wrapped_private_key, kdf_salt, kdf_iterations, key_version, created_at, updated_at) VALUES(?,?,?,?,?,1,?,?)
			ON CONFLICT(user_id) DO UPDATE SET public_key_jwk=excluded.public_key_jwk, wrapped_private_key=excluded.wrapped_private_key,
			kdf_salt=excluded.kdf_salt, kdf_iterations=excluded.kdf_iterations, key_version=e2ee_keys.key_version+1, updated_at=excluded.updated_at`,
			u.ID, pub, wrapped, salt, it, now, now)
		hub.chatsChanged(dmPeers(u.ID)...)
		return A{"ok": true, "message": "e2ee.keyPublished", "refresh": true}
	}
	actions["setRoomE2ee"] = func(c *actionCtx) A {
		u := c.user()
		if u == nil {
			return fail("unauthorized")
		}
		if !cfg.E2EEEnabled {
			return fail("featureDisabled")
		}
		roomID := c.val("roomId")
		enable := c.val("enable") == "true"
		room := getAccessibleRoom(u.ID, roomID, "")
		if room == nil || room.Type != "dm" {
			return fail("notFound")
		}
		if enable {
			n := countQ(`SELECT COUNT(*) FROM e2ee_keys WHERE user_id IN (SELECT DISTINCT user_id FROM room_members WHERE room_id=? AND user_id IS NOT NULL)`, room.ID)
			if n < 2 {
				return fail("e2eePeerNotReady")
			}
		}
		_, _ = db.Exec(`UPDATE rooms SET e2ee_enabled=?, state_version=state_version+1, updated_at=? WHERE id=?`, boolInt(enable), nowMs(), room.ID)
		hub.roomChanged(room.ID)
		msg := "e2ee.disabled"
		if enable {
			msg = "e2ee.enabled"
		}
		return A{"ok": true, "message": msg, "refresh": true}
	}
	actions["setRoomTtl"] = func(c *actionCtx) A {
		u := c.user()
		if u == nil {
			return fail("unauthorized")
		}
		room := getAccessibleRoom(u.ID, c.val("roomId"), readDeviceHash(c.r))
		if room == nil || (room.Type != "dm" && room.OwnerID != u.ID) {
			return fail("notFound")
		}
		raw := c.val("ttl")
		var ttl any
		if raw != "" && raw != "off" && raw != "null" {
			switch raw {
			case "3600", "86400", "604800":
				ttl = raw
			default:
				return fail("badRequest")
			}
		}
		_, _ = db.Exec(`UPDATE rooms SET default_ttl=?, state_version=state_version+1, updated_at=? WHERE id=?`, ttl, nowMs(), room.ID)
		hub.roomChanged(room.ID)
		return A{"ok": true, "message": "ttl.updated", "refresh": true}
	}
	actions["verifyRoomE2eeIntegrity"] = func(c *actionCtx) A {
		u := c.user()
		if u == nil {
			return A{"plaintextCount": 0}
		}
		room := getAccessibleRoom(u.ID, c.val("roomId"), "")
		if room == nil {
			return A{"plaintextCount": 0}
		}
		return A{"plaintextCount": countQ(`SELECT COUNT(*) FROM messages WHERE room_id=? AND encrypted=0 AND body LIKE 'e2ee.v1.%'`, room.ID)}
	}
}

func vaultChats(c *actionCtx, u *User) []A {
	chats := listDashboardChats(c.r, u, readDeviceHash(c.r), true, true)
	out := make([]A, 0, len(chats))
	for _, ch := range chats {
		out = append(out, A{"id": ch.ID, "name": ch.Name, "type": ch.Type, "lastMessage": ch.LastMessage, "lastActivityAt": ch.LastActivityAt,
			"hasUnread": ch.HasUnread, "hasPassword": ch.HasPassword, "isDisabled": ch.IsDisabled, "peerId": ch.PeerID, "avatarVersion": ch.AvatarVersion})
	}
	return out
}

func deleteRoom(roomID string) {
	aud := roomAudience(roomID)
	hub.toRoom(roomID, map[string]any{"t": "kicked", "room": roomID}, nil)
	deleteRoomFiles(roomID)
	_, _ = db.Exec(`DELETE FROM rooms WHERE id=?`, roomID)
	hub.chatsChanged(aud...)
}

func leaveJoinedRoom(room *Room, u *User, device string) {
	q := `m.room_id=? AND m.role='guest' AND (m.user_id=?`
	args := []any{room.ID, u.ID}
	if device != "" {
		q += ` OR m.device_hash=?`
		args = append(args, device)
	}
	q += `)`
	m := getMember(q, args...)
	if m == nil {
		return
	}
	_, _ = db.Exec(`UPDATE room_members SET nickname=NULL, user_id=NULL, password_version=-1 WHERE id=?`, m.ID)
	if m.Nickname.Valid {
		addSystemMessage(room.ID, "left", m.Nickname.String)
	}
	hub.chatsChanged(u.ID)
}
