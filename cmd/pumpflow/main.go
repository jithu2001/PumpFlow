package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"
	"pumpflow/internal/auth"
	"pumpflow/internal/db"
	"pumpflow/internal/dbgen"
	"pumpflow/internal/httpapi"
	"pumpflow/internal/meter"
	"pumpflow/web"
)

func run() error {
	command := "serve"
	if len(os.Args) > 1 {
		command = os.Args[1]
	}
	if command != "serve" && command != "migrate" && command != "bootstrap-admin" {
		return fmt.Errorf("unknown command %q", command)
	}
	var config serverConfig
	if command == "serve" {
		var err error
		config, err = loadServerConfig(os.Getenv)
		if err != nil {
			return err
		}
	}
	databaseConfig, err := loadDatabaseConfig(os.Getenv("DATABASE_URL"), os.Getenv)
	if err != nil {
		return err
	}
	ctx := context.Background()
	pool, e := pgxpool.NewWithConfig(ctx, databaseConfig)
	if e != nil {
		return e
	}
	defer pool.Close()
	pingCtx, cancelPing := context.WithTimeout(ctx, 15*time.Second)
	e = pool.Ping(pingCtx)
	cancelPing()
	if e != nil {
		return fmt.Errorf("database connection failed: %w", e)
	}
	switch command {
	case "migrate":
		return db.Migrate(ctx, pool)
	case "bootstrap-admin":
		if e = db.Verify(ctx, pool); e != nil {
			return e
		}
		return bootstrap(ctx, pool)
	case "serve":
	default:
		return fmt.Errorf("unknown command %q", command)
	}
	if e = db.Verify(ctx, pool); e != nil {
		return e
	}
	if !config.SecureCookies {
		slog.Warn("secure cookies disabled; use only for local development")
	}
	authService := &auth.Service{DB: pool, Secure: config.SecureCookies, TrustedProxies: config.TrustedProxies}
	api := (&httpapi.API{DB: pool, Auth: authService, Meter: meter.Service{DB: pool}}).Routes()
	assets, e := fs.Sub(web.Assets, "dist")
	if e != nil {
		return e
	}
	mux := http.NewServeMux()
	mux.Handle("/api/", api)
	mux.Handle("/", assetHandler(assets))
	server := &http.Server{Addr: config.ListenAddr, Handler: securityHeaders(mux), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 30 * time.Second, IdleTimeout: 60 * time.Second}
	signalCtx, stop := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	go func() {
		ticker := time.NewTicker(time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-signalCtx.Done():
				return
			case <-ticker.C:
				if _, err := pool.Exec(signalCtx, "DELETE FROM sessions WHERE expires_at<now()"); err != nil {
					slog.Error("expired session cleanup failed", "error", err)
				}
				if _, err := pool.Exec(signalCtx, "DELETE FROM auth_rate_limits WHERE window_started < now()-interval '30 minutes'"); err != nil {
					slog.Error("expired authentication rate limit cleanup failed", "error", err)
				}
			}
		}
	}()
	go func() {
		<-signalCtx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		server.Shutdown(shutdownCtx)
	}()
	slog.Info("server started", "address", config.ListenAddr, "environment", config.Environment)
	e = server.ListenAndServe()
	if errors.Is(e, http.ErrServerClosed) {
		return nil
	}
	return e
}

// assetHandler revalidates the entry point while caching fingerprinted assets.
func assetHandler(assets fs.FS) http.Handler {
	files := http.FileServer(http.FS(assets))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			if _, err := fs.Stat(assets, strings.TrimPrefix(r.URL.Path, "/")); err != nil {
				http.NotFound(w, r)
				return
			}
		}
		if r.URL.Path == "/" || r.URL.Path == "/index.html" {
			w.Header().Set("Cache-Control", "no-cache")
		} else if strings.HasPrefix(r.URL.Path, "/assets/") {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		}
		files.ServeHTTP(w, r)
	})
}
func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "same-origin")
		w.Header().Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		w.Header().Set("Cross-Origin-Opener-Policy", "same-origin")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'")
		next.ServeHTTP(w, r)
	})
}
func bootstrap(ctx context.Context, pool *pgxpool.Pool) error {
	name := strings.TrimSpace(os.Getenv("PUMPFLOW_ADMIN_NAME"))
	username := strings.TrimSpace(os.Getenv("PUMPFLOW_ADMIN_USERNAME"))
	password := os.Getenv("PUMPFLOW_ADMIN_PASSWORD")
	if name == "" || len(username) < 3 || len(username) > 100 {
		return errors.New("set PUMPFLOW_ADMIN_NAME and PUMPFLOW_ADMIN_USERNAME")
	}
	if e := auth.ValidatePassword(password); e != nil {
		return e
	}
	hash, e := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if e != nil {
		return e
	}
	tx, e := pool.Begin(ctx)
	if e != nil {
		return e
	}
	defer tx.Rollback(ctx)
	if _, e = tx.Exec(ctx, "SELECT pg_advisory_xact_lock(74290654)"); e != nil {
		return e
	}
	exists, e := dbgen.New(tx).AdminExists(ctx)
	if e != nil {
		return e
	}
	if exists {
		return errors.New("an admin already exists; bootstrap is only available for initial setup")
	}
	var id int64
	if e = tx.QueryRow(ctx, "INSERT INTO users(username,name,password_hash,role) VALUES($1,$2,$3,'admin') RETURNING id", username, name, string(hash)).Scan(&id); e != nil {
		return e
	}
	if _, e = tx.Exec(ctx, "INSERT INTO audit_logs(actor_id,action,entity_type,entity_id) VALUES($1,'bootstrap','user',$1)", id); e != nil {
		return e
	}
	return tx.Commit(ctx)
}
func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, nil)))
	if e := run(); e != nil {
		slog.Error("pumpflow stopped", "error", e)
		os.Exit(1)
	}
}
