package main

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func init() {
	actions["adminLogin"] = func(c *actionCtx) A {
		if !cfg.AdminEnabled {
			return fail("notFound")
		}
		ip := reqMeta(c.r).IP
		if ok, _ := rateLimit("admin-login:"+ip, 5, 15*time.Minute); !ok {
			return fail("rateLimited")
		}
		if !verifyAdminCredentials(c.val("username"), c.val("password")) {
			audit("admin.login_failed", "admin", "", "", ip)
			return fail("invalidCredentials")
		}
		clearRateLimit("admin-login:" + ip)
		createAdminSession(c.w, c.r)
		audit("admin.login", "admin", "", "", ip)
		return A{"ok": true, "reload": true}
	}
	actions["adminLogout"] = func(c *actionCtx) A {
		destroyAdminSession(c.w, c.r)
		return A{"ok": true, "reload": true}
	}
	actions["admin"] = func(c *actionCtx) A {
		if !adminSession(c.r) {
			return fail("unauthorized")
		}
		op := c.val("op")
		id := c.val("id")
		done := func(tt, tid, details string) A {
			audit("admin."+op, "admin", tt, tid, details)
			return A{"ok": true, "message": "admin.done", "refresh": true}
		}
		switch op {
		case "user.update":
			u := getUserByID(id)
			if u == nil {
				return fail("notFound")
			}
			st := c.val("status")
			if st != "active" && st != "suspended" {
				st = u.Status
			}
			var mr any
			if raw := strings.TrimSpace(c.val("maxRooms")); raw != "" {
				n, err := strconv.Atoi(raw)
				if err != nil || n < 0 || n > 10000 {
					return fail("invalidInput")
				}
				mr = n
			}
			vip := c.val("vip") == "on" || c.val("vip") == "1"
			_, _ = db.Exec(`UPDATE users SET status=?, max_rooms=?, is_vip=? WHERE id=?`, st, mr, boolInt(vip), u.ID)
			if vip != u.IsVIP {
				hub.toUsers([]string{u.ID}, map[string]any{"t": "settings"}) // re-read features (media)
			}
			if st == "suspended" {
				_, _ = db.Exec(`DELETE FROM sessions WHERE user_id=?`, u.ID)
				hub.toUsers([]string{u.ID}, map[string]any{"t": "logout"})
			}
			return done("user", u.ID, st)
		case "user.password":
			p := c.val("password")
			if runeLen(p) < 8 || runeLen(p) > 200 {
				return fail("passwordShort")
			}
			_, _ = db.Exec(`UPDATE users SET password_hash=? WHERE id=?`, hashPassword(p), id)
			_, _ = db.Exec(`DELETE FROM sessions WHERE user_id=?`, id)
			hub.toUsers([]string{id}, map[string]any{"t": "logout"})
			return done("user", id, "")
		case "user.revoke":
			_, _ = db.Exec(`DELETE FROM sessions WHERE user_id=?`, id)
			hub.toUsers([]string{id}, map[string]any{"t": "logout"})
			return done("user", id, "")
		case "user.delete":
			u := getUserByID(id)
			if u == nil {
				return fail("notFound")
			}
			hub.toUsers([]string{u.ID}, map[string]any{"t": "logout"})
			deleteUser(u.ID, u.Username, false)
			audit("admin.user.delete", "admin", "user", u.ID, u.Username)
			return A{"ok": true, "message": "admin.done", "redirect": "users"}
		case "room.update":
			room := getRoomByID(id)
			if room == nil {
				return fail("notFound")
			}
			name := cleanText(c.val("name"), 60)
			if name == "" {
				name = room.Name
			}
			locked := c.val("isLocked") == "on" || c.val("isLocked") == "1"
			disabled := c.val("isDisabled") == "on" || c.val("isDisabled") == "1"
			_, _ = db.Exec(`UPDATE rooms SET name=?, description=?, is_locked=?, is_disabled=?, state_version=state_version+1, updated_at=? WHERE id=?`,
				name, cleanText(c.val("description"), 280), boolInt(locked), boolInt(disabled), nowMs(), room.ID)
			hub.roomChanged(room.ID)
			hub.chatsChanged(roomAudience(room.ID)...)
			return done("room", room.ID, "")
		case "room.password":
			p := c.val("password")
			if runeLen(p) < 4 || runeLen(p) > 128 {
				return fail("roomPasswordShort")
			}
			setRoomPassword(id, p)
			hub.roomChanged(id)
			return done("room", id, "")
		case "room.removePassword":
			setRoomPassword(id, "")
			hub.roomChanged(id)
			return done("room", id, "")
		case "room.rotate":
			rotateInvite(id)
			return done("room", id, "")
		case "room.clear":
			clearRoom(id)
			hub.roomChanged(id)
			return done("room", id, "")
		case "room.delete":
			deleteRoom(id)
			audit("admin.room.delete", "admin", "room", id, "")
			return A{"ok": true, "message": "admin.done", "redirect": "rooms"}
		case "member.ban", "member.unban":
			st := "banned"
			if op == "member.unban" {
				st = "active"
			}
			roomID := c.val("roomId")
			if setMemberStatus(roomID, id, st) == nil {
				return fail("notFound")
			}
			hub.roomChanged(roomID)
			return done("member", id, roomID)
		case "message.delete":
			roomID := c.val("roomId")
			mid, _ := strconv.ParseInt(id, 10, 64)
			_, _ = db.Exec(`UPDATE messages SET deleted_at=?, body='' WHERE id=? AND room_id=?`, nowMs(), mid, roomID)
			hub.roomChanged(roomID)
			return done("message", id, roomID)
		case "settings.update":
			s := getSettings()
			s.RegistrationOpen = c.val("registrationOpen") == "on" || c.val("registrationOpen") == "1"
			s.MaintenanceMode = c.val("maintenanceMode") == "on" || c.val("maintenanceMode") == "1"
			s.Announcement = trunc(strings.TrimSpace(c.val("announcement")), 280)
			if n, err := strconv.Atoi(c.val("defaultMaxRooms")); err == nil && n >= 0 && n <= 10000 {
				s.DefaultMaxRooms = n
			}
			if n, err := strconv.Atoi(c.val("maxMessageLength")); err == nil && n >= 50 && n <= 10000 {
				s.MaxMessageLength = n
			}
			pu := strings.TrimRight(strings.TrimSpace(c.val("publicUrl")), "/")
			if pu != "" {
				if u, err := url.Parse(pu); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || len(pu) > 200 {
					return fail("invalidInput")
				}
			}
			s.PublicURL = pu
			if mp := c.val("mediaPolicy"); mp == "all" || mp == "vip" {
				s.MediaPolicy = mp
			}
			if s.RegistrationOpen {
				putSetting(alertKey, nil) // re-opening acknowledges a surge alert
			}
			saveSettings(s)
			hub.toAll(map[string]any{"t": "settings"})
			return done("settings", "", "")
		case "alert.dismiss":
			putSetting(alertKey, nil)
			return done("settings", "alert", "")
		case "giphy.update":
			k := strings.TrimSpace(c.val("giphyKey"))
			if len(k) > 200 {
				return fail("invalidInput")
			}
			putSetting("pc_giphy_key", k)
			return done("settings", "giphy", "")
		case "system.revokeAll":
			_, _ = db.Exec(`DELETE FROM sessions`)
			hub.toAll(map[string]any{"t": "logout"})
			return done("system", "", "")
		case "system.purge":
			n := runMaintenance()
			return done("system", "", fmt.Sprint(n))
		}
		return fail("invalidInput")
	}
}

