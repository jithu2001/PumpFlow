package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"
	"pumpflow/internal/auth"
	"pumpflow/internal/meter"
)

type testSession struct {
	cookies []*http.Cookie
	csrf    string
}

func TestStaffCannotSeeMeterReadings(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("set TEST_DATABASE_URL to run PostgreSQL integration tests")
	}
	ctx := context.Background()
	base, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	schema := fmt.Sprintf("pumpflow_visibility_test_%d", time.Now().UnixNano())
	if _, err = base.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		base.Close()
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
	t.Cleanup(func() { db.Close(); base.Exec(ctx, "DROP SCHEMA "+schema+" CASCADE"); base.Close() })
	migration, err := os.ReadFile(filepath.Join("..", "..", "migrations", "001_initial.up.sql"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(ctx, string(migration)); err != nil {
		t.Fatal(err)
	}
	extra, migrationErr := os.ReadFile(filepath.Join("..", "..", "migrations", "002_checkout_test_litres.up.sql"))
	if migrationErr != nil {
		t.Fatal(migrationErr)
	}
	if _, migrationErr = db.Exec(ctx, string(extra)); migrationErr != nil {
		t.Fatal(migrationErr)
	}
	rateMigration, rateErr := os.ReadFile(filepath.Join("..", "..", "migrations", "003_persistent_auth_limits.up.sql"))
	if rateErr != nil {
		t.Fatal(rateErr)
	}
	if _, rateErr = db.Exec(ctx, string(rateMigration)); rateErr != nil {
		t.Fatal(rateErr)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte("test-password-123"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(ctx, `INSERT INTO users(username,password_hash,name,role) VALUES ('worker',$1,'Worker','staff'),('admin',$1,'Admin','admin'),('trainee',$1,'Trainee','staff'),('incoming',$1,'Incoming','staff'),('admin2',$1,'Second Admin','admin')`, string(hash))
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(ctx, `
 INSERT INTO products(name) VALUES ('Petrol');
 INSERT INTO nozzles(identifier,name,product_id,initial_ml,current_ml) VALUES
 ('N1','Available nozzle',1,123456,123456),('N2','Staff nozzle',1,100000,111222),('N3','Admin nozzle',1,50000,50000);
 INSERT INTO attendance_sessions(user_id,check_in_at,check_out_at) VALUES (1,now()-interval '2 hours',now()-interval '1 hour');
 INSERT INTO attendance_sessions(user_id,check_in_at) VALUES (1,now()-interval '30 minutes'),(2,now()-interval '30 minutes');
 INSERT INTO nozzle_sessions(attendance_id,nozzle_id,product_id,submitted_opening_ml,effective_opening_ml,submitted_closing_ml,effective_closing_ml,opened_at,closed_at) VALUES (1,2,1,100000,100000,111222,111222,now()-interval '2 hours',now()-interval '1 hour');
 INSERT INTO nozzle_sessions(attendance_id,nozzle_id,product_id,submitted_opening_ml,effective_opening_ml,opened_at) VALUES (2,2,1,111222,111222,now()-interval '30 minutes'),(3,3,1,50000,50000,now()-interval '30 minutes');
 INSERT INTO notifications(user_id,message) VALUES (1,'An administrator corrected the opening reading for nozzle N2. Your effective opening reading is now 111.222 L.');`)
	if err != nil {
		t.Fatal(err)
	}
	api := (&API{DB: db, Auth: &auth.Service{DB: db}, Meter: meter.Service{DB: db}}).Routes()
	login := func(username string) testSession {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/api/auth/login", bytes.NewBufferString(fmt.Sprintf(`{"username":%q,"password":"test-password-123"}`, username)))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		api.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("login %s: %d %s", username, rec.Code, rec.Body.String())
		}
		session := testSession{cookies: rec.Result().Cookies()}
		for _, cookie := range session.cookies {
			if cookie.Name == "pumpflow_csrf" {
				session.csrf = cookie.Value
			}
		}
		if session.csrf == "" {
			t.Fatal("missing CSRF cookie")
		}
		return session
	}
	call := func(session testSession, method, path, body, key string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-CSRF-Token", session.csrf)
		if key != "" {
			req.Header.Set("Idempotency-Key", key)
		}
		for _, cookie := range session.cookies {
			req.AddCookie(cookie)
		}
		rec := httptest.NewRecorder()
		api.ServeHTTP(rec, req)
		return rec
	}
	staff := login("worker")
	admin := login("admin")
	trainee := login("trainee")
	incoming := login("incoming")
	secondAdmin := login("admin2")

	// Every privileged operation must reject both anonymous users and staff,
	// regardless of whether the submitted body or target ID is valid.
	adminOnly := []struct{ method, path string }{
		{"PUT", "/api/shifts/1"}, {"POST", "/api/shifts"},
		{"POST", "/api/assignments/1/cancel"}, {"POST", "/api/assignments"},
		{"GET", "/api/nozzles/1/history"}, {"GET", "/api/products"},
		{"PUT", "/api/products/1"}, {"PUT", "/api/nozzles/1"}, {"PUT", "/api/staff/1"},
		{"POST", "/api/products"}, {"POST", "/api/nozzles"}, {"GET", "/api/staff"}, {"POST", "/api/staff"},
		{"GET", "/api/attendance/review"}, {"POST", "/api/attendance/1/review"},
		{"GET", "/api/work-hours"}, {"GET", "/api/work-hours.csv"}, {"GET", "/api/performance"},
		{"GET", "/api/reports/performance.csv"}, {"GET", "/api/reports/attendance.csv"},
		{"GET", "/api/reports/corrections.csv"}, {"GET", "/api/reports/readings.csv"}, {"GET", "/api/reports/sales.csv"},
		{"GET", "/api/overview"}, {"GET", "/api/analytics"}, {"GET", "/api/settings"}, {"PUT", "/api/settings"},
		{"GET", "/api/audit"}, {"GET", "/api/corrections"}, {"GET", "/api/meter-events"},
		{"POST", "/api/meter-events"}, {"POST", "/api/corrections/preview"}, {"POST", "/api/corrections/confirm"},
		{"GET", "/api/history.csv"}, {"GET", "/api/history"}, {"GET", "/api/notifications/summary"},
		{"POST", "/api/notifications/1/read"}, {"POST", "/api/notifications/read-all"},
	}
	for _, route := range adminOnly {
		if rec := call(testSession{}, route.method, route.path, `{}`, ""); rec.Code != http.StatusUnauthorized {
			t.Errorf("anonymous %s %s: got %d, want 401", route.method, route.path, rec.Code)
		}
		if rec := call(staff, route.method, route.path, `{}`, ""); rec.Code != http.StatusForbidden {
			t.Errorf("staff %s %s: got %d, want 403", route.method, route.path, rec.Code)
		}
	}

	staffNozzles := call(staff, http.MethodGet, "/api/nozzles", "", "")
	if staffNozzles.Code != http.StatusOK {
		t.Fatalf("staff nozzles: %d %s", staffNozzles.Code, staffNozzles.Body.String())
	}
	var staffItems []map[string]any
	if err = json.Unmarshal(staffNozzles.Body.Bytes(), &staffItems); err != nil {
		t.Fatal(err)
	}
	if len(staffItems) != 3 {
		t.Fatalf("nozzle count %d", len(staffItems))
	}
	for _, item := range staffItems {
		if _, ok := item["current_ml"]; ok {
			t.Fatalf("staff nozzle response exposes reading: %v", item)
		}
	}
	adminNozzles := call(admin, http.MethodGet, "/api/nozzles", "", "")
	var adminItems []map[string]any
	if adminNozzles.Code != http.StatusOK || json.Unmarshal(adminNozzles.Body.Bytes(), &adminItems) != nil || len(adminItems) != 3 || adminItems[0]["current_ml"] != float64(123456) {
		t.Fatalf("admin nozzle readings unavailable: %d %s", adminNozzles.Code, adminNozzles.Body.String())
	}

	staffCurrent := call(staff, http.MethodGet, "/api/attendance/current", "", "")
	var current struct {
		Nozzles []map[string]any `json:"nozzles"`
	}
	if staffCurrent.Code != http.StatusOK || json.Unmarshal(staffCurrent.Body.Bytes(), &current) != nil || len(current.Nozzles) != 1 {
		t.Fatalf("staff current: %d %s", staffCurrent.Code, staffCurrent.Body.String())
	}
	if _, ok := current.Nozzles[0]["effective_opening_ml"]; ok {
		t.Fatalf("staff current exposes opening reading: %v", current.Nozzles[0])
	}
	if current.Nozzles[0]["identifier"] != "N2" {
		t.Fatalf("assigned nozzle missing: %v", current.Nozzles[0])
	}
	adminCurrent := call(admin, http.MethodGet, "/api/attendance/current", "", "")
	if adminCurrent.Code != http.StatusOK || json.Unmarshal(adminCurrent.Body.Bytes(), &current) != nil || len(current.Nozzles) != 1 || current.Nozzles[0]["effective_opening_ml"] != float64(50000) {
		t.Fatalf("admin current opening unavailable: %d %s", adminCurrent.Code, adminCurrent.Body.String())
	}
	for _, path := range []string{"/api/history", "/api/history.csv", "/api/nozzles/2/history", "/api/reports/readings.csv", "/api/work-hours", "/api/work-hours.csv"} {
		rec := call(staff, http.MethodGet, path, "", "")
		if rec.Code != http.StatusForbidden {
			t.Fatalf("staff access to %s: %d", path, rec.Code)
		}
	}
	for _, path := range []string{"/api/history?user_id=1", "/api/history.csv?user_id=1"} {
		rec := call(admin, http.MethodGet, path, "", "")
		if rec.Code != http.StatusOK {
			t.Fatalf("admin access to %s: %d %s", path, rec.Code, rec.Body.String())
		}
	}
	for _, path := range []string{"/api/work-hours?period=day", "/api/work-hours.csv?period=month"} {
		rec := call(admin, http.MethodGet, path, "", "")
		if rec.Code != http.StatusOK {
			t.Fatalf("admin work hours %s: %d %s", path, rec.Code, rec.Body.String())
		}
	}
	_, err = db.Exec(ctx, `INSERT INTO shifts(name,start_time,end_time) VALUES('Test shift','08:00','16:00');
 INSERT INTO shift_assignments(user_id,shift_id,starts_at,ends_at) VALUES(1,1,'2024-01-02 08:00+05:30','2024-01-02 16:00+05:30');
 INSERT INTO attendance_sessions(user_id,assignment_id,check_in_at,check_out_at) VALUES(1,1,'2024-01-02 08:00+05:30','2024-01-02 09:00+05:30');`)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		filter  string
		seconds float64
	}{{"1", 3600}, {"unassigned", 0}} {
		rec := call(admin, http.MethodGet, "/api/work-hours?period=day&date=2024-01-02&shift_id="+tc.filter, "", "")
		var data struct {
			Shift string `json:"shift"`
			Staff []struct {
				Username string  `json:"username"`
				Seconds  float64 `json:"total_seconds"`
			} `json:"staff"`
		}
		if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &data) != nil || data.Shift != tc.filter {
			t.Fatalf("filter %s: %d %s", tc.filter, rec.Code, rec.Body.String())
		}
		var found bool
		for _, row := range data.Staff {
			if row.Username == "worker" {
				found = true
				if row.Seconds != tc.seconds {
					t.Fatalf("filter %s seconds: %v", tc.filter, row.Seconds)
				}
			}
		}
		if !found {
			t.Fatal("worker missing from hours report")
		}
		export := call(admin, http.MethodGet, "/api/work-hours.csv?period=day&date=2024-01-02&shift_id="+tc.filter, "", "")
		if export.Code != 200 || !strings.Contains(export.Body.String(), ","+tc.filter+",") {
			t.Fatalf("filtered CSV: %d %s", export.Code, export.Body.String())
		}
	}
	if rec := call(admin, http.MethodGet, "/api/work-hours?shift_id=-1", "", ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid shift filter: %d", rec.Code)
	}
	legacy := call(staff, http.MethodGet, "/api/notifications", "", "")
	if legacy.Code != http.StatusOK || strings.Contains(legacy.Body.String(), "111.222") || !strings.Contains(legacy.Body.String(), "N2") {
		t.Fatalf("legacy notification not safely redacted: %d %s", legacy.Code, legacy.Body.String())
	}

	wrong := call(trainee, http.MethodPost, "/api/attendance/check-in", `{"readings":[{"nozzle_id":1,"litres":"123.455"}]}`, "incorrect-opening")
	if wrong.Code != http.StatusBadRequest || !strings.Contains(wrong.Body.String(), "N1") || strings.Contains(wrong.Body.String(), "123.456") || strings.Contains(wrong.Body.String(), "123456") {
		t.Fatalf("opening validation leaked reading: %d %s", wrong.Code, wrong.Body.String())
	}
	checkin := call(trainee, http.MethodPost, "/api/attendance/check-in", `{"readings":[{"nozzle_id":1,"litres":"123.456"}]}`, "valid-opening")
	if checkin.Code != http.StatusOK {
		t.Fatalf("check-in: %d %s", checkin.Code, checkin.Body.String())
	}
	payload := `{"readings":[{"nozzle_id":1,"litres":"124.000"}],"tests":[{"nozzle_id":1,"litres":"0.100"}],"prices":[{"product_id":1,"price":"100.00"}]}`
	checkoutPreview := call(trainee, http.MethodPost, "/api/attendance/check-out/preview", payload, "preview-test")
	var calculation struct {
		PreviewToken string `json:"preview_token"`
		Products     []struct {
			SalesML int64 `json:"sales_ml"`
			Amount  int64 `json:"amount_paise"`
		} `json:"products"`
	}
	if checkoutPreview.Code != 200 || json.Unmarshal(checkoutPreview.Body.Bytes(), &calculation) != nil || len(calculation.Products) != 1 || calculation.Products[0].SalesML != 444 || calculation.Products[0].Amount != 4440 || strings.Contains(checkoutPreview.Body.String(), "123456") {
		t.Fatalf("staff checkout preview: %d %s", checkoutPreview.Code, checkoutPreview.Body.String())
	}
	payload = strings.TrimSuffix(payload, "}") + `,"preview_token":"` + calculation.PreviewToken + `"}`
	checkout := call(trainee, http.MethodPost, "/api/attendance/check-out", payload, "valid-checkout")
	if checkout.Code != http.StatusOK {
		t.Fatalf("checkout: %d %s", checkout.Code, checkout.Body.String())
	}
	historyAfter := call(admin, http.MethodGet, "/api/history?user_id=3", "", "")
	var rowsAfter []struct {
		Sales int64 `json:"sales_ml"`
		Test  int64 `json:"test_ml"`
		Price int64 `json:"price_paise_per_litre"`
	}
	if historyAfter.Code != 200 || json.Unmarshal(historyAfter.Body.Bytes(), &rowsAfter) != nil || len(rowsAfter) != 1 || rowsAfter[0].Sales != 444 || rowsAfter[0].Test != 100 || rowsAfter[0].Price != 10000 {
		t.Fatalf("history net sales: %d %s", historyAfter.Code, historyAfter.Body.String())
	}
	var today string
	if err = db.QueryRow(ctx, `SELECT to_char(now() AT TIME ZONE 'Asia/Kolkata','YYYY-MM-DD')`).Scan(&today); err != nil {
		t.Fatal(err)
	}
	analytics := call(admin, http.MethodGet, "/api/analytics?from="+today+"&to="+today+"&user_id=3", "", "")
	var totals struct {
		Range int64 `json:"range_ml"`
	}
	if analytics.Code != 200 || json.Unmarshal(analytics.Body.Bytes(), &totals) != nil || totals.Range != 444 {
		t.Fatalf("analytics net sales: %d %s", analytics.Code, analytics.Body.String())
	}
	export := call(admin, http.MethodGet, "/api/history.csv?user_id=3", "", "")
	if export.Code != 200 || !strings.Contains(export.Body.String(), "0.444,0.100,100.00") {
		t.Fatalf("history CSV: %d %s", export.Code, export.Body.String())
	}

	// A different opening is reported to a manager; it must not silently change sales.
	mismatch := call(incoming, http.MethodPost, "/api/attendance/check-in", `{"readings":[{"nozzle_id":1,"litres":"125.000"}]}`, "incoming-mismatch")
	var mismatchData struct {
		Code     string `json:"code"`
		NozzleID int64  `json:"nozzle_id"`
	}
	if mismatch.Code != 400 || json.Unmarshal(mismatch.Body.Bytes(), &mismatchData) != nil || mismatchData.Code != "opening_mismatch" || mismatchData.NozzleID != 1 || strings.Contains(mismatch.Body.String(), "124.000") {
		t.Fatalf("mismatch response: %d %s", mismatch.Code, mismatch.Body.String())
	}
	request := call(incoming, http.MethodPost, "/api/attendance/opening-review", `{"nozzle_id":1,"litres":"125.000"}`, "review-request")
	if request.Code != 200 {
		t.Fatalf("request manager review: %d %s", request.Code, request.Body.String())
	}
	// A lost response can be retried without sending duplicate notifications.
	retryReview := call(incoming, http.MethodPost, "/api/attendance/opening-review", `{"nozzle_id":1,"litres":"125.000"}`, "review-request")
	if retryReview.Code != 200 {
		t.Fatalf("review retry: %d %s", retryReview.Code, retryReview.Body.String())
	}
	changedReview := call(incoming, http.MethodPost, "/api/attendance/opening-review", `{"nozzle_id":1,"litres":"126.000"}`, "review-request")
	if changedReview.Code != 400 {
		t.Fatalf("reused review key with different reading: %d", changedReview.Code)
	}
	managerNotices := call(admin, http.MethodGet, "/api/notifications", "", "")
	if managerNotices.Code != 200 || !strings.Contains(managerNotices.Body.String(), "Incoming requests") || !strings.Contains(managerNotices.Body.String(), "125.000") {
		t.Fatalf("manager notification: %d %s", managerNotices.Code, managerNotices.Body.String())
	}

	type notificationSummaryResult struct {
		Unread int `json:"unread_count"`
		Items  []struct {
			ID     int64      `json:"id"`
			ReadAt *time.Time `json:"read_at"`
		} `json:"items"`
	}
	getSummary := func(session testSession) notificationSummaryResult {
		t.Helper()
		response := call(session, http.MethodGet, "/api/notifications/summary", "", "")
		var result notificationSummaryResult
		if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &result) != nil {
			t.Fatalf("notification summary: %d %s", response.Code, response.Body.String())
		}
		return result
	}
	firstSummary, secondSummary := getSummary(admin), getSummary(secondAdmin)
	if firstSummary.Unread != 1 || secondSummary.Unread != 1 || len(firstSummary.Items) != 1 || len(secondSummary.Items) != 1 {
		t.Fatalf("initial notifications: %+v %+v", firstSummary, secondSummary)
	}
	if response := call(staff, http.MethodGet, "/api/notifications/summary", "", ""); response.Code != 403 {
		t.Fatalf("staff accessed admin notifications: %d", response.Code)
	}
	if response := call(staff, http.MethodPost, "/api/notifications/read-all", "", ""); response.Code != 403 {
		t.Fatalf("staff marked admin notifications: %d", response.Code)
	}
	otherID := secondSummary.Items[0].ID
	if response := call(admin, http.MethodPost, fmt.Sprintf("/api/notifications/%d/read", otherID), "", ""); response.Code != 404 {
		t.Fatalf("marked another admin notification: %d", response.Code)
	}
	firstID := firstSummary.Items[0].ID
	if response := call(admin, http.MethodPost, fmt.Sprintf("/api/notifications/%d/read", firstID), "", ""); response.Code != 200 {
		t.Fatalf("mark notification: %d %s", response.Code, response.Body.String())
	}
	firstSummary = getSummary(admin)
	secondSummary = getSummary(secondAdmin)
	if firstSummary.Unread != 0 || firstSummary.Items[0].ReadAt == nil || secondSummary.Unread != 1 {
		t.Fatalf("read isolation: %+v %+v", firstSummary, secondSummary)
	}
	_, err = db.Exec(ctx, `INSERT INTO notifications(user_id,message) SELECT 2,'Test notification '||n FROM generate_series(1,101) n`)
	if err != nil {
		t.Fatal(err)
	}
	firstSummary = getSummary(admin)
	if firstSummary.Unread != 101 || len(firstSummary.Items) != 100 || firstSummary.Items[0].ReadAt != nil {
		t.Fatalf("bounded list or unread count: %+v", firstSummary)
	}
	if response := call(admin, http.MethodPost, "/api/notifications/read-all", "", ""); response.Code != 200 {
		t.Fatalf("mark all: %d", response.Code)
	}
	firstSummary = getSummary(admin)
	secondSummary = getSummary(secondAdmin)
	if firstSummary.Unread != 0 || secondSummary.Unread != 1 {
		t.Fatalf("mark all isolation: %+v %+v", firstSummary, secondSummary)
	}
	var stillCurrent int64
	if err = db.QueryRow(ctx, `SELECT current_ml FROM nozzles WHERE id=1`).Scan(&stillCurrent); err != nil || stillCurrent != 124000 {
		t.Fatalf("request changed nozzle: %d %v", stillCurrent, err)
	}
	history := call(admin, http.MethodGet, "/api/nozzles/1/history", "", "")
	var nozzleRows []struct {
		ID       int64  `json:"id"`
		Employee string `json:"employee"`
	}
	if history.Code != 200 || json.Unmarshal(history.Body.Bytes(), &nozzleRows) != nil || len(nozzleRows) != 1 || nozzleRows[0].Employee != "Trainee" {
		t.Fatalf("last nozzle history: %d %s", history.Code, history.Body.String())
	}
	correctionBody := fmt.Sprintf(`{"session_id":%d,"litres":"125.000","reason":"verify opening","confirm_next":false}`, nozzleRows[0].ID)
	forbidden := call(incoming, http.MethodPost, "/api/corrections/preview", correctionBody, "staff-correct")
	if forbidden.Code != http.StatusForbidden {
		t.Fatalf("staff correction status: %d", forbidden.Code)
	}
	correctedPreview := call(admin, http.MethodPost, "/api/corrections/preview", correctionBody, "preview-last")
	var correctionImpact struct {
		PreviousSales  int64  `json:"previous_sales_ml"`
		CorrectedSales int64  `json:"corrected_sales_ml"`
		PreviewToken   string `json:"preview_token"`
	}
	if correctedPreview.Code != 200 || json.Unmarshal(correctedPreview.Body.Bytes(), &correctionImpact) != nil || correctionImpact.PreviousSales != 444 || correctionImpact.CorrectedSales != 1444 {
		t.Fatalf("correction preview: %d %s", correctedPreview.Code, correctedPreview.Body.String())
	}
	confirmation := fmt.Sprintf(`{"session_id":%d,"litres":"125.000","reason":"verify opening","confirm_next":true,"preview_token":%q}`, nozzleRows[0].ID, correctionImpact.PreviewToken)
	corrected := call(admin, http.MethodPost, "/api/corrections/confirm", confirmation, "correct-last-reading")
	if corrected.Code != 200 {
		t.Fatalf("correction confirm: %d %s", corrected.Code, corrected.Body.String())
	}
	analytics = call(admin, http.MethodGet, "/api/analytics?from="+today+"&to="+today+"&user_id=3", "", "")
	if analytics.Code != 200 || json.Unmarshal(analytics.Body.Bytes(), &totals) != nil || totals.Range != 1444 {
		t.Fatalf("updated previous staff sales: %d %s", analytics.Code, analytics.Body.String())
	}
	export = call(admin, http.MethodGet, "/api/history.csv?user_id=3", "", "")
	if export.Code != 200 || !strings.Contains(export.Body.String(), "1.444,0.100,100.00") {
		t.Fatalf("corrected sales CSV: %d %s", export.Code, export.Body.String())
	}
	if err = db.QueryRow(ctx, `SELECT submitted_closing_ml FROM nozzle_sessions WHERE id=$1`, nozzleRows[0].ID).Scan(&stillCurrent); err != nil || stillCurrent != 124000 {
		t.Fatalf("original submission changed: %d %v", stillCurrent, err)
	}
	retryCheckIn := call(incoming, http.MethodPost, "/api/attendance/check-in", `{"readings":[{"nozzle_id":1,"litres":"125.000"}]}`, "incoming-checkin")
	if retryCheckIn.Code != 200 {
		t.Fatalf("check-in after correction: %d %s", retryCheckIn.Code, retryCheckIn.Body.String())
	}

	correction := meter.Correction{SessionID: 1, Litres: "110.222", Reason: "test correction", ConfirmNext: true}
	preview, err := (meter.Service{DB: db}).PreviewCorrection(ctx, correction)
	if err != nil || !preview.NextIsActive {
		t.Fatalf("correction preview: %+v %v", preview, err)
	}
	correction.PreviewToken = preview.PreviewToken
	if _, err = (meter.Service{DB: db}).Correct(ctx, 2, "correction-test", correction); err != nil {
		t.Fatal(err)
	}
	notices := call(staff, http.MethodGet, "/api/notifications", "", "")
	if notices.Code != http.StatusOK || strings.Contains(notices.Body.String(), "110.222") || strings.Contains(notices.Body.String(), "111.222") || !strings.Contains(notices.Body.String(), "N2") {
		t.Fatalf("correction notification leaked a reading: %d %s", notices.Code, notices.Body.String())
	}
	var stored string
	if err = db.QueryRow(ctx, "SELECT message FROM notifications WHERE user_id=1 ORDER BY id DESC LIMIT 1").Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(stored, "110.222") {
		t.Fatalf("new notification stores a meter value: %q", stored)
	}
	adminNozzles = call(admin, http.MethodGet, "/api/nozzles", "", "")
	if adminNozzles.Code != http.StatusOK || json.Unmarshal(adminNozzles.Body.Bytes(), &adminItems) != nil || adminItems[1]["current_ml"] != float64(110222) {
		t.Fatalf("admin corrected reading unavailable: %d %s", adminNozzles.Code, adminNozzles.Body.String())
	}
}
