package meter

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func testDB(t *testing.T) *pgxpool.Pool {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("set TEST_DATABASE_URL to run PostgreSQL integration tests")
	}
	ctx := context.Background()
	base, e := pgxpool.New(ctx, url)
	if e != nil {
		t.Fatal(e)
	}
	schema := fmt.Sprintf("pumpflow_test_%d", time.Now().UnixNano())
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
	sql, e := os.ReadFile(filepath.Join("..", "..", "migrations", "001_initial.up.sql"))
	if e != nil {
		t.Fatal(e)
	}
	if _, e = db.Exec(ctx, string(sql)); e != nil {
		t.Fatal(e)
	}
	extra, migrationErr := os.ReadFile(filepath.Join("..", "..", "migrations", "002_checkout_test_litres.up.sql"))
	if migrationErr != nil {
		t.Fatal(migrationErr)
	}
	if _, migrationErr = db.Exec(ctx, string(extra)); migrationErr != nil {
		t.Fatal(migrationErr)
	}
	t.Cleanup(func() { db.Close(); base.Exec(ctx, "DROP SCHEMA "+schema+" CASCADE"); base.Close() })
	return db
}
func TestHandoverAndCorrections(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	_, e := db.Exec(ctx, `INSERT INTO users(username,password_hash,name,role) VALUES ('alice','x','A','staff'),('bobby','x','B','staff'),('admin','x','Admin','admin'); INSERT INTO products(name) VALUES ('Petrol'); INSERT INTO nozzles(identifier,name,product_id,initial_ml,current_ml) VALUES ('N1','One',1,100000,100000),('N2','Two',1,200000,200000)`)
	if e != nil {
		t.Fatal(e)
	}
	s := Service{db}
	_, e = s.CheckIn(ctx, 1, "invalid-opening", CheckIn{Readings: []Reading{{1, "100"}, {2, "199"}}})
	if e == nil {
		t.Fatal("invalid opening accepted")
	}
	var count int
	db.QueryRow(ctx, "SELECT count(*) FROM attendance_sessions").Scan(&count)
	if count != 0 {
		t.Fatal("partial check-in")
	}
	input := CheckIn{Readings: []Reading{{1, "100"}, {2, "200"}}}
	a, e := s.CheckIn(ctx, 1, "first-check-in", input)
	if e != nil {
		t.Fatal(e)
	}
	again, e := s.CheckIn(ctx, 1, "first-check-in", input)
	if e != nil || again != a {
		t.Fatalf("idempotence: %+v %v", again, e)
	}
	_, e = s.CheckIn(ctx, 2, "occupied-nozzle", CheckIn{Readings: []Reading{{1, "100"}}})
	if e == nil {
		t.Fatal("occupied nozzle accepted")
	}
	_, e = s.CheckOut(ctx, 1, "missing-closing", CheckOut{Readings: []Reading{{1, "101"}}})
	if e == nil {
		t.Fatal("missing reading accepted")
	}
	_, e = s.CheckOut(ctx, 1, "negative-sales", CheckOut{Readings: []Reading{{1, "99"}, {2, "201"}}})
	if e == nil {
		t.Fatal("negative sales accepted")
	}
	_, e = s.CheckOut(ctx, 1, "first-checkout", CheckOut{Readings: []Reading{{1, "110"}, {2, "220"}}})
	if e != nil {
		t.Fatal(e)
	}
	_, e = s.CheckIn(ctx, 2, "second-check-in", CheckIn{Readings: []Reading{{1, "110"}}})
	if e != nil {
		t.Fatal(e)
	}
	c := Correction{SessionID: 1, Litres: "108", Reason: "transcription", ConfirmNext: true}
	impact, e := s.PreviewCorrection(ctx, c)
	if e != nil || impact.NextSessionID == nil || !impact.NextIsActive {
		t.Fatalf("preview: %+v %v", impact, e)
	}
	c.PreviewToken = impact.PreviewToken
	if _, e = s.Correct(ctx, 1, "unauthorized-correction", c); e == nil {
		t.Fatal("staff corrected a reading")
	}
	stale := c
	stale.PreviewToken = "stale"
	if _, e = s.Correct(ctx, 3, "stale-correction", stale); e == nil {
		t.Fatal("stale preview accepted")
	}
	unconfirmed := c
	unconfirmed.ConfirmNext = false
	if _, e = s.Correct(ctx, 3, "unconfirmed-correction", unconfirmed); e == nil {
		t.Fatal("next session changed without confirmation")
	}
	applied, e := s.Correct(ctx, 3, "correction-1", c)
	if e != nil {
		t.Fatal(e)
	}
	replay, e := s.Correct(ctx, 3, "correction-1", c)
	if e != nil || replay.PreviewToken != applied.PreviewToken || replay.CorrectedSalesML != applied.CorrectedSalesML {
		t.Fatalf("correction retry: %+v %v", replay, e)
	}
	var opening int64
	db.QueryRow(ctx, "SELECT effective_opening_ml FROM nozzle_sessions WHERE id=$1", *impact.NextSessionID).Scan(&opening)
	if opening != 108000 {
		t.Fatalf("next opening %d", opening)
	}
	db.QueryRow(ctx, "SELECT current_ml FROM nozzles WHERE id=1").Scan(&opening)
	if opening != 108000 {
		t.Fatalf("confirmed nozzle reading %d", opening)
	}
	db.QueryRow(ctx, "SELECT count(*) FROM notifications WHERE user_id=2").Scan(&count)
	if count != 1 {
		t.Fatal("missing notification")
	}
	var message string
	if e = db.QueryRow(ctx, "SELECT message FROM notifications WHERE user_id=2").Scan(&message); e != nil || !strings.Contains(message, "N1") {
		t.Fatalf("notification does not identify nozzle: %q %v", message, e)
	}
	_, e = s.CheckOut(ctx, 2, "second-checkout", CheckOut{Readings: []Reading{{1, "115"}}})
	if e != nil {
		t.Fatal(e)
	}
	c.Litres = "107"
	impact, e = s.PreviewCorrection(ctx, c)
	if e != nil {
		t.Fatal(e)
	}
	c.PreviewToken = impact.PreviewToken
	_, e = s.Correct(ctx, 3, "correction-2", c)
	if e != nil {
		t.Fatal(e)
	}
	db.QueryRow(ctx, "SELECT count(*) FROM meter_corrections").Scan(&count)
	if count != 2 {
		t.Fatalf("audit history: %d", count)
	}
	db.QueryRow(ctx, "SELECT effective_closing_ml-effective_opening_ml FROM nozzle_sessions WHERE id=$1", *impact.NextSessionID).Scan(&opening)
	if opening != 8000 {
		t.Fatalf("next sales %d", opening)
	}
	bad := c
	bad.Litres = "116"
	if _, e = s.PreviewCorrection(ctx, bad); e == nil {
		t.Fatal("correction made next session negative")
	}
	bad.Litres = "99"
	if _, e = s.PreviewCorrection(ctx, bad); e == nil {
		t.Fatal("correction made original session negative")
	}
	last := Correction{SessionID: 2, Litres: "219", Reason: "correct last reading"}
	lastImpact, e := s.PreviewCorrection(ctx, last)
	if e != nil || lastImpact.NextSessionID != nil {
		t.Fatalf("last correction preview %+v %v", lastImpact, e)
	}
	last.PreviewToken = lastImpact.PreviewToken
	if _, e = s.Correct(ctx, 3, "last-correction", last); e != nil {
		t.Fatal(e)
	}
	db.QueryRow(ctx, "SELECT current_ml FROM nozzles WHERE id=2").Scan(&opening)
	if opening != 219000 {
		t.Fatalf("corrected expected opening %d", opening)
	}
	event := MeterEvent{NozzleID: 1, Type: "replacement", Litres: "0", Reason: "new meter"}
	if _, e = s.RecordEvent(ctx, 1, "unauthorized-event", event); e == nil {
		t.Fatal("staff created a meter event")
	}
	if _, e = s.RecordEvent(ctx, 3, "meter-event-test", event); e != nil {
		t.Fatal(e)
	}
	// Transaction timestamps can be older than commits; ordering must use the session boundary.
	if _, e = db.Exec(ctx, "UPDATE meter_events SET created_at='2000-01-01'"); e != nil {
		t.Fatal(e)
	}
	// A correction before a later reset still updates its immediate same-epoch successor.
	c.Litres = "106"
	p, e := s.PreviewCorrection(ctx, c)
	if e != nil || p.NextSessionID == nil || p.NextEventID != nil {
		t.Fatalf("same-epoch preview %+v %v", p, e)
	}
	c.PreviewToken = p.PreviewToken
	if _, e = s.Correct(ctx, 3, "before-event-correction", c); e != nil {
		t.Fatal(e)
	}
	if _, e = s.CheckIn(ctx, 1, "new-meter-epoch", CheckIn{Readings: []Reading{{1, "0"}}}); e != nil {
		t.Fatal(e)
	}
	// The session immediately before replacement shares a boundary with the event,
	// not the active session on the new meter.
	boundary := Correction{SessionID: *impact.NextSessionID, Litres: "114", Reason: "correct prior meter", ConfirmNext: true}
	p, e = s.PreviewCorrection(ctx, boundary)
	if e != nil || p.NextEventID == nil || p.NextSessionID != nil || p.ExpectedOpeningML != 0 {
		t.Fatalf("event impact %+v %v", p, e)
	}
	boundary.PreviewToken = p.PreviewToken
	if _, e = s.Correct(ctx, 3, "event-boundary-correction", boundary); e != nil {
		t.Fatal(e)
	}
	var original, effective, current, newOpen int64
	if e = db.QueryRow(ctx, `SELECT e.previous_ml,e.effective_previous_ml,n.current_ml,ns.effective_opening_ml FROM meter_events e JOIN nozzles n ON n.id=e.nozzle_id JOIN nozzle_sessions ns ON ns.nozzle_id=n.id AND ns.closed_at IS NULL WHERE e.id=$1`, *p.NextEventID).Scan(&original, &effective, &current, &newOpen); e != nil {
		t.Fatal(e)
	}
	if original != 115000 || effective != 114000 || current != 0 || newOpen != 0 {
		t.Fatalf("reset boundary %d %d %d %d", original, effective, current, newOpen)
	}
	boundary.Litres = "113"
	p, e = s.PreviewCorrection(ctx, boundary)
	if e != nil {
		t.Fatal(e)
	}
	boundary.PreviewToken = p.PreviewToken
	if _, e = s.Correct(ctx, 3, "event-boundary-repeat", boundary); e != nil {
		t.Fatal(e)
	}
	var eventCorrections int
	if e = db.QueryRow(ctx, "SELECT count(*) FROM meter_corrections WHERE next_event_id=$1", *p.NextEventID).Scan(&eventCorrections); e != nil || eventCorrections != 2 {
		t.Fatalf("event boundary audit count %d: %v", eventCorrections, e)
	}
	if _, e = s.RecordEvent(ctx, 3, "active-meter-event", event); e == nil {
		t.Fatal("reset an active meter")
	}
}
func TestConcurrentCheckIn(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	_, e := db.Exec(ctx, `INSERT INTO users(username,password_hash,name,role) VALUES ('alice','x','A','staff'),('bobby','x','B','staff'); INSERT INTO products(name) VALUES ('Petrol'); INSERT INTO nozzles(identifier,name,product_id,initial_ml,current_ml) VALUES ('N1','One',1,0,0)`)
	if e != nil {
		t.Fatal(e)
	}
	s := Service{db}
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for i := int64(1); i <= 2; i++ {
		wg.Add(1)
		go func(id int64) {
			defer wg.Done()
			_, err := s.CheckIn(ctx, id, fmt.Sprintf("concurrent-%d", id), CheckIn{Readings: []Reading{{1, "0"}}})
			results <- err
		}(i)
	}
	wg.Wait()
	close(results)
	ok := 0
	for err := range results {
		if err == nil {
			ok++
		}
	}
	if ok != 1 {
		t.Fatalf("expected one successful check-in, got %d", ok)
	}
}