func requireAdminAPI(w http.ResponseWriter, r *http.Request) bool {
	if !adminSession(r) {
		jsonErr(w, 401, "unauthorized")
		return false
	}
	return true
}

func likeTerm(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return "%" + r.Replace(s) + "%"
}

func roomRowJSON(rm *Room, ownerName, ownerID string) A {
	return A{"id": rm.ID, "name": rm.Name, "type": rm.Type, "description": rm.Description, "hasPassword": rm.PasswordHash.Valid,
		"isLocked": rm.IsLocked, "isDisabled": rm.IsDisabled, "createdAt": isoMs(rm.CreatedAt), "lastActivityAt": isoMs(rm.LastActivityAt),
		"owner": ownerName, "ownerId": ownerID, "e2eeEnabled": rm.E2EEEnabled}
}

func adminUserJSON(u *User) A {
	var mr any
	if u.MaxRooms.Valid {
		mr = u.MaxRooms.Int64
	}
	return A{"id": u.ID, "username": u.Username, "displayName": u.DisplayName, "status": u.Status, "maxRooms": mr,
		"createdAt": isoMs(u.CreatedAt), "lastLoginAt": isoNull(u.LastLoginAt), "avatarVersion": u.AvatarVersion, "bio": nullStr(u.Bio), "vip": u.IsVIP}
}

