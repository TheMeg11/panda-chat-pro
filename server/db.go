package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/mattn/go-sqlite3"
)

var db *sql.DB

const schemaSQL = `
CREATE TABLE IF NOT EXISTS users (
  id TEXT PRIMARY KEY,
  username TEXT NOT NULL UNIQUE COLLATE NOCASE,
  display_name TEXT NOT NULL,
  password_hash TEXT NOT NULL,
  bio TEXT,
  status TEXT NOT NULL DEFAULT 'active',
  max_rooms INTEGER,
  hidden_pin_hash TEXT,
  decoy_pin_hash TEXT,
  panic_mode INTEGER NOT NULL DEFAULT 0,
  avatar_version INTEGER NOT NULL DEFAULT 0,
  is_vip INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL,
  last_login_at INTEGER
);
CREATE TABLE IF NOT EXISTS sessions (
  id TEXT PRIMARY KEY,
  user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  persistent INTEGER NOT NULL DEFAULT 0,
  expires_at INTEGER NOT NULL,
  created_at INTEGER NOT NULL,
  last_seen_at INTEGER NOT NULL,
  user_agent TEXT,
  ip TEXT
);
CREATE INDEX IF NOT EXISTS sessions_user_idx ON sessions(user_id);
CREATE TABLE IF NOT EXISTS admin_sessions (
  id TEXT PRIMARY KEY,
  expires_at INTEGER NOT NULL,
  created_at INTEGER NOT NULL,
  user_agent TEXT,
  ip TEXT
);
CREATE TABLE IF NOT EXISTS two_factor (
  user_id TEXT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
  secret_encrypted TEXT NOT NULL,
  enabled_at INTEGER,
  last_step INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS recovery_codes (
  id TEXT PRIMARY KEY,
  user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  code_hash TEXT NOT NULL,
  used_at INTEGER,
  created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS recovery_codes_user_idx ON recovery_codes(user_id);
CREATE TABLE IF NOT EXISTS user_onboarding (
  user_id TEXT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
  tutorial_version INTEGER NOT NULL DEFAULT 1,
  status TEXT NOT NULL DEFAULT 'pending',
  completed_at INTEGER,
  updated_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS rooms (
  id TEXT PRIMARY KEY,
  owner_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  type TEXT NOT NULL DEFAULT 'room',
  name TEXT NOT NULL,
  description TEXT NOT NULL DEFAULT '',
  invite_token TEXT NOT NULL UNIQUE,
  password_hash TEXT,
  password_version INTEGER NOT NULL DEFAULT 0,
  is_locked INTEGER NOT NULL DEFAULT 0,
  is_disabled INTEGER NOT NULL DEFAULT 0,
  state_version INTEGER NOT NULL DEFAULT 0,
  e2ee_enabled INTEGER NOT NULL DEFAULT 0,
  default_ttl INTEGER,
  dm_key TEXT UNIQUE,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL,
  last_activity_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS rooms_owner_idx ON rooms(owner_id);
CREATE TABLE IF NOT EXISTS room_members (
  id TEXT PRIMARY KEY,
  room_id TEXT NOT NULL REFERENCES rooms(id) ON DELETE CASCADE,
  device_hash TEXT NOT NULL,
  user_id TEXT REFERENCES users(id) ON DELETE SET NULL,
  nickname TEXT,
  role TEXT NOT NULL DEFAULT 'guest',
  status TEXT NOT NULL DEFAULT 'active',
  password_version INTEGER NOT NULL DEFAULT 0,
  last_read_at INTEGER,
  created_at INTEGER NOT NULL,
  last_seen_at INTEGER NOT NULL,
  UNIQUE(room_id, device_hash)
);
CREATE INDEX IF NOT EXISTS room_members_user_idx ON room_members(user_id);
CREATE INDEX IF NOT EXISTS room_members_device_idx ON room_members(device_hash);
CREATE TABLE IF NOT EXISTS files (
  id TEXT PRIMARY KEY,
  room_id TEXT NOT NULL REFERENCES rooms(id) ON DELETE CASCADE,
  member_id TEXT REFERENCES room_members(id) ON DELETE SET NULL,
  name TEXT NOT NULL,
  mime TEXT NOT NULL,
  size INTEGER NOT NULL,
  created_at INTEGER NOT NULL,
  expires_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS files_expires_idx ON files(expires_at);
CREATE INDEX IF NOT EXISTS files_room_idx ON files(room_id);
CREATE TABLE IF NOT EXISTS messages (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  room_id TEXT NOT NULL REFERENCES rooms(id) ON DELETE CASCADE,
  member_id TEXT REFERENCES room_members(id) ON DELETE SET NULL,
  author_name TEXT NOT NULL,
  author_role TEXT NOT NULL DEFAULT 'guest',
  source TEXT NOT NULL DEFAULT 'web',
  body TEXT NOT NULL,
  gif_id TEXT,
  file_id TEXT REFERENCES files(id) ON DELETE SET NULL,
  file_name TEXT,
  file_mime TEXT,
  file_size INTEGER,
  reply_to_id INTEGER,
  client_id TEXT,
  deleted_at INTEGER,
  expires_at INTEGER,
  encrypted INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS messages_room_id_idx ON messages(room_id, id);
CREATE INDEX IF NOT EXISTS messages_expires_idx ON messages(expires_at) WHERE expires_at IS NOT NULL;
CREATE TABLE IF NOT EXISTS e2ee_keys (
  user_id TEXT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
  public_key_jwk TEXT NOT NULL,
  wrapped_private_key TEXT NOT NULL,
  kdf_salt TEXT NOT NULL,
  kdf_iterations INTEGER NOT NULL DEFAULT 310000,
  key_version INTEGER NOT NULL DEFAULT 1,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS deleted_accounts (
  user_id TEXT PRIMARY KEY,
  username TEXT NOT NULL,
  deleted_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS platform_settings (
  key TEXT PRIMARY KEY,
  value TEXT NOT NULL,
  updated_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS audit_logs (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  actor TEXT NOT NULL,
  action TEXT NOT NULL,
  target_type TEXT,
  target_id TEXT,
  details TEXT,
  created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS audit_created_idx ON audit_logs(created_at);
CREATE TABLE IF NOT EXISTS user_blocks (
  blocker_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  blocked_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  created_at INTEGER NOT NULL,
  PRIMARY KEY (blocker_id, blocked_id)
);
CREATE TABLE IF NOT EXISTS hidden_rooms (
  user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  room_id TEXT NOT NULL REFERENCES rooms(id) ON DELETE CASCADE,
  hidden_at INTEGER NOT NULL,
  PRIMARY KEY (user_id, room_id)
);
`

