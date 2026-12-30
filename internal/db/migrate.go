package db

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"sort"
	"strconv"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"pumpflow/migrations"
)

var migrationName = regexp.MustCompile(`^([0-9]+)_.+\.up\.sql$`)

type migration struct {
	version  int
	name     string
	sql      []byte
	checksum string
}

func loadMigrations() ([]migration, error) {
	names, e := fs.Glob(migrations.Files, "*.up.sql")
	if e != nil {
		return nil, e
	}
	var list []migration
	seen := map[int]bool{}
	for _, name := range names {
		m := migrationName.FindStringSubmatch(name)
		if m == nil {
			return nil, fmt.Errorf("invalid migration filename %q", name)
		}
		version, e := strconv.Atoi(m[1])
		if e != nil || version < 1 || seen[version] {
			return nil, fmt.Errorf("invalid or duplicate migration version in %q", name)
		}
		seen[version] = true
		body, e := migrations.Files.ReadFile(name)
		if e != nil {
			return nil, e
		}
		digest := sha256.Sum256(body)
		list = append(list, migration{version, name, body, hex.EncodeToString(digest[:])})
	}
	if len(list) == 0 {
		return nil, errors.New("no migrations embedded")
	}
	sort.Slice(list, func(i, j int) bool { return list[i].version < list[j].version })
	return list, nil
}

// appliedCount validates that applied migrations are an unchanged prefix of the embedded list.
func appliedCount(ctx context.Context, query interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}, list []migration) (int, error) {
	rows, e := query.Query(ctx, "SELECT version,name,checksum FROM schema_migrations ORDER BY version")
	if e != nil {
		return 0, fmt.Errorf("cannot read migration state; run the migrate command: %w", e)
	}
	defer rows.Close()
	i := 0
	for rows.Next() {
		var version int
		var name, checksum string
		if e = rows.Scan(&version, &name, &checksum); e != nil {
			return 0, e
		}
		if i >= len(list) || version != list[i].version || name != list[i].name || checksum != list[i].checksum {
			return 0, fmt.Errorf("applied migration %d does not match the embedded migration sequence", version)
		}
		i++
	}
	if e = rows.Err(); e != nil {
		return 0, e
	}
	return i, nil
}

// Verify refuses to serve with missing, newer, or modified migration history.
func Verify(ctx context.Context, pool *pgxpool.Pool) error {
	list, e := loadMigrations()
	if e != nil {
		return e
	}
	count, e := appliedCount(ctx, pool, list)
	if e != nil {
		return e
	}
	if count != len(list) {
		return errors.New("database migrations are pending; run the migrate command")
	}
	return nil
}

// Migrate applies embedded up migrations under a transaction-scoped advisory lock.
func Migrate(ctx context.Context, pool *pgxpool.Pool) error {
	list, e := loadMigrations()
	if e != nil {
		return e
	}
	tx, e := pool.Begin(ctx)
	if e != nil {
		return e
	}
	defer tx.Rollback(ctx)
	if _, e = tx.Exec(ctx, "SELECT pg_advisory_xact_lock(74290653)"); e != nil {
		return e
	}
	if _, e = tx.Exec(ctx, "CREATE TABLE IF NOT EXISTS schema_migrations(version integer PRIMARY KEY,name text NOT NULL,checksum text NOT NULL,applied_at timestamptz NOT NULL DEFAULT now())"); e != nil {
		return e
	}
	count, e := appliedCount(ctx, tx, list)
	if e != nil {
		return e
	}
	for _, m := range list[count:] {
		if _, e = tx.Exec(ctx, string(m.sql)); e != nil {
			return fmt.Errorf("migration %s: %w", m.name, e)
		}
		if _, e = tx.Exec(ctx, "INSERT INTO schema_migrations(version,name,checksum) VALUES($1,$2,$3)", m.version, m.name, m.checksum); e != nil {
			return e
		}
	}
	return tx.Commit(ctx)
}
