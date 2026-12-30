package httpapi

import (
	"encoding/csv"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"pumpflow/internal/auth"
)

func csvText(s string) string {
	trim := strings.TrimLeft(s, " \t\r\n")
	if len(trim) > 0 && strings.ContainsRune("=+-@", rune(trim[0])) {
		return "'" + s
	}
	return s
}
func csvLitres(n *int64) string {
	if n == nil {
		return ""
	}
	return fmt.Sprintf("%d.%03d", *n/1000, *n%1000)
}
func csvPrice(n *int64) string {
	if n == nil {
		return ""
	}
	return fmt.Sprintf("%d.%02d", *n/100, *n%100)
}
func (a *API) historyCSV(w http.ResponseWriter, r *http.Request, u auth.User) {
	user := u.ID
	if u.Role == "admin" && r.URL.Query().Get("user_id") != "" {
		id, e := strconv.ParseInt(r.URL.Query().Get("user_id"), 10, 64)
		if e != nil || id <= 0 {
			failure(w, 400, "invalid user ID")
			return
		}
		user = id
	}
	rows, e := a.DB.Query(r.Context(), `SELECT u.name,a.check_in_at,a.check_out_at,n.identifier,p.name,ns.effective_opening_ml,ns.effective_closing_ml,CASE WHEN ns.closed_at IS NOT NULL THEN ns.effective_closing_ml-ns.effective_opening_ml-ns.test_ml END,ns.test_ml,ns.price_paise_per_litre FROM attendance_sessions a JOIN users u ON u.id=a.user_id JOIN nozzle_sessions ns ON ns.attendance_id=a.id JOIN nozzles n ON n.id=ns.nozzle_id JOIN products p ON p.id=ns.product_id WHERE a.user_id=$1 ORDER BY a.id DESC,n.id`, user)
	if e != nil {
		failure(w, 500, "database request failed")
		return
	}
	defer rows.Close()
	loc, e := time.LoadLocation("Asia/Kolkata")
	if e != nil {
		failure(w, 500, "timezone unavailable")
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="pumpflow-attendance.csv"`)
	w.Header().Set("Cache-Control", "no-store")
	out := csv.NewWriter(w)
	out.Write([]string{"Employee", "Check-in (Asia/Kolkata)", "Checkout (Asia/Kolkata)", "Nozzle", "Product", "Effective opening (L)", "Effective closing (L)", "Confirmed sales (L)", "Test litres (L)", "Price per litre"})
	for rows.Next() {
		var employee, nozzle, product string
		var start time.Time
		var end *time.Time
		var opening, testML int64
		var closing, sales, price *int64
		if e = rows.Scan(&employee, &start, &end, &nozzle, &product, &opening, &closing, &sales, &testML, &price); e != nil {
			break
		}
		endText := ""
		if end != nil {
			endText = end.In(loc).Format(time.RFC3339)
		}
		if e = out.Write([]string{csvText(employee), start.In(loc).Format(time.RFC3339), endText, csvText(nozzle), csvText(product), csvLitres(&opening), csvLitres(closing), csvLitres(sales), csvLitres(&testML), csvPrice(price)}); e != nil {
			break
		}
	}
	out.Flush()
	if e != nil || rows.Err() != nil || out.Error() != nil {
		slog.Error("CSV export failed", "error", e, "row_error", rows.Err(), "write_error", out.Error())
	}
}

func (a *API) salesCSV(w http.ResponseWriter, r *http.Request, u auth.User) {
	loc, e := time.LoadLocation("Asia/Kolkata")
	if e != nil {
		failure(w, 500, "timezone unavailable")
		return
	}
	now := time.Now().In(loc)
	from := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	to := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	if raw := r.URL.Query().Get("from"); raw != "" {
		from, e = time.Parse("2006-01-02", raw)
		if e != nil {
			failure(w, 400, "invalid from date")
			return
		}
	}
	if raw := r.URL.Query().Get("to"); raw != "" {
		to, e = time.Parse("2006-01-02", raw)
		if e != nil {
			failure(w, 400, "invalid to date")
			return
		}
	}
	if from.After(to) {
		failure(w, 400, "invalid date range")
		return
	}
	ids := make([]int64, 4)
	for i, key := range []string{"product_id", "nozzle_id", "user_id", "shift_id"} {
		if raw := r.URL.Query().Get(key); raw != "" {
			ids[i], e = strconv.ParseInt(raw, 10, 64)
			if e != nil || ids[i] <= 0 {
				failure(w, 400, "invalid "+key)
				return
			}
		}
	}
	group := r.URL.Query().Get("group")
	if group == "" {
		group = "daily"
	}
	switch group {
	case "daily", "weekly", "monthly", "product", "employee", "nozzle", "shift":
	default:
		failure(w, 400, "invalid report group")
		return
	}
	rows, e := a.DB.Query(r.Context(), `SELECT CASE $7::text WHEN 'daily' THEN to_char((a.check_in_at AT TIME ZONE 'Asia/Kolkata')::date,'YYYY-MM-DD') WHEN 'weekly' THEN to_char(date_trunc('week',a.check_in_at AT TIME ZONE 'Asia/Kolkata'),'YYYY-MM-DD') WHEN 'monthly' THEN to_char(a.check_in_at AT TIME ZONE 'Asia/Kolkata','YYYY-MM') WHEN 'product' THEN p.name WHEN 'employee' THEN u.name WHEN 'nozzle' THEN n.identifier WHEN 'shift' THEN COALESCE(s.name,'Unscheduled') END AS label, CASE $7::text WHEN 'product' THEN p.id WHEN 'employee' THEN u.id WHEN 'nozzle' THEN n.id WHEN 'shift' THEN COALESCE(s.id,0) ELSE 0 END AS group_id, sum(ns.effective_closing_ml-ns.effective_opening_ml-ns.test_ml)::bigint, count(DISTINCT a.id) FROM nozzle_sessions ns JOIN attendance_sessions a ON a.id=ns.attendance_id JOIN products p ON p.id=ns.product_id JOIN nozzles n ON n.id=ns.nozzle_id JOIN users u ON u.id=a.user_id LEFT JOIN shift_assignments sa ON sa.id=a.assignment_id LEFT JOIN shifts s ON s.id=sa.shift_id WHERE ns.closed_at IS NOT NULL AND (a.check_in_at AT TIME ZONE 'Asia/Kolkata')::date BETWEEN $1::date AND $2::date AND ($3::bigint=0 OR p.id=$3) AND ($4::bigint=0 OR n.id=$4) AND ($5::bigint=0 OR u.id=$5) AND ($6::bigint=0 OR s.id=$6) GROUP BY 1,2 ORDER BY 1,2`, from, to, ids[0], ids[1], ids[2], ids[3], group)
	if e != nil {
		failure(w, 500, "database request failed")
		return
	}
	defer rows.Close()
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="pumpflow-sales.csv"`)
	w.Header().Set("Cache-Control", "no-store")
	out := csv.NewWriter(w)
	out.Write([]string{"Group", "Name or start date", "ID", "Confirmed sales (L)", "Sessions"})
	for rows.Next() {
		var label string
		var id, sales, count int64
		if e = rows.Scan(&label, &id, &sales, &count); e != nil {
			break
		}
		idText := ""
		if id > 0 {
			idText = strconv.FormatInt(id, 10)
		}
		if e = out.Write([]string{group, csvText(label), idText, csvLitres(&sales), strconv.FormatInt(count, 10)}); e != nil {
			break
		}
	}
	out.Flush()
	if e != nil || rows.Err() != nil || out.Error() != nil {
		slog.Error("sales CSV export failed", "error", e, "row_error", rows.Err(), "write_error", out.Error())
	}
}