func auditRows(limit int) []A {
	rows, err := db.Query(`SELECT id, actor, action, COALESCE(target_type,''), COALESCE(target_id,''), COALESCE(details,''), created_at FROM audit_logs ORDER BY id DESC LIMIT ?`, limit)
	out := []A{}
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var id, at int64
		var actor, action, tt, tid, det string
		if rows.Scan(&id, &actor, &action, &tt, &tid, &det, &at) == nil {
			out = append(out, A{"id": id, "actor": actor, "action": action, "targetType": tt, "targetId": tid, "details": det, "createdAt": isoMs(at)})
		}
	}
	return out
}

// GET /api/admin/{view} — data for every admin page.
func handleAdminAPI(w http.ResponseWriter, r *http.Request) {
	if !requireAdminAPI(w, r) {
		return
	}
	q := r.URL.Query()
	now := nowMs()
	switch r.PathValue("view") {
	case "overview":
		recentUsers := []A{}
		if rows, err := db.Query(`SELECT ` + userCols + ` FROM users u ORDER BY u.created_at DESC LIMIT 6`); err == nil {
			for rows.Next() {
				if u, err := scanUser(rows); err == nil {
					recentUsers = append(recentUsers, adminUserJSON(u))
				}
			}
			rows.Close()
		}
		recentRooms := []A{}
		if rows, err := db.Query(`SELECT ` + roomCols + `, u.username, u.id FROM rooms r JOIN users u ON u.id=r.owner_id WHERE r.type<>'dm' ORDER BY r.last_activity_at DESC LIMIT 6`); err == nil {
			for rows.Next() {
				var on, oid string
				if rm, err := scanRoom(rows, &on, &oid); err == nil {
					recentRooms = append(recentRooms, roomRowJSON(rm, on, oid))
				}
			}
			rows.Close()
		}
		users, conns := hub.stats()
		writeJSON(w, 200, A{
			"users":       A{"total": countQ(`SELECT COUNT(*) FROM users`), "suspended": countQ(`SELECT COUNT(*) FROM users WHERE status='suspended'`)},
			"rooms":       A{"total": countQ(`SELECT COUNT(*) FROM rooms`), "disabled": countQ(`SELECT COUNT(*) FROM rooms WHERE is_disabled=1`)},
			"messages":    A{"total": countQ(`SELECT COUNT(*) FROM messages`), "day": countQ(`SELECT COUNT(*) FROM messages WHERE created_at>?`, now-86400_000)},
			"sessions":    countQ(`SELECT COUNT(*) FROM sessions WHERE expires_at>?`, now),
			"online":      users,
			"connections": conns,
			"recentUsers": recentUsers, "recentRooms": recentRooms, "audit": auditRows(8),
			"alert": adminAlert(), "vipUsers": countQ(`SELECT COUNT(*) FROM users WHERE is_vip=1`),
		})
	case "users":
		term := strings.TrimSpace(q.Get("q"))
		sqlq := `SELECT ` + userCols + ` FROM users u`
		args := []any{}
		if term != "" {
			sqlq += ` WHERE u.username LIKE ? ESCAPE '\' OR u.display_name LIKE ? ESCAPE '\'`
			args = append(args, likeTerm(term), likeTerm(term))
		}
		sqlq += ` ORDER BY u.created_at DESC LIMIT 200`
		list := []A{}
		if rows, err := db.Query(sqlq, args...); err == nil {
			for rows.Next() {
				if u, err := scanUser(rows); err == nil {
					list = append(list, adminUserJSON(u))
				}
			}
			rows.Close()
		}
		// room counts in one grouped query (no N+1)
		if len(list) > 0 {
			counts := map[string]int{}
			if rows, err := db.Query(`SELECT owner_id, COUNT(*) FROM rooms GROUP BY owner_id`); err == nil {
				for rows.Next() {
					var id string
					var n int
					if rows.Scan(&id, &n) == nil {
						counts[id] = n
					}
				}
				rows.Close()
			}
			for _, it := range list {
				it["roomCount"] = counts[it["id"].(string)]
			}
		}
		writeJSON(w, 200, A{"users": list})
	case "user":
		u := getUserByID(q.Get("id"))
		if u == nil {
			jsonErr(w, 404, "notFound")
			return
		}
		rooms := []A{}
		if rows, err := db.Query(`SELECT `+roomCols+` FROM rooms r WHERE r.owner_id=? ORDER BY r.last_activity_at DESC`, u.ID); err == nil {
			for rows.Next() {
				if rm, err := scanRoom(rows); err == nil {
					rooms = append(rooms, roomRowJSON(rm, u.Username, u.ID))
				}
			}
			rows.Close()
		}
		writeJSON(w, 200, A{"user": adminUserJSON(u), "rooms": rooms, "sessions": countQ(`SELECT COUNT(*) FROM sessions WHERE user_id=? AND expires_at>?`, u.ID, now),
			"twofa": twoFactorEnabled(u.ID), "online": hub.userOnline(u.ID), "defaultMaxRooms": getSettings().DefaultMaxRooms})
	case "rooms":
		term := strings.TrimSpace(q.Get("q"))
		conds := []string{"1=1"}
		args := []any{}
		if term != "" {
			conds = append(conds, `(r.name LIKE ? ESCAPE '\' OR u.username LIKE ? ESCAPE '\')`)
			args = append(args, likeTerm(term), likeTerm(term))
		}
		switch q.Get("f") {
		case "protected":
			conds = append(conds, "r.password_hash IS NOT NULL")
		case "locked":
			conds = append(conds, "r.is_locked=1")
		case "disabled":
			conds = append(conds, "r.is_disabled=1")
		}
		list := []A{}
		ids := []string{}
		if rows, err := db.Query(`SELECT `+roomCols+`, u.username, u.id FROM rooms r JOIN users u ON u.id=r.owner_id WHERE `+strings.Join(conds, " AND ")+` ORDER BY r.last_activity_at DESC LIMIT 200`, args...); err == nil {
			for rows.Next() {
				var on, oid string
				if rm, err := scanRoom(rows, &on, &oid); err == nil {
					list = append(list, roomRowJSON(rm, on, oid))
					ids = append(ids, rm.ID)
				}
			}
			rows.Close()
		}
		counters := roomCounters(ids)
		for _, it := range list {
			if c := counters[it["id"].(string)]; c != nil {
				it["members"], it["messages"] = c.Members, c.Messages
			}
		}
		writeJSON(w, 200, A{"rooms": list})
	case "room":
		var on, oid string
		rm, err := scanRoom(db.QueryRow(`SELECT `+roomCols+`, u.username, u.id FROM rooms r JOIN users u ON u.id=r.owner_id WHERE r.id=?`, q.Get("id")), &on, &oid)
		if err != nil {
			jsonErr(w, 404, "notFound")
			return
		}
		members := []A{}
		if rows, err := db.Query(`SELECT `+memberCols+` FROM room_members m WHERE m.room_id=? ORDER BY m.last_seen_at DESC LIMIT 300`, rm.ID); err == nil {
			for rows.Next() {
				if m, err := scanMember(rows); err == nil && m.Nickname.Valid {
					members = append(members, A{"id": m.ID, "nickname": m.Nickname.String, "role": m.Role, "status": m.Status, "lastSeenAt": isoMs(m.LastSeenAt), "userId": nullStr(m.UserID)})
				}
			}
			rows.Close()
		}
		msgs := []A{}
		if rows, err := db.Query(`SELECT id, author_name, author_role, body, encrypted, file_name, gif_id, created_at FROM messages WHERE room_id=? AND deleted_at IS NULL AND author_role<>'system' ORDER BY id DESC LIMIT 50`, rm.ID); err == nil {
			for rows.Next() {
				var id, at int64
				var an, ar, body string
				var enc bool
				var fn, gif sql.NullString
				if rows.Scan(&id, &an, &ar, &body, &enc, &fn, &gif, &at) == nil {
					if enc {
						body = ""
					}
					msgs = append(msgs, A{"id": id, "authorName": an, "authorRole": ar, "body": body, "encrypted": enc, "fileName": nullStr(fn), "gifId": nullStr(gif), "createdAt": isoMs(at)})
				}
			}
			rows.Close()
		}
		invite := ""
		if rm.Type != "dm" {
			invite = baseURL(r) + "/r/" + rm.InviteToken
		}
		j := roomRowJSON(rm, on, oid)
		j["inviteUrl"] = invite
		writeJSON(w, 200, A{"room": j, "members": members, "messages": msgs})
	case "settings":
		s := getSettings()
		writeJSON(w, 200, A{"settings": s, "giphyConfigured": giphyKey() != "", "giphyFromEnv": cfg.GiphyKey != "", "alert": adminAlert(),
			"guard": A{"powBits": cfg.PowBits, "minSeconds": cfg.RegisterMinSeconds, "ipHourly": cfg.RegisterIPHourly, "ipDaily": cfg.RegisterIPDaily,
				"subnetHourly": cfg.RegisterSubnetHourly, "globalHourly": cfg.RegisterGlobalHourly},
			"voiceMaxMB": cfg.VoiceMaxBytes >> 20})
	case "system":
		users, conns := hub.stats()
		writeJSON(w, 200, A{
			"counts": A{"sessions": countQ(`SELECT COUNT(*) FROM sessions WHERE expires_at>?`, now), "adminSessions": countQ(`SELECT COUNT(*) FROM admin_sessions WHERE expires_at>?`, now),
				"users": countQ(`SELECT COUNT(*) FROM users`), "rooms": countQ(`SELECT COUNT(*) FROM rooms`), "messages": countQ(`SELECT COUNT(*) FROM messages`),
				"members": countQ(`SELECT COUNT(*) FROM room_members`), "audit": countQ(`SELECT COUNT(*) FROM audit_logs`), "files": countQ(`SELECT COUNT(*) FROM files`)},
			"audit":   auditRows(100),
			"runtime": A{"version": AppVersion, "connections": conns, "onlineUsers": users, "storageBytes": storageBytes(), "quotaMB": cfg.StorageQuotaMB, "dbBytes": dbFileBytes()},
			"config":  A{"adminHost": cfg.AdminHost, "e2ee": cfg.E2EEEnabled, "tutorial": cfg.TutorialEnabled, "fileTtlHours": cfg.FileTTLHours, "fileMaxMB": cfg.FileMaxBytes >> 20},
		})
	case "backup":
		var last any
		if raw := getSettingJSON(lastBackupKey); raw != "" {
			var v any
			if json.Unmarshal([]byte(raw), &v) == nil {
				last = v
			}
		}
		writeJSON(w, 200, A{"last": last, "keyHint": backupKeyHint()})
	default:
		jsonErr(w, 404, "notFound")
	}
}