func dataPath(parts ...string) string {
	return filepath.Join(append([]string{cfg.DataDir}, parts...)...)
}

func openDB() error {
	for _, d := range []string{cfg.DataDir, dataPath("files"), dataPath("avatars"), dataPath("tmp")} {
		if err := os.MkdirAll(d, 0o750); err != nil {
			return fmt.Errorf("data dir %s: %w", d, err)
		}
	}
	return openDBAt(dataPath("panda.db"))
}

func openDBAt(path string) error {
	dsn := "file:" + path + "?_journal_mode=WAL&_synchronous=NORMAL&_foreign_keys=on&_busy_timeout=8000&_txlock=immediate&cache=private"
	d, err := sql.Open("sqlite3", dsn)
	if err != nil {
		return err
	}
	// SQLite allows one writer at a time; a small pool keeps memory tiny while
	// letting reads proceed concurrently under WAL.
	d.SetMaxOpenConns(4)
	d.SetMaxIdleConns(4)
	d.SetConnMaxIdleTime(10 * time.Minute)
	if _, err := d.Exec(schemaSQL); err != nil {
		return fmt.Errorf("schema: %w", err)
	}
	if err := migrate(d); err != nil {
		return fmt.Errorf("migrate: %w", err)
	}
	// Small page cache per connection (~2 MB) — keeps RSS low on Railway.
	_, _ = d.Exec("PRAGMA cache_size=-2000; PRAGMA temp_store=MEMORY;")
	db = d
	return nil
}

func nowMs() int64 { return time.Now().UnixMilli() }

func isoMs(ms int64) string {
	return time.UnixMilli(ms).UTC().Format("2006-01-02T15:04:05.000Z")
}

func isoNull(ms sql.NullInt64) any {
	if !ms.Valid {
		return nil
	}
	return isoMs(ms.Int64)
}

func nullStr(s sql.NullString) any {
	if !s.Valid {
		return nil
	}
	return s.String
}

func noRows(err error) bool { return errors.Is(err, sql.ErrNoRows) }

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// writeMu serialises explicit write transactions inside the process.
// SQLite allows a single writer anyway; queueing here (Go's mutex hands off
// fairly under contention) means waiting writers don't each pin a pooled
// connection while polling SQLite's unfair busy handler — which used to starve
// both other writers ("database is locked" after busy_timeout) and plain reads
// (pool exhausted) under a burst of sign-ups.
// Never do slow work (scrypt, network, file IO) inside fn.
var writeMu sync.Mutex

// tx runs fn inside an IMMEDIATE transaction.
func tx(fn func(*sql.Tx) error) error { return txAfter(fn, nil) }

// txAfter is tx plus a callback that runs after a successful commit while
// the write lock is still held (keeps side effects in commit order).
func txAfter(fn func(*sql.Tx) error, after func()) error {
	writeMu.Lock()
	defer writeMu.Unlock()
	t, err := db.BeginTx(context.Background(), nil)
	if err != nil {
		return err
	}
	if err := fn(t); err != nil {
		_ = t.Rollback()
		return err
	}
	if err := t.Commit(); err != nil {
		return err
	}
	if after != nil {
		after()
	}
	return nil
}

func countQ(q string, args ...any) int {
	var n int
	_ = db.QueryRow(q, args...).Scan(&n)
	return n
}

// isUniqueViolation reports whether err is a SQLite UNIQUE / PRIMARY KEY
// constraint failure (as opposed to e.g. "database is locked").
func isUniqueViolation(err error) bool {
	var se sqlite3.Error
	if errors.As(err, &se) {
		return se.ExtendedCode == sqlite3.ErrConstraintUnique || se.ExtendedCode == sqlite3.ErrConstraintPrimaryKey
	}
	return false
}

// migrate upgrades databases created by earlier v3 builds (and restored
// backups) in place. Every step is idempotent.
func migrate(d *sql.DB) error {
	if !hasColumn(d, "users", "is_vip") {
		if _, err := d.Exec(`ALTER TABLE users ADD COLUMN is_vip INTEGER NOT NULL DEFAULT 0`); err != nil {
			return err
		}
	}
	_, err := d.Exec(`CREATE INDEX IF NOT EXISTS users_created_idx ON users(created_at);
		CREATE INDEX IF NOT EXISTS messages_room_created_idx ON messages(room_id, created_at);
		CREATE INDEX IF NOT EXISTS messages_client_idx ON messages(room_id, client_id) WHERE client_id IS NOT NULL;`)
	return err
}

func hasColumn(d *sql.DB, table, col string) bool {
	rows, err := d.Query(`SELECT name FROM pragma_table_info(?)`, table)
	if err != nil {
		return false
	}
	defer rows.Close()
	for rows.Next() {
		var n string
		if rows.Scan(&n) == nil && n == col {
			return true
		}
	}
	return false
}