func (a *API) correctionCSV(w http.ResponseWriter, r *http.Request, u auth.User) {
	rows, e := a.DB.Query(r.Context(), `SELECT c.id,c.created_at,admin.name,employee.name,n.identifier,p.name,c.session_id,c.next_session_id,c.original_closing_ml,c.previous_closing_ml,c.corrected_closing_ml,c.previous_sales_ml,c.corrected_sales_ml,c.next_previous_sales_ml,c.next_corrected_sales_ml,c.reason,c.next_event_id FROM meter_corrections c JOIN users admin ON admin.id=c.admin_id JOIN nozzle_sessions ns ON ns.id=c.session_id JOIN attendance_sessions a ON a.id=ns.attendance_id JOIN users employee ON employee.id=a.user_id JOIN nozzles n ON n.id=c.nozzle_id JOIN products p ON p.id=ns.product_id ORDER BY c.id DESC`)
	if e != nil {
		failure(w, 500, "database request failed")
		return
	}
	defer rows.Close()
	loc, e := time.LoadLocation("Asia/Kolkata")
	if e != nil {
		failure(w, 500, "timezone unavailable")
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="pumpflow-corrections.csv"`)
	w.Header().Set("Cache-Control", "no-store")
	out := csv.NewWriter(w)
	out.Write([]string{"Correction ID", "Time (Asia/Kolkata)", "Administrator", "Employee", "Nozzle", "Product", "Session ID", "Next session ID", "Submitted closing (L)", "Previous closing (L)", "Corrected closing (L)", "Previous sales (L)", "Corrected sales (L)", "Next previous sales (L)", "Next corrected sales (L)", "Reason", "Next meter event ID"})
	for rows.Next() {
		var id, session, original, previous, corrected, prevSales, newSales int64
		var next, nextPreviousSales, nextCorrectedSales, nextEvent *int64
		var at time.Time
		var admin, employee, nozzle, product, reason string
		if e = rows.Scan(&id, &at, &admin, &employee, &nozzle, &product, &session, &next, &original, &previous, &corrected, &prevSales, &newSales, &nextPreviousSales, &nextCorrectedSales, &reason, &nextEvent); e != nil {
			break
		}
		nextText := ""
		if next != nil {
			nextText = strconv.FormatInt(*next, 10)
		}
		eventText := ""
		if nextEvent != nil {
			eventText = strconv.FormatInt(*nextEvent, 10)
		}
		if e = out.Write([]string{strconv.FormatInt(id, 10), at.In(loc).Format(time.RFC3339), csvText(admin), csvText(employee), csvText(nozzle), csvText(product), strconv.FormatInt(session, 10), nextText, csvLitres(&original), csvLitres(&previous), csvLitres(&corrected), csvLitres(&prevSales), csvLitres(&newSales), csvLitres(nextPreviousSales), csvLitres(nextCorrectedSales), csvText(reason), eventText}); e != nil {
			break
		}
	}
	out.Flush()
	if e != nil || rows.Err() != nil || out.Error() != nil {
		slog.Error("corrections CSV export failed", "error", e, "row_error", rows.Err(), "write_error", out.Error())
	}
}
func (a *API) readingsCSV(w http.ResponseWriter, r *http.Request, u auth.User) {
	var nozzleID int64
	var e error
	if raw := r.URL.Query().Get("nozzle_id"); raw != "" {
		nozzleID, e = strconv.ParseInt(raw, 10, 64)
		if e != nil || nozzleID <= 0 {
			failure(w, 400, "invalid nozzle ID")
			return
		}
	}
	rows, e := a.DB.Query(r.Context(), `SELECT ns.id,n.identifier,p.name,u.name,a.check_in_at,a.check_out_at,ns.submitted_opening_ml,ns.effective_opening_ml,ns.submitted_closing_ml,ns.effective_closing_ml,CASE WHEN ns.closed_at IS NULL THEN NULL ELSE ns.effective_closing_ml-ns.effective_opening_ml-ns.test_ml END,ns.test_ml,ns.price_paise_per_litre FROM nozzle_sessions ns JOIN nozzles n ON n.id=ns.nozzle_id JOIN products p ON p.id=ns.product_id JOIN attendance_sessions a ON a.id=ns.attendance_id JOIN users u ON u.id=a.user_id WHERE ($1::bigint=0 OR n.id=$1) ORDER BY ns.id DESC`, nozzleID)
	if e != nil {
		failure(w, 500, "database request failed")
		return
	}
	defer rows.Close()
	loc, e := time.LoadLocation("Asia/Kolkata")
	if e != nil {
		failure(w, 500, "timezone unavailable")
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="pumpflow-readings.csv"`)
	w.Header().Set("Cache-Control", "no-store")
	out := csv.NewWriter(w)
	out.Write([]string{"Session ID", "Nozzle", "Product", "Employee", "Check-in (Asia/Kolkata)", "Checkout (Asia/Kolkata)", "Submitted opening (L)", "Effective opening (L)", "Submitted closing (L)", "Effective closing (L)", "Confirmed sales (L)", "Test litres (L)", "Price per litre"})
	for rows.Next() {
		var id, submittedOpen, effectiveOpen, testML int64
		var submittedClose, effectiveClose, sales, price *int64
		var nozzle, product, employee string
		var start time.Time
		var end *time.Time
		if e = rows.Scan(&id, &nozzle, &product, &employee, &start, &end, &submittedOpen, &effectiveOpen, &submittedClose, &effectiveClose, &sales, &testML, &price); e != nil {
			break
		}
		endText := ""
		if end != nil {
			endText = end.In(loc).Format(time.RFC3339)
		}
		if e = out.Write([]string{strconv.FormatInt(id, 10), csvText(nozzle), csvText(product), csvText(employee), start.In(loc).Format(time.RFC3339), endText, csvLitres(&submittedOpen), csvLitres(&effectiveOpen), csvLitres(submittedClose), csvLitres(effectiveClose), csvLitres(sales), csvLitres(&testML), csvPrice(price)}); e != nil {
			break
		}
	}
	out.Flush()
	if e != nil || rows.Err() != nil || out.Error() != nil {
		slog.Error("readings CSV export failed", "error", e, "row_error", rows.Err(), "write_error", out.Error())
	}
}
func (a *API) attendanceCSV(w http.ResponseWriter, r *http.Request, u auth.User) {
	loc, e := time.LoadLocation("Asia/Kolkata")
	if e != nil {
		failure(w, 500, "timezone unavailable")
		return
	}
	now := time.Now().In(loc)
	from := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	to := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	if raw := r.URL.Query().Get("from"); raw != "" {
		from, e = time.Parse("2006-01-02", raw)
		if e != nil {
			failure(w, 400, "invalid from date")
			return
		}
	}
	if raw := r.URL.Query().Get("to"); raw != "" {
		to, e = time.Parse("2006-01-02", raw)
		if e != nil {
			failure(w, 400, "invalid to date")
			return
		}
	}
	if from.After(to) {
		failure(w, 400, "invalid date range")
		return
	}
	var userID, shiftID int64
	for _, entry := range []struct {
		key  string
		dest *int64
	}{{"user_id", &userID}, {"shift_id", &shiftID}} {
		if raw := r.URL.Query().Get(entry.key); raw != "" {
			*entry.dest, e = strconv.ParseInt(raw, 10, 64)
			if e != nil || *entry.dest <= 0 {
				failure(w, 400, "invalid "+entry.key)
				return
			}
		}
	}
	rows, e := a.DB.Query(r.Context(), `SELECT a.id,u.name,COALESCE(s.name,'Unscheduled'),a.check_in_at,a.check_out_at,CASE WHEN a.check_out_at IS NOT NULL THEN extract(epoch from (a.check_out_at-a.check_in_at))::bigint END,CASE WHEN sa.id IS NOT NULL AND prev.session_count=0 THEN CASE WHEN a.check_in_at>sa.starts_at+COALESCE((SELECT (value #>> '{}')::integer FROM settings WHERE key='late_grace_minutes'),0)*interval '1 minute' THEN greatest(0,extract(epoch from (a.check_in_at-sa.starts_at)))::bigint ELSE 0 END END,CASE WHEN sa.id IS NOT NULL AND a.check_out_at IS NOT NULL THEN (greatest(0,prev.worked_seconds+extract(epoch from (a.check_out_at-a.check_in_at))-extract(epoch from (sa.ends_at-sa.starts_at)))-greatest(0,prev.worked_seconds-extract(epoch from (sa.ends_at-sa.starts_at))))::bigint END,((a.requires_review AND a.reviewed_at IS NULL) OR (a.check_out_at IS NULL AND now() AT TIME ZONE 'Asia/Kolkata' > date_trunc('day',a.check_in_at AT TIME ZONE 'Asia/Kolkata')+interval '1 day')) FROM attendance_sessions a JOIN users u ON u.id=a.user_id LEFT JOIN shift_assignments sa ON sa.id=a.assignment_id LEFT JOIN shifts s ON s.id=sa.shift_id LEFT JOIN LATERAL (SELECT count(*) AS session_count,COALESCE(sum(extract(epoch from (prior.check_out_at-prior.check_in_at))) FILTER (WHERE prior.check_out_at IS NOT NULL),0) AS worked_seconds FROM attendance_sessions prior WHERE prior.assignment_id=sa.id AND prior.id<a.id) prev ON true WHERE (a.check_in_at AT TIME ZONE 'Asia/Kolkata')::date BETWEEN $1::date AND $2::date AND ($3::bigint=0 OR a.user_id=$3) AND ($4::bigint=0 OR sa.shift_id=$4) ORDER BY a.check_in_at DESC`, from, to, userID, shiftID)
	if e != nil {
		failure(w, 500, "database request failed")
		return
	}
	defer rows.Close()
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="pumpflow-attendance-report.csv"`)
	w.Header().Set("Cache-Control", "no-store")
	out := csv.NewWriter(w)
	out.Write([]string{"Session ID", "Employee", "Shift", "Check-in (Asia/Kolkata)", "Checkout (Asia/Kolkata)", "Worked seconds", "Late seconds", "Overtime seconds", "Needs review"})
	format := func(n *int64) string {
		if n == nil {
			return ""
		}
		return strconv.FormatInt(*n, 10)
	}
	for rows.Next() {
		var id int64
		var employee, shift string
		var start time.Time
		var end *time.Time
		var worked, late, overtime *int64
		var review bool
		if e = rows.Scan(&id, &employee, &shift, &start, &end, &worked, &late, &overtime, &review); e != nil {
			break
		}
		endText := ""
		if end != nil {
			endText = end.In(loc).Format(time.RFC3339)
		}
		if e = out.Write([]string{strconv.FormatInt(id, 10), csvText(employee), csvText(shift), start.In(loc).Format(time.RFC3339), endText, format(worked), format(late), format(overtime), strconv.FormatBool(review)}); e != nil {
			break
		}
	}
	out.Flush()
	if e != nil || rows.Err() != nil || out.Error() != nil {
		slog.Error("attendance CSV export failed", "error", e, "row_error", rows.Err(), "write_error", out.Error())
	}
}