func dbFileBytes() int64 {
	var n int64
	for _, s := range []string{"", "-wal"} {
		if st, err := os.Stat(dataPath("panda.db" + s)); err == nil {
			n += st.Size()
		}
	}
	return n
}

/* ---------------- encrypted backups (PCENC1) ----------------
 * Archive = tar.gz { panda.db (VACUUM INTO snapshot), avatars/* }, sealed with
 * AES-256-GCM: "PCENC1" | ver(1) | iv(12) | ciphertext+tag. AAD = magic+ver.
 * Chat files are excluded on purpose: they self-destruct after 24h anyway. */

const lastBackupKey = "pc_backup_last"

var backupMagic = []byte("PCENC1")

func backupKey() []byte { return cfg.BackupKey }

func backupKeyHint() string {
	s := sha256.Sum256(backupKey())
	return hex.EncodeToString(s[:4])
}

func sealBackup(plain []byte) ([]byte, error) {
	block, err := aes.NewCipher(backupKey())
	if err != nil {
		return nil, err
	}
	g, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	iv := randomBytes(12)
	aad := append(append([]byte{}, backupMagic...), 1)
	out := append(append([]byte{}, aad...), iv...)
	return g.Seal(out, iv, plain, aad), nil
}

func openBackup(data []byte) ([]byte, error) {
	if len(data) < len(backupMagic)+1+12+16 || !bytes.Equal(data[:len(backupMagic)], backupMagic) || data[len(backupMagic)] != 1 {
		return nil, errors.New("not a Panda Chat backup")
	}
	block, err := aes.NewCipher(backupKey())
	if err != nil {
		return nil, err
	}
	g, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	h := len(backupMagic) + 1
	plain, err := g.Open(nil, data[h:h+12], data[h+12:], data[:h])
	if err != nil {
		return nil, errors.New("wrong key or corrupted file")
	}
	return plain, nil
}

