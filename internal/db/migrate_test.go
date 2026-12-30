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
	if e = db.QueryRow(ctx, "SELECT count(*) FROM schema_migrations").Scan(&count); e != nil || count != 1 {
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
