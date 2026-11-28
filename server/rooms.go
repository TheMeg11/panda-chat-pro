package main

import (
	"database/sql"
	"net/http"
	"regexp"
	"sort"
	"strings"
)

type Room struct {
	ID              string
	OwnerID         string
	Type            string
	Name            string
	Description     string
	InviteToken     string
	PasswordHash    sql.NullString
	PasswordVersion int
	IsLocked        bool
	IsDisabled      bool
	StateVersion    int
	E2EEEnabled     bool
	DefaultTTL      sql.NullInt64
	CreatedAt       int64
	UpdatedAt       int64
	LastActivityAt  int64
}

const roomCols = `r.id, r.owner_id, r.type, r.name, r.description, r.invite_token, r.password_hash, r.password_version,
	r.is_locked, r.is_disabled, r.state_version, r.e2ee_enabled, r.default_ttl, r.created_at, r.updated_at, r.last_activity_at`

func scanRoom(sc interface{ Scan(...any) error }, extra ...any) (*Room, error) {
	x := &Room{}
	d := []any{&x.ID, &x.OwnerID, &x.Type, &x.Name, &x.Description, &x.InviteToken, &x.PasswordHash, &x.PasswordVersion,
		&x.IsLocked, &x.IsDisabled, &x.StateVersion, &x.E2EEEnabled, &x.DefaultTTL, &x.CreatedAt, &x.UpdatedAt, &x.LastActivityAt}
	if err := sc.Scan(append(d, extra...)...); err != nil {
		return nil, err
	}
	return x, nil
}

type Member struct {
	ID              string
	RoomID          string
	DeviceHash      string
	UserID          sql.NullString
	Nickname        sql.NullString
	Role            string
	Status          string
	PasswordVersion int
	LastReadAt      sql.NullInt64
	CreatedAt       int64
	LastSeenAt      int64
}

const memberCols = `m.id, m.room_id, m.device_hash, m.user_id, m.nickname, m.role, m.status, m.password_version, m.last_read_at, m.created_at, m.last_seen_at`

func scanMember(sc interface{ Scan(...any) error }) (*Member, error) {
	m := &Member{}
	if err := sc.Scan(&m.ID, &m.RoomID, &m.DeviceHash, &m.UserID, &m.Nickname, &m.Role, &m.Status, &m.PasswordVersion, &m.LastReadAt, &m.CreatedAt, &m.LastSeenAt); err != nil {
		return nil, err
	}
	return m, nil
}

var inviteRe = regexp.MustCompile(`^[A-Za-z0-9_-]{30,96}$`)

func newInviteToken() string { return randomToken(32) }

func cleanText(v string, max int) string {
	return trunc(strings.Join(strings.Fields(v), " "), max)
}

func getRoomByToken(token string) *Room {
	if !inviteRe.MatchString(token) {
		return nil
	}
	x, err := scanRoom(db.QueryRow(`SELECT `+roomCols+` FROM rooms r WHERE r.invite_token=? AND r.type<>'dm'`, token))
	if err != nil {
		return nil
	}
	return x
}

func getRoomByID(id string) *Room {
	if !isUUID(id) {
		return nil
	}
	x, err := scanRoom(db.QueryRow(`SELECT `+roomCols+` FROM rooms r WHERE r.id=?`, id))
	if err != nil {
		return nil
	}
	return x
}

func getOwnedRoom(userID, roomID string) *Room {
	x := getRoomByID(roomID)
	if x == nil || x.OwnerID != userID {
		return nil
	}
	return x
}

func dmDeviceHash(userID string) string { return "owner:" + userID }

func getMember(q string, args ...any) *Member {
	m, err := scanMember(db.QueryRow(`SELECT `+memberCols+` FROM room_members m WHERE `+q+` LIMIT 1`, args...))
	if err != nil {
		return nil
	}
	return m
}

type GuestAccess struct {
	State  string // password | banned | join | chat
	Member *Member
}

func resolveGuestAccess(room *Room, deviceHash string) GuestAccess {
	var member *Member
	if deviceHash != "" {
		member = getMember(`m.room_id=? AND m.device_hash=?`, room.ID, deviceHash)
	}
	if member != nil && member.Status == "banned" {
		return GuestAccess{State: "banned"}
	}
	if room.PasswordHash.Valid && (member == nil || member.PasswordVersion != room.PasswordVersion) {
		return GuestAccess{State: "password"}
	}
	if member == nil || !member.Nickname.Valid || member.Nickname.String == "" {
		return GuestAccess{State: "join", Member: member}
	}
	return GuestAccess{State: "chat", Member: member}
}

