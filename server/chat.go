package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type ChatFile struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Mime string `json:"mime"`
	Size int64  `json:"size"`
}

type ReplyRef struct {
	ID         int64  `json:"id"`
	AuthorName string `json:"authorName"`
	Body       string `json:"body"`
	Deleted    bool   `json:"deleted"`
}

type ChatMessage struct {
	ID         int64     `json:"id"`
	Body       string    `json:"body"`
	AuthorName string    `json:"authorName"`
	AuthorRole string    `json:"authorRole"`
	Source     string    `json:"source"`
	MemberID   *string   `json:"memberId"`
	CreatedAt  string    `json:"createdAt"`
	Mine       bool      `json:"mine"`
	CanDelete  bool      `json:"canDelete"`
	File       *ChatFile `json:"file"`
	GifID      *string   `json:"gifId"`
	ReplyTo    *ReplyRef `json:"replyTo"`
	Encrypted  bool      `json:"encrypted"`
	ExpiresAt  *string   `json:"expiresAt"`
	ClientID   *string   `json:"clientId,omitempty"`
}

type ChatRoomInfo struct {
	ID             string  `json:"id"`
	Name           string  `json:"name"`
	Description    string  `json:"description"`
	IsLocked       bool    `json:"isLocked"`
	HasPassword    bool    `json:"hasPassword"`
	MemberCount    int     `json:"memberCount"`
	OnlineCount    int     `json:"onlineCount"`
	E2EEEnabled    bool    `json:"e2eeEnabled"`
	DefaultTTL     *int64  `json:"defaultTtl"`
	Subtitle       *string `json:"subtitle,omitempty"`
	Direct         bool    `json:"direct,omitempty"`
	PeerID         *string `json:"peerId,omitempty"`
	PeerAvatar     int64   `json:"peerAvatarVersion,omitempty"`
	PeerLastSeenAt *string `json:"peerLastSeenAt,omitempty"`
	PeerOnline     bool    `json:"peerOnline,omitempty"`
	PeerLastReadAt *string `json:"peerLastReadAt,omitempty"`
}

type Viewer struct {
	MemberID   string `json:"memberId"`
	Nickname   string `json:"nickname"`
	Role       string `json:"role"`
	MarkRead   bool   `json:"markRead,omitempty"`
	AuthorName string `json:"-"`
	UserID     string `json:"-"`
}

type ChatSnapshot struct {
	Messages     []ChatMessage `json:"messages"`
	StateVersion int           `json:"stateVersion"`
	Reset        bool          `json:"reset"`
	Room         ChatRoomInfo  `json:"room"`
	Me           Viewer        `json:"me"`
}

type RoomOverride struct {
	Name        string
	Subtitle    string
	Description string
	Direct      bool
	PeerID      string
	PeerAvatar  int64
}

const snapshotWindow = 150

const msgCols = `id, member_id, author_name, author_role, source, body, gif_id, file_id, file_name, file_mime, file_size, reply_to_id, client_id, expires_at, encrypted, created_at`

type msgRow struct {
	ID         int64
	MemberID   sql.NullString
	AuthorName string
	AuthorRole string
	Source     string
	Body       string
	GifID      sql.NullString
	FileID     sql.NullString
	FileName   sql.NullString
	FileMime   sql.NullString
	FileSize   sql.NullInt64
	ReplyToID  sql.NullInt64
	ClientID   sql.NullString
	ExpiresAt  sql.NullInt64
	Encrypted  bool
	CreatedAt  int64
}

func scanMsgs(rows *sql.Rows) []msgRow {
	defer rows.Close()
	var out []msgRow
	for rows.Next() {
		var m msgRow
		if rows.Scan(&m.ID, &m.MemberID, &m.AuthorName, &m.AuthorRole, &m.Source, &m.Body, &m.GifID, &m.FileID, &m.FileName,
			&m.FileMime, &m.FileSize, &m.ReplyToID, &m.ClientID, &m.ExpiresAt, &m.Encrypted, &m.CreatedAt) == nil {
			out = append(out, m)
		}
	}
	return out
}