func buildBackup() ([]byte, map[string]int, error) {
	snap := dataPath("tmp", "backup-"+randomToken(8)+".db")
	defer os.Remove(snap)
	if _, err := db.Exec(`VACUUM INTO ?`, snap); err != nil {
		return nil, nil, err
	}
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	add := func(name, path string) error {
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o600, Size: int64(len(b)), ModTime: time.Now()}); err != nil {
			return err
		}
		_, err = tw.Write(b)
		return err
	}
	if err := add("panda.db", snap); err != nil {
		return nil, nil, err
	}
	entries, _ := os.ReadDir(dataPath("avatars"))
	for _, e := range entries {
		if !e.IsDir() && isUUID(e.Name()) {
			_ = add("avatars/"+e.Name(), dataPath("avatars", e.Name()))
		}
	}
	if err := tw.Close(); err != nil {
		return nil, nil, err
	}
	if err := gz.Close(); err != nil {
		return nil, nil, err
	}
	sealed, err := sealBackup(buf.Bytes())
	counts := map[string]int{"users": countQ(`SELECT COUNT(*) FROM users`), "rooms": countQ(`SELECT COUNT(*) FROM rooms`),
		"messages": countQ(`SELECT COUNT(*) FROM messages`), "avatars": len(entries)}
	return sealed, counts, err
}

