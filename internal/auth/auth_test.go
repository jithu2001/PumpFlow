package auth

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestRateLimitsAreSharedAcrossInstances(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("set TEST_DATABASE_URL to run PostgreSQL integration tests")
	}
	ctx := context.Background()
	base, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	schema := fmt.Sprintf("pumpflow_rate_test_%d", time.Now().UnixNano())
	if _, err = base.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	db, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close(); _, _ = base.Exec(ctx, "DROP SCHEMA "+schema+" CASCADE"); base.Close() })
	migration, err := os.ReadFile(filepath.Join("..", "..", "migrations", "003_persistent_auth_limits.up.sql"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(ctx, string(migration)); err != nil {
		t.Fatal(err)
	}
	services := []*Service{{DB: db}, {DB: db}}
	for i := 0; i < rateUserLimit; i++ {
		_, ok, e := services[i%2].reserveAttempt(ctx, "login", fmt.Sprintf("198.51.100.%d", i), "worker")
		if e != nil || !ok {
			t.Fatalf("blocked too early: %d %v", i, e)
		}
	}
	if _, ok, e := services[1].reserveAttempt(ctx, "login", "203.0.113.1", "WORKER"); e != nil || ok {
		t.Fatalf("shared user limit not enforced: %v %v", ok, e)
	}
	if _, err = db.Exec(ctx, `UPDATE auth_rate_limits SET window_started=now()-interval '16 minutes'`); err != nil {
		t.Fatal(err)
	}
	if _, ok, e := services[0].reserveAttempt(ctx, "login", "203.0.113.1", "worker"); e != nil || !ok {
		t.Fatalf("expired limit did not reset: %v %v", ok, e)
	}
	// Successful requests release only their own attempt, not earlier failures.
	ip := "192.0.2.20"
	for i := 0; i < rateIPLimit-1; i++ {
		_, ok, e := services[0].reserveAttempt(ctx, "login", ip, fmt.Sprintf("user%d", i))
		if e != nil || !ok {
			t.Fatalf("IP attempt %d: %v", i, e)
		}
	}
	ticket, ok, err := services[1].reserveAttempt(ctx, "login", ip, "valid-user")
	if err != nil || !ok {
		t.Fatalf("successful reservation: %v", err)
	}
	if err = services[1].releaseAttempt(ctx, ticket); err != nil {
		t.Fatal(err)
	}
	if _, ok, err = services[0].reserveAttempt(ctx, "login", ip, "other"); err != nil || !ok {
		t.Fatalf("valid login did not release itself: %v", err)
	}
	if _, ok, err = services[0].reserveAttempt(ctx, "login", ip, "other2"); err != nil || ok {
		t.Fatalf("successful login erased earlier IP failures: %v %v", ok, err)
	}
	// Concurrent requests cannot exceed the per-user limit.
	var wg sync.WaitGroup
	results := make(chan bool, rateUserLimit*2)
	errs := make(chan error, rateUserLimit*2)
	for i := 0; i < rateUserLimit*2; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, ok, e := services[i%2].reserveAttempt(ctx, "login", fmt.Sprintf("203.0.113.%d", i), "parallel")
			results <- ok
			errs <- e
		}(i)
	}
	wg.Wait()
	close(results)
	close(errs)
	for e := range errs {
		if e != nil {
			t.Fatal(e)
		}
	}
	allowed := 0
	for ok := range results {
		if ok {
			allowed++
		}
	}
	if allowed != rateUserLimit {
		t.Fatalf("concurrent attempts accepted: %d", allowed)
	}
}

func TestLogoutReportsSessionStoreFailure(t *testing.T) {
	pool, err := pgxpool.New(context.Background(), "postgres://localhost/pumpflow")
	if err != nil {
		t.Fatal(err)
	}
	pool.Close()
	req := httptest.NewRequest(http.MethodPost, "/api/auth/logout", nil)
	req.AddCookie(&http.Cookie{Name: "pumpflow_session", Value: "test-session"})
	w := httptest.NewRecorder()
	if err = (&Service{DB: pool}).Logout(req.Context(), w, req); err == nil {
		t.Fatal("logout reported success with an unavailable session store")
	}
	if len(w.Result().Cookies()) != 0 {
		t.Fatal("cookies were cleared before server-side session revocation")
	}
}
