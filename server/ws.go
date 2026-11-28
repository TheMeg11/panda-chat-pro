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
Realtime hub. The protocol is deliberately "push a hint, pull the data":
the server tells clients WHAT changed (room X has new messages, chat list
changed, someone is typing) and clients fetch the delta over the normal JSON
API with their `after`/`v` cursor. That keeps all access control in one place
(the HTTP handlers), makes reconnects trivially correct and costs almost no
CPU when nobody is chatting — no polling loops at all.

Client -> server:  {"t":"sub","room":"<id>"} | {"t":"sub","token":"<invite>"} | {"t":"unsub"}
                   {"t":"typing","on":true}  | {"t":"ping"}
Server -> client:  {"t":"msg","room":id}  {"t":"typing","room":id,"member":mid,"name":n,"on":b}
                   {"t":"read","room":id,"member":mid}  {"t":"presence","user":uid,"online":b}
                   {"t":"chats"}  {"t":"kicked","room":id}  {"t":"pong"}
*/

type wsConn struct {
	ws       *websocket.Conn
	send     chan []byte
	userID   string
	device   string
	room     string
	memberID string
	name     string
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

func (h *Hub) roomRead(roomID, memberID string) {
	h.toRoom(roomID, map[string]any{"t": "read", "room": roomID, "member": memberID}, nil)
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
		h.toRoom(room, map[string]any{"t": "online", "room": room}, nil)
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

func (h *Hub) subscribe(c *wsConn, roomID, memberID, name string) {
	h.mu.Lock()
	if c.room != "" {
		delete(h.rooms[c.room], c)
	}
	c.room, c.memberID, c.name = roomID, memberID, name
	if roomID != "" {
		set := h.rooms[roomID]
		if set == nil {
			set = map[*wsConn]bool{}
			h.rooms[roomID] = set
		}
		set[c] = true
	}
	h.mu.Unlock()
	if roomID != "" {
		h.toRoom(roomID, map[string]any{"t": "online", "room": roomID}, c)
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
			hub.subscribe(c, "", "", "")
		case "typing":
			if ok, _ := rateLimit("typing:"+c.memberID, 30, 10*time.Second); ok {
				hub.setTyping(c, m.On)
			}
		case "sub":
			roomID, memberID, name := authorizeSub(r, u, device, m.Room, m.Token)
			hub.subscribe(c, roomID, memberID, name)
			if roomID != "" {
				c.push(encode(map[string]any{"t": "subbed", "room": roomID, "member": memberID}))
				touchMember(memberID)
			}
		}
	}
}

// authorizeSub resolves which room/member the socket may listen to, using the
// exact same rules as the HTTP chat endpoints.
func authorizeSub(r *http.Request, u *User, device, roomID, token string) (string, string, string) {
	if token != "" {
		room := getRoomByToken(token)
		if room == nil || room.IsDisabled {
			return "", "", ""
		}
		acc := resolveGuestAccess(room, device)
		if acc.State != "chat" {
			return "", "", ""
		}
		return room.ID, acc.Member.ID, acc.Member.Nickname.String
	}
	if u == nil || roomID == "" {
		return "", "", ""
	}
	room := getAccessibleRoom(u.ID, roomID, device)
	if room == nil || room.IsDisabled {
		return "", "", ""
	}
	m := getEffectiveMember(room, u, device)
	if m == nil {
		return "", "", ""
	}
	name := m.Nickname.String
	if name == "" {
		name = u.DisplayName
	}
	return room.ID, m.ID, name
}

var _ = log.Println