func handleAdminBackup(w http.ResponseWriter, r *http.Request) {
	if !adminSession(r) {
		http.Error(w, "Unauthorized", 401)
		return
	}
	if r.Method == http.MethodGet {
		data, counts, err := buildBackup()
		if err != nil {
			putSetting(lastBackupKey, A{"ok": false, "at": isoMs(nowMs()), "error": trunc(err.Error(), 200)})
			http.Error(w, "Backup failed", 500)
			return
		}
		sum := sha256.Sum256(data)
		hexSum := hex.EncodeToString(sum[:])
		putSetting(lastBackupKey, A{"ok": true, "at": isoMs(nowMs()), "bytes": len(data), "sha256": hexSum, "counts": counts})
		audit("admin.backup", "admin", "", "", hexSum[:16])
		name := "panda-chat-" + time.Now().UTC().Format("20060102-150405") + ".pcbak.enc"
		h := w.Header()
		h.Set("Content-Type", "application/octet-stream")
		h.Set("Content-Disposition", `attachment; filename="`+name+`"`)
		h.Set("Cache-Control", "no-store")
		h.Set("X-Backup-Sha256", hexSum)
		h.Set("Content-Length", strconv.Itoa(len(data)))
		_, _ = w.Write(data)
		return
	}
	if r.Method != http.MethodPost || !sameOrigin(r) {
		http.Error(w, "Bad request", 400)
		return
	}
	back := func(q string) {
		base := "/" + cfg.AdminPath
		if isAdminHost(r) {
			base = ""
		}
		http.Redirect(w, r, base+"/backup?"+q, http.StatusSeeOther)
	}
	r.Body = http.MaxBytesReader(w, r.Body, 512<<20)
	f, _, err := r.FormFile("file")
	if err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			back("restore=toobig")
		} else {
			back("restore=badrequest")
		}
		return
	}
	defer f.Close()
	data, err := io.ReadAll(f)
	if err != nil {
		back("restore=toobig")
		return
	}
	counts, err := restoreBackup(data)
	if err != nil {
		audit("admin.restore_failed", "admin", "", "", trunc(err.Error(), 200))
		back("restore=failed&detail=" + url.QueryEscape(trunc(err.Error(), 120)))
		return
	}
	audit("admin.restore", "admin", "", "", fmt.Sprintf("users=%d rooms=%d", counts["users"], counts["rooms"]))
	hub.toAll(map[string]any{"t": "logout"})
	back(fmt.Sprintf("restore=ok&users=%d&rooms=%d", counts["users"], counts["rooms"]))
}

// Table order respects foreign keys (parents first).
var backupTables = []string{"users", "sessions", "two_factor", "recovery_codes", "user_onboarding", "rooms", "room_members", "files",
	"messages", "e2ee_keys", "deleted_accounts", "platform_settings", "audit_logs", "user_blocks", "hidden_rooms"}

