package main

/*
 * v2 → v3 migration.
 *
 * Panda Chat v2.x (Next.js + Postgres) downloaded backups as a PCENC1
 * envelope around a gzipped JSON document:
 *
 *   {"app":"panda-chat-backup","version":4,"createdAt":"…","counts":{…},
 *    "tables":{"users":[…],"rooms":[…],"roomMembers":[…],"files":[…],
 *              "messages":[…],"platformSettings":[…],"auditLogs":[…],
 *              "deletedAccounts":[…]}}
 *
 * Rows are drizzle objects (camelCase keys, ISO-8601 timestamps, file bytes
 * base64 with "__b64":true). The envelope key derivation is identical in v3,
 * so the same APP_SECRET / BACKUP_ENCRYPTION_KEY opens it.
 *
 * importV2JSON writes those rows into a fresh SQLite file that carries the v3
 * schema (plus file bytes into stageDir/files); restoreBackup then copies it in
 * exactly like a native v3 archive. Not part of v2 archives (by design there):
 * sessions, 2FA, avatars — users simply sign in again and re-upload a picture.
 */

import (
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

type v2Payload struct {
	App       string                      `json:"app"`
	Version   int                         `json:"version"`
	CreatedAt string                      `json:"createdAt"`
	Tables    map[string][]map[string]any `json:"tables"`
}

// v2 row helpers -------------------------------------------------------------

func v2ms(v any) any {
	switch x := v.(type) {
	case nil:
		return nil
	case float64:
		return int64(x)
	case string:
		if x == "" {
			return nil
		}
		for _, layout := range []string{time.RFC3339Nano, "2006-01-02 15:04:05.999999-07", "2006-01-02 15:04:05.999999-07:00", "2006-01-02T15:04:05.999999"} {
			if t, err := time.Parse(layout, x); err == nil {
				return t.UnixMilli()
			}
		}
	}
	return nil
}

// v2msOr returns the timestamp or a fallback (for NOT NULL columns).
func v2msOr(v any, fallback int64) int64 {
	if t, ok := v2ms(v).(int64); ok {
		return t
	}
	return fallback
}

func v2bool(v any) int {
	if b, ok := v.(bool); ok && b {
		return 1
	}
	return 0
}

func v2int(v any) any {
	if f, ok := v.(float64); ok {
		return int64(f)
	}
	return nil
}

func v2intOr(v any, fallback int64) int64 {
	if f, ok := v.(float64); ok {
		return int64(f)
	}
	return fallback
}

func v2str(v any) any {
	if s, ok := v.(string); ok {
		return s
	}
	return nil
}

func v2strOr(v any, fallback string) string {
	if s, ok := v.(string); ok {
		return s
	}
	return fallback
}

// looksLikeJSON reports whether a decompressed archive is a v2 JSON document
// (v3 archives are tar streams, which start with a file name).
func looksLikeJSON(head []byte) bool {
	for _, c := range head {
		switch c {
		case ' ', '\n', '\r', '\t':
			continue
		case '{':
			return true
		default:
			return false
		}
	}
	return false
}

// importV2JSON builds stageDir/panda.db (+ stageDir/files/<id>) from a v2 archive.
func importV2JSON(r io.Reader, stageDir string) (map[string]int, error) {
	var p v2Payload
	dec := json.NewDecoder(r)
	if err := dec.Decode(&p); err != nil {
		return nil, errors.New("corrupted v2 archive")
	}
	if p.App != "" && p.App != "panda-chat-backup" {
		return nil, errors.New("not a Panda Chat backup")
	}
	if p.Tables == nil {
		return nil, errors.New("v2 archive has no table data")
	}
	if len(p.Tables["users"]) == 0 {
		return nil, errors.New("v2 archive has no users")
	}

	dbPath := filepath.Join(stageDir, "panda.db")
	sdb, err := sql.Open("sqlite3", "file:"+dbPath+"?_foreign_keys=on&_journal_mode=OFF&_synchronous=OFF")
	if err != nil {
		return nil, err
	}
	defer sdb.Close()
	sdb.SetMaxOpenConns(1)
	if _, err := sdb.Exec(schemaSQL); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Join(stageDir, "files"), 0o700); err != nil {
		return nil, err
	}
	t, err := sdb.Begin()
	if err != nil {
		return nil, err
	}
	fail := func(table string, err error) (map[string]int, error) {
		t.Rollback()
		return nil, fmt.Errorf("v2 %s: %v", table, err)
	}
	now := nowMs()
	counts := map[string]int{}

	for _, u := range p.Tables["users"] {
		_, err := t.Exec(`INSERT INTO users(id, username, display_name, password_hash, bio, status, max_rooms,
			hidden_pin_hash, decoy_pin_hash, panic_mode, created_at, last_login_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`,
			v2str(u["id"]), v2str(u["username"]), v2strOr(u["displayName"], v2strOr(u["username"], "user")),
			v2str(u["passwordHash"]), v2str(u["bio"]), v2strOr(u["status"], "active"), v2int(u["maxRooms"]),
			v2str(u["hiddenPinHash"]), v2str(u["decoyPinHash"]), v2bool(u["panicMode"]),
			v2msOr(u["createdAt"], now), v2ms(u["lastLoginAt"]))
		if err != nil {
			return fail("users", err)
		}
		counts["users"]++
	}

	// v3 makes DMs race-safe with a UNIQUE dm_key (sorted user pair); derive it
	// from each DM's two account members.
	dmUsers := map[string][]string{}
	for _, m := range p.Tables["roomMembers"] {
		if uid, ok := m["userId"].(string); ok && uid != "" {
			rid := v2strOr(m["roomId"], "")
			dmUsers[rid] = append(dmUsers[rid], uid)
		}
	}
	seenKeys := map[string]bool{}
	for _, rm := range p.Tables["rooms"] {
		id := v2strOr(rm["id"], "")
		typ := v2strOr(rm["type"], "room")
		var dmKey any
		if typ == "dm" {
			set := map[string]bool{}
			for _, u := range dmUsers[id] {
				set[u] = true
			}
			if len(set) == 2 {
				pair := make([]string, 0, 2)
				for u := range set {
					pair = append(pair, u)
				}
				sort.Strings(pair)
				if k := pair[0] + ":" + pair[1]; !seenKeys[k] {
					seenKeys[k] = true
					dmKey = k
				}
			}
		}
		created := v2msOr(rm["createdAt"], now)
		_, err := t.Exec(`INSERT INTO rooms(id, owner_id, type, name, description, invite_token, password_hash,
			password_version, is_locked, is_disabled, state_version, e2ee_enabled, default_ttl, dm_key,
			created_at, updated_at, last_activity_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			id, v2str(rm["ownerId"]), typ, v2strOr(rm["name"], "Room"), v2strOr(rm["description"], ""),
			v2strOr(rm["inviteToken"], newInviteToken()), v2str(rm["passwordHash"]), v2intOr(rm["passwordVersion"], 0),
			v2bool(rm["isLocked"]), v2bool(rm["isDisabled"]), v2intOr(rm["stateVersion"], 0), v2bool(rm["e2eeEnabled"]),
			v2int(rm["defaultTtl"]), dmKey, created, v2msOr(rm["updatedAt"], created), v2msOr(rm["lastActivityAt"], created))
		if err != nil {
			return fail("rooms", err)
		}
		counts["rooms"]++
	}

	for _, m := range p.Tables["roomMembers"] {
		created := v2msOr(m["createdAt"], now)
		_, err := t.Exec(`INSERT INTO room_members(id, room_id, device_hash, user_id, nickname, role, status,
			password_version, last_read_at, created_at, last_seen_at) VALUES(?,?,?,?,?,?,?,?,?,?,?)`,
			v2str(m["id"]), v2str(m["roomId"]), v2str(m["deviceHash"]), v2str(m["userId"]), v2str(m["nickname"]),
			v2strOr(m["role"], "guest"), v2strOr(m["status"], "active"), v2intOr(m["passwordVersion"], 0),
			v2ms(m["lastReadAt"]), created, v2msOr(m["lastSeenAt"], created))
		if err != nil {
			return fail("room_members", err)
		}
		counts["members"]++
	}

	for _, f := range p.Tables["files"] {
		id := v2strOr(f["id"], "")
		if !isUUID(id) {
			continue
		}
		var data []byte
		switch d := f["data"].(type) {
		case string: // "__b64": true
			data, err = base64.StdEncoding.DecodeString(d)
			if err != nil {
				continue
			}
		case map[string]any: // legacy Buffer JSON {"type":"Buffer","data":[…]}
			if arr, ok := d["data"].([]any); ok {
				data = make([]byte, len(arr))
				for i, b := range arr {
					if n, ok := b.(float64); ok {
						data[i] = byte(n)
					}
				}
			}
		}
		if data == nil {
			continue
		}
		if err := os.WriteFile(filepath.Join(stageDir, "files", id), data, 0o600); err != nil {
			return fail("files", err)
		}
		created := v2msOr(f["createdAt"], now)
		_, err := t.Exec(`INSERT INTO files(id, room_id, member_id, name, mime, size, created_at, expires_at)
			VALUES(?,?,?,?,?,?,?,?)`, id, v2str(f["roomId"]), v2str(f["memberId"]), v2strOr(f["name"], "file"),
			v2strOr(f["mime"], "application/octet-stream"), int64(len(data)), created,
			v2msOr(f["expiresAt"], created+int64(cfg.FileTTLHours)*3600_000))
		if err != nil {
			return fail("files", err)
		}
		counts["files"]++
	}

	for _, m := range p.Tables["messages"] {
		_, err := t.Exec(`INSERT INTO messages(id, room_id, member_id, author_name, author_role, source, body, gif_id,
			file_id, file_name, file_mime, file_size, reply_to_id, deleted_at, expires_at, encrypted, created_at)
			VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			v2int(m["id"]), v2str(m["roomId"]), v2str(m["memberId"]), v2strOr(m["authorName"], "?"),
			v2strOr(m["authorRole"], "guest"), v2strOr(m["source"], "web"), v2strOr(m["body"], ""), v2str(m["gifId"]),
			nil, v2str(m["fileName"]), v2str(m["fileMime"]), v2int(m["fileSize"]), v2int(m["replyToId"]),
			v2ms(m["deletedAt"]), v2ms(m["expiresAt"]), v2bool(m["encrypted"]), v2msOr(m["createdAt"], now))
		if err != nil {
			return fail("messages", err)
		}
		// file_id is linked separately: the file may have expired out of the archive
		if fid, ok := m["fileId"].(string); ok && fid != "" {
			_, _ = t.Exec(`UPDATE messages SET file_id=? WHERE id=? AND EXISTS(SELECT 1 FROM files WHERE id=?)`, fid, v2int(m["id"]), fid)
		}
		counts["messages"]++
	}

	for _, s := range p.Tables["platformSettings"] {
		key := v2strOr(s["key"], "")
		if key == "" || key == "pc_backup_last" || key == lastBackupKey {
			continue
		}
		val, err := json.Marshal(s["value"])
		if err != nil {
			continue
		}
		if _, err := t.Exec(`INSERT OR REPLACE INTO platform_settings(key, value, updated_at) VALUES(?,?,?)`,
			key, string(val), v2msOr(s["updatedAt"], now)); err != nil {
			return fail("platform_settings", err)
		}
	}

	for _, a := range p.Tables["auditLogs"] {
		if _, err := t.Exec(`INSERT INTO audit_logs(id, actor, action, target_type, target_id, details, created_at)
			VALUES(?,?,?,?,?,?,?)`, v2int(a["id"]), v2strOr(a["actor"], "system"), v2strOr(a["action"], "unknown"),
			v2str(a["targetType"]), v2str(a["targetId"]), v2str(a["details"]), v2msOr(a["createdAt"], now)); err != nil {
			return fail("audit_logs", err)
		}
	}

	for _, d := range p.Tables["deletedAccounts"] {
		if _, err := t.Exec(`INSERT OR IGNORE INTO deleted_accounts(user_id, username, deleted_at) VALUES(?,?,?)`,
			v2str(d["userId"]), v2strOr(d["username"], ""), v2msOr(d["deletedAt"], now)); err != nil {
			return fail("deleted_accounts", err)
		}
	}
	// An account deleted on v2 must not come back from an older archive.
	if _, err := t.Exec(`DELETE FROM users WHERE id IN (SELECT user_id FROM deleted_accounts)`); err != nil {
		return fail("deleted_accounts", err)
	}
	// Every imported user starts the v3 tour as "done" — they already know the app.
	if _, err := t.Exec(`INSERT OR IGNORE INTO user_onboarding(user_id, tutorial_version, status, completed_at, updated_at)
		SELECT id, 1, 'completed', ?, ? FROM users`, now, now); err != nil {
		return fail("user_onboarding", err)
	}
	if err := t.Commit(); err != nil {
		return nil, err
	}
	if p.CreatedAt != "" {
		counts["v2CreatedAtMs"] = int(v2msOr(p.CreatedAt, 0) / 1000)
	}
	return counts, nil
}

// moveStagedFiles moves restored upload bytes into the live files directory.
func moveStagedFiles(stageDir string) {
	entries, _ := os.ReadDir(filepath.Join(stageDir, "files"))
	for _, e := range entries {
		if isUUID(e.Name()) && !strings.Contains(e.Name(), "/") {
			_ = os.Rename(filepath.Join(stageDir, "files", e.Name()), dataPath("files", e.Name()))
		}
	}
}