func TestAutomaticAssignmentAndMidnightReview(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	_, e := db.Exec(ctx, `INSERT INTO users(username,password_hash,name,role) VALUES ('alice','x','Alice','staff'); INSERT INTO products(name) VALUES ('Petrol'); INSERT INTO nozzles(identifier,name,product_id,initial_ml,current_ml) VALUES ('N1','One',1,0,0); INSERT INTO shifts(name,start_time,end_time) VALUES ('Morning','08:00','16:00'); INSERT INTO shift_assignments(user_id,shift_id,starts_at,ends_at) VALUES (1,1,now()+interval '20 minutes',now()+interval '8 hours 20 minutes')`)
	if e != nil {
		t.Fatal(e)
	}
	s := Service{db}
	first, e := s.CheckIn(ctx, 1, "assignment-test", CheckIn{Readings: []Reading{{1, "0"}}})
	if e != nil {
		t.Fatal(e)
	}
	var assignment *int64
	if e = db.QueryRow(ctx, "SELECT assignment_id FROM attendance_sessions WHERE id=$1", first.AttendanceID).Scan(&assignment); e != nil || assignment == nil || *assignment != 1 {
		t.Fatalf("automatic assignment %v: %v", assignment, e)
	}
	_, e = s.CheckOut(ctx, 1, "assignment-checkout", CheckOut{Readings: []Reading{{1, "1"}}})
	if e != nil {
		t.Fatal(e)
	}
	second, e := s.CheckIn(ctx, 1, "unscheduled-test", CheckIn{Readings: []Reading{{1, "1"}}})
	if e != nil {
		t.Fatal(e)
	}
	if e = db.QueryRow(ctx, "SELECT assignment_id FROM attendance_sessions WHERE id=$1", second.AttendanceID).Scan(&assignment); e != nil || assignment != nil {
		t.Fatalf("assignment reused: %v %v", assignment, e)
	}
	_, e = db.Exec(ctx, `UPDATE attendance_sessions SET check_in_at=(date_trunc('day', now() AT TIME ZONE 'Asia/Kolkata') - interval '1 hour') AT TIME ZONE 'Asia/Kolkata' WHERE id=$1`, second.AttendanceID)
	if e != nil {
		t.Fatal(e)
	}
	_, e = s.CheckOut(ctx, 1, "late-checkout-test", CheckOut{Readings: []Reading{{1, "2"}}})
	if e != nil {
		t.Fatal(e)
	}
	var flagged bool
	if e = db.QueryRow(ctx, "SELECT requires_review FROM attendance_sessions WHERE id=$1", second.AttendanceID).Scan(&flagged); e != nil || !flagged {
		t.Fatalf("midnight review flag %v: %v", flagged, e)
	}
}

