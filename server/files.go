package main

import (
	"bytes"
	"io"
	"log"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

var inlineMimes = map[string]bool{
	"image/jpeg": true, "image/png": true, "image/webp": true, "image/gif": true, "image/avif": true,
	"video/mp4": true, "video/webm": true, "audio/mpeg": true, "audio/ogg": true, "audio/wav": true,
	"audio/mp4": true, "audio/webm": true,
}

func sniffMime(buf []byte) string {
	if len(buf) < 12 {
		if len(buf) > 0 && mostlyText(buf) {
			return "application/octet-stream"
		}
		return ""
	}
	s := func(a, b int) string { return string(buf[a:b]) }
	switch {
	case buf[0] == 0xff && buf[1] == 0xd8 && buf[2] == 0xff:
		return "image/jpeg"
	case buf[0] == 0x89 && buf[1] == 0x50 && buf[2] == 0x4e && buf[3] == 0x47:
		return "image/png"
	case s(0, 3) == "GIF":
		return "image/gif"
	case s(0, 4) == "RIFF" && s(8, 12) == "WEBP":
		return "image/webp"
	case s(4, 8) == "ftyp":
		brand := s(8, 12)
		if strings.HasPrefix(brand, "avif") || strings.HasPrefix(brand, "avis") {
			return "image/avif"
		}
		// iPhone photos (HEIC/HEIF): browsers outside Safari can't render
		// them, so they travel as a download — never as a broken <video>.
		switch brand {
		case "heic", "heix", "hevc", "hevx", "heim", "heis", "mif1", "msf1":
			return "application/octet-stream"
		}
		if strings.HasPrefix(brand, "M4A") || strings.HasPrefix(brand, "M4B") {
			return "audio/mp4"
		}
		return "video/mp4"
	case buf[0] == 0x1a && buf[1] == 0x45 && buf[2] == 0xdf && buf[3] == 0xa3:
		return "video/webm"
	case s(0, 4) == "OggS":
		return "audio/ogg"
	case s(0, 4) == "RIFF" && s(8, 12) == "WAVE":
		return "audio/wav"
	case s(0, 3) == "ID3":
		return "audio/mpeg"
	case buf[0] == 0xff && buf[1]&0xe0 == 0xe0:
		return "audio/mpeg"
	case s(0, 4) == "%PDF":
		return "application/octet-stream"
	case buf[0] == 0x50 && buf[1] == 0x4b && (buf[2] == 0x03 || buf[2] == 0x05 || buf[2] == 0x07):
		return "application/octet-stream"
	case mostlyText(buf):
		return "application/octet-stream"
	}
	return ""
}

func mostlyText(buf []byte) bool {
	sample := buf
	if len(sample) > 4096 {
		sample = sample[:4096]
	}
	sus := 0
	for _, b := range sample {
		if b == 0 {
			return false
		}
		if b < 0x09 || (b > 0x0d && b < 0x20) {
			sus++
		}
	}
	return float64(sus)/float64(max(1, len(sample))) < 0.05
}

func sanitizeFileName(name string) string {
	name = strings.ReplaceAll(name, "\\", "/")
	if i := strings.LastIndex(name, "/"); i >= 0 {
		name = name[i+1:]
	}
	var b strings.Builder
	for _, r := range name {
		if r < 0x20 || r == 0x7f {
			continue
		}
		b.WriteRune(r)
	}
	out := strings.TrimLeft(b.String(), ". \t")
	out = strings.TrimSpace(trunc(out, 180))
	if out == "" {
		return "file"
	}
	return out
}

func asciiFallbackName(name string) string {
	var b strings.Builder
	for _, r := range name {
		if r < 0x20 || r > 0x7e || r == '"' || r == '\\' {
			b.WriteByte('_')
		} else {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return "file"
	}
	return b.String()
}

func filePath(id string) string { return dataPath("files", id) }

// storeFile streams the upload to disk (never fully into RAM), validates the
// magic bytes and records metadata in SQLite.
// voiceOnly (media policy "vip", non-VIP sender): only audio up to
// VOICE_MAX_MB is accepted — or, in an E2EE room, an encrypted blob the
// client declares as a voice note (the server cannot look inside it).
func storeFile(roomID, memberID string, f multipart.File, name, declared string, size int64, voiceOnly, encryptedVoice bool) (*ChatFile, string) {
	limit := cfg.FileMaxBytes
	if voiceOnly {
		limit = cfg.VoiceMaxBytes
	}
	if size <= 0 {
		return nil, "fileInvalid"
	}
	if size > limit {
		return nil, "fileTooBig"
	}
	head := make([]byte, 4096)
	n, _ := io.ReadFull(f, head)
	head = head[:n]
	if n == 0 {
		return nil, "fileInvalid"
	}
	// The MIME type comes from the magic bytes only; the client's claim is
	// used just to tell audio from video inside shared containers. Anything
	// unrecognised (archives, office files, E2EE ciphertext, …) is stored as
	// application/octet-stream and always served as a forced download with
	// nosniff — it can never render as HTML/SVG in the browser.
	magic := sniffMime(head)
	if magic == "" {
		magic = "application/octet-stream"
	}
	if strings.HasPrefix(declared, "audio/") {
		switch magic {
		case "video/webm":
			magic = "audio/webm" // Chrome/Firefox voice notes
		case "video/mp4":
			magic = "audio/mp4" // Safari voice notes (MP4/AAC)
		}
	}
	mime := magic
	if !inlineMimes[mime] {
		mime = "application/octet-stream"
	}
	if voiceOnly && !strings.HasPrefix(mime, "audio/") && !(encryptedVoice && mime == "application/octet-stream") {
		return nil, "mediaVipOnly"
	}
	id := newUUID()
	tmp, err := os.CreateTemp(dataPath("tmp"), "up-*")
	if err != nil {
		return nil, "fileInvalid"
	}
	written, err := io.Copy(tmp, io.LimitReader(io.MultiReader(bytes.NewReader(head), f), limit+1))
	tmp.Close()
	if err != nil || written == 0 || written > limit {
		os.Remove(tmp.Name())
		if written > limit {
			return nil, "fileTooBig"
		}
		return nil, "fileInvalid"
	}
	if err := os.Rename(tmp.Name(), filePath(id)); err != nil {
		os.Remove(tmp.Name())
		return nil, "fileInvalid"
	}
	clean := sanitizeFileName(name)
	now := nowMs()
	var mid any
	if memberID != "" {
		mid = memberID
	}
	if _, err := db.Exec(`INSERT INTO files(id, room_id, member_id, name, mime, size, created_at, expires_at) VALUES(?,?,?,?,?,?,?,?)`,
		id, roomID, mid, clean, mime, written, now, now+int64(cfg.FileTTLHours)*3600_000); err != nil {
		os.Remove(filePath(id))
		return nil, "fileInvalid"
	}
	return &ChatFile{ID: id, Name: clean, Mime: mime, Size: written}, ""
}

func deleteFile(id string) {
	_ = os.Remove(filePath(id))
	_, _ = db.Exec(`DELETE FROM files WHERE id=?`, id)
}

// deleteRoomFiles removes stored blobs for a room (rows cascade with the room).
func deleteRoomFiles(roomID string) {
	rows, err := db.Query(`SELECT id FROM files WHERE room_id=?`, roomID)
	if err != nil {
		return
	}
	var ids []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	for _, id := range ids {
		_ = os.Remove(filePath(id))
	}
	_, _ = db.Exec(`DELETE FROM files WHERE room_id=?`, roomID)
}

func handleFileGet(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !isUUID(id) {
		http.Error(w, "Not found", 404)
		return
	}
	var roomID, name, mime string
	var size, exp int64
	if err := db.QueryRow(`SELECT room_id, name, mime, size, expires_at FROM files WHERE id=?`, id).Scan(&roomID, &name, &mime, &size, &exp); err != nil {
		http.Error(w, "Not found", 404)
		return
	}
	if exp <= nowMs() {
		deleteFile(id)
		http.Error(w, "Expired", 410)
		return
	}
	room := getRoomByID(roomID)
	if room == nil {
		http.Error(w, "Not found", 404)
		return
	}
	u := currentUser(r)
	allowed := u != nil && (u.ID == room.OwnerID || getAccessibleRoom(u.ID, room.ID, readDeviceHash(r)) != nil)
	if !allowed && room.Type != "dm" {
		allowed = resolveGuestAccess(room, readDeviceHash(r)).State == "chat"
	}
	if !allowed {
		http.Error(w, "Forbidden", 403)
		return
	}
	f, err := os.Open(filePath(id))
	if err != nil {
		http.Error(w, "Not found", 404)
		return
	}
	defer f.Close()
	disp := "attachment"
	if inlineMimes[mime] {
		disp = "inline"
	}
	h := w.Header()
	h.Set("Content-Type", mime)
	h.Set("Content-Disposition", disp+`; filename="`+asciiFallbackName(name)+`"; filename*=UTF-8''`+url.PathEscape(name))
	h.Set("Cache-Control", "private, max-age=600")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; media-src 'self'; img-src 'self'; style-src 'unsafe-inline'; sandbox")
	// ServeContent gives Range support — needed for seeking voice notes / video on iOS.
	http.ServeContent(w, r, "", time.UnixMilli(exp-int64(cfg.FileTTLHours)*3600_000), f)
}

/* ---------------- avatars ---------------- */

func avatarPath(userID string) string { return dataPath("avatars", userID) }

func handleAvatarGet(w http.ResponseWriter, r *http.Request) {
	if currentUser(r) == nil {
		http.Error(w, "Unauthorized", 401)
		return
	}
	id := r.PathValue("id")
	if !isUUID(id) {
		http.Error(w, "Bad request", 400)
		return
	}
	data, err := os.ReadFile(avatarPath(id))
	if err != nil {
		w.Header().Set("Cache-Control", "private, max-age=600")
		http.Error(w, "Not found", 404)
		return
	}
	mime := sniffMime(data)
	if mime != "image/png" && mime != "image/jpeg" && mime != "image/webp" {
		http.Error(w, "Not found", 404)
		return
	}
	h := w.Header()
	h.Set("Content-Type", mime)
	h.Set("Content-Length", strconv.Itoa(len(data)))
	// URLs are versioned (?v=), so the bytes behind one URL never change.
	if r.URL.Query().Get("v") != "" {
		h.Set("Cache-Control", "private, max-age=2592000, immutable")
	} else {
		h.Set("Cache-Control", "private, max-age=300")
	}
	h.Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(data)
}

func saveAvatar(userID string, data []byte) error {
	tmp := avatarPath(userID) + ".tmp"
	if err := os.WriteFile(tmp, data, 0o640); err != nil {
		return err
	}
	return os.Rename(tmp, avatarPath(userID))
}

func removeAvatar(userID string) { _ = os.Remove(avatarPath(userID)) }

// storageBytes reports bytes used by uploaded files (quota enforcement).
func storageBytes() int64 {
	var n int64
	_ = db.QueryRow(`SELECT COALESCE(SUM(size),0) FROM files`).Scan(&n)
	return n
}

func cleanupOrphanFiles() {
	entries, err := os.ReadDir(dataPath("files"))
	if err != nil {
		return
	}
	for _, e := range entries {
		if !isUUID(e.Name()) {
			continue
		}
		if countQ(`SELECT COUNT(*) FROM files WHERE id=?`, e.Name()) == 0 {
			info, err := e.Info()
			if err == nil && time.Since(info.ModTime()) > time.Hour {
				_ = os.Remove(filepath.Join(dataPath("files"), e.Name()))
			}
		}
	}
	tmps, _ := os.ReadDir(dataPath("tmp"))
	for _, e := range tmps {
		info, err := e.Info()
		if err == nil && time.Since(info.ModTime()) > time.Hour {
			_ = os.Remove(filepath.Join(dataPath("tmp"), e.Name()))
		}
	}
}

var _ = log.Println
