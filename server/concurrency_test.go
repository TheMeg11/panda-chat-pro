package main

import (
	"database/sql"
	"sync"
	"testing"
)

// Regression: a burst of concurrent sign-ups must neither fail with
// "database is locked" nor be reported as a taken username.
func TestConcurrentWritesAndUniqueMapping(t *testing.T) {
	testConfig()
	cfg.DataDir = t.TempDir()
	if err := openDBAt(cfg.DataDir + "/p.db"); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	errs := make(chan error, 64)
	for i := 0; i < 24; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			h := hashPassword("password123")
			_ = getUserByUsername("nobody")
			err := tx(func(tt *sql.Tx) error {
				_, err := tt.Exec(`INSERT INTO users(id, username, display_name, password_hash, created_at, last_login_at) VALUES(?,?,?,?,?,?)`,
					newUUID(), "user"+string(rune('a'+i)), "U", h, 1, 1)
				return err
			})
			if err != nil {
				errs <- err
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		t.Errorf("concurrent insert failed: %v", e)
	}
	err := tx(func(tt *sql.Tx) error {
		_, err := tt.Exec(`INSERT INTO users(id, username, display_name, password_hash, created_at, last_login_at) VALUES(?,?,?,?,?,?)`, newUUID(), "usera", "U", "x", 1, 1)
		return err
	})
	if !isUniqueViolation(err) {
		t.Fatalf("expected unique violation, got %v", err)
	}
}