func TestOngoingAssignmentCanResumeAfterCheckout(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	_, e := db.Exec(ctx, `INSERT INTO users(username,password_hash,name,role) VALUES ('alice','x','Alice','staff'); INSERT INTO products(name) VALUES ('Petrol'); INSERT INTO nozzles(identifier,name,product_id,initial_ml,current_ml) VALUES ('N1','One',1,0,0); INSERT INTO shifts(name,start_time,end_time) VALUES ('Night','22:00','06:00'); INSERT INTO shift_assignments(user_id,shift_id,starts_at,ends_at) VALUES (1,1,now()-interval '2 hours',now()+interval '6 hours')`)
	if e != nil {
		t.Fatal(e)
	}
	s := Service{db}
	first, e := s.CheckIn(ctx, 1, "overnight-first", CheckIn{Readings: []Reading{{1, "0"}}})
	if e != nil {
		t.Fatal(e)
	}
	_, e = s.CheckOut(ctx, 1, "overnight-close", CheckOut{Readings: []Reading{{1, "1"}}})
	if e != nil {
		t.Fatal(e)
	}
	second, e := s.CheckIn(ctx, 1, "overnight-second", CheckIn{Readings: []Reading{{1, "1"}}})
	if e != nil {
		t.Fatal(e)
	}
	var firstShift, secondShift *int64
	if e = db.QueryRow(ctx, "SELECT assignment_id FROM attendance_sessions WHERE id=$1", first.AttendanceID).Scan(&firstShift); e != nil {
		t.Fatal(e)
	}
	if e = db.QueryRow(ctx, "SELECT assignment_id FROM attendance_sessions WHERE id=$1", second.AttendanceID).Scan(&secondShift); e != nil {
		t.Fatal(e)
	}
	if firstShift == nil || secondShift == nil || *firstShift != *secondShift {
		t.Fatalf("overnight assignment lost: %v %v", firstShift, secondShift)
	}
}

