package main

import "testing"

func TestServerConfig(t *testing.T) {
	tests := []struct {
		name string
		env  map[string]string
		ok   bool
	}{
		{"safe defaults", map[string]string{}, true},
		{"local development HTTP", map[string]string{"COOKIE_SECURE": "false"}, true},
		{"invalid secure value", map[string]string{"COOKIE_SECURE": "no"}, false},
		{"unknown environment", map[string]string{"PUMPFLOW_ENV": "prod"}, false},
		{"production rejects insecure cookies", map[string]string{"PUMPFLOW_ENV": "production", "COOKIE_SECURE": "false", "TRUSTED_PROXY_CIDRS": "127.0.0.1/32"}, false},
		{"production needs trusted proxy", map[string]string{"PUMPFLOW_ENV": "production"}, false},
		{"production refuses public cleartext listener", map[string]string{"PUMPFLOW_ENV": "production", "LISTEN_ADDR": "0.0.0.0:8080", "TRUSTED_PROXY_CIDRS": "127.0.0.1/32"}, false},
		{"production behind local HTTPS proxy", map[string]string{"PUMPFLOW_ENV": "production", "LISTEN_ADDR": "127.0.0.1:8080", "TRUSTED_PROXY_CIDRS": "127.0.0.1/32,::1/128"}, true},
		{"invalid proxy", map[string]string{"TRUSTED_PROXY_CIDRS": "bad"}, false},
		{"invalid listener", map[string]string{"LISTEN_ADDR": "not-a-host-port"}, false},
		{"invalid port", map[string]string{"LISTEN_ADDR": "127.0.0.1:99999"}, false},
		{"unsafe proxy trust", map[string]string{"PUMPFLOW_ENV": "production", "TRUSTED_PROXY_CIDRS": "0.0.0.0/0"}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := loadServerConfig(func(k string) string { return tc.env[k] })
			if (err == nil) != tc.ok {
				t.Fatalf("config error %v, want ok %v", err, tc.ok)
			}
		})
	}
}

func TestDatabasePoolConfig(t *testing.T) {
	env := map[string]string{}
	get := func(k string) string { return env[k] }
	cfg, err := loadDatabaseConfig("postgres:///pumpflow", get)
	if err != nil || cfg.MaxConns != 10 {
		t.Fatalf("default pool: %v", err)
	}
	env["PUMPFLOW_DB_MAX_CONNS"] = "20"
	cfg, err = loadDatabaseConfig("postgres:///pumpflow", get)
	if err != nil || cfg.MaxConns != 20 {
		t.Fatalf("configured pool: %v", err)
	}
	for _, bad := range []string{"0", "101", "invalid"} {
		env["PUMPFLOW_DB_MAX_CONNS"] = bad
		if _, err = loadDatabaseConfig("postgres:///pumpflow", get); err == nil {
			t.Fatalf("accepted invalid max %q", bad)
		}
	}
}