func buildSnapshot(room *Room, v Viewer, afterID int64, clientVersion *int, ov *RoomOverride) ChatSnapshot {
	reset := afterID <= 0 || clientVersion == nil || *clientVersion != room.StateVersion
	now := nowMs()
	var rows []msgRow
	if reset {
		r, err := db.Query(`SELECT `+msgCols+` FROM messages WHERE room_id=? AND deleted_at IS NULL AND (expires_at IS NULL OR expires_at>?) ORDER BY id DESC LIMIT ?`, room.ID, now, snapshotWindow)
		if err == nil {
			rows = scanMsgs(r)
		}
		for i, j := 0, len(rows)-1; i < j; i, j = i+1, j-1 {
			rows[i], rows[j] = rows[j], rows[i]
		}
	} else {
		r, err := db.Query(`SELECT `+msgCols+` FROM messages WHERE room_id=? AND deleted_at IS NULL AND (expires_at IS NULL OR expires_at>?) AND id>? ORDER BY id ASC LIMIT 200`, room.ID, now, afterID)
		if err == nil {
			rows = scanMsgs(r)
		}
	}
	replies := map[int64]*ReplyRef{}
	var replyIDs []string
	seen := map[int64]bool{}
	for _, m := range rows {
		if m.ReplyToID.Valid && !seen[m.ReplyToID.Int64] {
			seen[m.ReplyToID.Int64] = true
			replyIDs = append(replyIDs, strconv.FormatInt(m.ReplyToID.Int64, 10))
		}
	}
	if len(replyIDs) > 0 {
		ph, a := inList(replyIDs)
		r, err := db.Query(`SELECT id, author_name, body, file_name, deleted_at FROM messages WHERE room_id=? AND id IN (`+ph+`)`, append([]any{room.ID}, a...)...)
		if err == nil {
			for r.Next() {
				var id int64
				var an, body string
				var fn sql.NullString
				var del sql.NullInt64
				if r.Scan(&id, &an, &body, &fn, &del) != nil {
					continue
				}
				ref := &ReplyRef{ID: id, AuthorName: an, Deleted: del.Valid}
				if !del.Valid {
					ref.Body = body
					if body == "" && fn.Valid {
						ref.Body = "📎 " + fn.String
					}
				}
				replies[id] = ref
			}
			r.Close()
		}
	}
	info := ChatRoomInfo{
		ID: room.ID, Name: room.Name, Description: room.Description, IsLocked: room.IsLocked, HasPassword: room.PasswordHash.Valid,
		E2EEEnabled: room.E2EEEnabled,
	}
	if room.DefaultTTL.Valid {
		t := room.DefaultTTL.Int64
		info.DefaultTTL = &t
	}
	_ = db.QueryRow(`SELECT COUNT(*), COALESCE(SUM(CASE WHEN last_seen_at > ? THEN 1 ELSE 0 END),0) FROM room_members WHERE room_id=? AND status='active' AND nickname IS NOT NULL`,
		now-45_000, room.ID).Scan(&info.MemberCount, &info.OnlineCount)
	if live := hub.roomOnlineCount(room.ID); live > info.OnlineCount {
		info.OnlineCount = live
	}
	if room.Type == "dm" {
		var lastSeen int64
		var lastRead sql.NullInt64
		var peerUser sql.NullString
		err := db.QueryRow(`SELECT last_seen_at, last_read_at, user_id FROM room_members WHERE room_id=? AND user_id IS NOT NULL AND id<>? ORDER BY last_seen_at DESC LIMIT 1`,
			room.ID, v.MemberID).Scan(&lastSeen, &lastRead, &peerUser)
		if err == nil {
			s := isoMs(lastSeen)
			info.PeerLastSeenAt = &s
			if lastRead.Valid {
				lr := isoMs(lastRead.Int64)
				info.PeerLastReadAt = &lr
			}
			if peerUser.Valid && hub.userOnline(peerUser.String) {
				info.PeerOnline = true
				ns := isoMs(nowMs())
				info.PeerLastSeenAt = &ns
			}
		}
	}
	if ov != nil {
		info.Name = ov.Name
		info.Description = ov.Description
		info.Direct = ov.Direct
		if ov.Subtitle != "" {
			s := ov.Subtitle
			info.Subtitle = &s
		}
		if ov.PeerID != "" {
			p := ov.PeerID
			info.PeerID = &p
			info.PeerAvatar = ov.PeerAvatar
		}
	}
	msgs := make([]ChatMessage, 0, len(rows))
	for _, m := range rows {
		msgs = append(msgs, serializeMsg(m, v, replies))
	}
	return ChatSnapshot{Messages: msgs, StateVersion: room.StateVersion, Reset: reset, Room: info, Me: v}
}