func getOwnerMember(room *Room, u *User) *Member {
	hash := dmDeviceHash(u.ID)
	nick := trunc(u.DisplayName, 32)
	if m := getMember(`m.room_id=? AND m.device_hash=?`, room.ID, hash); m != nil {
		if m.Nickname.String != nick {
			_, _ = db.Exec(`UPDATE room_members SET nickname=? WHERE id=?`, nick, m.ID)
			m.Nickname = sql.NullString{String: nick, Valid: true}
		}
		return m
	}
	now := nowMs()
	_, _ = db.Exec(`INSERT INTO room_members(id, room_id, device_hash, user_id, nickname, role, password_version, created_at, last_seen_at)
		VALUES(?,?,?,?,?,'owner',?,?,?) ON CONFLICT(room_id, device_hash) DO UPDATE SET nickname=excluded.nickname`,
		newUUID(), room.ID, hash, u.ID, nick, room.PasswordVersion, now, now)
	return getMember(`m.room_id=? AND m.device_hash=?`, room.ID, hash)
}

func addSystemMessage(roomID, code, name string) {
	if name == "" {
		name = "system"
	}
	_, _ = db.Exec(`INSERT INTO messages(room_id, author_name, author_role, source, body, created_at) VALUES(?,?,'system','system',?,?)`,
		roomID, trunc(name, 64), code, nowMs())
	hub.roomChanged(roomID)
}

func bumpState(roomID string) {
	_, _ = db.Exec(`UPDATE rooms SET state_version=state_version+1, updated_at=? WHERE id=?`, nowMs(), roomID)
}

func rotateInvite(roomID string) string {
	t := newInviteToken()
	_, _ = db.Exec(`UPDATE rooms SET invite_token=?, updated_at=? WHERE id=?`, t, nowMs(), roomID)
	return t
}

func setRoomPassword(roomID, password string) {
	var hash any
	if password != "" {
		hash = hashPassword(password)
	}
	_, _ = db.Exec(`UPDATE rooms SET password_hash=?, password_version=password_version+1, state_version=state_version+1, updated_at=? WHERE id=?`,
		hash, nowMs(), roomID)
	hub.roomChanged(roomID)
}

func setRoomLocked(roomID string, locked bool) {
	_, _ = db.Exec(`UPDATE rooms SET is_locked=?, updated_at=? WHERE id=?`, boolInt(locked), nowMs(), roomID)
	if locked {
		addSystemMessage(roomID, "locked", "")
	} else {
		addSystemMessage(roomID, "unlocked", "")
	}
}

func clearRoom(roomID string) {
	deleteRoomFiles(roomID)
	_, _ = db.Exec(`DELETE FROM messages WHERE room_id=?`, roomID)
	bumpState(roomID)
	addSystemMessage(roomID, "cleared", "")
}

func setMemberStatus(roomID, memberID, status string) *Member {
	if !isUUID(memberID) {
		return nil
	}
	res, _ := db.Exec(`UPDATE room_members SET status=? WHERE id=? AND room_id=? AND role='guest'`, status, memberID, roomID)
	if n, _ := res.RowsAffected(); n == 0 {
		return nil
	}
	m := getMember(`m.id=?`, memberID)
	if m != nil && status == "banned" && m.Nickname.Valid {
		addSystemMessage(roomID, "removed", m.Nickname.String)
		hub.kickMember(roomID, memberID)
	}
	return m
}

type RoomCounter struct{ Members, Messages int }

func roomCounters(ids []string) map[string]*RoomCounter {
	out := map[string]*RoomCounter{}
	if len(ids) == 0 {
		return out
	}
	ph, args := inList(ids)
	for _, id := range ids {
		out[id] = &RoomCounter{}
	}
	rows, err := db.Query(`SELECT room_id, COUNT(*) FROM room_members WHERE room_id IN (`+ph+`) AND role='guest' AND status='active' AND nickname IS NOT NULL GROUP BY room_id`, args...)
	if err == nil {
		for rows.Next() {
			var id string
			var n int
			if rows.Scan(&id, &n) == nil && out[id] != nil {
				out[id].Members = n
			}
		}
		rows.Close()
	}
	rows, err = db.Query(`SELECT room_id, COUNT(*) FROM messages WHERE room_id IN (`+ph+`) AND deleted_at IS NULL AND author_role<>'system' GROUP BY room_id`, args...)
	if err == nil {
		for rows.Next() {
			var id string
			var n int
			if rows.Scan(&id, &n) == nil && out[id] != nil {
				out[id].Messages = n
			}
		}
		rows.Close()
	}
	return out
}

