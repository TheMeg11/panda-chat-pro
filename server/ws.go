package main

import (
	"encoding/json"
	"log"
	"net/http"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

/*
Realtime hub — "push the data when it's cheap, hint otherwise".

A new message is serialised ONCE and pushed to every subscriber together
with `prev` (the room's previous newest id) and the room state version, so
each client appends it locally without a round-trip; a client whose cursor
doesn't match `prev`/`sv` (missed hint, reconnect, deletion) falls back to
pulling the delta from the JSON API, which stays the single source of truth
for access control. Chat lists are patched the same way. Before v3.1 every
message made every member re-fetch both the room and the whole chat list.

Client -> server:  {"t":"sub","room":"<id>"} | {"t":"sub","token":"<invite>"} | {"t":"unsub"}
                   {"t":"typing","on":true}  | {"t":"read"} | {"t":"ping"}
Server -> client:  {"t":"msg","room":id[,"sv":n,"prev":id,"m":{…}]}
                   {"t":"typing","room":id,"member":mid,"name":n,"on":b}
                   {"t":"read","room":id,"member":mid,"at":iso}  {"t":"online","room":id,"n":k}
                   {"t":"presence","user":uid,"online":b}
                   {"t":"chats"[,"room":id,"m":{…}|"read":true]}  {"t":"kicked","room":id}  {"t":"pong"}
*/

type wsConn struct {
	ws       *websocket.Conn
	send     chan []byte
	userID   string
	device   string
	room     string
	memberID string
	name     string
	roomType string
	canRead  bool // account members mark messages read; invite-link guests don't
	typingAt time.Time
	closed   bool
}

type Hub struct {
	mu     sync.RWMutex
	users  map[string]map[*wsConn]bool
	rooms  map[string]map[*wsConn]bool
	typing map[string]map[string]time.Time // room -> member -> last typing
}

var hub = &Hub{
	users:  map[string]map[*wsConn]bool{},
	rooms:  map[string]map[*wsConn]bool{},
	typing: map[string]map[string]time.Time{},
}

var upgrader = websocket.Upgrader{
	ReadBufferSize:  1024,
	WriteBufferSize: 1024,
	CheckOrigin:     func(r *http.Request) bool { return sameOrigin(r) },
}

func (c *wsConn) push(b []byte) {
	if c.closed {
		return
	}
	select {
	case c.send <- b:
	default: // slow consumer: drop the hint, the client resyncs on its own
	}
}

func encode(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}

func (h *Hub) userOnline(userID string) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.users[userID]) > 0
}

func (h *Hub) roomOnlineCount(roomID string) int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	seen := map[string]bool{}
	for c := range h.rooms[roomID] {
		if c.memberID != "" {
			seen[c.memberID] = true
		}
	}
	return len(seen)
}

func (h *Hub) toRoom(roomID string, v any, except *wsConn) {
	b := encode(v)
	h.mu.RLock()
	defer h.mu.RUnlock()
	for c := range h.rooms[roomID] {
		if c != except {
			c.push(b)
		}
	}
}

func (h *Hub) toUsers(ids []string, v any) {
	b := encode(v)
	h.mu.RLock()
	defer h.mu.RUnlock()
	for _, id := range ids {
		for c := range h.users[id] {
			c.push(b)
		}
	}
}

func (h *Hub) toAll(v any) {
	b := encode(v)
	h.mu.RLock()
	defer h.mu.RUnlock()
	for _, set := range h.users {
		for c := range set {
			c.push(b)
		}
	}
	for _, set := range h.rooms {
		for c := range set {
			if c.userID == "" {
				c.push(b)
			}
		}
	}
}

// pushMessage delivers a freshly posted message to everyone in the room and
// a chat-list patch to every account that can see it. Encoded once.
func (h *Hub) pushMessage(roomID string, sv int, prev int64, m ChatMessage, authorUserID string, preview *LastMessage) {
	h.toRoom(roomID, map[string]any{"t": "msg", "room": roomID, "sv": sv, "prev": prev, "m": m}, nil)
	preview.Author = m.AuthorName
	patch := map[string]any{"t": "chats", "room": roomID, "m": map[string]any{
		"id": m.ID, "at": m.CreatedAt, "uid": authorUserID, "system": m.AuthorRole == "system", "last": preview,
	}}
	go func() {
		if aud := roomAudience(roomID); len(aud) > 0 {
			h.toUsers(aud, patch)
		}
	}()
}

// roomOnline: members active in the last 45 s (HTTP pollers) or connected now.
func roomOnline(roomID string) int {
	var n int
	_ = db.QueryRow(`SELECT COUNT(*) FROM room_members WHERE room_id=? AND status='active' AND nickname IS NOT NULL AND last_seen_at > ?`,
		roomID, nowMs()-45_000).Scan(&n)
	if live := hub.roomOnlineCount(roomID); live > n {
		n = live
	}
	return n
}