func serializeMsg(m msgRow, v Viewer, replies map[int64]*ReplyRef) ChatMessage {
	system := m.AuthorRole == "system"
	mine := !system && m.MemberID.Valid && m.MemberID.String == v.MemberID
	role := m.AuthorRole
	if role != "owner" && role != "guest" && role != "system" {
		role = "guest"
	}
	src := "web"
	if m.Source == "system" {
		src = "system"
	}
	out := ChatMessage{
		ID: m.ID, Body: m.Body, AuthorName: m.AuthorName, AuthorRole: role, Source: src,
		CreatedAt: isoMs(m.CreatedAt), Mine: mine, CanDelete: !system && (v.Role == "owner" || mine), Encrypted: m.Encrypted,
	}
	if m.MemberID.Valid {
		s := m.MemberID.String
		out.MemberID = &s
	}
	if m.FileID.Valid && m.FileName.Valid && m.FileMime.Valid && m.FileSize.Valid {
		out.File = &ChatFile{ID: m.FileID.String, Name: m.FileName.String, Mime: m.FileMime.String, Size: m.FileSize.Int64}
	}
	if m.GifID.Valid {
		g := m.GifID.String
		out.GifID = &g
	}
	if m.ReplyToID.Valid {
		if ref, ok := replies[m.ReplyToID.Int64]; ok {
			out.ReplyTo = ref
		} else {
			out.ReplyTo = &ReplyRef{ID: m.ReplyToID.Int64, Deleted: true}
		}
	}
	if m.ExpiresAt.Valid {
		s := isoMs(m.ExpiresAt.Int64)
		out.ExpiresAt = &s
	}
	if mine && m.ClientID.Valid {
		c := m.ClientID.String
		out.ClientID = &c
	}
	return out
}

/* ---------------- presence ---------------- */

var touchMu = make(chan struct{}, 1)
var touched = map[string]int64{}

func touchMember(memberID string) {
	touchMu <- struct{}{}
	now := nowMs()
	last := touched[memberID]
	skip := now-last < 20_000
	if !skip {
		touched[memberID] = now
		if len(touched) > 10000 {
			touched = map[string]int64{}
		}
	}
	<-touchMu
	if !skip {
		_, _ = db.Exec(`UPDATE room_members SET last_seen_at=? WHERE id=?`, now, memberID)
	}
}

var multiNL = regexp.MustCompile(`\n{4,}`)

func normalizeBody(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	s = multiNL.ReplaceAllString(s, "\n\n\n")
	return strings.TrimSpace(s)
}

var errBlocked = errors.New("dmBlocked")

// dmBlocked: a block row between the two DM participants (either direction) freezes the chat.
func dmBlocked(room *Room, memberID string) bool {
	if room.Type != "dm" {
		return false
	}
	self := getMember(`m.id=?`, memberID)
	if self == nil || !strings.HasPrefix(self.DeviceHash, "owner:") {
		return false
	}
	peer := getMember(`m.room_id=? AND m.id<>? AND m.role='owner'`, room.ID, memberID)
	if peer == nil || !strings.HasPrefix(peer.DeviceHash, "owner:") {
		return false
	}
	a := strings.TrimPrefix(self.DeviceHash, "owner:")
	b := strings.TrimPrefix(peer.DeviceHash, "owner:")
	return countQ(`SELECT COUNT(*) FROM user_blocks WHERE (blocker_id=? AND blocked_id=?) OR (blocker_id=? AND blocked_id=?)`, a, b, b, a) > 0
}

type postOpts struct {
	TTL       int64
	Encrypted bool
	GifID     string
	ClientID  string
}

func postMessage(room *Room, v Viewer, body string, replyTo int64, fileID string, o postOpts) (int64, error) {
	if dmBlocked(room, v.MemberID) {
		return 0, errBlocked
	}
	var reply any
	if replyTo > 0 {
		var id int64
		if db.QueryRow(`SELECT id FROM messages WHERE id=? AND room_id=?`, replyTo, room.ID).Scan(&id) == nil {
			reply = id
		}
	}
	var fid, fname, fmime, fsize any
	if fileID != "" {
		var n, m string
		var s, exp int64
		if db.QueryRow(`SELECT name, mime, size, expires_at FROM files WHERE id=? AND room_id=?`, fileID, room.ID).Scan(&n, &m, &s, &exp) == nil && exp > nowMs() {
			fid, fname, fmime, fsize = fileID, n, m, s
		}
	}
	now := nowMs()
	var expires, gif, cid any
	if o.TTL > 0 {
		expires = now + o.TTL*1000
	}
	if o.GifID != "" {
		gif = trunc(o.GifID, 64)
	}
	if o.ClientID != "" {
		cid = o.ClientID
	}
	res, err := db.Exec(`INSERT INTO messages(room_id, member_id, author_name, author_role, source, body, gif_id, file_id, file_name, file_mime, file_size, reply_to_id, client_id, expires_at, encrypted, created_at)
		VALUES(?,?,?,?,'web',?,?,?,?,?,?,?,?,?,?,?)`,
		room.ID, v.MemberID, trunc(v.AuthorName, 64), v.Role, body, gif, fid, fname, fmime, fsize, reply, cid, expires, boolInt(o.Encrypted), now)
	if err != nil {
		return 0, err
	}
	id, _ := res.LastInsertId()
	_, _ = db.Exec(`UPDATE rooms SET last_activity_at=? WHERE id=?`, now, room.ID)
	// The author has obviously read everything up to their own message.
	_, _ = db.Exec(`UPDATE room_members SET last_read_at=? WHERE id=?`, now, v.MemberID)
	return id, nil
}