func TestCheckInTimestampAfterNozzleLock(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	_, e := db.Exec(ctx, `INSERT INTO users(username,password_hash,name,role) VALUES ('alice','x','Alice','staff'); INSERT INTO products(name) VALUES ('Petrol'); INSERT INTO nozzles(identifier,name,product_id,initial_ml,current_ml) VALUES ('N1','One',1,0,0)`)
	if e != nil {
		t.Fatal(e)
	}
	tx, e := db.Begin(ctx)
	if e != nil {
		t.Fatal(e)
	}
	defer tx.Rollback(ctx)
	if _, e = tx.Exec(ctx, "SELECT id FROM nozzles WHERE id=1 FOR UPDATE"); e != nil {
		t.Fatal(e)
	}
	type result struct {
		value Result
		err   error
	}
	done := make(chan result, 1)
	go func() {
		v, e := (Service{db}).CheckIn(ctx, 1, "wait-for-nozzle", CheckIn{Readings: []Reading{{1, "0"}}})
		done <- result{v, e}
	}()
	deadline := time.Now().Add(5 * time.Second)
	for {
		var waiting bool
		e = db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE wait_event_type='Lock' AND query LIKE 'SELECT n.id,n.identifier,n.product_id%')`).Scan(&waiting)
		if e != nil {
			t.Fatal(e)
		}
		if waiting {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("check-in did not block on the nozzle lock")
		}
		time.Sleep(10 * time.Millisecond)
	}
	var marker time.Time
	if e = db.QueryRow(ctx, "SELECT clock_timestamp()").Scan(&marker); e != nil {
		t.Fatal(e)
	}
	if e = tx.Commit(ctx); e != nil {
		t.Fatal(e)
	}
	res := <-done
	if res.err != nil {
		t.Fatal(res.err)
	}
	var actual time.Time
	if e = db.QueryRow(ctx, "SELECT check_in_at FROM attendance_sessions WHERE id=$1", res.value.AttendanceID).Scan(&actual); e != nil {
		t.Fatal(e)
	}
	if actual.Before(marker) {
		t.Fatalf("check-in recorded before the nozzle lock was released: %s < %s", actual, marker)
	}
	tx2, e := db.Begin(ctx)
	if e != nil {
		t.Fatal(e)
	}
	defer tx2.Rollback(ctx)
	if _, e = tx2.Exec(ctx, "SELECT id FROM nozzles WHERE id=1 FOR UPDATE"); e != nil {
		t.Fatal(e)
	}
	checkout := make(chan error, 1)
	go func() {
		_, e := (Service{db}).CheckOut(ctx, 1, "wait-for-checkout", CheckOut{Readings: []Reading{{1, "1"}}})
		checkout <- e
	}()
	deadline = time.Now().Add(5 * time.Second)
	for {
		var waiting bool
		e = db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE wait_event_type='Lock' AND query LIKE 'SELECT n.id FROM nozzles n JOIN nozzle_sessions%')`).Scan(&waiting)
		if e != nil {
			t.Fatal(e)
		}
		if waiting {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("checkout did not block on the nozzle lock")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if e = db.QueryRow(ctx, "SELECT clock_timestamp()").Scan(&marker); e != nil {
		t.Fatal(e)
	}
	if e = tx2.Commit(ctx); e != nil {
		t.Fatal(e)
	}
	if e = <-checkout; e != nil {
		t.Fatal(e)
	}
	var closed time.Time
	if e = db.QueryRow(ctx, "SELECT a.check_out_at,ns.closed_at FROM attendance_sessions a JOIN nozzle_sessions ns ON ns.attendance_id=a.id WHERE a.id=$1", res.value.AttendanceID).Scan(&actual, &closed); e != nil {
		t.Fatal(e)
	}
	if actual.Before(marker) || !actual.Equal(closed) {
		t.Fatalf("checkout timestamps incorrect: %s %s marker %s", actual, closed, marker)
	}
}

