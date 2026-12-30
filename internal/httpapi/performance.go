package httpapi

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"strconv"
	"time"

	"pumpflow/internal/auth"
)

type performanceRow struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Sales     int64  `json:"sales_ml"`
	Seconds   int64  `json:"worked_seconds"`
	Due       int64  `json:"assignments_due"`
	Completed int64  `json:"completed_assignments"`
	Punctual  int64  `json:"punctual_assignments"`
}
type productLeader struct {
	Product  string `json:"product"`
	Employee string `json:"employee"`
	Sales    int64  `json:"sales_ml"`
}
type performanceReport struct {
	Employees      []performanceRow `json:"employees"`
	ProductLeaders []productLeader  `json:"product_leaders"`
}

func (a *API) performanceData(ctx context.Context, r *http.Request) (performanceReport, error) {
	var out performanceReport
	loc, e := time.LoadLocation("Asia/Kolkata")
	if e != nil {
		return out, e
	}
	now := time.Now().In(loc)
	from := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	to := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	if raw := r.URL.Query().Get("from"); raw != "" {
		from, e = time.Parse("2006-01-02", raw)
		if e != nil {
			return out, errors.New("invalid from date")
		}
	}
	if raw := r.URL.Query().Get("to"); raw != "" {
		to, e = time.Parse("2006-01-02", raw)
		if e != nil {
			return out, errors.New("invalid to date")
		}
	}
	if from.After(to) {
		return out, errors.New("invalid date range")
	}
	ids := make([]int64, 4)
	for i, key := range []string{"product_id", "nozzle_id", "user_id", "shift_id"} {
		if raw := r.URL.Query().Get(key); raw != "" {
			ids[i], e = strconv.ParseInt(raw, 10, 64)
			if e != nil || ids[i] <= 0 {
				return out, fmt.Errorf("invalid %s", key)
			}
		}
	}
	var data []byte
	e = a.DB.QueryRow(ctx, `WITH sales_rows AS (
 SELECT a.id,a.user_id,a.check_in_at,a.check_out_at,ns.product_id,p.name AS product,ns.effective_closing_ml-ns.effective_opening_ml-ns.test_ml AS sales_ml
 FROM attendance_sessions a JOIN nozzle_sessions ns ON ns.attendance_id=a.id JOIN products p ON p.id=ns.product_id LEFT JOIN shift_assignments sa ON sa.id=a.assignment_id
 WHERE a.check_out_at IS NOT NULL AND ns.closed_at IS NOT NULL AND (a.check_in_at AT TIME ZONE 'Asia/Kolkata')::date BETWEEN $1::date AND $2::date AND ($3::bigint=0 OR ns.product_id=$3) AND ($4::bigint=0 OR ns.nozzle_id=$4) AND ($5::bigint=0 OR a.user_id=$5) AND ($6::bigint=0 OR sa.shift_id=$6)
 ), per_session AS (SELECT id,user_id,extract(epoch from (check_out_at-check_in_at))::bigint AS seconds,sum(sales_ml)::bigint AS sales FROM sales_rows GROUP BY id,user_id,check_in_at,check_out_at), totals AS (SELECT user_id,sum(sales)::bigint AS sales,sum(seconds)::bigint AS seconds FROM per_session GROUP BY user_id),
 assignment_work AS (SELECT sa.user_id,sa.starts_at,sa.ends_at,(SELECT min(a.check_in_at) FROM attendance_sessions a WHERE a.assignment_id=sa.id) AS first_check_in,COALESCE((SELECT sum(extract(epoch from (a.check_out_at-a.check_in_at))) FROM attendance_sessions a WHERE a.assignment_id=sa.id AND a.check_out_at IS NOT NULL),0) AS worked_seconds,EXISTS(SELECT 1 FROM attendance_sessions a WHERE a.assignment_id=sa.id AND a.check_out_at IS NULL) AS active FROM shift_assignments sa WHERE sa.cancelled_at IS NULL AND sa.ends_at<=now() AND (sa.starts_at AT TIME ZONE 'Asia/Kolkata')::date BETWEEN $1::date AND $2::date AND ($5::bigint=0 OR sa.user_id=$5) AND ($6::bigint=0 OR sa.shift_id=$6)), due AS (SELECT user_id,count(*)::bigint AS due,count(*) FILTER (WHERE NOT active AND worked_seconds>=extract(epoch from (ends_at-starts_at)))::bigint AS completed,count(*) FILTER (WHERE NOT active AND worked_seconds>=extract(epoch from (ends_at-starts_at)) AND first_check_in<=starts_at+COALESCE((SELECT (value #>> '{}')::integer FROM settings WHERE key='late_grace_minutes'),0)*interval '1 minute')::bigint AS punctual FROM assignment_work GROUP BY user_id)
 SELECT json_build_object('employees',COALESCE((SELECT json_agg(q ORDER BY q.sales_ml DESC,q.name) FROM (SELECT u.id,u.name,COALESCE(t.sales,0) AS sales_ml,COALESCE(t.seconds,0) AS worked_seconds,COALESCE(d.due,0) AS assignments_due,COALESCE(d.completed,0) AS completed_assignments,COALESCE(d.punctual,0) AS punctual_assignments FROM users u LEFT JOIN totals t ON t.user_id=u.id LEFT JOIN due d ON d.user_id=u.id WHERE u.role='staff' AND (t.user_id IS NOT NULL OR d.user_id IS NOT NULL)) q),'[]'::json),'product_leaders',COALESCE((SELECT json_agg(q ORDER BY q.product,q.sales_ml DESC,q.employee) FROM (SELECT sr.product,u.name AS employee,sum(sr.sales_ml)::bigint AS sales_ml FROM sales_rows sr JOIN users u ON u.id=sr.user_id WHERE u.role='staff' GROUP BY sr.product_id,sr.product,u.id,u.name) q),'[]'::json))`, from, to, ids[0], ids[1], ids[2], ids[3]).Scan(&data)
	if e != nil {
		return out, e
	}
	e = json.Unmarshal(data, &out)
	return out, e
}
func (a *API) performance(w http.ResponseWriter, r *http.Request, u auth.User) {
	data, e := a.performanceData(r.Context(), r)
	if e != nil {
		failure(w, 400, "could not load performance report")
		return
	}
	respond(w, 200, data)
}
func ratio(n, d int64, multiplier int64) string {
	if d <= 0 {
		return ""
	}
	num := new(big.Int).Mul(big.NewInt(n), big.NewInt(multiplier))
	return new(big.Rat).SetFrac(num, big.NewInt(d)).FloatString(2)
}
func (a *API) performanceCSV(w http.ResponseWriter, r *http.Request, u auth.User) {
	data, e := a.performanceData(r.Context(), r)
	if e != nil {
		failure(w, 400, "could not load performance report")
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="pumpflow-performance.csv"`)
	w.Header().Set("Cache-Control", "no-store")
	out := csv.NewWriter(w)
	out.Write([]string{"Employee ID", "Employee", "Confirmed sales (L)", "Worked seconds", "Sales per working hour (L)", "Assignments due", "Assignments completed", "Punctual assignments", "Punctuality %", "Attendance consistency %"})
	for _, p := range data.Employees {
		sales := p.Sales
		perHour := ""
		if p.Seconds > 0 {
			num := new(big.Int).Mul(big.NewInt(sales), big.NewInt(3600))
			den := new(big.Int).Mul(big.NewInt(p.Seconds), big.NewInt(1000))
			perHour = new(big.Rat).SetFrac(num, den).FloatString(3)
		}
		out.Write([]string{strconv.FormatInt(p.ID, 10), csvText(p.Name), csvLitres(&sales), strconv.FormatInt(p.Seconds, 10), perHour, strconv.FormatInt(p.Due, 10), strconv.FormatInt(p.Completed, 10), strconv.FormatInt(p.Punctual, 10), ratio(p.Punctual, p.Completed, 100), ratio(p.Completed, p.Due, 100)})
	}
	out.Flush()
}
