package db

import (
	"context"
	"fmt"
	"github.com/jackc/pgx/v5/pgxpool"
	"os"
	"sync"
	"testing"
	"time"
)

func TestMigrateConcurrentAndChecksum(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("set TEST_DATABASE_URL to run PostgreSQL integration tests")
	}
	ctx := context.Background()
	base, e := pgxpool.New(ctx, url)
	if e != nil {
		t.Fatal(e)
	}
	schema := fmt.Sprintf("pumpflow_migration_test_%d", time.Now().UnixNano())
	if _, e = base.Exec(ctx, "CREATE SCHEMA "+schema); e != nil {
		t.Fatal(e)
	}
	cfg, e := pgxpool.ParseConfig(url)
	if e != nil {
		t.Fatal(e)
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	db, e := pgxpool.NewWithConfig(ctx, cfg)
	if e != nil {
		t.Fatal(e)
	}
	defer func() { db.Close(); base.Exec(ctx, "DROP SCHEMA "+schema+" CASCADE"); base.Close() }()
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); errs <- Migrate(ctx, db) }()
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		if e != nil {
			t.Fatal(e)
		}
	}
	var count int
	if e = db.QueryRow(ctx, "SELECT count(*) FROM schema_migrations").Scan(&count); e != nil || count != 3 {
		t.Fatalf("migration count %d: %v", count, e)
	}
	if e = Verify(ctx, db); e != nil {
		t.Fatal(e)
	}
	if _, e = db.Exec(ctx, "UPDATE schema_migrations SET checksum='modified'"); e != nil {
		t.Fatal(e)
	}
	if e = Migrate(ctx, db); e == nil {
		t.Fatal("modified applied migration accepted")
	}
	if e = Verify(ctx, db); e == nil {
		t.Fatal("modified schema accepted for serving")
	}
}

func TestUpgradeKeepsExistingAndActiveSessions(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("set TEST_DATABASE_URL to run PostgreSQL integration tests")
	}
	ctx := context.Background()
	base, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	schema := fmt.Sprintf("pumpflow_upgrade_test_%d", time.Now().UnixNano())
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
	migrations, err := loadMigrations()
	if err != nil || len(migrations) < 2 {
		t.Fatalf("load migrations: %v", err)
	}
	if _, err = db.Exec(ctx, string(migrations[0].sql)); err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(ctx, `CREATE TABLE schema_migrations(version integer PRIMARY KEY,name text NOT NULL,checksum text NOT NULL,applied_at timestamptz NOT NULL DEFAULT now());
 INSERT INTO users(username,password_hash,name,role) VALUES ('alice','x','Alice','staff'),('bob','x','Bob','staff');
 INSERT INTO products(name) VALUES ('Diesel');
 INSERT INTO nozzles(identifier,name,product_id,initial_ml,current_ml) VALUES ('D1','D1',1,0,1000),('D2','D2',1,0,0);
 INSERT INTO attendance_sessions(user_id,check_in_at,check_out_at) VALUES (1,now()-interval '2 hours',now()-interval '1 hour'),(2,now(),NULL);
 INSERT INTO nozzle_sessions(attendance_id,nozzle_id,product_id,submitted_opening_ml,effective_opening_ml,submitted_closing_ml,effective_closing_ml,closed_at) VALUES (1,1,1,0,0,1000,1000,now());
 INSERT INTO nozzle_sessions(attendance_id,nozzle_id,product_id,submitted_opening_ml,effective_opening_ml) VALUES(2,2,1,0,0);`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(ctx, "INSERT INTO schema_migrations(version,name,checksum) VALUES($1,$2,$3)", migrations[0].version, migrations[0].name, migrations[0].checksum); err != nil {
		t.Fatal(err)
	}
	if err = Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	var count int
	err = db.QueryRow(ctx, `SELECT count(*) FROM nozzle_sessions WHERE test_ml=0 AND price_paise_per_litre IS NULL`).Scan(&count)
	if err != nil || count != 2 {
		t.Fatalf("existing and active sessions: %d %v", count, err)
	}
	var active bool
	if err = db.QueryRow(ctx, `SELECT check_out_at IS NULL FROM attendance_sessions WHERE id=2`).Scan(&active); err != nil || !active {
		t.Fatalf("active session not preserved: %v %v", active, err)
	}
}
