package main

import (
	"errors"
	"net"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"

	"pumpflow/internal/auth"
)

type serverConfig struct {
	Environment    string
	ListenAddr     string
	SecureCookies  bool
	TrustedProxies []*net.IPNet
}

// Production runs behind a trusted local HTTPS reverse proxy. Development may
// use local HTTP explicitly, but secure cookies remain the default.
func loadServerConfig(getenv func(string) string) (serverConfig, error) {
	cfg := serverConfig{Environment: strings.TrimSpace(getenv("PUMPFLOW_ENV")), ListenAddr: strings.TrimSpace(getenv("LISTEN_ADDR")), SecureCookies: true}
	if cfg.Environment == "" {
		cfg.Environment = "development"
	}
	if cfg.Environment != "development" && cfg.Environment != "production" {
		return cfg, errors.New("PUMPFLOW_ENV must be development or production")
	}
	switch strings.TrimSpace(getenv("COOKIE_SECURE")) {
	case "", "true":
	case "false":
		cfg.SecureCookies = false
	default:
		return cfg, errors.New("COOKIE_SECURE must be true or false")
	}
	if cfg.ListenAddr == "" {
		cfg.ListenAddr = "127.0.0.1:8080"
	}
	host, port, err := net.SplitHostPort(cfg.ListenAddr)
	if err != nil || port == "" {
		return cfg, errors.New("LISTEN_ADDR must contain a host and numeric port")
	}
	portNumber, portErr := strconv.Atoi(port)
	if portErr != nil || portNumber < 1 || portNumber > 65535 {
		return cfg, errors.New("LISTEN_ADDR must contain a valid numeric port")
	}
	cfg.TrustedProxies, err = auth.ParseTrustedProxies(getenv("TRUSTED_PROXY_CIDRS"))
	if err != nil {
		return cfg, err
	}
	if cfg.Environment == "production" {
		if !cfg.SecureCookies {
			return cfg, errors.New("production requires COOKIE_SECURE=true")
		}
		address := net.ParseIP(host)
		if host != "localhost" && (address == nil || !address.IsLoopback()) {
			return cfg, errors.New("production LISTEN_ADDR must use a loopback address behind an HTTPS proxy")
		}
		if len(cfg.TrustedProxies) == 0 {
			return cfg, errors.New("production requires explicitly configured TRUSTED_PROXY_CIDRS")
		}
		loopbackTrusted := false
		for _, network := range cfg.TrustedProxies {
			ones, _ := network.Mask.Size()
			if ones == 0 {
				return cfg, errors.New("production must not trust all proxy addresses")
			}
			if network.Contains(net.ParseIP("127.0.0.1")) || network.Contains(net.ParseIP("::1")) {
				loopbackTrusted = true
			}
		}
		if !loopbackTrusted {
			return cfg, errors.New("production trusted proxies must include the local HTTPS proxy")
		}

	}
	return cfg, nil
}

// loadDatabaseConfig applies an explicit connection cap so a large VM does not
// exhaust PostgreSQL's connection limit. The value can be tuned per deployment.
func loadDatabaseConfig(url string, getenv func(string) string) (*pgxpool.Config, error) {
	if url == "" {
		return nil, errors.New("DATABASE_URL is required")
	}
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, errors.New("DATABASE_URL is invalid")
	}
	maxConnections := 10
	if value := strings.TrimSpace(getenv("PUMPFLOW_DB_MAX_CONNS")); value != "" {
		maxConnections, err = strconv.Atoi(value)
		if err != nil || maxConnections < 1 || maxConnections > 100 {
			return nil, errors.New("PUMPFLOW_DB_MAX_CONNS must be between 1 and 100")
		}
	}
	cfg.MaxConns = int32(maxConnections)
	if cfg.MinConns > cfg.MaxConns {
		return nil, errors.New("database minimum connections must not exceed the maximum")
	}
	return cfg, nil
}
