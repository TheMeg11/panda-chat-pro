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
	_ = db.QueryRow(`SELECT COUNT(*) FROM room_members WHERE room_id=? AND status='active' AND nickname IS NOT NULL`, room.ID).Scan(&info.MemberCount)
	info.OnlineCount = roomOnline(room.ID)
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
	var replyRef *ReplyRef
	if replyTo > 0 {
		var id int64
		var an, rb string
		var fn sql.NullString
		var del sql.NullInt64
		// System notices (join/leave, "chat created", …) are not replyable;
		// an invalid target is dropped exactly like an unknown id.
		if db.QueryRow(`SELECT id, author_name, body, file_name, deleted_at FROM messages WHERE id=? AND room_id=? AND author_role<>'system'`, replyTo, room.ID).Scan(&id, &an, &rb, &fn, &del) == nil {
			reply = id
			replyRef = &ReplyRef{ID: id, AuthorName: an, Deleted: del.Valid}
			if !del.Valid {
				replyRef.Body = rb
				if rb == "" && fn.Valid {
					replyRef.Body = "📎 " + fn.String
				}
			}
		}
	}
	m := msgRow{MemberID: sql.NullString{String: v.MemberID, Valid: true}, AuthorName: trunc(v.AuthorName, 64), AuthorRole: v.Role, Source: "web",
		Body: body, Encrypted: o.Encrypted}
	var fid, fname, fmime, fsize any
	if fileID != "" {
		var n, mm string
		var sz, exp int64
		if db.QueryRow(`SELECT name, mime, size, expires_at FROM files WHERE id=? AND room_id=?`, fileID, room.ID).Scan(&n, &mm, &sz, &exp) == nil && exp > nowMs() {
			fid, fname, fmime, fsize = fileID, n, mm, sz
			m.FileID, m.FileName = sql.NullString{String: fileID, Valid: true}, sql.NullString{String: n, Valid: true}
			m.FileMime, m.FileSize = sql.NullString{String: mm, Valid: true}, sql.NullInt64{Int64: sz, Valid: true}
		}
	}
	now := nowMs()
	m.CreatedAt = now
	var expires, gif, cid any
	if o.TTL > 0 {
		expires = now + o.TTL*1000
		m.ExpiresAt = sql.NullInt64{Int64: now + o.TTL*1000, Valid: true}
	}
	if o.GifID != "" {
		gif = trunc(o.GifID, 64)
		m.GifID = sql.NullString{String: trunc(o.GifID, 64), Valid: true}
	}
	if o.ClientID != "" {
		cid = o.ClientID
		m.ClientID = sql.NullString{String: o.ClientID, Valid: true}
	}
	if reply != nil {
		m.ReplyToID = sql.NullInt64{Int64: replyTo, Valid: true}
	}
	// One write transaction (one WAL commit instead of three). `prev` — the
	// newest message id before this one — lets every client verify it has
	// no gap and apply the pushed message without re-fetching anything.
	var prev int64
	var sv int
	dup := false
	err := txAfter(func(t *sql.Tx) error {
		// Idempotency (QA report F4): a retried send carries the same
		// clientId — hand back the stored message instead of a second copy.
		// Checked inside the write lock, so concurrent retries can't race.
		if o.ClientID != "" {
			var existing int64
			if t.QueryRow(`SELECT id FROM messages WHERE room_id=? AND member_id=? AND client_id=? AND created_at>? ORDER BY id DESC LIMIT 1`,
				room.ID, v.MemberID, o.ClientID, now-clientIDWindow.Milliseconds()).Scan(&existing) == nil {
				m.ID, dup = existing, true
				return errDuplicate
			}
		}
		_ = t.QueryRow(`SELECT COALESCE(MAX(id),0) FROM messages WHERE room_id=?`, room.ID).Scan(&prev)
		res, err := t.Exec(`INSERT INTO messages(room_id, member_id, author_name, author_role, source, body, gif_id, file_id, file_name, file_mime, file_size, reply_to_id, client_id, expires_at, encrypted, created_at)
			VALUES(?,?,?,?,'web',?,?,?,?,?,?,?,?,?,?,?)`,
			room.ID, v.MemberID, trunc(v.AuthorName, 64), v.Role, body, gif, fid, fname, fmime, fsize, reply, cid, expires, boolInt(o.Encrypted), now)
		if err != nil {
			return err
		}
		m.ID, _ = res.LastInsertId()
		if _, err := t.Exec(`UPDATE rooms SET last_activity_at=? WHERE id=?`, now, room.ID); err != nil {
			return err
		}
		// The author has obviously read everything up to their own message.
		if _, err := t.Exec(`UPDATE room_members SET last_read_at=? WHERE id=?`, now, v.MemberID); err != nil {
			return err
		}
		return t.QueryRow(`SELECT state_version FROM rooms WHERE id=?`, room.ID).Scan(&sv)
	}, func() {
		// Still inside the write lock: pushes leave in commit order.
		replies := map[int64]*ReplyRef{}
		if replyRef != nil {
			replies[replyRef.ID] = replyRef
		}
		out := serializeMsg(m, Viewer{}, replies)
		if m.ClientID.Valid {
			c := m.ClientID.String
			out.ClientID = &c // lets the author's tab reconcile its echo in place
		}
		hub.pushMessage(room.ID, sv, prev, out, v.UserID, previewFor(m.Body, m.FileName, m.GifID, m.Encrypted))
	})
	if dup && errors.Is(err, errDuplicate) {
		return m.ID, nil
	}
	if err != nil {
		return 0, err
	}
	return m.ID, nil
}

