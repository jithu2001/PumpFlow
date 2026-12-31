package httpapi

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"pumpflow/internal/auth"
)

func TestAuthenticationDatabaseFailureIsNotReportedAsBadCredentials(t *testing.T) {
	pool, err := pgxpool.New(context.Background(), "postgres://localhost/pumpflow")
	if err != nil {
		t.Fatal(err)
	}
	pool.Close()
	handler := (&API{DB: pool, Auth: &auth.Service{DB: pool}}).Routes()
	req := httptest.NewRequest(http.MethodPost, "/api/auth/login", bytes.NewBufferString(`{"username":"worker","password":"example-password"}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	if w.Code != http.StatusServiceUnavailable || strings.Contains(w.Body.String(), "closed pool") {
		t.Fatalf("login failure response: %d %s", w.Code, w.Body.String())
	}
	req = httptest.NewRequest(http.MethodGet, "/api/auth/me", nil)
	req.AddCookie(&http.Cookie{Name: "pumpflow_session", Value: "test-session"})
	w = httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	if w.Code != http.StatusServiceUnavailable || strings.Contains(w.Body.String(), "closed pool") {
		t.Fatalf("session failure response: %d %s", w.Code, w.Body.String())
	}
}
