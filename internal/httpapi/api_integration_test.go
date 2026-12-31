package httpapi

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"
	"pumpflow/internal/auth"
	"pumpflow/internal/meter"
)

func TestAuthenticationAndAuthorization(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("set TEST_DATABASE_URL to run PostgreSQL integration tests")
	}
	ctx := context.Background()
	base, e := pgxpool.New(ctx, url)
	if e != nil {
		t.Fatal(e)
	}
	schema := fmt.Sprintf("pumpflow_api_test_%d", time.Now().UnixNano())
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
	rateMigration, rateErr := os.ReadFile(filepath.Join("..", "..", "migrations", "003_persistent_auth_limits.up.sql"))
	if rateErr != nil {
		t.Fatal(rateErr)
	}
	if _, rateErr = db.Exec(ctx, string(rateMigration)); rateErr != nil {
		t.Fatal(rateErr)
	}
	password, _ := bcrypt.GenerateFromPassword([]byte("correct-horse-battery"), bcrypt.MinCost)
	_, e = db.Exec(ctx, "INSERT INTO users(username,password_hash,name,role) VALUES('worker',$1,'Worker','staff')", string(password))
	if e != nil {
		t.Fatal(e)
	}
	api := (&API{DB: db, Auth: &auth.Service{DB: db}, Meter: meter.Service{DB: db}}).Routes()
	req := httptest.NewRequest("GET", "/api/nozzles", nil)
	rr := httptest.NewRecorder()
	api.ServeHTTP(rr, req)
	if rr.Code != 401 {
		t.Fatalf("anonymous status %d", rr.Code)
	}
	req = httptest.NewRequest("POST", "/api/auth/login", bytes.NewBufferString(`{"username":"worker","password":"correct-horse-battery"}`))
	req.Header.Set("Content-Type", "application/json")
	rr = httptest.NewRecorder()
	api.ServeHTTP(rr, req)
	if rr.Code != 200 {
		t.Fatalf("login status %d: %s", rr.Code, rr.Body.String())
	}
	cookies := rr.Result().Cookies()
	var csrf string
	for _, c := range cookies {
		if c.Name == "pumpflow_csrf" {
			csrf = c.Value
		}
		if c.Name == "pumpflow_session" && !c.HttpOnly {
			t.Fatal("session cookie must be HttpOnly")
		}
	}
	if csrf == "" {
		t.Fatal("missing CSRF cookie")
	}
	request := func(path, token string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", path, bytes.NewBufferString(`{"name":"Petrol"}`))
		r.Header.Set("Content-Type", "application/json")
		if token != "" {
			r.Header.Set("X-CSRF-Token", token)
		}
		for _, c := range cookies {
			r.AddCookie(c)
		}
		w := httptest.NewRecorder()
		api.ServeHTTP(w, r)
		return w
	}
	if w := request("/api/products", ""); w.Code != 401 {
		t.Fatalf("missing CSRF status %d", w.Code)
	}
	if w := request("/api/products", csrf); w.Code != 403 {
		t.Fatalf("staff admin access status %d", w.Code)
	}
	req = httptest.NewRequest(http.MethodGet, "/api/auth/me", nil)
	for _, c := range cookies {
		req.AddCookie(c)
	}
	rr = httptest.NewRecorder()
	api.ServeHTTP(rr, req)
	if rr.Code != 200 {
		t.Fatalf("me status %d", rr.Code)
	}
	_, e = db.Exec(ctx, "UPDATE users SET enabled=false WHERE username='worker'")
	if e != nil {
		t.Fatal(e)
	}
	rr = httptest.NewRecorder()
	api.ServeHTTP(rr, req)
	if rr.Code != 401 {
		t.Fatalf("disabled account status %d", rr.Code)
	}
	_, e = db.Exec(ctx, `INSERT INTO users(username,password_hash,name,role) VALUES('admin',$1,'Admin','admin'),('staffer',$1,'Staffer','staff')`, string(password))
	if e != nil {
		t.Fatal(e)
	}
	_, e = db.Exec(ctx, `INSERT INTO products(name) VALUES('Petrol'),('Diesel'); INSERT INTO nozzles(identifier,name,product_id,initial_ml,current_ml) VALUES('N1','Nozzle',1,0,0); INSERT INTO attendance_sessions(user_id) VALUES (3); INSERT INTO nozzle_sessions(attendance_id,nozzle_id,product_id,submitted_opening_ml,effective_opening_ml) VALUES (1,1,1,0,0)`)
	if e != nil {
		t.Fatal(e)
	}
	loginAdmin := httptest.NewRequest("POST", "/api/auth/login", bytes.NewBufferString(`{"username":"admin","password":"correct-horse-battery"}`))
	loginAdmin.Header.Set("Content-Type", "application/json")
	adminResponse := httptest.NewRecorder()
	api.ServeHTTP(adminResponse, loginAdmin)
	if adminResponse.Code != 200 {
		t.Fatalf("admin login %d", adminResponse.Code)
	}
	adminCookies := adminResponse.Result().Cookies()
	var adminCSRF string
	for _, c := range adminCookies {
		if c.Name == "pumpflow_csrf" {
			adminCSRF = c.Value
		}
	}
	put := func(path, body string) int {
		req := httptest.NewRequest("PUT", path, bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-CSRF-Token", adminCSRF)
		for _, c := range adminCookies {
			req.AddCookie(c)
		}
		out := httptest.NewRecorder()
		api.ServeHTTP(out, req)
		return out.Code
	}
	if code := put("/api/staff/3", `{"username":"staffer","name":"Staffer","enabled":false,"password":""}`); code != 400 {
		t.Fatalf("disabled active staff: %d", code)
	}
	if code := put("/api/nozzles/1", `{"identifier":"N1","name":"Nozzle","product_id":2,"enabled":true}`); code != 400 {
		t.Fatalf("remapped active nozzle: %d", code)
	}
	_, e = db.Exec(ctx, `UPDATE nozzle_sessions SET submitted_closing_ml=0,effective_closing_ml=0,closed_at=now() WHERE id=1; UPDATE attendance_sessions SET check_out_at=now() WHERE id=1`)
	if e != nil {
		t.Fatal(e)
	}
	if code := put("/api/staff/3", `{"username":"staffer","name":"Staffer","enabled":false,"password":""}`); code != 200 {
		t.Fatalf("disable staff %d", code)
	}
	if code := put("/api/nozzles/1", `{"identifier":"N1","name":"Nozzle","product_id":2,"enabled":true}`); code != 200 {
		t.Fatalf("remap nozzle %d", code)
	}
	var previousProduct int
	if e = db.QueryRow(ctx, "SELECT product_id FROM nozzle_sessions WHERE id=1").Scan(&previousProduct); e != nil || previousProduct != 1 {
		t.Fatal("historical product changed")
	}
	var auditCount int
	if e = db.QueryRow(ctx, "SELECT count(*) FROM audit_logs WHERE action='update'").Scan(&auditCount); e != nil || auditCount != 2 {
		t.Fatalf("audit records %d: %v", auditCount, e)
	}
	_, e = db.Exec(ctx, `UPDATE nozzle_sessions SET effective_closing_ml=1250 WHERE id=1; UPDATE attendance_sessions SET check_in_at=(date_trunc('day',now() AT TIME ZONE 'Asia/Kolkata') - interval '1 hour') AT TIME ZONE 'Asia/Kolkata' WHERE id=1`)
	if e != nil {
		t.Fatal(e)
	}
	loc, _ := time.LoadLocation("Asia/Kolkata")
	day := time.Now().In(loc).AddDate(0, 0, -1).Format("2006-01-02")
	req = httptest.NewRequest("GET", "/api/analytics?from="+day+"&to="+day, nil)
	for _, c := range adminCookies {
		req.AddCookie(c)
	}
	rr = httptest.NewRecorder()
	api.ServeHTTP(rr, req)
	if rr.Code != 200 {
		t.Fatalf("analytics status %d: %s", rr.Code, rr.Body.String())
	}
	var analytics struct {
		Range int64 `json:"range_ml"`
	}
	if e = json.Unmarshal(rr.Body.Bytes(), &analytics); e != nil || analytics.Range != 1250 {
		t.Fatalf("sales attributed to start date: %+v %v", analytics, e)
	}
	req = httptest.NewRequest("GET", "/api/reports/sales.csv?group=daily&from="+day+"&to="+day, nil)
	for _, c := range adminCookies {
		req.AddCookie(c)
	}
	rr = httptest.NewRecorder()
	api.ServeHTTP(rr, req)
	if rr.Code != 200 {
		t.Fatalf("sales CSV status %d: %s", rr.Code, rr.Body.String())
	}
	lines, e := csv.NewReader(rr.Body).ReadAll()
	if e != nil || len(lines) != 2 || lines[1][1] != day || lines[1][3] != "1.250" {
		t.Fatalf("sales CSV: %v %v", lines, e)
	}
	if code := put("/api/settings", `{"late_grace_minutes":5}`); code != 200 {
		t.Fatalf("save settings %d", code)
	}
	_, e = db.Exec(ctx, `INSERT INTO shifts(name,start_time,end_time) VALUES('Night','22:00','06:00'); INSERT INTO shift_assignments(user_id,shift_id,starts_at,ends_at) VALUES(3,1,now()-interval '11 hours',now()-interval '3 hours'); INSERT INTO attendance_sessions(user_id,assignment_id,check_in_at,check_out_at) VALUES(3,1,now()-interval '11 hours'+interval '3 minutes',now()-interval '7 hours'),(3,1,now()-interval '7 hours',now()-interval '1 hour'); INSERT INTO nozzle_sessions(attendance_id,nozzle_id,product_id,submitted_opening_ml,effective_opening_ml,submitted_closing_ml,effective_closing_ml,closed_at) VALUES(2,1,1,0,0,1000,1000,now()-interval '7 hours'),(3,1,1,1000,1000,2000,2000,now()-interval '1 hour')`)
	if e != nil {
		t.Fatal(e)
	}
	history := func() []struct {
		ID       int64  `json:"attendance_id"`
		Late     *int64 `json:"late_seconds"`
		Overtime *int64 `json:"overtime_seconds"`
	} {
		req := httptest.NewRequest("GET", "/api/history?user_id=3", nil)
		for _, c := range adminCookies {
			req.AddCookie(c)
		}
		w := httptest.NewRecorder()
		api.ServeHTTP(w, req)
		if w.Code != 200 {
			t.Fatalf("history status %d: %s", w.Code, w.Body.String())
		}
		var h []struct {
			ID       int64  `json:"attendance_id"`
			Late     *int64 `json:"late_seconds"`
			Overtime *int64 `json:"overtime_seconds"`
		}
		if e = json.Unmarshal(w.Body.Bytes(), &h); e != nil {
			t.Fatal(e)
		}
		return h
	}
	h := history()
	if len(h) < 2 || h[0].ID != 3 || h[0].Late != nil || h[0].Overtime == nil || *h[0].Overtime != 7020 || h[1].Late == nil || *h[1].Late != 0 {
		t.Fatalf("split-shift overtime/grace: %+v", h)
	}
	_, e = db.Exec(ctx, "UPDATE attendance_sessions SET check_in_at=check_in_at+interval '5 minutes' WHERE id=2")
	if e != nil {
		t.Fatal(e)
	}
	h = history()
	if h[1].Late == nil || *h[1].Late != 480 {
		t.Fatalf("late arrival should show full delay: %+v", h[1])
	}
	_, e = db.Exec(ctx, `INSERT INTO nozzles(identifier,name,product_id,initial_ml,current_ml) VALUES('N2','Nozzle 2',1,0,0); INSERT INTO nozzle_sessions(attendance_id,nozzle_id,product_id,submitted_opening_ml,effective_opening_ml,submitted_closing_ml,effective_closing_ml,closed_at) VALUES(3,2,1,0,0,1000,1000,now()-interval '1 hour')`)
	if e != nil {
		t.Fatal(e)
	}
	today := time.Now().In(loc).Format("2006-01-02")
	req = httptest.NewRequest("GET", "/api/performance?from="+day+"&to="+today, nil)
	for _, c := range adminCookies {
		req.AddCookie(c)
	}
	rr = httptest.NewRecorder()
	api.ServeHTTP(rr, req)
	if rr.Code != 200 {
		t.Fatalf("performance status %d: %s", rr.Code, rr.Body.String())
	}
	var performance performanceReport
	if e = json.Unmarshal(rr.Body.Bytes(), &performance); e != nil || len(performance.Employees) != 1 {
		t.Fatalf("performance rows %+v: %v", performance, e)
	}
	var seconds int64
	e = db.QueryRow(ctx, `SELECT sum(extract(epoch from (check_out_at-check_in_at)))::bigint FROM attendance_sessions WHERE user_id=3`).Scan(&seconds)
	if e != nil {
		t.Fatal(e)
	}
	p := performance.Employees[0]
	if p.Seconds != seconds || p.Sales != 4250 || p.Due != 1 || p.Completed != 1 || p.Punctual != 0 {
		t.Fatalf("performance double counted time or wrong attendance: %+v, expected seconds %d", p, seconds)
	}
	req = httptest.NewRequest("GET", "/api/reports/performance.csv?from="+day+"&to="+today, nil)
	for _, c := range adminCookies {
		req.AddCookie(c)
	}
	rr = httptest.NewRecorder()
	api.ServeHTTP(rr, req)
	if rr.Code != 200 {
		t.Fatalf("performance CSV status %d: %s", rr.Code, rr.Body.String())
	}
	lines, e = csv.NewReader(rr.Body).ReadAll()
	if e != nil || len(lines) != 2 || lines[1][2] != "4.250" {
		t.Fatalf("performance CSV: %v %v", lines, e)
	}
	getCSV := func(path string) [][]string {
		req := httptest.NewRequest("GET", path, nil)
		for _, c := range adminCookies {
			req.AddCookie(c)
		}
		w := httptest.NewRecorder()
		api.ServeHTTP(w, req)
		if w.Code != 200 {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
		}
		rows, e := csv.NewReader(w.Body).ReadAll()
		if e != nil {
			t.Fatal(e)
		}
		return rows
	}
	attendanceRows := getCSV("/api/reports/attendance.csv?from=" + day + "&to=" + today)
	if len(attendanceRows) != 4 {
		t.Fatalf("attendance CSV has %d rows", len(attendanceRows))
	}
	readingRows := getCSV("/api/reports/readings.csv")
	if len(readingRows) != 5 {
		t.Fatalf("reading CSV has %d rows", len(readingRows))
	}
	_, e = db.Exec(ctx, `INSERT INTO meter_corrections(admin_id,nozzle_id,session_id,original_closing_ml,previous_closing_ml,corrected_closing_ml,previous_sales_ml,corrected_sales_ml,reason) VALUES (2,1,1,0,0,1250,0,1250,'=unsafe')`)
	if e != nil {
		t.Fatal(e)
	}
	correctionRows := getCSV("/api/reports/corrections.csv")
	if len(correctionRows) != 2 || correctionRows[1][15] != "'=unsafe" {
		t.Fatalf("correction CSV %v", correctionRows)
	}
	_, e = db.Exec(ctx, `INSERT INTO shift_assignments(user_id,shift_id,starts_at,ends_at) VALUES(3,1,now()+interval '10 days',now()+interval '10 days 8 hours')`)
	if e != nil {
		t.Fatal(e)
	}
	cancel := func(id string) int {
		req := httptest.NewRequest("POST", "/api/assignments/"+id+"/cancel", nil)
		req.Header.Set("X-CSRF-Token", adminCSRF)
		for _, c := range adminCookies {
			req.AddCookie(c)
		}
		w := httptest.NewRecorder()
		api.ServeHTTP(w, req)
		return w.Code
	}
	if code := cancel("1"); code != 400 {
		t.Fatalf("cancelled assignment with attendance: %d", code)
	}
	if code := cancel("2"); code != 200 {
		t.Fatalf("cancel unused assignment: %d", code)
	}
	_, e = db.Exec(ctx, `INSERT INTO shift_assignments(user_id,shift_id,starts_at,ends_at) SELECT user_id,shift_id,starts_at,ends_at FROM shift_assignments WHERE id=2`)
	if e != nil {
		t.Fatalf("reassign cancelled shift: %v", e)
	}
	future := time.Now().In(loc).AddDate(0, 0, 10).Format("2006-01-02")
	req = httptest.NewRequest("GET", "/api/assignments?from="+future+"&to="+future, nil)
	for _, c := range adminCookies {
		req.AddCookie(c)
	}
	rr = httptest.NewRecorder()
	api.ServeHTTP(rr, req)
	var scheduled []struct {
		ID int64 `json:"id"`
	}
	if rr.Code != 200 {
		t.Fatalf("calendar status %d: %s", rr.Code, rr.Body.String())
	}
	if e = json.Unmarshal(rr.Body.Bytes(), &scheduled); e != nil || len(scheduled) != 2 {
		t.Fatalf("calendar range: %+v %v", scheduled, e)
	}
	req = httptest.NewRequest("GET", "/api/history?user_id=3&offset=2", nil)
	for _, c := range adminCookies {
		req.AddCookie(c)
	}
	rr = httptest.NewRecorder()
	api.ServeHTTP(rr, req)
	var older []json.RawMessage
	if rr.Code != 200 || json.Unmarshal(rr.Body.Bytes(), &older) != nil || len(older) != 2 {
		t.Fatalf("history pagination: %d %s", rr.Code, rr.Body.String())
	}
	req = httptest.NewRequest("GET", "/api/history?offset=-1", nil)
	for _, c := range adminCookies {
		req.AddCookie(c)
	}
	rr = httptest.NewRecorder()
	api.ServeHTTP(rr, req)
	if rr.Code != 400 {
		t.Fatalf("negative history offset: %d", rr.Code)
	}
	if code := put("/api/staff/1", `{"username":"worker","name":"Worker","enabled":true,"password":"new-temporary-pass-123"}`); code != 200 {
		t.Fatalf("reset credentials %d", code)
	}
	req = httptest.NewRequest("GET", "/api/auth/me", nil)
	for _, c := range cookies {
		req.AddCookie(c)
	}
	rr = httptest.NewRecorder()
	api.ServeHTTP(rr, req)
	if rr.Code != 401 {
		t.Fatalf("password reset did not revoke old session: %d", rr.Code)
	}
	req = httptest.NewRequest("POST", "/api/auth/login", bytes.NewBufferString(`{"username":"worker","password":"new-temporary-pass-123"}`))
	req.Header.Set("Content-Type", "application/json")
	rr = httptest.NewRecorder()
	api.ServeHTTP(rr, req)
	if rr.Code != 200 {
		t.Fatalf("new credentials failed: %d %s", rr.Code, rr.Body.String())
	}
	_, e = db.Exec(ctx, `INSERT INTO shift_assignments(user_id,shift_id,starts_at,ends_at) VALUES (3,1,now()-interval '20 hours',now()-interval '12 hours'); INSERT INTO attendance_sessions(user_id,assignment_id,check_in_at,check_out_at) VALUES (3,4,now()-interval '20 hours',now()-interval '16 hours'); INSERT INTO nozzle_sessions(attendance_id,nozzle_id,product_id,submitted_opening_ml,effective_opening_ml,submitted_closing_ml,effective_closing_ml,closed_at) VALUES (4,1,1,0,0,0,0,now()-interval '16 hours')`)
	if e != nil {
		t.Fatal(e)
	}
	req = httptest.NewRequest("GET", "/api/performance?from="+day+"&to="+today, nil)
	for _, c := range adminCookies {
		req.AddCookie(c)
	}
	rr = httptest.NewRecorder()
	api.ServeHTTP(rr, req)
	if rr.Code != 200 {
		t.Fatalf("performance status %d: %s", rr.Code, rr.Body.String())
	}
	if e = json.Unmarshal(rr.Body.Bytes(), &performance); e != nil || len(performance.Employees) != 1 || performance.Employees[0].Due != 2 || performance.Employees[0].Completed != 1 {
		t.Fatalf("partial shift incorrectly completed: %+v %v", performance, e)
	}
}