// errDuplicate aborts the insert transaction of an already-stored clientId.
var errDuplicate = errors.New("duplicate clientId")

// clientIDWindow bounds the idempotency lookup (client ids are random, so
// this only limits the index range scanned).
const clientIDWindow = 24 * time.Hour

// previewFor is the one-line chat-list preview of a message.
func previewFor(body string, fileName, gif sql.NullString, encrypted bool) *LastMessage {
	lm := &LastMessage{Body: body}
	if gif.Valid && body == "" {
		lm.Body = "GIF"
	}
	if encrypted || strings.HasPrefix(body, "e2ee.v1.") {
		lm.Body = "🔒 E2EE"
	} else if fileName.Valid {
		fn := fileName.String
		lm.FileName = &fn
	}
	return lm
}

func softDeleteMessage(roomID string, id int64, onlyMember string) bool {
	// System notices are never deletable one by one (the UI already shows
	// canDelete=false for them — QA report F5); "clear history" still wipes them.
	q := `UPDATE messages SET deleted_at=?, body='' WHERE id=? AND room_id=? AND deleted_at IS NULL AND author_role<>'system'`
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

// markRead advances the member's read marker — but only when there is
// something new to read. Broadcasting unconditionally used to make two open
// tabs ping-pong "read" hints (and full re-fetches) forever.
func markRead(room *Room, v Viewer) {
	now := nowMs()
	res, err := db.Exec(`UPDATE room_members SET last_read_at=? WHERE id=? AND COALESCE(last_read_at,0) < (SELECT last_activity_at FROM rooms WHERE id=?)`,
		now, v.MemberID, room.ID)
	if err != nil {
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return
	}
	if room.Type == "dm" { // read receipts are shown in DMs only
		hub.roomRead(room.ID, v.MemberID, now)
	}
	if v.UserID != "" {
		hub.toUsers([]string{v.UserID}, map[string]any{"t": "chats", "room": room.ID, "read": true})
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
		if !mediaAllowed(r) {
			jsonErr(w, 403, "mediaVipOnly")
			return
		}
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
	voiceOnly := !mediaAllowed(r)
	limit := cfg.FileMaxBytes
	if voiceOnly {
		limit = cfg.VoiceMaxBytes
	}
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
	encryptedVoice := room.E2EEEnabled && r.FormValue("kind") == "voice"
	stored, code := storeFile(room.ID, v.MemberID, f, hdr.Filename, hdr.Header.Get("Content-Type"), hdr.Size, voiceOnly, encryptedVoice)
	if code != "" {
		st := 400
		if code == "fileTooBig" {
			st = 413
		} else if code == "mediaVipOnly" {
			st = 403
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

// mediaAllowed: may this request send photos, videos, files and GIFs?
// Under the "vip" policy only VIP accounts may; everyone can always send
// text and voice notes.
func mediaAllowed(r *http.Request) bool {
	if getSettings().MediaPolicy != "vip" {
		return true
	}
	u := currentUser(r)
	return u != nil && u.IsVIP
}
