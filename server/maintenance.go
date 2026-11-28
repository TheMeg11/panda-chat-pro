package main

import (
	"log"
	"time"
)

// runMaintenance purges expired data. Returns the number of rows touched.
func runMaintenance() int64 {
	now := nowMs()
	var total int64
	exec := func(q string, args ...any) {
		res, err := db.Exec(q, args...)
		if err != nil {
			log.Println("[panda-chat] maintenance:", err)
			return
		}
		n, _ := res.RowsAffected()
		total += n
	}
	// expired files (rows + blobs)
	if rows, err := db.Query(`SELECT id FROM files WHERE expires_at<=?`, now); err == nil {
		var ids []string
		for rows.Next() {
			var id string
			if rows.Scan(&id) == nil {
				ids = append(ids, id)
			}
		}
		rows.Close()
		for _, id := range ids {
			deleteFile(id)
		}
		total += int64(len(ids))
	}
	// self-destructing messages: tell rooms so open clients drop them
	if rows, err := db.Query(`SELECT DISTINCT room_id FROM messages WHERE expires_at IS NOT NULL AND expires_at<=? AND deleted_at IS NULL`, now); err == nil {
		var rooms []string
		for rows.Next() {
			var id string
			if rows.Scan(&id) == nil {
				rooms = append(rooms, id)
			}
		}
		rows.Close()
		exec(`DELETE FROM messages WHERE expires_at IS NOT NULL AND expires_at<=?`, now)
		for _, id := range rooms {
			hub.roomChanged(id)
		}
	}
	exec(`DELETE FROM sessions WHERE expires_at<=?`, now)
	exec(`DELETE FROM admin_sessions WHERE expires_at<=?`, now)
	exec(`DELETE FROM recovery_codes WHERE used_at IS NOT NULL AND used_at<=?`, now-30*86400_000)
	exec(`DELETE FROM two_factor WHERE enabled_at IS NULL AND created_at<=?`, now-86400_000)
	exec(`DELETE FROM audit_logs WHERE created_at<=?`, now-int64(cfg.AuditTTLDays)*86400_000)
	exec(`UPDATE sessions SET ip=NULL, user_agent=NULL WHERE created_at<=? AND (ip IS NOT NULL OR user_agent IS NOT NULL)`, now-int64(cfg.IPRetentionDays)*86400_000)
	// soft-deleted message bodies are already blank; drop their rows after a day
	exec(`DELETE FROM messages WHERE deleted_at IS NOT NULL AND deleted_at<=?`, now-86400_000)

	// storage quota: prune the oldest files at 85% down to 70%
	quota := int64(cfg.StorageQuotaMB) << 20
	if used := storageBytes(); used > quota*85/100 {
		target := quota * 70 / 100
		rows, err := db.Query(`SELECT id, size FROM files ORDER BY created_at ASC`)
		if err == nil {
			var ids []string
			for rows.Next() && used > target {
				var id string
				var sz int64
				if rows.Scan(&id, &sz) == nil {
					ids = append(ids, id)
					used -= sz
				}
			}
			rows.Close()
			for _, id := range ids {
				deleteFile(id)
			}
			log.Printf("[panda-chat] storage quota: pruned %d files", len(ids))
		}
	}
	cleanupOrphanFiles()
	sweepRateLimits()
	sweepUsedCaptchas()
	return total
}

func startMaintenance() {
	go func() {
		time.Sleep(20 * time.Second)
		runMaintenance()
		t := time.NewTicker(10 * time.Minute)
		for range t.C {
			runMaintenance()
			_, _ = db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
		}
	}()
	go func() {
		t := time.NewTicker(2 * time.Second)
		for range t.C {
			hub.expireTyping()
		}
	}()
}
