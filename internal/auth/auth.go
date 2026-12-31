package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strings"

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
}

func random() (string, error) {
	b := make([]byte, 32)
	if _, e := rand.Read(b); e != nil {
		return "", e
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}
func hash(s string) []byte { v := sha256.Sum256([]byte(s)); return v[:] }
func (s *Service) Login(ctx context.Context, w http.ResponseWriter, ip, username, password string) (User, error) {
	var u User
	if len(username) > 100 || len(password) > 72 {
		return u, ErrInvalidCredentials
	}
	ticket, allowed, e := s.reserveAttempt(ctx, "login", ip, username)
	if e != nil {
		return u, e
	}
	if !allowed {
		return u, ErrLoginRateLimit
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
		return User{}, ErrInvalidCredentials
	}
	if e != nil {
		return User{}, e
	}
	if bcrypt.CompareHashAndPassword([]byte(account.PasswordHash), []byte(password)) != nil || !account.Enabled {
		return User{}, ErrInvalidCredentials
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
	if err := s.releaseAttempt(ctx, ticket); err != nil {
		slog.Warn("could not release successful login rate limit", "error", err)
	}
	http.SetCookie(w, &http.Cookie{Name: "pumpflow_session", Value: token, Path: "/", MaxAge: 43200, HttpOnly: true, Secure: s.Secure, SameSite: http.SameSiteStrictMode})
	http.SetCookie(w, &http.Cookie{Name: "pumpflow_csrf", Value: csrf, Path: "/", MaxAge: 43200, Secure: s.Secure, SameSite: http.SameSiteStrictMode})
	return u, nil
}

var ErrAuthUnavailable = errors.New("authentication is temporarily unavailable")
var ErrInvalidCredentials = errors.New("invalid credentials")
var ErrLoginRateLimit = errors.New("too many login attempts; try again later")

var ErrCurrentPassword = errors.New("current password is incorrect")
var ErrPasswordRateLimit = errors.New("too many attempts; try again later")
var ErrPasswordSession = errors.New("session expired; sign in again")

// ChangePassword verifies the current password and session under a user lock,
// updates the hash, and revokes all other sessions in the same transaction.
func (s *Service) ChangePassword(ctx context.Context, user User, token, currentPassword, newPassword, ip string) error {
	if err := ValidatePassword(newPassword); err != nil {
		return err
	}
	ticket, allowed, err := s.reserveAttempt(ctx, "password-change", ip, user.Username)
	if err != nil {
		return err
	}
	if !allowed {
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
	if err := s.releaseAttempt(ctx, ticket); err != nil {
		slog.Warn("could not release successful password-change rate limit", "error", err)
	}
	return nil
}
func (s *Service) Authenticate(ctx context.Context, r *http.Request) (User, error) {
	var u User
	c, e := r.Cookie("pumpflow_session")
	if e != nil {
		return u, errors.New("authentication required")
	}
	account, e := dbgen.New(s.DB).GetSessionUser(ctx, hash(c.Value))
	if errors.Is(e, pgx.ErrNoRows) {
		return User{}, errors.New("authentication required")
	}
	if e != nil {
		slog.Error("session lookup failed", "error", e)
		return User{}, ErrAuthUnavailable
	}
	u = User{ID: account.ID, Username: account.Username, Name: account.Name, Role: account.Role}
	if r.Method != "GET" && r.Method != "HEAD" {
		csrf := r.Header.Get("X-CSRF-Token")
		if csrf == "" {
			return User{}, errors.New("CSRF token required")
		}
		ok, err := dbgen.New(s.DB).SessionCSRFMatches(ctx, dbgen.SessionCSRFMatchesParams{TokenHash: hash(c.Value), CsrfHash: hash(csrf)})
		e = err
		if e != nil {
			slog.Error("session CSRF lookup failed", "error", e)
			return User{}, ErrAuthUnavailable
		}
		if !ok {
			return User{}, errors.New("invalid CSRF token")
		}
	}
	return u, nil
}
func (s *Service) Logout(ctx context.Context, w http.ResponseWriter, r *http.Request) error {
	c, err := r.Cookie("pumpflow_session")
	if err != nil {
		return err
	}
	if err = dbgen.New(s.DB).DeleteSession(ctx, hash(c.Value)); err != nil {
		return err
	}
	for _, name := range []string{"pumpflow_session", "pumpflow_csrf"} {
		http.SetCookie(w, &http.Cookie{Name: name, Value: "", Path: "/", MaxAge: -1, HttpOnly: name == "pumpflow_session", Secure: s.Secure, SameSite: http.SameSiteStrictMode})
	}
	return nil
}
func ValidatePassword(s string) error {
	if len(s) < 12 || len(s) > 72 || strings.TrimSpace(s) == "" {
		return fmt.Errorf("password must contain 12 to 72 bytes")
	}
	return nil
}
