package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"
	"pumpflow/internal/dbgen"
)

type User struct {
	ID       int64  `json:"id"`
	Username string `json:"username"`
	Name     string `json:"name"`
	Role     string `json:"role"`
}
type Service struct {
	DB             *pgxpool.Pool
	Secure         bool
	TrustedProxies []*net.IPNet
	mu             sync.Mutex
	attempts       map[string][]time.Time
}

func random() (string, error) {
	b := make([]byte, 32)
	if _, e := rand.Read(b); e != nil {
		return "", e
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}
func hash(s string) []byte { v := sha256.Sum256([]byte(s)); return v[:] }
func (s *Service) allowed(ip, username string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.attempts == nil {
		s.attempts = map[string][]time.Time{}
	}
	now := time.Now()
	for key, values := range s.attempts {
		if len(values) == 0 || now.Sub(values[len(values)-1]) > 15*time.Minute {
			delete(s.attempts, key)
		}
	}
	keys := []string{"ip:" + ip, "user:" + strings.ToLower(username)}
	if len(s.attempts) >= 9998 {
		for _, key := range keys {
			if _, exists := s.attempts[key]; !exists {
				return false
			}
		}
	}
	limits := []int{10, 20}
	for i, key := range keys {
		values := s.attempts[key]
		valid := values[:0]
		for _, at := range values {
			if now.Sub(at) < 15*time.Minute {
				valid = append(valid, at)
			}
		}
		s.attempts[key] = valid
		if len(valid) >= limits[i] {
			return false
		}
	}
	for _, key := range keys {
		s.attempts[key] = append(s.attempts[key], now)
	}
	return true
}

func (s *Service) Login(ctx context.Context, w http.ResponseWriter, ip, username, password string) (User, error) {
	var u User
	if len(username) > 100 || len(password) > 72 {
		return u, errors.New("invalid credentials")
	}
	if !s.allowed(ip, username) {
		return u, errors.New("too many login attempts; try again later")
	}
	account, e := dbgen.New(s.DB).GetUserForLogin(ctx, username)
	if e != nil {
		bcrypt.CompareHashAndPassword([]byte("$2a$10$N9qo8uLOickgx2ZMRZoMyeIjZAgcfl7p92ldGxad68LJZdL17lhWy"), []byte(password))
		return User{}, errors.New("invalid credentials")
	}
	if bcrypt.CompareHashAndPassword([]byte(account.PasswordHash), []byte(password)) != nil || !account.Enabled {
		return User{}, errors.New("invalid credentials")
	}
	u = User{ID: account.ID, Username: account.Username, Name: account.Name, Role: account.Role}
	s.mu.Lock()
	delete(s.attempts, "ip:"+ip)
	delete(s.attempts, "user:"+strings.ToLower(username))
	s.mu.Unlock()
	token, e := random()
	if e != nil {
		return User{}, e
	}
	csrf, e := random()
	if e != nil {
		return User{}, e
	}
	e = dbgen.New(s.DB).CreateSession(ctx, dbgen.CreateSessionParams{TokenHash: hash(token), UserID: u.ID, CsrfHash: hash(csrf)})
	if e != nil {
		return User{}, e
	}
	http.SetCookie(w, &http.Cookie{Name: "pumpflow_session", Value: token, Path: "/", MaxAge: 43200, HttpOnly: true, Secure: s.Secure, SameSite: http.SameSiteStrictMode})
	http.SetCookie(w, &http.Cookie{Name: "pumpflow_csrf", Value: csrf, Path: "/", MaxAge: 43200, Secure: s.Secure, SameSite: http.SameSiteStrictMode})
	return u, nil
}
func (s *Service) Authenticate(ctx context.Context, r *http.Request) (User, error) {
	var u User
	c, e := r.Cookie("pumpflow_session")
	if e != nil {
		return u, errors.New("authentication required")
	}
	account, e := dbgen.New(s.DB).GetSessionUser(ctx, hash(c.Value))
	if e != nil {
		return User{}, errors.New("authentication required")
	}
	u = User{ID: account.ID, Username: account.Username, Name: account.Name, Role: account.Role}
	if r.Method != "GET" && r.Method != "HEAD" {
		csrf := r.Header.Get("X-CSRF-Token")
		if csrf == "" {
			return User{}, errors.New("CSRF token required")
		}
		ok, err := dbgen.New(s.DB).SessionCSRFMatches(ctx, dbgen.SessionCSRFMatchesParams{TokenHash: hash(c.Value), CsrfHash: hash(csrf)})
		e = err
		if e != nil || !ok {
			return User{}, errors.New("invalid CSRF token")
		}
	}
	return u, nil
}
func (s *Service) Logout(ctx context.Context, w http.ResponseWriter, r *http.Request) {
	if c, e := r.Cookie("pumpflow_session"); e == nil {
		dbgen.New(s.DB).DeleteSession(ctx, hash(c.Value))
	}
	for _, name := range []string{"pumpflow_session", "pumpflow_csrf"} {
		http.SetCookie(w, &http.Cookie{Name: name, Value: "", Path: "/", MaxAge: -1, HttpOnly: name == "pumpflow_session", Secure: s.Secure, SameSite: http.SameSiteStrictMode})
	}
}
func ValidatePassword(s string) error {
	if len(s) < 12 || len(s) > 72 || strings.TrimSpace(s) == "" {
		return fmt.Errorf("password must contain 12 to 72 bytes")
	}
	return nil
}