func inList(ids []string) (string, []any) {
	ph := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	args := make([]any, len(ids))
	for i, v := range ids {
		args[i] = v
	}
	return ph, args
}

const DMLimit = 100

// getAccessibleRoom: the owner, a DM participant, or an active joined member
// (by account link or by this browser's device cookie).
func getAccessibleRoom(userID, roomID, deviceHash string) *Room {
	x := getRoomByID(roomID)
	if x == nil {
		return nil
	}
	if x.OwnerID == userID {
		return x
	}
	if x.Type == "dm" {
		if getMember(`m.room_id=? AND m.device_hash=? AND m.role='owner'`, x.ID, dmDeviceHash(userID)) != nil {
			return x
		}
		return nil
	}
	q := `m.room_id=? AND m.status='active' AND m.nickname IS NOT NULL AND (m.user_id=?`
	args := []any{x.ID, userID}
	if deviceHash != "" {
		q += ` OR m.device_hash=?`
		args = append(args, deviceHash)
	}
	q += `) ORDER BY m.last_seen_at DESC`
	if getMember(q, args...) != nil {
		return x
	}
	return nil
}

func getEffectiveMember(room *Room, u *User, deviceHash string) *Member {
	if own := getMember(`m.room_id=? AND m.device_hash=?`, room.ID, dmDeviceHash(u.ID)); own != nil {
		nick := trunc(u.DisplayName, 32)
		if own.Nickname.String != nick {
			_, _ = db.Exec(`UPDATE room_members SET nickname=? WHERE id=?`, nick, own.ID)
			own.Nickname = sql.NullString{String: nick, Valid: true}
		}
		return own
	}
	q := `m.room_id=? AND m.status='active' AND m.nickname IS NOT NULL AND (m.user_id=?`
	args := []any{room.ID, u.ID}
	if deviceHash != "" {
		q += ` OR m.device_hash=?`
		args = append(args, deviceHash)
	}
	q += `) ORDER BY m.last_seen_at DESC`
	if j := getMember(q, args...); j != nil {
		return j
	}
	return getOwnerMember(room, u)
}

// findOrCreateDm is race-safe through the UNIQUE dm_key column (sorted user pair).
func findOrCreateDm(a, b *User) (*Room, error) {
	pair := []string{a.ID, b.ID}
	sort.Strings(pair)
	key := pair[0] + ":" + pair[1]
	if x, err := scanRoom(db.QueryRow(`SELECT `+roomCols+` FROM rooms r WHERE r.dm_key=?`, key)); err == nil {
		return x, nil
	}
	id := newUUID()
	now := nowMs()
	err := tx(func(t *sql.Tx) error {
		res, err := t.Exec(`INSERT INTO rooms(id, owner_id, type, name, description, invite_token, dm_key, created_at, updated_at, last_activity_at)
			VALUES(?,?,'dm',?,'',?,?,?,?,?) ON CONFLICT(dm_key) DO NOTHING`, id, a.ID, trunc(b.DisplayName, 80), newInviteToken(), key, now, now, now)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return nil // raced: the other request created it
		}
		for _, u := range []*User{a, b} {
			if _, err := t.Exec(`INSERT INTO room_members(id, room_id, device_hash, user_id, nickname, role, created_at, last_seen_at)
				VALUES(?,?,?,?,?,'owner',?,?) ON CONFLICT DO NOTHING`, newUUID(), id, dmDeviceHash(u.ID), u.ID, trunc(u.DisplayName, 32), now, now); err != nil {
				return err
			}
		}
		_, err = t.Exec(`INSERT INTO messages(room_id, author_name, author_role, source, body, created_at) VALUES(?,'system','system','system','dmCreated',?)`, id, now)
		return err
	})
	if err != nil {
		return nil, err
	}
	return scanRoom(db.QueryRow(`SELECT `+roomCols+` FROM rooms r WHERE r.dm_key=?`, key))
}

