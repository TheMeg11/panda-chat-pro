package main

import (
	"encoding/json"
	"log"
	"sync"
	"time"
)

type PlatformSettings struct {
	RegistrationOpen bool   `json:"registrationOpen"`
	MaintenanceMode  bool   `json:"maintenanceMode"`
	Announcement     string `json:"announcement"`
	DefaultMaxRooms  int    `json:"defaultMaxRooms"`
	MaxMessageLength int    `json:"maxMessageLength"`
	PublicURL        string `json:"publicUrl"`
	// MediaPolicy: "all" | "vip" (default from MEDIA_POLICY, switchable in the panel)
	MediaPolicy string `json:"mediaPolicy"`
}

var defaultSettings = PlatformSettings{
	RegistrationOpen: true,
	DefaultMaxRooms:  20,
	MaxMessageLength: 2000,
}

var (
	settingsMu    sync.Mutex
	settingsCache *PlatformSettings
	settingsAt    time.Time
)

func getSettings() PlatformSettings {
	settingsMu.Lock()
	defer settingsMu.Unlock()
	if settingsCache != nil && time.Since(settingsAt) < 30*time.Second {
		return *settingsCache
	}
	s := defaultSettings
	rows, err := db.Query(`SELECT key, value FROM platform_settings`)
	if err != nil {
		log.Println("[panda-chat] settings:", err)
	} else {
		defer rows.Close()
		for rows.Next() {
			var k, v string
			if rows.Scan(&k, &v) != nil {
				continue
			}
			switch k {
			case "registrationOpen":
				_ = json.Unmarshal([]byte(v), &s.RegistrationOpen)
			case "maintenanceMode":
				_ = json.Unmarshal([]byte(v), &s.MaintenanceMode)
			case "announcement":
				_ = json.Unmarshal([]byte(v), &s.Announcement)
			case "defaultMaxRooms":
				_ = json.Unmarshal([]byte(v), &s.DefaultMaxRooms)
			case "maxMessageLength":
				_ = json.Unmarshal([]byte(v), &s.MaxMessageLength)
			case "publicUrl":
				_ = json.Unmarshal([]byte(v), &s.PublicURL)
			case "mediaPolicy":
				_ = json.Unmarshal([]byte(v), &s.MediaPolicy)
			}
		}
	}
	if s.MediaPolicy != "all" && s.MediaPolicy != "vip" {
		s.MediaPolicy = cfg.MediaPolicy
	}
	settingsCache = &s
	settingsAt = time.Now()
	return s
}

func putSetting(key string, value any) {
	b, _ := json.Marshal(value)
	_, err := db.Exec(`INSERT INTO platform_settings(key, value, updated_at) VALUES(?,?,?)
		ON CONFLICT(key) DO UPDATE SET value=excluded.value, updated_at=excluded.updated_at`, key, string(b), nowMs())
	if err != nil {
		log.Println("[panda-chat] put setting:", err)
	}
	settingsMu.Lock()
	settingsCache = nil
	settingsMu.Unlock()
}

func getRawSetting(key string) string {
	var v string
	_ = db.QueryRow(`SELECT value FROM platform_settings WHERE key=?`, key).Scan(&v)
	var s string
	if json.Unmarshal([]byte(v), &s) == nil {
		return s
	}
	return ""
}

func audit(action, actor, targetType, targetID, details string) {
	if actor == "" {
		actor = "admin"
	}
	nz := func(s string, n int) any {
		if s == "" {
			return nil
		}
		return trunc(s, n)
	}
	_, err := db.Exec(`INSERT INTO audit_logs(actor, action, target_type, target_id, details, created_at) VALUES(?,?,?,?,?,?)`,
		trunc(actor, 64), trunc(action, 64), nz(targetType, 32), nz(targetID, 64), nz(details, 2000), nowMs())
	if err != nil {
		log.Println("[panda-chat] audit:", err)
	}
}

// getSettingJSON returns the raw stored JSON for a key ("" when absent).
func getSettingJSON(key string) string {
	var v string
	_ = db.QueryRow(`SELECT value FROM platform_settings WHERE key=?`, key).Scan(&v)
	return v
}

func saveSettings(s PlatformSettings) {
	putSetting("registrationOpen", s.RegistrationOpen)
	putSetting("maintenanceMode", s.MaintenanceMode)
	putSetting("announcement", s.Announcement)
	putSetting("defaultMaxRooms", s.DefaultMaxRooms)
	putSetting("maxMessageLength", s.MaxMessageLength)
	putSetting("publicUrl", s.PublicURL)
	putSetting("mediaPolicy", s.MediaPolicy)
}

func invalidateSettings() {
	settingsMu.Lock()
	settingsCache = nil
	settingsMu.Unlock()
}
