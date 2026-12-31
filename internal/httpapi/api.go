package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"
	"pumpflow/internal/auth"
	"pumpflow/internal/meter"
)

type API struct {
	DB    *pgxpool.Pool
	Auth  *auth.Service
	Meter meter.Service
}

func respond(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}
func failure(w http.ResponseWriter, status int, msg string) {
	respond(w, status, map[string]string{"error": msg})
}
func operationFailure(w http.ResponseWriter, e error) {
	var pgError *pgconn.PgError
	if errors.As(e, &pgError) || errors.Is(e, context.DeadlineExceeded) || errors.Is(e, context.Canceled) {
		slog.Error("operation failed", "error", e)
		failure(w, 500, "database request failed")
		return
	}
	failure(w, 400, e.Error())
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		failure(w, 415, "application/json required")
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if e := d.Decode(v); e != nil {
		failure(w, 400, "invalid JSON request")
		return false
	}
	if d.Decode(new(any)) != io.EOF {
		failure(w, 400, "invalid JSON request")
		return false
	}
	return true
}

type handler func(http.ResponseWriter, *http.Request, auth.User)

func (a *API) protected(admin bool, fn handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		u, e := a.Auth.Authenticate(r.Context(), r)
		if e != nil {
			if errors.Is(e, auth.ErrAuthUnavailable) {
				failure(w, 503, e.Error())
			} else {
				failure(w, 401, e.Error())
			}
			return
		}
		if admin && u.Role != "admin" {
			failure(w, 403, "administrator access required")
			return
		}
		fn(w, r, u)
	}
}
func (a *API) Routes() http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("GET /api/health", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if e := a.DB.Ping(ctx); e != nil {
			failure(w, 503, "database unavailable")
			return
		}
		respond(w, 200, map[string]string{"status": "ok"})
	})
	m.HandleFunc("POST /api/auth/login", a.login)
	m.HandleFunc("GET /api/auth/me", a.protected(false, func(w http.ResponseWriter, r *http.Request, u auth.User) { respond(w, 200, u) }))
	m.HandleFunc("POST /api/auth/change-password", a.protected(false, a.changePassword))
	m.HandleFunc("POST /api/auth/logout", a.protected(false, func(w http.ResponseWriter, r *http.Request, u auth.User) {
		if err := a.Auth.Logout(r.Context(), w, r); err != nil {
			slog.Error("logout failed", "error", err)
			failure(w, 503, "Sign out could not be completed. Please try again.")
			return
		}
		respond(w, 200, map[string]bool{"ok": true})
	}))
	m.HandleFunc("GET /api/shifts", a.protected(false, a.shiftList))
	m.HandleFunc("PUT /api/shifts/{id}", a.protected(true, a.shiftUpdate))
	m.HandleFunc("POST /api/shifts", a.protected(true, a.shiftCreate))
	m.HandleFunc("GET /api/assignments", a.protected(false, a.assignmentList))
	m.HandleFunc("POST /api/assignments/{id}/cancel", a.protected(true, a.assignmentCancel))
	m.HandleFunc("POST /api/assignments", a.protected(true, a.assignmentCreate))
	m.HandleFunc("GET /api/nozzles/{id}/history", a.protected(true, a.nozzleHistory))
	m.HandleFunc("GET /api/nozzles", a.protected(false, a.nozzles))
	m.HandleFunc("GET /api/products", a.protected(true, a.products))
	m.HandleFunc("PUT /api/products/{id}", a.protected(true, a.productUpdate))
	m.HandleFunc("PUT /api/nozzles/{id}", a.protected(true, a.nozzleUpdate))
	m.HandleFunc("PUT /api/staff/{id}", a.protected(true, a.staffUpdate))
	m.HandleFunc("POST /api/products", a.protected(true, a.createProduct))
	m.HandleFunc("POST /api/nozzles", a.protected(true, a.createNozzle))
	m.HandleFunc("GET /api/staff", a.protected(true, a.staff))
	m.HandleFunc("POST /api/staff", a.protected(true, a.createStaff))
	m.HandleFunc("GET /api/attendance/review", a.protected(true, a.reviewList))
	m.HandleFunc("POST /api/attendance/{id}/review", a.protected(true, a.reviewComplete))
	m.HandleFunc("GET /api/attendance/current", a.protected(false, a.current))
	m.HandleFunc("POST /api/attendance/check-in", a.protected(false, a.checkin))
	m.HandleFunc("POST /api/attendance/opening-review", a.protected(false, a.requestOpeningReview))
	m.HandleFunc("POST /api/attendance/check-out", a.protected(false, a.checkout))
	m.HandleFunc("POST /api/attendance/check-out/preview", a.protected(false, a.checkoutPreview))
	m.HandleFunc("GET /api/work-hours", a.protected(true, a.workHours))
	m.HandleFunc("GET /api/work-hours.csv", a.protected(true, a.workHoursCSV))
	m.HandleFunc("GET /api/performance", a.protected(true, a.performance))
	m.HandleFunc("GET /api/reports/performance.csv", a.protected(true, a.performanceCSV))
	m.HandleFunc("GET /api/reports/attendance.csv", a.protected(true, a.attendanceCSV))
	m.HandleFunc("GET /api/reports/corrections.csv", a.protected(true, a.correctionCSV))
	m.HandleFunc("GET /api/reports/readings.csv", a.protected(true, a.readingsCSV))
	m.HandleFunc("GET /api/reports/sales.csv", a.protected(true, a.salesCSV))
	m.HandleFunc("GET /api/overview", a.protected(true, a.overviewStats))
	m.HandleFunc("GET /api/analytics", a.protected(true, a.analytics))
	m.HandleFunc("GET /api/settings", a.protected(true, a.settingsGet))
	m.HandleFunc("PUT /api/settings", a.protected(true, a.settingsUpdate))
	m.HandleFunc("GET /api/audit", a.protected(true, a.auditList))
	m.HandleFunc("GET /api/corrections", a.protected(true, a.correctionList))
	m.HandleFunc("GET /api/meter-events", a.protected(true, a.eventList))
	m.HandleFunc("POST /api/meter-events", a.protected(true, a.meterEvent))
	m.HandleFunc("POST /api/corrections/preview", a.protected(true, a.preview))
	m.HandleFunc("POST /api/corrections/confirm", a.protected(true, a.correct))
	m.HandleFunc("GET /api/history.csv", a.protected(true, a.historyCSV))
	m.HandleFunc("GET /api/history", a.protected(true, a.history))
	m.HandleFunc("GET /api/notifications", a.protected(false, a.notifications))
	m.HandleFunc("GET /api/notifications/summary", a.protected(true, a.notificationSummary))
	m.HandleFunc("POST /api/notifications/{id}/read", a.protected(true, a.notificationRead))
	m.HandleFunc("POST /api/notifications/read-all", a.protected(true, a.notificationsReadAll))
	return m
}
func (a *API) login(w http.ResponseWriter, r *http.Request) {
	var v struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if !decode(w, r, &v) {
		return
	}
	ip := auth.ClientIP(r, a.Auth.TrustedProxies)
	u, e := a.Auth.Login(r.Context(), w, ip, v.Username, v.Password)
	if e != nil {
		switch {
		case errors.Is(e, auth.ErrInvalidCredentials):
			failure(w, 401, e.Error())
		case errors.Is(e, auth.ErrLoginRateLimit):
			w.Header().Set("Retry-After", "900")
			failure(w, 429, e.Error())
		default:
			slog.Error("login failed", "error", e)
			failure(w, 503, "Sign-in is temporarily unavailable. Please try again.")
		}
		return
	}
	respond(w, 200, u)
}
func (a *API) nozzles(w http.ResponseWriter, r *http.Request, u auth.User) {
	a.jsonQuery(w, r, `SELECT COALESCE(json_agg(CASE WHEN $1::boolean THEN to_jsonb(q) ELSE to_jsonb(q)-'current_ml' END),'[]'::json) FROM (SELECT n.id,n.identifier,n.name,p.name AS product,n.product_id,n.current_ml,n.enabled,CASE WHEN ns.id IS NOT NULL THEN 'in_use' WHEN NOT n.enabled OR NOT p.enabled THEN 'disabled' ELSE 'available' END AS status,usr.name AS employee FROM nozzles n JOIN products p ON p.id=n.product_id LEFT JOIN nozzle_sessions ns ON ns.nozzle_id=n.id AND ns.closed_at IS NULL LEFT JOIN attendance_sessions a ON a.id=ns.attendance_id LEFT JOIN users usr ON usr.id=a.user_id ORDER BY n.identifier) q`, u.Role == "admin")
}
func (a *API) staff(w http.ResponseWriter, r *http.Request, u auth.User) {
	a.jsonQuery(w, r, `SELECT COALESCE(json_agg(row_to_json(q)),'[]'::json) FROM (SELECT u.id,u.username,u.name,u.enabled,EXISTS(SELECT 1 FROM attendance_sessions a WHERE a.user_id=u.id AND a.check_out_at IS NULL) AS on_duty FROM users u WHERE u.role='staff' ORDER BY u.name) q`)
}
func (a *API) products(w http.ResponseWriter, r *http.Request, u auth.User) {
	a.jsonQuery(w, r, `SELECT COALESCE(json_agg(row_to_json(q)),'[]'::json) FROM (SELECT id,name,enabled FROM products ORDER BY name) q`)
}
func (a *API) jsonQuery(w http.ResponseWriter, r *http.Request, query string, args ...any) {
	var data []byte
	if e := a.DB.QueryRow(r.Context(), query, args...).Scan(&data); e != nil {
		slog.Error("query failed", "error", e)
		failure(w, 500, "database request failed")
		return
	}
	respond(w, 200, json.RawMessage(data))
}
func (a *API) createProduct(w http.ResponseWriter, r *http.Request, u auth.User) {
	var v struct {
		Name string `json:"name"`
	}
	if !decode(w, r, &v) {
		return
	}
	v.Name = strings.TrimSpace(v.Name)
	if len(v.Name) == 0 || len(v.Name) > 100 {
		failure(w, 400, "product name is required (up to 100 characters)")
		return
	}
	a.create(w, r, u, "product", `INSERT INTO products(name) VALUES($1) RETURNING id`, v.Name)
}
func (a *API) createNozzle(w http.ResponseWriter, r *http.Request, u auth.User) {
	var v struct {
		Identifier string `json:"identifier"`
		Name       string `json:"name"`
		ProductID  int64  `json:"product_id"`
		Initial    string `json:"initial_litres"`
	}
	if !decode(w, r, &v) {
		return
	}
	v.Name = strings.TrimSpace(v.Name)
	v.Identifier = strings.TrimSpace(v.Identifier)
	reading, e := meter.ParseLitres(v.Initial)
	if e != nil || v.Name == "" || v.Identifier == "" || len(v.Name) > 100 || len(v.Identifier) > 100 || v.ProductID <= 0 {
		failure(w, 400, "valid identifier, name, product and initial reading are required")
		return
	}
	a.create(w, r, u, "nozzle", `INSERT INTO nozzles(identifier,name,product_id,initial_ml,current_ml) SELECT $1,$2,id,$4,$4 FROM products WHERE id=$3 AND enabled RETURNING id`, v.Identifier, v.Name, v.ProductID, reading)
}
func (a *API) createStaff(w http.ResponseWriter, r *http.Request, u auth.User) {
	var v struct {
		Username string `json:"username"`
		Name     string `json:"name"`
		Password string `json:"password"`
	}
	if !decode(w, r, &v) {
		return
	}
	v.Name = strings.TrimSpace(v.Name)
	v.Username = strings.TrimSpace(v.Username)
	if len(v.Username) < 3 || len(v.Username) > 100 || len(v.Name) == 0 || len(v.Name) > 100 {
		failure(w, 400, "valid username and name are required")
		return
	}
	if e := auth.ValidatePassword(v.Password); e != nil {
		failure(w, 400, e.Error())
		return
	}
	password, e := bcrypt.GenerateFromPassword([]byte(v.Password), bcrypt.DefaultCost)
	if e != nil {
		failure(w, 500, "cannot create account")
		return
	}
	a.create(w, r, u, "staff", `INSERT INTO users(username,name,password_hash,role) VALUES($1,$2,$3,'staff') RETURNING id`, v.Username, v.Name, string(password))
}
func (a *API) create(w http.ResponseWriter, r *http.Request, u auth.User, kind, query string, args ...any) {
	tx, e := a.DB.Begin(r.Context())
	if e != nil {
		failure(w, 500, "database request failed")
		return
	}
	defer tx.Rollback(r.Context())
	var id int64
	e = tx.QueryRow(r.Context(), query, args...).Scan(&id)
	if e != nil {
		if !errors.Is(e, pgx.ErrNoRows) {
			slog.Warn("creation rejected", "entity", kind, "error", e)
		}
		failure(w, 400, "could not create "+kind+"; check for duplicate or invalid values")
		return
	}
	_, e = tx.Exec(r.Context(), "INSERT INTO audit_logs(actor_id,action,entity_type,entity_id) VALUES($1,'create',$2,$3)", u.ID, kind, id)
	if e == nil {
		e = tx.Commit(r.Context())
	}
	if e != nil {
		failure(w, 500, "database request failed")
		return
	}
	respond(w, 201, map[string]int64{"id": id})
}
func (a *API) current(w http.ResponseWriter, r *http.Request, u auth.User) {
	a.jsonQuery(w, r, `SELECT COALESCE((SELECT json_build_object('id',a.id,'check_in_at',a.check_in_at,'nozzles',COALESCE((SELECT json_agg(CASE WHEN $2::boolean THEN jsonb_build_object('id',n.id,'identifier',n.identifier,'product_id',ns.product_id,'product',p.name,'effective_opening_ml',ns.effective_opening_ml) ELSE jsonb_build_object('id',n.id,'identifier',n.identifier,'product_id',ns.product_id,'product',p.name) END ORDER BY n.id) FROM nozzle_sessions ns JOIN nozzles n ON n.id=ns.nozzle_id JOIN products p ON p.id=ns.product_id WHERE ns.attendance_id=a.id),'[]'::json)) FROM attendance_sessions a WHERE a.user_id=$1 AND a.check_out_at IS NULL),'null'::json)`, u.ID, u.Role == "admin")
}
func (a *API) checkin(w http.ResponseWriter, r *http.Request, u auth.User) {
	var v meter.CheckIn
	if !decode(w, r, &v) {
		return
	}
	res, e := a.Meter.CheckIn(r.Context(), u.ID, r.Header.Get("Idempotency-Key"), v)
	if e != nil {
		var mismatch *meter.OpeningMismatchError
		if errors.As(e, &mismatch) {
			respond(w, 400, map[string]any{"error": mismatch.Error(), "code": "opening_mismatch", "nozzle_id": mismatch.NozzleID})
			return
		}
		operationFailure(w, e)
		return
	}
	respond(w, 200, res)
}
func (a *API) checkout(w http.ResponseWriter, r *http.Request, u auth.User) {
	var v meter.CheckOut
	if !decode(w, r, &v) {
		return
	}
	res, e := a.Meter.CheckOut(r.Context(), u.ID, r.Header.Get("Idempotency-Key"), v)
	if e != nil {
		operationFailure(w, e)
		return
	}
	respond(w, 200, res)
}
func (a *API) checkoutPreview(w http.ResponseWriter, r *http.Request, u auth.User) {
	var v meter.CheckOut
	if !decode(w, r, &v) {
		return
	}
	res, err := a.Meter.PreviewCheckout(r.Context(), u.ID, v)
	if err != nil {
		operationFailure(w, err)
		return
	}
	respond(w, 200, res)
}
func (a *API) meterEvent(w http.ResponseWriter, r *http.Request, u auth.User) {
	var v meter.MeterEvent
	if !decode(w, r, &v) {
		return
	}
	result, e := a.Meter.RecordEvent(r.Context(), u.ID, r.Header.Get("Idempotency-Key"), v)
	if e != nil {
		operationFailure(w, e)
		return
	}
	respond(w, 200, map[string]int64{"event_id": result.AttendanceID})
}
func (a *API) preview(w http.ResponseWriter, r *http.Request, u auth.User) {
	var v meter.Correction
	if !decode(w, r, &v) {
		return
	}
	res, e := a.Meter.PreviewCorrection(r.Context(), v)
	if e != nil {
		operationFailure(w, e)
		return
	}
	respond(w, 200, res)
}
func (a *API) correct(w http.ResponseWriter, r *http.Request, u auth.User) {
	var v meter.Correction
	if !decode(w, r, &v) {
		return
	}
	res, e := a.Meter.Correct(r.Context(), u.ID, r.Header.Get("Idempotency-Key"), v)
	if e != nil {
		operationFailure(w, e)
		return
	}
	respond(w, 200, res)
}
func readOffset(r *http.Request) (int64, error) {
	raw := r.URL.Query().Get("offset")
	if raw == "" {
		return 0, nil
	}
	offset, e := strconv.ParseInt(raw, 10, 64)
	if e != nil || offset < 0 || offset > 10000000 {
		return 0, errors.New("invalid offset")
	}
	return offset, nil
}
func (a *API) history(w http.ResponseWriter, r *http.Request, u auth.User) {
	user := u.ID
	if u.Role == "admin" && r.URL.Query().Get("user_id") != "" {
		id, e := strconv.ParseInt(r.URL.Query().Get("user_id"), 10, 64)
		if e != nil || id <= 0 {
			failure(w, 400, "invalid user ID")
			return
		}
		user = id
	}
	offset, e := readOffset(r)
	if e != nil {
		failure(w, 400, e.Error())
		return
	}
	a.jsonQuery(w, r, `SELECT COALESCE(json_agg(row_to_json(q)),'[]'::json) FROM (SELECT a.id AS attendance_id,a.check_in_at,a.check_out_at,s.name AS shift,CASE WHEN a.check_out_at IS NOT NULL THEN extract(epoch from (a.check_out_at-a.check_in_at))::bigint END AS worked_seconds,CASE WHEN sa.id IS NOT NULL AND prev.session_count=0 THEN CASE WHEN a.check_in_at > sa.starts_at + COALESCE((SELECT (value #>> '{}')::integer FROM settings WHERE key='late_grace_minutes'),0) * interval '1 minute' THEN greatest(0,extract(epoch from (a.check_in_at-sa.starts_at)))::bigint ELSE 0 END END AS late_seconds,CASE WHEN sa.id IS NOT NULL AND a.check_out_at IS NOT NULL THEN (greatest(0,prev.worked_seconds+extract(epoch from (a.check_out_at-a.check_in_at))-extract(epoch from (sa.ends_at-sa.starts_at)))-greatest(0,prev.worked_seconds-extract(epoch from (sa.ends_at-sa.starts_at))))::bigint END AS overtime_seconds,n.identifier,p.name AS product,ns.id AS nozzle_session_id,ns.submitted_opening_ml,ns.submitted_closing_ml,ns.effective_opening_ml,ns.effective_closing_ml,ns.test_ml,ns.price_paise_per_litre,CASE WHEN ns.closed_at IS NOT NULL THEN ns.effective_closing_ml-ns.effective_opening_ml-ns.test_ml END AS sales_ml FROM attendance_sessions a LEFT JOIN shift_assignments sa ON sa.id=a.assignment_id LEFT JOIN shifts s ON s.id=sa.shift_id LEFT JOIN LATERAL (SELECT count(*) AS session_count,COALESCE(sum(extract(epoch from (prior.check_out_at-prior.check_in_at))) FILTER (WHERE prior.check_out_at IS NOT NULL),0) AS worked_seconds FROM attendance_sessions prior WHERE prior.assignment_id=sa.id AND prior.id<a.id) prev ON true JOIN nozzle_sessions ns ON ns.attendance_id=a.id JOIN nozzles n ON n.id=ns.nozzle_id JOIN products p ON p.id=ns.product_id WHERE a.user_id=$1 ORDER BY a.id DESC, n.id LIMIT 500 OFFSET $2) q`, user, offset)
}
func (a *API) notifications(w http.ResponseWriter, r *http.Request, u auth.User) {
	// Older correction notifications include the effective reading in their text.
	// Redact it in staff responses without changing the stored notification history.
	a.jsonQuery(w, r, `SELECT COALESCE(json_agg(row_to_json(q)),'[]'::json) FROM (SELECT id,CASE WHEN $2::boolean AND message LIKE 'An administrator corrected the opening reading for nozzle %. Your effective opening reading is now %' THEN split_part(message,'. Your effective opening reading is now ',1) || '. Please contact an administrator for details.' ELSE message END AS message,created_at,read_at FROM notifications WHERE user_id=$1 ORDER BY id DESC LIMIT 100) q`, u.ID, u.Role == "staff")
}
