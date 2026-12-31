package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"
	"pumpflow/internal/auth"
	"pumpflow/internal/meter"
)

func TestPasswordChangesForStaffAndAdmin(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("set TEST_DATABASE_URL to run PostgreSQL integration tests")
	}
	ctx := context.Background()
	base, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	schema := fmt.Sprintf("pumpflow_password_test_%d", time.Now().UnixNano())
	if _, err = base.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	cfg.ConnConfig.RuntimeParams["application_name"] = schema
	db, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close(); _, _ = base.Exec(ctx, "DROP SCHEMA "+schema+" CASCADE"); base.Close() })
	migration, err := os.ReadFile(filepath.Join("..", "..", "migrations", "001_initial.up.sql"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(ctx, string(migration)); err != nil {
		t.Fatal(err)
	}
	rateMigration, rateErr := os.ReadFile(filepath.Join("..", "..", "migrations", "003_persistent_auth_limits.up.sql"))
	if rateErr != nil {
		t.Fatal(rateErr)
	}
	if _, rateErr = db.Exec(ctx, string(rateMigration)); rateErr != nil {
		t.Fatal(rateErr)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte("initial-password-123"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(ctx, `INSERT INTO users(username,name,password_hash,role) VALUES ('worker','Worker',$1,'staff'),('admin','Admin',$1,'admin'),('racer','Racer',$1,'staff')`, string(hash)); err != nil {
		t.Fatal(err)
	}
	api := (&API{DB: db, Auth: &auth.Service{DB: db}, Meter: meter.Service{DB: db}}).Routes()
	login := func(username, password string) (testSession, int) {
		t.Helper()
		payload, _ := json.Marshal(map[string]string{"username": username, "password": password})
		req := httptest.NewRequest(http.MethodPost, "/api/auth/login", bytes.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		api.ServeHTTP(w, req)
		sess := testSession{cookies: w.Result().Cookies()}
		for _, c := range sess.cookies {
			if c.Name == "pumpflow_csrf" {
				sess.csrf = c.Value
			}
		}
		return sess, w.Code
	}
	call := func(sess testSession, method, path string, body []byte, includeCSRF bool) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if includeCSRF {
			req.Header.Set("X-CSRF-Token", sess.csrf)
		}
		for _, c := range sess.cookies {
			req.AddCookie(c)
		}
		w := httptest.NewRecorder()
		api.ServeHTTP(w, req)
		return w
	}
	body := func(current, next, confirm string) []byte {
		v, _ := json.Marshal(map[string]string{"current_password": current, "new_password": next, "confirm_password": confirm})
		return v
	}
	staff, code := login("worker", "initial-password-123")
	if code != 200 {
		t.Fatalf("staff login status %d", code)
	}
	admin, code := login("admin", "initial-password-123")
	if code != 200 {
		t.Fatalf("admin login status %d", code)
	}
	for _, tc := range []struct {
		username    string
		current     testSession
		newPassword string
	}{{"worker", staff, "staff-new-password-123"}, {"admin", admin, "admin-new-password-123"}} {
		t.Run(tc.username, func(t *testing.T) {
			other, status := login(tc.username, "initial-password-123")
			if status != 200 {
				t.Fatalf("second login %d", status)
			}
			if w := call(tc.current, http.MethodPost, "/api/auth/change-password", body("initial-password-123", tc.newPassword, tc.newPassword), false); w.Code != 401 {
				t.Fatalf("missing CSRF %d", w.Code)
			}
			spoof := []byte(`{"current_password":"initial-password-123","new_password":"other-password-123","confirm_password":"other-password-123","user_id":99}`)
			if w := call(tc.current, http.MethodPost, "/api/auth/change-password", spoof, true); w.Code != 400 {
				t.Fatalf("accepted a target user ID: %d", w.Code)
			}
			if w := call(tc.current, http.MethodPost, "/api/auth/change-password", body("wrong-password-123", tc.newPassword, tc.newPassword), true); w.Code != 400 {
				t.Fatalf("incorrect current password %d", w.Code)
			}
			if w := call(tc.current, http.MethodPost, "/api/auth/change-password", body("initial-password-123", tc.newPassword, "mismatch-password-123"), true); w.Code != 400 {
				t.Fatalf("mismatched confirmation %d", w.Code)
			}
			if w := call(tc.current, http.MethodPost, "/api/auth/change-password", body("initial-password-123", "short", "short"), true); w.Code != 400 {
				t.Fatalf("short password %d", w.Code)
			}
			if w := call(other, http.MethodGet, "/api/auth/me", nil, false); w.Code != 200 {
				t.Fatalf("failed change revoked session: %d", w.Code)
			}
			if w := call(tc.current, http.MethodPost, "/api/auth/change-password", body("initial-password-123", tc.newPassword, tc.newPassword), true); w.Code != 200 {
				t.Fatalf("change status %d: %s", w.Code, w.Body.String())
			}
			if w := call(tc.current, http.MethodGet, "/api/auth/me", nil, false); w.Code != 200 {
				t.Fatalf("current session not retained: %d", w.Code)
			}
			if w := call(other, http.MethodGet, "/api/auth/me", nil, false); w.Code != 401 {
				t.Fatalf("other session not revoked: %d", w.Code)
			}
			if _, status = login(tc.username, "initial-password-123"); status != 401 {
				t.Fatalf("old password accepted: %d", status)
			}
			newSession, newStatus := login(tc.username, tc.newPassword)
			if newStatus != 200 {
				t.Fatalf("new password rejected: %d", newStatus)
			}
			logout := call(newSession, http.MethodPost, "/api/auth/logout", nil, true)
			if logout.Code != 200 {
				t.Fatalf("logout failed: %d", logout.Code)
			}
			if w := call(newSession, http.MethodGet, "/api/auth/me", nil, false); w.Code != 401 {
				t.Fatalf("logged-out session still works: %d", w.Code)
			}
			if w := call(tc.current, http.MethodGet, "/api/auth/me", nil, false); w.Code != 200 {
				t.Fatalf("logout affected another session: %d", w.Code)
			}
			var stored string
			if err = db.QueryRow(ctx, `SELECT password_hash FROM users WHERE username=$1`, tc.username).Scan(&stored); err != nil || bcrypt.CompareHashAndPassword([]byte(stored), []byte(tc.newPassword)) != nil {
				t.Fatalf("new password hash invalid: %v", err)
			}
		})
	}
	var auditCount int
	if err = db.QueryRow(ctx, `SELECT count(*) FROM audit_logs WHERE action='change_password' AND details='{}'::jsonb`).Scan(&auditCount); err != nil || auditCount != 2 {
		t.Fatalf("safe audit entries %d: %v", auditCount, err)
	}
	// Two sessions cannot both use the old password to overwrite each other's change.
	first, status := login("racer", "initial-password-123")
	if status != 200 {
		t.Fatal(status)
	}
	second, status := login("racer", "initial-password-123")
	if status != 200 {
		t.Fatal(status)
	}
	var wg sync.WaitGroup
	results := make(chan int, 2)
	for i, sess := range []testSession{first, second} {
		wg.Add(1)
		go func(i int, sess testSession) {
			defer wg.Done()
			pw := fmt.Sprintf("race-password-%d-123", i)
			results <- call(sess, http.MethodPost, "/api/auth/change-password", body("initial-password-123", pw, pw), true).Code
		}(i, sess)
	}
	wg.Wait()
	close(results)
	success := 0
	for result := range results {
		if result == 200 {
			success++
		} else if result != 400 && result != 401 {
			t.Fatalf("unexpected concurrent status %d", result)
		}
	}
	if success != 1 {
		t.Fatalf("concurrent password changes succeeded %d times", success)
	}
	// A login waiting for a password update must check the new hash after the lock.
	if _, err = db.Exec(ctx, `INSERT INTO users(username,name,password_hash,role) VALUES('blocked','Blocked',$1,'staff')`, string(hash)); err != nil {
		t.Fatal(err)
	}
	replacement, err := bcrypt.GenerateFromPassword([]byte("replacement-password-123"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	lock, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Rollback(ctx)
	var id int64
	if err = lock.QueryRow(ctx, `SELECT id FROM users WHERE username='blocked' FOR UPDATE`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	loginResult := make(chan int, 1)
	go func() { _, result := login("blocked", "initial-password-123"); loginResult <- result }()
	blocked := false
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if err = db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE application_name=$1 AND wait_event_type='Lock' AND query LIKE '%SELECT id,username,name,role,password_hash,enabled FROM users%')`, schema).Scan(&blocked); err != nil {
			t.Fatal(err)
		}
		if blocked {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !blocked {
		t.Fatal("login did not wait for the user lock")
	}
	if _, err = lock.Exec(ctx, `UPDATE users SET password_hash=$1 WHERE id=$2`, string(replacement), id); err != nil {
		t.Fatal(err)
	}
	if err = lock.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if status := <-loginResult; status != 401 {
		t.Fatalf("old password accepted after a concurrent update: %d", status)
	}
	if _, status = login("blocked", "replacement-password-123"); status != 200 {
		t.Fatalf("new password rejected after a concurrent update: %d", status)
	}
	// Limits survive replacement of the in-memory API/service instance.
	if _, err = db.Exec(ctx, `INSERT INTO users(username,name,password_hash,role) VALUES('limited','Limited',$1,'staff')`, string(hash)); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 10; i++ {
		if _, status = login("limited", "incorrect-password"); status != 401 {
			t.Fatalf("failed login %d: %d", i, status)
		}
	}
	api = (&API{DB: db, Auth: &auth.Service{DB: db}, Meter: meter.Service{DB: db}}).Routes()
	req := httptest.NewRequest(http.MethodPost, "/api/auth/login", bytes.NewBufferString(`{"username":"limited","password":"initial-password-123"}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	api.ServeHTTP(w, req)
	if w.Code != 429 || w.Header().Get("Retry-After") == "" {
		t.Fatalf("rate limit after restart: %d", w.Code)
	}
	if _, err = db.Exec(ctx, `UPDATE auth_rate_limits SET window_started=now()-interval '16 minutes'`); err != nil {
		t.Fatal(err)
	}
	if _, status = login("limited", "initial-password-123"); status != 200 {
		t.Fatalf("login after rate window expired: %d", status)
	}
}