func softDeleteMessage(roomID string, id int64, onlyMember string) bool {
	q := `UPDATE messages SET deleted_at=?, body='' WHERE id=? AND room_id=? AND deleted_at IS NULL`
	args := []any{nowMs(), id, roomID}
	if onlyMember != "" {
		q += ` AND member_id=?`
		args = append(args, onlyMember)
	}
	res, err := db.Exec(q, args...)
	if err != nil {
		return false
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return false
	}
	bumpState(roomID)
	return true
}

/* ---------------- HTTP handlers shared by the dashboard and guest routes ---------------- */

func parseVersion(s string) *int {
	if s == "" {
		return nil
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 0 {
		return nil
	}
	return &n
}

func markRead(room *Room, v Viewer) {
	_, _ = db.Exec(`UPDATE room_members SET last_read_at=? WHERE id=?`, nowMs(), v.MemberID)
	hub.roomRead(room.ID, v.MemberID)
	if v.UserID != "" {
		hub.toUsers([]string{v.UserID}, map[string]any{"t": "chats"})
	}
}

func chatGet(w http.ResponseWriter, r *http.Request, room *Room, v Viewer, ov *RoomOverride) {
	q := r.URL.Query()
	after, _ := strconv.ParseInt(q.Get("after"), 10, 64)
	if after < 0 {
		after = 0
	}
	if q.Get("read") == "1" && (v.Role == "owner" || v.MarkRead) {
		markRead(room, v)
	}
	touchMember(v.MemberID)
	writeJSON(w, 200, buildSnapshot(room, v, after, parseVersion(q.Get("v")), ov))
}

var gifIDRe = regexp.MustCompile(`^[A-Za-z0-9_-]{3,64}$`)
var envelopeRe = regexp.MustCompile(`^e2ee\.v1\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+$`)
var clientIDRe = regexp.MustCompile(`^[A-Za-z0-9_-]{6,40}$`)

const maxJSONBytes = 256 * 1024
const maxEnvelopeBytes = 96 * 1024

func chatPost(w http.ResponseWriter, r *http.Request, room *Room, v Viewer, ov *RoomOverride) {
	if !sameOrigin(r) {
		jsonErr(w, 403, "unauthorized")
		return
	}
	if r.ContentLength > maxJSONBytes {
		jsonErr(w, 413, "messageTooLong")
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxJSONBytes+1))
	if err != nil || len(raw) > maxJSONBytes {
		jsonErr(w, 413, "messageTooLong")
		return
	}
	var p struct {
		Body      any    `json:"body"`
		FileID    any    `json:"fileId"`
		GifID     any    `json:"gifId"`
		ReplyToID any    `json:"replyToId"`
		TTL       any    `json:"ttl"`
		After     any    `json:"after"`
		V         any    `json:"v"`
		ClientID  string `json:"clientId"`
	}
	_ = json.Unmarshal(raw, &p)
	settings := getSettings()
	body := normalizeBody(asString(p.Body))
	fileID := asString(p.FileID)
	rawGif := strings.TrimSpace(asString(p.GifID))
	gifID := ""
	if gifIDRe.MatchString(rawGif) {
		gifID = rawGif
	}
	if rawGif != "" && gifID == "" {
		jsonErr(w, 400, "badRequest")
		return
	}
	if gifID != "" {
		if v.Role == "guest" && !v.MarkRead || room.E2EEEnabled {
			jsonErr(w, 403, "gifUnsupported")
			return
		}
		if body != "" || fileID != "" {
			jsonErr(w, 400, "badRequest")
			return
		}
	}
	if body == "" && fileID == "" && gifID == "" {
		jsonErr(w, 400, "messageEmpty")
		return
	}
	if room.IsLocked && v.Role != "owner" {
		jsonErr(w, 403, "roomLocked")
		return
	}
	if ok, _ := rateLimit("msg:"+v.MemberID, 12, 10*time.Second); !ok {
		jsonErr(w, 429, "rateLimited")
		return
	}
	encrypted := room.E2EEEnabled
	if encrypted {
		if !envelopeRe.MatchString(body) {
			jsonErr(w, 400, "e2eeRequired")
			return
		}
		if len(body) > maxEnvelopeBytes {
			jsonErr(w, 413, "messageTooLong")
			return
		}
	} else {
		if envelopeRe.MatchString(body) {
			jsonErr(w, 400, "badRequest")
			return
		}
		if runeLen(body) > settings.MaxMessageLength {
			jsonErr(w, 400, "messageTooLong")
			return
		}
	}
	ttl := int64(asNumber(p.TTL))
	if ttl > 0 {
		if ttl > 7*86400 {
			ttl = 7 * 86400
		}
	} else if room.DefaultTTL.Valid {
		ttl = room.DefaultTTL.Int64
	} else {
		ttl = 0
	}
	if dmBlocked(room, v.MemberID) {
		jsonErr(w, 403, "dmBlocked")
		return
	}
	cid := ""
	if clientIDRe.MatchString(p.ClientID) {
		cid = p.ClientID
	}
	if _, err := postMessage(room, v, body, int64(asNumber(p.ReplyToID)), fileID, postOpts{TTL: ttl, Encrypted: encrypted, GifID: gifID, ClientID: cid}); err != nil {
		if errors.Is(err, errBlocked) {
			jsonErr(w, 403, "dmBlocked")
			return
		}
		jsonErr(w, 500, "unknown")
		return
	}
	touchMember(v.MemberID)
	hub.roomChanged(room.ID)
	hub.stopTyping(room.ID, v.MemberID)
	fresh := getRoomByID(room.ID)
	if fresh == nil {
		fresh = room
	}
	after := int64(asNumber(p.After))
	var ver *int
	if f := asNumber(p.V); p.V != nil && f >= 0 {
		n := int(f)
		ver = &n
	}
	writeJSON(w, 200, buildSnapshot(fresh, v, after, ver, ov))
}