func (h *Hub) onlineChanged(roomID string, except *wsConn) {
	h.toRoom(roomID, map[string]any{"t": "online", "room": roomID, "n": roomOnline(roomID)}, except)
}

// roomChanged: new/deleted messages or room state changed.
func (h *Hub) roomChanged(roomID string) {
	h.toRoom(roomID, map[string]any{"t": "msg", "room": roomID}, nil)
	go func() {
		if aud := roomAudience(roomID); len(aud) > 0 {
			h.toUsers(aud, map[string]any{"t": "chats", "room": roomID})
		}
	}()
}

func (h *Hub) chatsChanged(userIDs ...string) {
	h.toUsers(userIDs, map[string]any{"t": "chats"})
}

func (h *Hub) roomRead(roomID, memberID string, at int64) {
	h.toRoom(roomID, map[string]any{"t": "read", "room": roomID, "member": memberID, "at": isoMs(at)}, nil)
}

func (h *Hub) stopTyping(roomID, memberID string) {
	h.mu.Lock()
	_, was := h.typing[roomID][memberID]
	delete(h.typing[roomID], memberID)
	h.mu.Unlock()
	if was {
		h.toRoom(roomID, map[string]any{"t": "typing", "room": roomID, "member": memberID, "on": false}, nil)
	}
}

func (h *Hub) kickMember(roomID, memberID string) {
	b := encode(map[string]any{"t": "kicked", "room": roomID})
	h.mu.RLock()
	defer h.mu.RUnlock()
	for c := range h.rooms[roomID] {
		if c.memberID == memberID {
			c.push(b)
		}
	}
}

func (h *Hub) register(c *wsConn) {
	if c.userID == "" {
		return
	}
	h.mu.Lock()
	set := h.users[c.userID]
	first := len(set) == 0
	if set == nil {
		set = map[*wsConn]bool{}
		h.users[c.userID] = set
	}
	set[c] = true
	h.mu.Unlock()
	if first {
		go h.announcePresence(c.userID, true)
	}
}

func (h *Hub) unregister(c *wsConn) {
	h.mu.Lock()
	c.closed = true
	last := false
	if c.userID != "" {
		delete(h.users[c.userID], c)
		if len(h.users[c.userID]) == 0 {
			delete(h.users, c.userID)
			last = true
		}
	}
	room, member := c.room, c.memberID
	if room != "" {
		delete(h.rooms[room], c)
		if len(h.rooms[room]) == 0 {
			delete(h.rooms, room)
		}
	}
	h.mu.Unlock()
	close(c.send)
	if room != "" && member != "" {
		h.stopTyping(room, member)
		h.onlineChanged(room, nil)
	}
	if last {
		uid := c.userID
		// grace period: a page reload should not flash "offline" to peers
		time.AfterFunc(4*time.Second, func() {
			if !h.userOnline(uid) {
				h.announcePresence(uid, false)
				_, _ = db.Exec(`UPDATE room_members SET last_seen_at=? WHERE user_id=?`, nowMs(), uid)
			}
		})
	}
}

// announcePresence tells every DM peer that this user went on/offline.
func (h *Hub) announcePresence(userID string, online bool) {
	rows, err := db.Query(`SELECT DISTINCT p.user_id FROM room_members me
		JOIN rooms r ON r.id=me.room_id AND r.type='dm'
		JOIN room_members p ON p.room_id=me.room_id AND p.user_id IS NOT NULL AND p.user_id<>me.user_id
		WHERE me.user_id=?`, userID)
	if err != nil {
		return
	}
	var peers []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			peers = append(peers, id)
		}
	}
	rows.Close()
	h.toUsers(peers, map[string]any{"t": "presence", "user": userID, "online": online})
}

func (h *Hub) subscribe(c *wsConn, si subInfo) {
	roomID := si.RoomID
	h.mu.Lock()
	old := c.room
	if old != "" {
		delete(h.rooms[old], c)
	}
	c.room, c.memberID, c.name, c.roomType, c.canRead = roomID, si.MemberID, si.Name, si.RoomType, si.CanRead
	if roomID != "" {
		set := h.rooms[roomID]
		if set == nil {
			set = map[*wsConn]bool{}
			h.rooms[roomID] = set
		}
		set[c] = true
	}
	h.mu.Unlock()
	if old != "" && old != roomID {
		h.onlineChanged(old, nil)
	}
	if roomID != "" {
		h.onlineChanged(roomID, nil)
	}
}

func (h *Hub) setTyping(c *wsConn, on bool) {
	if c.room == "" || c.memberID == "" {
		return
	}
	room, member := c.room, c.memberID
	if !on {
		h.stopTyping(room, member)
		return
	}
	h.mu.Lock()
	if h.typing[room] == nil {
		h.typing[room] = map[string]time.Time{}
	}
	h.typing[room][member] = time.Now()
	h.mu.Unlock()
	h.toRoom(room, map[string]any{"t": "typing", "room": room, "member": member, "name": c.name, "on": true}, c)
}

