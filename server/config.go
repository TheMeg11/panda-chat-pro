package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// AppVersion is shown in the admin console and the app footer.
const AppVersion = "3.1.0"

type Config struct {
	Production        bool
	Addr              string
	DataDir           string
	AppSecret         string
	BackupKey         []byte
	FileMaxBytes      int64
	FileTTLHours      int
	StorageQuotaMB    int
	AuditTTLDays      int
	IPRetentionDays   int
	E2EEEnabled       bool
	TutorialEnabled   bool
	AppURL            string
	GiphyKey          string
	AdminPath         string
	AdminUsername     string
	AdminPassword     string
	AdminPasswordHash string
	AdminHost         string
	AdminEnabled      bool

	// media policy: "all" = everyone may send photos/videos/files/GIFs;
	// "vip" = only VIP accounts may, everyone else sends text + voice.
	MediaPolicy   string
	VoiceMaxBytes int64

	// sign-up guard (signup_guard.go)
	PowBits              int
	RegisterMinSeconds   int
	RegisterIPHourly     int
	RegisterIPDaily      int
	RegisterSubnetHourly int
	RegisterGlobalHourly int

	// Strict-Transport-Security (sent on HTTPS responses only); 0 disables.
	HSTSMaxAge     int
	HSTSSubdomains bool
	// CSPReportOnly sends the document CSP as Content-Security-Policy-Report-Only.
	CSPReportOnly bool
}

var cfg *Config

func envBool(name string, fallback bool) bool {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return fallback
	}
	return !regexp.MustCompile(`(?i)^(0|false|off|no)$`).MatchString(raw)
}

func envInt(name string, fallback, min, max int) int {
	raw := strings.TrimSpace(os.Getenv(name))
	n, err := strconv.ParseFloat(raw, 64)
	if raw == "" || err != nil {
		return fallback
	}
	v := int(n + 0.5)
	if v < min {
		v = min
	}
	if v > max {
		v = max
	}
	return v
}

// deriveKey mirrors the Node version: HMAC-SHA256 keyed by the label over the secret.
func deriveKey(secret, label string) []byte {
	m := hmac.New(sha256.New, []byte(label))
	m.Write([]byte(secret))
	return m.Sum(nil)
}

var adminPathRe = regexp.MustCompile(`^[A-Za-z0-9_-]{6,128}$`)

func loadConfig() *Config {
	c := &Config{}
	env := strings.ToLower(os.Getenv("APP_ENV") + os.Getenv("NODE_ENV"))
	c.Production = strings.Contains(env, "production") || os.Getenv("RAILWAY_ENVIRONMENT") != ""
	port := strings.TrimSpace(os.Getenv("PORT"))
	if port == "" {
		port = "3000"
	}
	c.Addr = "0.0.0.0:" + port
	c.DataDir = strings.TrimSpace(os.Getenv("DATA_DIR"))
	if c.DataDir == "" {
		if mp := strings.TrimSpace(os.Getenv("RAILWAY_VOLUME_MOUNT_PATH")); mp != "" {
			c.DataDir = mp
		} else {
			c.DataDir = "./data"
		}
	}
	c.DataDir, _ = filepath.Abs(c.DataDir)

	secret := strings.TrimSpace(os.Getenv("APP_SECRET"))
	if len(secret) >= 16 {
		c.AppSecret = secret
	} else if c.Production {
		log.Fatal("[panda-chat] APP_SECRET is missing or too short (min 16 chars). Generate one with `openssl rand -hex 32`.")
	} else {
		log.Println("[panda-chat] APP_SECRET is not set — using a DEVELOPMENT-ONLY key.")
		c.AppSecret = "panda-chat-dev-secret"
	}
	backupSrc := strings.TrimSpace(os.Getenv("BACKUP_ENCRYPTION_KEY"))
	if backupSrc == "" {
		backupSrc = c.AppSecret
	}
	c.BackupKey = deriveKey(backupSrc, "panda-chat:backup:v1")
	c.FileMaxBytes = int64(envInt("FILES_MAX_MB", 15, 1, 64)) * 1024 * 1024
	c.FileTTLHours = envInt("FILES_TTL_HOURS", 24, 1, 24*30)
	c.StorageQuotaMB = envInt("STORAGE_QUOTA_MB", 800, 50, 100000)
	c.AuditTTLDays = envInt("AUDIT_TTL_DAYS", 90, 7, 3650)
	c.IPRetentionDays = envInt("IP_RETENTION_DAYS", 30, 1, 3650)
	c.E2EEEnabled = envBool("E2EE_ENABLED", true)
	c.TutorialEnabled = envBool("TUTORIAL_ENABLED", true)
	c.AppURL = strings.TrimRight(strings.TrimSpace(os.Getenv("APP_URL")), "/")
	c.GiphyKey = strings.TrimSpace(os.Getenv("GIPHY_API_KEY"))
	c.MediaPolicy = "vip"
	if strings.EqualFold(strings.TrimSpace(os.Getenv("MEDIA_POLICY")), "all") {
		c.MediaPolicy = "all"
	}
	c.VoiceMaxBytes = int64(envInt("VOICE_MAX_MB", 3, 1, 64)) * 1024 * 1024
	if c.VoiceMaxBytes > c.FileMaxBytes {
		c.VoiceMaxBytes = c.FileMaxBytes
	}
	c.PowBits = envInt("POW_BITS", 18, 0, 24)
	c.RegisterMinSeconds = envInt("REGISTER_MIN_SECONDS", 3, 0, 60)
	c.RegisterIPHourly = envInt("REGISTER_IP_HOURLY", 3, 1, 100000)
	c.RegisterIPDaily = envInt("REGISTER_IP_DAILY", 10, 1, 100000)
	c.RegisterSubnetHourly = envInt("REGISTER_SUBNET_HOURLY", 10, 1, 100000)
	c.RegisterGlobalHourly = envInt("REGISTER_GLOBAL_HOURLY", 60, 0, 1000000)
	c.HSTSMaxAge = envInt("HSTS_MAX_AGE", 31536000, 0, 63072000)
	c.HSTSSubdomains = envBool("HSTS_INCLUDE_SUBDOMAINS", true)
	c.CSPReportOnly = envBool("CSP_REPORT_ONLY", false)

	c.AdminPath = strings.Trim(strings.TrimSpace(os.Getenv("ADMIN_PATH")), "/")
	c.AdminUsername = strings.TrimSpace(os.Getenv("ADMIN_USERNAME"))
	c.AdminPassword = os.Getenv("ADMIN_PASSWORD")
	c.AdminPasswordHash = os.Getenv("ADMIN_PASSWORD_HASH")
	host := strings.ToLower(strings.TrimSpace(os.Getenv("ADMIN_HOST")))
	host = strings.TrimPrefix(strings.TrimPrefix(host, "https://"), "http://")
	c.AdminHost = strings.Split(strings.TrimRight(host, "/"), ":")[0]
	c.AdminEnabled = adminPathRe.MatchString(c.AdminPath) && c.AdminUsername != "" && (c.AdminPassword != "" || c.AdminPasswordHash != "")
	return c
}