func chatDelete(w http.ResponseWriter, r *http.Request, room *Room, v Viewer) {
	if !sameOrigin(r) {
		jsonErr(w, 403, "unauthorized")
		return
	}
	id, err := strconv.ParseInt(r.URL.Query().Get("id"), 10, 64)
	if err != nil || id <= 0 {
		jsonErr(w, 400, "notFound")
		return
	}
	only := v.MemberID
	if v.Role == "owner" {
		only = ""
	}
	if !softDeleteMessage(room.ID, id, only) {
		jsonErr(w, 404, "notFound")
		return
	}
	hub.roomChanged(room.ID)
	sv := room.StateVersion
	if f := getRoomByID(room.ID); f != nil {
		sv = f.StateVersion
	}
	writeJSON(w, 200, map[string]any{"ok": true, "stateVersion": sv})
}

func filePost(w http.ResponseWriter, r *http.Request, room *Room, v Viewer) {
	if !sameOrigin(r) {
		jsonErr(w, 403, "unauthorized")
		return
	}
	if room.IsLocked && v.Role != "owner" {
		jsonErr(w, 403, "roomLocked")
		return
	}
	if ok, _ := rateLimit("file:"+v.MemberID, 8, time.Minute); !ok {
		jsonErr(w, 429, "rateLimited")
		return
	}
	limit := cfg.FileMaxBytes
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
		jsonErr(w, 400, "fileInvalid")
		return
	}
	if r.ContentLength > limit+128*1024 {
		jsonErr(w, 413, "fileTooBig")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, limit+128*1024)
	if err := r.ParseMultipartForm(1 << 20); err != nil {
		jsonErr(w, 400, "fileInvalid")
		return
	}
	defer r.MultipartForm.RemoveAll()
	f, hdr, err := r.FormFile("file")
	if err != nil {
		jsonErr(w, 400, "fileInvalid")
		return
	}
	defer f.Close()
	stored, code := storeFile(room.ID, v.MemberID, f, hdr.Filename, hdr.Header.Get("Content-Type"), hdr.Size)
	if code != "" {
		st := 400
		if code == "fileTooBig" {
			st = 413
		}
		jsonErr(w, st, code)
		return
	}
	writeJSON(w, 201, stored)
}

func asString(v any) string {
	s, _ := v.(string)
	return s
}

func asNumber(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case string:
		f, err := strconv.ParseFloat(x, 64)
		if err == nil {
			return f
		}
	}
	return 0
}