func TestCorrectionRacingCheckoutKeepsBoundaryConsistent(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	_, e := db.Exec(ctx, `INSERT INTO users(username,password_hash,name,role) VALUES ('alice','x','Alice','staff'),('bobby','x','Bob','staff'),('admin','x','Admin','admin'); INSERT INTO products(name) VALUES ('Petrol'); INSERT INTO nozzles(identifier,name,product_id,initial_ml,current_ml) VALUES ('N1','One',1,0,0)`)
	if e != nil {
		t.Fatal(e)
	}
	s := Service{db}
	if _, e = s.CheckIn(ctx, 1, "race-first-in", CheckIn{Readings: []Reading{{1, "0"}}}); e != nil {
		t.Fatal(e)
	}
	if _, e = s.CheckOut(ctx, 1, "race-first-out", CheckOut{Readings: []Reading{{1, "10"}}}); e != nil {
		t.Fatal(e)
	}
	if _, e = s.CheckIn(ctx, 2, "race-second-in", CheckIn{Readings: []Reading{{1, "10"}}}); e != nil {
		t.Fatal(e)
	}
	correction := Correction{SessionID: 1, Litres: "8", Reason: "reading error", ConfirmNext: true}
	preview, e := s.PreviewCorrection(ctx, correction)
	if e != nil {
		t.Fatal(e)
	}
	correction.PreviewToken = preview.PreviewToken
	correctionResult := make(chan error, 1)
	checkoutResult := make(chan error, 1)
	go func() { _, e := s.Correct(ctx, 3, "race-correction", correction); correctionResult <- e }()
	go func() {
		_, e := s.CheckOut(ctx, 2, "race-second-out", CheckOut{Readings: []Reading{{1, "15"}}})
		checkoutResult <- e
	}()
	var ce, oe error
	select {
	case ce = <-correctionResult:
	case <-time.After(5 * time.Second):
		t.Fatal("correction blocked")
	}
	select {
	case oe = <-checkoutResult:
	case <-time.After(5 * time.Second):
		t.Fatal("checkout blocked")
	}
	if oe != nil {
		t.Fatalf("checkout failed: %v", oe)
	}
	if ce != nil && !strings.Contains(ce.Error(), "impact has changed") {
		t.Fatalf("unexpected correction failure: %v", ce)
	}
	var firstClose, nextOpen, nextClose, current int64
	e = db.QueryRow(ctx, `SELECT first.effective_closing_ml,second.effective_opening_ml,second.effective_closing_ml,n.current_ml FROM nozzle_sessions first JOIN nozzle_sessions second ON second.nozzle_id=first.nozzle_id AND second.id>first.id JOIN nozzles n ON n.id=first.nozzle_id WHERE first.id=1`).Scan(&firstClose, &nextOpen, &nextClose, &current)
	if e != nil {
		t.Fatal(e)
	}
	if firstClose != nextOpen || nextClose != 15000 || current != 15000 {
		t.Fatalf("inconsistent chain: %d %d %d %d", firstClose, nextOpen, nextClose, current)
	}
}

