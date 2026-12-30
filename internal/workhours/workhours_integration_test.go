package workhours

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestReportClipsSessionsToPeriodAndCountsEachOnce(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("set TEST_DATABASE_URL to run PostgreSQL integration tests")
	}
	ctx := context.Background()
	base, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	schema := fmt.Sprintf("pumpflow_hours_test_%d", time.Now().UnixNano())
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
	_, err = db.Exec(ctx, `CREATE TABLE users(id bigint PRIMARY KEY,username text,name text,role text,enabled boolean);
 CREATE TABLE shift_assignments(id bigint PRIMARY KEY,shift_id bigint);
 CREATE TABLE attendance_sessions(id bigint PRIMARY KEY,user_id bigint,check_in_at timestamptz,check_out_at timestamptz,assignment_id bigint);
 CREATE TABLE nozzle_sessions(id bigint PRIMARY KEY,attendance_id bigint);
 INSERT INTO users VALUES(1,'alice','Alice','staff',true),(2,'bob','Bob','staff',false),(3,'admin','Admin','admin',true);
 INSERT INTO shift_assignments VALUES(1,10),(2,20);
 INSERT INTO attendance_sessions VALUES
 (1,1,'2026-12-28 23:00+05:30','2026-12-29 02:00+05:30',1),
 (2,1,'2026-12-29 23:00+05:30','2026-12-30 01:00+05:30',2),
 (3,1,'2026-12-30 02:00+05:30',NULL,NULL),
 (4,2,'2026-12-31 23:00+05:30','2027-01-01 02:00+05:30',1);
 INSERT INTO nozzle_sessions VALUES(1,2),(2,2);`)
	if err != nil {
		t.Fatal(err)
	}
	asOf, err := time.Parse(time.RFC3339, "2026-12-30T04:30:00+05:30")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		kind, day string
		seconds   int64
		ongoing   bool
	}{
		{"day", "2026-12-29", 10800, false}, {"day", "2026-12-30", 12600, true},
		{"week", "2026-12-30", 27000, true}, {"month", "2026-12-30", 27000, true},
		{"day", "2027-01-01", 0, false},
	} {
		t.Run(tc.kind+tc.day, func(t *testing.T) {
			period, err := Bounds(tc.kind, tc.day, asOf)
			if err != nil {
				t.Fatal(err)
			}
			report, err := (Service{DB: db}).Report(ctx, period, asOf, 0)
			if err != nil {
				t.Fatal(err)
			}
			got := map[string]StaffTotal{}
			for _, row := range report.Staff {
				got[row.Username] = row
			}
			if len(got) != 2 || got["alice"].Seconds != tc.seconds || got["alice"].Ongoing != tc.ongoing || got["bob"].Seconds != 0 {
				t.Fatalf("unexpected totals: %+v", report.Staff)
			}
		})
	}
	later, err := time.Parse(time.RFC3339, "2027-01-01T03:00:00+05:30")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		kind, day string
		seconds   int64
	}{{"month", "2026-12-15", 3600}, {"day", "2027-01-01", 7200}} {
		period, err := Bounds(tc.kind, tc.day, later)
		if err != nil {
			t.Fatal(err)
		}
		report, err := (Service{DB: db}).Report(ctx, period, later, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range report.Staff {
			if row.Username == "bob" && row.Seconds != tc.seconds {
				t.Fatalf("%s: Bob got %d seconds, want %d", tc.day, row.Seconds, tc.seconds)
			}
		}
	}

	period, err := Bounds("week", "2026-12-30", asOf)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		id, seconds int64
		active      bool
	}{{10, 10800, false}, {20, 7200, false}, {-1, 9000, true}, {999, 0, false}} {
		report, err := (Service{DB: db}).Report(ctx, period, asOf, tc.id)
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range report.Staff {
			if row.Username == "alice" && (row.Seconds != tc.seconds || row.Ongoing != tc.active) {
				t.Fatalf("shift %d: got %+v", tc.id, row)
			}
		}
	}

}