func restoreBackup(data []byte) (map[string]int, error) {
	plain, err := openBackup(data)
	if err != nil {
		return nil, err
	}
	gz, err := gzip.NewReader(bytes.NewReader(plain))
	if err != nil {
		return nil, errors.New("corrupted archive")
	}
	stage := dataPath("tmp", "restore-"+randomToken(8))
	if err := os.MkdirAll(filepath.Join(stage, "avatars"), 0o700); err != nil {
		return nil, err
	}
	defer os.RemoveAll(stage)
	br := bufio.NewReaderSize(gz, 64<<10)
	head, _ := br.Peek(64)
	haveDB := false
	fromV2 := false
	if looksLikeJSON(head) {
		// a v2.x (Next.js/Postgres) archive — convert it into a staged v3 database
		if _, err := importV2JSON(br, stage); err != nil {
			return nil, err
		}
		haveDB, fromV2 = true, true
	}
	tr := tar.NewReader(br)
	for !fromV2 {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, errors.New("corrupted archive")
		}
		var dst string
		switch {
		case h.Name == "panda.db":
			dst, haveDB = filepath.Join(stage, "panda.db"), true
		case strings.HasPrefix(h.Name, "avatars/") && isUUID(strings.TrimPrefix(h.Name, "avatars/")):
			dst = filepath.Join(stage, h.Name)
		default:
			continue
		}
		out, err := os.Create(dst)
		if err != nil {
			return nil, err
		}
		_, err = io.Copy(out, io.LimitReader(tr, 1<<30))
		out.Close()
		if err != nil {
			return nil, err
		}
	}
	if !haveDB {
		return nil, errors.New("archive has no database")
	}
	ctx := context.Background()
	conn, err := db.Conn(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, `ATTACH DATABASE ? AS bk`, filepath.Join(stage, "panda.db")); err != nil {
		return nil, errors.New("invalid database in archive")
	}
	defer conn.ExecContext(ctx, `DETACH DATABASE bk`)
	t, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	_, _ = t.Exec(`PRAGMA defer_foreign_keys=ON`)
	for i := len(backupTables) - 1; i >= 0; i-- {
		if _, err := t.Exec(`DELETE FROM main.` + backupTables[i]); err != nil {
			t.Rollback()
			return nil, err
		}
	}
	for _, tbl := range backupTables {
		cols, err := commonColumns(t, tbl)
		if err != nil || cols == "" {
			continue // table absent in the archive (older build) — leave empty
		}
		if _, err := t.Exec(`INSERT INTO main.` + tbl + `(` + cols + `) SELECT ` + cols + ` FROM bk.` + tbl); err != nil {
			t.Rollback()
			return nil, fmt.Errorf("%s: %v", tbl, err)
		}
	}
	if err := t.Commit(); err != nil {
		return nil, err
	}
	// swap avatars
	old, _ := os.ReadDir(dataPath("avatars"))
	for _, e := range old {
		_ = os.Remove(dataPath("avatars", e.Name()))
	}
	newAv, _ := os.ReadDir(filepath.Join(stage, "avatars"))
	for _, e := range newAv {
		_ = os.Rename(filepath.Join(stage, "avatars", e.Name()), dataPath("avatars", e.Name()))
	}
	moveStagedFiles(stage)
	cleanupOrphanFiles()
	invalidateSettings()
	if fromV2 {
		_, _ = db.Exec(`UPDATE users SET avatar_version=0`) // v2 archives carry no pictures
		audit("admin.restore_v2", "admin", "", "", "imported a v2.x archive")
	}
	return map[string]int{"users": countQ(`SELECT COUNT(*) FROM users`), "rooms": countQ(`SELECT COUNT(*) FROM rooms`)}, nil
}

func commonColumns(t *sql.Tx, table string) (string, error) {
	get := func(schema string) (map[string]bool, []string, error) {
		rows, err := t.Query(`SELECT name FROM `+schema+`.pragma_table_info(?)`, table)
		if err != nil {
			return nil, nil, err
		}
		defer rows.Close()
		m := map[string]bool{}
		var order []string
		for rows.Next() {
			var n string
			if rows.Scan(&n) == nil {
				m[n] = true
				order = append(order, n)
			}
		}
		return m, order, nil
	}
	bk, _, err := get("bk")
	if err != nil {
		return "", err
	}
	_, mainOrder, err := get("main")
	if err != nil {
		return "", err
	}
	var cols []string
	for _, c := range mainOrder {
		if bk[c] {
			cols = append(cols, `"`+c+`"`)
		}
	}
	return strings.Join(cols, ","), nil
}