func TestCheckoutTestLitresPricesAndCorrections(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	_, err := db.Exec(ctx, `INSERT INTO users(username,password_hash,name,role) VALUES ('alice','x','Alice','staff'),('admin','x','Admin','admin');
 INSERT INTO products(name) VALUES ('Diesel'),('Petrol E20');
 INSERT INTO nozzles(identifier,name,product_id,initial_ml,current_ml) VALUES ('D1','Diesel 1',1,100000,100000),('D2','Diesel 2',1,200000,200000),('P1','Petrol',2,50000,50000)`)
	if err != nil {
		t.Fatal(err)
	}
	svc := Service{db}
	_, err = svc.CheckIn(ctx, 1, "checkout-input", CheckIn{Readings: []Reading{{1, "100"}, {2, "200"}, {3, "50"}}})
	if err != nil {
		t.Fatal(err)
	}
	input := CheckOut{Readings: []Reading{{1, "120"}, {2, "210"}, {3, "60"}}, Tests: []Reading{{1, "5"}, {2, "0.5"}, {3, "1"}}, Prices: []ProductPrice{{1, "95.25"}, {2, "104.10"}}}
	preview, err := svc.PreviewCheckout(ctx, 1, input)
	if err != nil {
		t.Fatal(err)
	}
	if len(preview.Products) != 2 || preview.Products[0].SalesML != 24500 || preview.Products[0].TestML != 5500 || *preview.Products[0].AmountPaise != 233363 || preview.Products[1].SalesML != 9000 || *preview.Products[1].AmountPaise != 93690 {
		t.Fatalf("unexpected product totals: %+v", preview.Products)
	}
	var closed bool
	var reading int64
	if err = db.QueryRow(ctx, `SELECT check_out_at IS NOT NULL FROM attendance_sessions WHERE id=$1`, preview.AttendanceID).Scan(&closed); err != nil || closed {
		t.Fatalf("preview closed session: %v %v", closed, err)
	}
	if err = db.QueryRow(ctx, `SELECT current_ml FROM nozzles WHERE id=1`).Scan(&reading); err != nil || reading != 100000 {
		t.Fatalf("preview changed reading: %d %v", reading, err)
	}
	invalid := input
	invalid.Tests = []Reading{{1, "21"}}
	if _, err = svc.PreviewCheckout(ctx, 1, invalid); err == nil {
		t.Fatal("test litres greater than dispensed accepted")
	}
	invalid = input
	invalid.Prices = []ProductPrice{{1, "1.001"}}
	if _, err = svc.PreviewCheckout(ctx, 1, invalid); err == nil {
		t.Fatal("price with fractional paise accepted")
	}
	invalid = input
	invalid.PreviewToken = preview.PreviewToken
	invalid.Tests = []Reading{{1, "4"}}
	if _, err = svc.CheckOut(ctx, 1, "checkout-stale", invalid); err == nil {
		t.Fatal("stale preview accepted")
	}
	input.PreviewToken = preview.PreviewToken
	result, err := svc.CheckOut(ctx, 1, "checkout-finished", input)
	if err != nil {
		t.Fatal(err)
	}
	retry, err := svc.CheckOut(ctx, 1, "checkout-finished", input)
	if err != nil || retry.AttendanceID != result.AttendanceID || *retry.Products[0].AmountPaise != 233363 {
		t.Fatalf("idempotent retry: %+v %v", retry, err)
	}
	var test, price, sales int64
	if err = db.QueryRow(ctx, `SELECT test_ml,price_paise_per_litre,effective_closing_ml-effective_opening_ml-test_ml FROM nozzle_sessions WHERE nozzle_id=1`).Scan(&test, &price, &sales); err != nil || test != 5000 || price != 9525 || sales != 15000 {
		t.Fatalf("persisted test and price: %d %d %d %v", test, price, sales, err)
	}
	if _, err = svc.PreviewCorrection(ctx, Correction{SessionID: 1, Litres: "104", Reason: "too low"}); err == nil {
		t.Fatal("correction below test litres accepted")
	}
	correction := Correction{SessionID: 1, Litres: "123", Reason: "correct reading"}
	impact, err := svc.PreviewCorrection(ctx, correction)
	if err != nil || impact.PreviousSalesML != 15000 || impact.CorrectedSalesML != 18000 {
		t.Fatalf("net correction preview: %+v %v", impact, err)
	}
	correction.PreviewToken = impact.PreviewToken
	if _, err = svc.Correct(ctx, 2, "correction-test", correction); err != nil {
		t.Fatal(err)
	}
	if err = db.QueryRow(ctx, `SELECT effective_closing_ml-effective_opening_ml-test_ml FROM nozzle_sessions WHERE id=1`).Scan(&sales); err != nil || sales != 18000 {
		t.Fatalf("corrected net sales: %d %v", sales, err)
	}
	if _, err = svc.CheckIn(ctx, 1, "second-session-in", CheckIn{Readings: []Reading{{1, "123"}}}); err != nil {
		t.Fatal(err)
	}
	if _, err = svc.CheckOut(ctx, 1, "second-session-out", CheckOut{Readings: []Reading{{1, "133"}}, Tests: []Reading{{1, "4"}}}); err != nil {
		t.Fatal(err)
	}
	if _, err = svc.PreviewCorrection(ctx, Correction{SessionID: 1, Litres: "130", Reason: "invalid next session"}); err == nil {
		t.Fatal("correction making next net sales negative accepted")
	}
	nextImpact, err := svc.PreviewCorrection(ctx, Correction{SessionID: 1, Litres: "128", Reason: "update boundary"})
	if err != nil || nextImpact.NextPreviousSalesML == nil || *nextImpact.NextPreviousSalesML != 6000 || *nextImpact.NextCorrectedSalesML != 1000 {
		t.Fatalf("next session net correction: %+v %v", nextImpact, err)
	}
}