// expireTyping clears typing flags that were never turned off (tab closed etc).
func (h *Hub) expireTyping() {
	type pair struct{ room, member string }
	var stale []pair
	h.mu.Lock()
	for room, m := range h.typing {
		for member, at := range m {
			if time.Since(at) > 6*time.Second {
				stale = append(stale, pair{room, member})
			}
		}
	}
	h.mu.Unlock()
	for _, p := range stale {
		h.stopTyping(p.room, p.member)
	}
}

func (h *Hub) stats() (int, int) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	n := 0
	for _, s := range h.users {
		n += len(s)
	}
	return len(h.users), n
}

func handleWS(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	device := readDeviceHash(r)
	if u == nil && device == "" {
		http.Error(w, "unauthorized", 401)
		return
	}
	ws, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	c := &wsConn{ws: ws, send: make(chan []byte, 32), device: device}
	if u != nil {
		c.userID = u.ID
	}
	hub.register(c)

	go func() { // writer
		ping := time.NewTicker(25 * time.Second)
		defer func() {
			ping.Stop()
			ws.Close()
		}()
		for {
			select {
			case b, ok := <-c.send:
				_ = ws.SetWriteDeadline(time.Now().Add(10 * time.Second))
				if !ok {
					_ = ws.WriteMessage(websocket.CloseMessage, []byte{})
					return
				}
				if err := ws.WriteMessage(websocket.TextMessage, b); err != nil {
					return
				}
			case <-ping.C:
				_ = ws.SetWriteDeadline(time.Now().Add(10 * time.Second))
				if err := ws.WriteMessage(websocket.PingMessage, nil); err != nil {
					return
				}
			}
		}
	}()

	ws.SetReadLimit(4096)
	_ = ws.SetReadDeadline(time.Now().Add(70 * time.Second))
	ws.SetPongHandler(func(string) error { return ws.SetReadDeadline(time.Now().Add(70 * time.Second)) })
	defer hub.unregister(c)
	for {
		_, data, err := ws.ReadMessage()
		if err != nil {
			return
		}
		_ = ws.SetReadDeadline(time.Now().Add(70 * time.Second))
		var m struct {
			T     string `json:"t"`
			Room  string `json:"room"`
			Token string `json:"token"`
			On    bool   `json:"on"`
		}
		if json.Unmarshal(data, &m) != nil {
			continue
		}
		switch m.T {
		case "ping":
			c.push([]byte(`{"t":"pong"}`))
		case "unsub":
			hub.subscribe(c, subInfo{})
		case "read":
			// the client applied pushed messages while visible → mark read
			if c.room != "" && c.canRead && c.memberID != "" {
				if ok, _ := rateLimit("wsread:"+c.memberID, 30, 10*time.Second); ok {
					markRead(&Room{ID: c.room, Type: c.roomType}, Viewer{MemberID: c.memberID, UserID: c.userID})
				}
			}
		case "typing":
			if ok, _ := rateLimit("typing:"+c.memberID, 30, 10*time.Second); ok {
				hub.setTyping(c, m.On)
			}
		case "sub":
			si := authorizeSub(r, u, device, m.Room, m.Token)
			hub.subscribe(c, si)
			if si.RoomID != "" {
				c.push(encode(map[string]any{"t": "subbed", "room": si.RoomID, "member": si.MemberID}))
				touchMember(si.MemberID)
			}
		}
	}
}

type subInfo struct {
	RoomID, MemberID, Name, RoomType string
	CanRead                          bool
}

// authorizeSub resolves which room/member the socket may listen to, using the
// exact same rules as the HTTP chat endpoints.
func authorizeSub(r *http.Request, u *User, device, roomID, token string) subInfo {
	if token != "" {
		room := getRoomByToken(token)
		if room == nil || room.IsDisabled {
			return subInfo{}
		}
		acc := resolveGuestAccess(room, device)
		if acc.State != "chat" {
			return subInfo{}
		}
		return subInfo{RoomID: room.ID, MemberID: acc.Member.ID, Name: acc.Member.Nickname.String, RoomType: room.Type}
	}
	if u == nil || roomID == "" {
		return subInfo{}
	}
	room := getAccessibleRoom(u.ID, roomID, device)
	if room == nil || room.IsDisabled {
		return subInfo{}
	}
	m := getEffectiveMember(room, u, device)
	if m == nil {
		return subInfo{}
	}
	name := m.Nickname.String
	if name == "" {
		name = u.DisplayName
	}
	return subInfo{RoomID: room.ID, MemberID: m.ID, Name: name, RoomType: room.Type, CanRead: true}
}

var _ = log.Println
