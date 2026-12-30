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

	"github.com/jackc/pgx/v5"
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
	tx, e := s.DB.Begin(ctx)
	if e != nil {
		return User{}, e
	}
	defer tx.Rollback(ctx)
	var account struct {
		ID                                 int64
		Username, Name, Role, PasswordHash string
		Enabled                            bool
	}
	e = tx.QueryRow(ctx, `SELECT id,username,name,role,password_hash,enabled FROM users WHERE username=$1 FOR UPDATE`, username).Scan(&account.ID, &account.Username, &account.Name, &account.Role, &account.PasswordHash, &account.Enabled)
	if errors.Is(e, pgx.ErrNoRows) {
		bcrypt.CompareHashAndPassword([]byte("$2a$10$N9qo8uLOickgx2ZMRZoMyeIjZAgcfl7p92ldGxad68LJZdL17lhWy"), []byte(password))
		return User{}, errors.New("invalid credentials")
	}
	if e != nil {
		return User{}, e
	}
	if bcrypt.CompareHashAndPassword([]byte(account.PasswordHash), []byte(password)) != nil || !account.Enabled {
		return User{}, errors.New("invalid credentials")
	}
	u = User{ID: account.ID, Username: account.Username, Name: account.Name, Role: account.Role}
	token, e := random()
	if e != nil {
		return User{}, e
	}
	csrf, e := random()
	if e != nil {
		return User{}, e
	}
	e = dbgen.New(tx).CreateSession(ctx, dbgen.CreateSessionParams{TokenHash: hash(token), UserID: u.ID, CsrfHash: hash(csrf)})
	if e != nil {
		return User{}, e
	}
	if e = tx.Commit(ctx); e != nil {
		return User{}, e
	}
	s.clearAttempts(ip, username)
	http.SetCookie(w, &http.Cookie{Name: "pumpflow_session", Value: token, Path: "/", MaxAge: 43200, HttpOnly: true, Secure: s.Secure, SameSite: http.SameSiteStrictMode})
	http.SetCookie(w, &http.Cookie{Name: "pumpflow_csrf", Value: csrf, Path: "/", MaxAge: 43200, Secure: s.Secure, SameSite: http.SameSiteStrictMode})
	return u, nil
}

// clearAttempts clears only the rate-limit keys used by a successful operation.
func (s *Service) clearAttempts(ip, username string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.attempts, "ip:"+ip)
	delete(s.attempts, "user:"+strings.ToLower(username))
}

var ErrCurrentPassword = errors.New("current password is incorrect")
var ErrPasswordRateLimit = errors.New("too many attempts; try again later")
var ErrPasswordSession = errors.New("session expired; sign in again")

// ChangePassword verifies the current password and session under a user lock,
// updates the hash, and revokes all other sessions in the same transaction.
func (s *Service) ChangePassword(ctx context.Context, user User, token, currentPassword, newPassword, ip string) error {
	if err := ValidatePassword(newPassword); err != nil {
		return err
	}
	rateName := "password-change:" + user.Username
	rateIP := "password-change:" + ip
	if !s.allowed(rateIP, rateName) {
		return ErrPasswordRateLimit
	}
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var stored string
	var enabled bool
	err = tx.QueryRow(ctx, `SELECT password_hash,enabled FROM users WHERE id=$1 FOR UPDATE`, user.ID).Scan(&stored, &enabled)
	if errors.Is(err, pgx.ErrNoRows) || !enabled && err == nil {
		return ErrPasswordSession
	}
	if err != nil {
		return err
	}
	var sessionExists bool
	err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM sessions WHERE token_hash=$1 AND user_id=$2 AND expires_at>now())`, hash(token), user.ID).Scan(&sessionExists)
	if err != nil {
		return err
	}
	if !sessionExists {
		return ErrPasswordSession
	}
	if len(currentPassword) > 72 || bcrypt.CompareHashAndPassword([]byte(stored), []byte(currentPassword)) != nil {
		return ErrCurrentPassword
	}
	newHash, err := bcrypt.GenerateFromPassword([]byte(newPassword), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `UPDATE users SET password_hash=$1 WHERE id=$2`, string(newHash), user.ID); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `DELETE FROM sessions WHERE user_id=$1 AND token_hash<>$2`, user.ID, hash(token)); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `INSERT INTO audit_logs(actor_id,action,entity_type,entity_id) VALUES($1,'change_password','user',$1)`, user.ID); err != nil {
		return err
	}
	if err = tx.Commit(ctx); err != nil {
		return err
	}
	s.clearAttempts(rateIP, rateName)
	return nil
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