type LastMessage struct {
	Author   string  `json:"author"`
	Body     string  `json:"body"`
	FileName *string `json:"fileName"`
}

type DashboardChat struct {
	ID             string       `json:"id"`
	Type           string       `json:"type"`
	Name           string       `json:"name"`
	Username       *string      `json:"username"`
	PeerID         *string      `json:"peerId"`
	AvatarVersion  int64        `json:"avatarVersion"`
	Description    string       `json:"description"`
	IsOwner        bool         `json:"isOwner"`
	HasPassword    bool         `json:"hasPassword"`
	IsLocked       bool         `json:"isLocked"`
	IsDisabled     bool         `json:"isDisabled"`
	MessagesCount  int          `json:"messagesCount"`
	HasUnread      bool         `json:"hasUnread"`
	UnreadCount    int          `json:"unreadCount"`
	LastMessage    *LastMessage `json:"lastMessage"`
	LastActivityAt string       `json:"lastActivityAt"`
	InviteURL      *string      `json:"inviteUrl"`
	E2EE           bool         `json:"e2ee"`
	PeerOnline     bool         `json:"peerOnline"`
	hidden         bool
}

// listDashboardChats returns every conversation visible to the user.
// onlyIDs (optional) narrows to specific rooms (vault list).
func listDashboardChats(r *http.Request, u *User, deviceHash string, includeHidden bool, onlyHidden bool) []DashboardChat {
	hash := dmDeviceHash(u.ID)
	q := `SELECT ` + roomCols + `, EXISTS(SELECT 1 FROM hidden_rooms h WHERE h.user_id=? AND h.room_id=r.id) FROM rooms r WHERE (
		r.owner_id=?
		OR (r.type='dm' AND EXISTS(SELECT 1 FROM room_members m WHERE m.room_id=r.id AND m.device_hash=? AND m.role='owner'))
		OR EXISTS(SELECT 1 FROM room_members m WHERE m.room_id=r.id AND m.status='active' AND m.nickname IS NOT NULL AND (m.user_id=?`
	args := []any{u.ID, u.ID, hash, u.ID}
	if deviceHash != "" {
		q += ` OR m.device_hash=?`
		args = append(args, deviceHash)
	}
	q += `)))`
	if onlyHidden {
		q += ` AND EXISTS(SELECT 1 FROM hidden_rooms h WHERE h.user_id=? AND h.room_id=r.id)`
		args = append(args, u.ID)
	} else if !includeHidden {
		q += ` AND NOT EXISTS(SELECT 1 FROM hidden_rooms h WHERE h.user_id=? AND h.room_id=r.id)`
		args = append(args, u.ID)
	}
	q += ` ORDER BY r.last_activity_at DESC LIMIT 400`
	rows, err := db.Query(q, args...)
	if err != nil {
		return []DashboardChat{}
	}
	var list []*Room
	hiddenMap := map[string]bool{}
	for rows.Next() {
		var hidden bool
		x, err := scanRoom(rows, &hidden)
		if err == nil {
			list = append(list, x)
			hiddenMap[x.ID] = hidden
		}
	}
	rows.Close()
	if len(list) == 0 {
		return []DashboardChat{}
	}
	ids := make([]string, len(list))
	var dmIDs, roomIDs []string
	for i, x := range list {
		ids[i] = x.ID
		if x.Type == "dm" {
			dmIDs = append(dmIDs, x.ID)
		} else {
			roomIDs = append(roomIDs, x.ID)
		}
	}
	type peer struct {
		id, username, display string
		avatar                int64
		lastSeen              int64
	}
	peers := map[string]peer{}
	if len(dmIDs) > 0 {
		ph, a := inList(dmIDs)
		a = append(a, u.ID)
		pr, err := db.Query(`SELECT m.room_id, u.id, u.username, u.display_name, u.avatar_version, m.last_seen_at FROM room_members m JOIN users u ON u.id=m.user_id
			WHERE m.room_id IN (`+ph+`) AND m.role='owner' AND m.user_id<>?`, a...)
		if err == nil {
			for pr.Next() {
				var rid string
				var p peer
				if pr.Scan(&rid, &p.id, &p.username, &p.display, &p.avatar, &p.lastSeen) == nil {
					peers[rid] = p
				}
			}
			pr.Close()
		}
	}
	ph, a := inList(ids)
	last := map[string]*LastMessage{}
	// Newest visible message per room: a backwards index walk that stops at
	// the first hit (the old GROUP BY/MAX scanned every message of every room).
	lr, err := db.Query(`SELECT m.room_id, m.author_name, m.body, m.file_name, m.gif_id, m.encrypted FROM messages m WHERE m.id IN (
		SELECT (SELECT x.id FROM messages x WHERE x.room_id=rr.id AND x.deleted_at IS NULL
		        AND NOT (x.author_role='system' AND x.body='dmCreated') ORDER BY x.id DESC LIMIT 1)
		FROM rooms rr WHERE rr.id IN (`+ph+`))`, a...)
	if err == nil {
		for lr.Next() {
			var rid, author, body string
			var fileName, gif sql.NullString
			var enc bool
			if lr.Scan(&rid, &author, &body, &fileName, &gif, &enc) != nil {
				continue
			}
			lm := previewFor(body, fileName, gif, enc)
			lm.Author = author
			last[rid] = lm
		}
		lr.Close()
	}
	unread := map[string]int{}
	ua := []any{nowMs(), hash, u.ID}
	// Unread counter: range scan over messages_room_created_idx, capped at
	// 100 (the UI shows "99+") so a huge backlog can't make it expensive.
	uq := `SELECT rm.room_id, (SELECT COUNT(*) FROM (SELECT 1 FROM messages m WHERE m.room_id=rm.room_id
			AND m.created_at > COALESCE(rm.last_read_at, rm.created_at) AND m.deleted_at IS NULL AND m.author_role<>'system'
			AND (m.member_id IS NULL OR m.member_id<>rm.id) AND (m.expires_at IS NULL OR m.expires_at>?) LIMIT 100))
		FROM room_members rm WHERE rm.status='active' AND (rm.device_hash=? OR rm.user_id=?`
	if deviceHash != "" {
		uq += ` OR rm.device_hash=?`
		ua = append(ua, deviceHash)
	}
	uq += `) AND rm.room_id IN (` + ph + `)`
	ua = append(ua, a...)
	ur, err := db.Query(uq, ua...)
	if err == nil {
		for ur.Next() {
			var rid string
			var n int
			if ur.Scan(&rid, &n) == nil {
				if n > unread[rid] {
					unread[rid] = n
				}
			}
		}
		ur.Close()
	}
	counters := roomCounters(roomIDs)
	base := baseURL(r)
	out := make([]DashboardChat, 0, len(list))
	for _, x := range list {
		c := DashboardChat{
			ID: x.ID, Type: "room", Name: x.Name, Description: x.Description,
			IsOwner: x.OwnerID == u.ID, HasPassword: x.PasswordHash.Valid, IsLocked: x.IsLocked, IsDisabled: x.IsDisabled,
			HasUnread: unread[x.ID] > 0, UnreadCount: unread[x.ID], LastMessage: last[x.ID], LastActivityAt: isoMs(x.LastActivityAt),
			E2EE: x.E2EEEnabled, hidden: hiddenMap[x.ID],
		}
		if x.Type == "dm" {
			c.Type = "dm"
			c.Description = ""
			if p, ok := peers[x.ID]; ok {
				c.Name = p.display
				un, pid := p.username, p.id
				c.Username, c.PeerID = &un, &pid
				c.AvatarVersion = p.avatar
				c.PeerOnline = hub.userOnline(p.id)
			}
		} else {
			if cc := counters[x.ID]; cc != nil {
				c.MessagesCount = cc.Messages
			}
			if x.OwnerID == u.ID {
				link := base + "/r/" + x.InviteToken
				c.InviteURL = &link
			}
		}
		out = append(out, c)
	}
	return out
}

func roomLimitFor(u *User) int {
	if u.MaxRooms.Valid {
		return int(u.MaxRooms.Int64)
	}
	return getSettings().DefaultMaxRooms
}

// roomAudience lists the user ids that can see a room (owner + account-linked members).
func roomAudience(roomID string) []string {
	rows, err := db.Query(`SELECT owner_id FROM rooms WHERE id=? UNION SELECT user_id FROM room_members WHERE room_id=? AND user_id IS NOT NULL AND status='active'`, roomID, roomID)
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
