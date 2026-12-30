package httpapi

import (
	"net/http"
	"strconv"
	"time"

	"pumpflow/internal/auth"
)

func (a *API) analytics(w http.ResponseWriter, r *http.Request, u auth.User) {
	loc, e := time.LoadLocation("Asia/Kolkata")
	if e != nil {
		failure(w, 500, "timezone unavailable")
		return
	}
	now := time.Now().In(loc)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	from := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	to := today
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
		failure(w, 400, "from date must not be after to date")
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
	month := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	a.jsonQuery(w, r, `WITH base AS (
 SELECT ns.effective_closing_ml-ns.effective_opening_ml-ns.test_ml AS sales_ml,
 (a.check_in_at AT TIME ZONE 'Asia/Kolkata')::date AS sale_date,
 ns.product_id,p.name AS product,ns.nozzle_id,n.identifier AS nozzle,a.user_id,u.name AS employee,sa.shift_id,COALESCE(s.name,'Unscheduled') AS shift
 FROM nozzle_sessions ns JOIN attendance_sessions a ON a.id=ns.attendance_id JOIN products p ON p.id=ns.product_id JOIN nozzles n ON n.id=ns.nozzle_id JOIN users u ON u.id=a.user_id LEFT JOIN shift_assignments sa ON sa.id=a.assignment_id LEFT JOIN shifts s ON s.id=sa.shift_id
 WHERE ns.closed_at IS NOT NULL AND ($3::bigint=0 OR ns.product_id=$3) AND ($4::bigint=0 OR ns.nozzle_id=$4) AND ($5::bigint=0 OR a.user_id=$5) AND ($6::bigint=0 OR sa.shift_id=$6)
 ), filtered AS (SELECT * FROM base WHERE sale_date BETWEEN $1::date AND $2::date)
 SELECT json_build_object(
 'from',to_char($1::date,'YYYY-MM-DD'),'to',to_char($2::date,'YYYY-MM-DD'),
 'today_ml',COALESCE((SELECT sum(sales_ml) FROM base WHERE sale_date=$7::date),0),
 'month_ml',COALESCE((SELECT sum(sales_ml) FROM base WHERE sale_date BETWEEN $8::date AND $7::date),0),
 'range_ml',COALESCE((SELECT sum(sales_ml) FROM filtered),0),
 'daily',COALESCE((SELECT json_agg(q ORDER BY q.date) FROM (SELECT to_char(sale_date,'YYYY-MM-DD') AS date,sum(sales_ml) AS sales_ml FROM filtered GROUP BY sale_date) q),'[]'::json),
 'weekly',COALESCE((SELECT json_agg(q ORDER BY q.date) FROM (SELECT to_char(date_trunc('week',sale_date::timestamp),'YYYY-MM-DD') AS date,sum(sales_ml) AS sales_ml FROM filtered GROUP BY date_trunc('week',sale_date::timestamp)) q),'[]'::json),
 'monthly',COALESCE((SELECT json_agg(q ORDER BY q.date) FROM (SELECT to_char(date_trunc('month',sale_date::timestamp),'YYYY-MM') AS date,sum(sales_ml) AS sales_ml FROM filtered GROUP BY date_trunc('month',sale_date::timestamp)) q),'[]'::json),
 'products',COALESCE((SELECT json_agg(q ORDER BY q.sales_ml DESC) FROM (SELECT product AS name,sum(sales_ml) AS sales_ml FROM filtered GROUP BY product_id,product) q),'[]'::json),
 'employees',COALESCE((SELECT json_agg(q ORDER BY q.sales_ml DESC) FROM (SELECT employee AS name,sum(sales_ml) AS sales_ml FROM filtered GROUP BY user_id,employee) q),'[]'::json),
 'nozzles',COALESCE((SELECT json_agg(q ORDER BY q.sales_ml DESC) FROM (SELECT nozzle AS name,sum(sales_ml) AS sales_ml FROM filtered GROUP BY nozzle_id,nozzle) q),'[]'::json),
 'shifts',COALESCE((SELECT json_agg(q ORDER BY q.sales_ml DESC) FROM (SELECT shift AS name,sum(sales_ml) AS sales_ml FROM filtered GROUP BY shift_id,shift) q),'[]'::json))`, from, to, ids[0], ids[1], ids[2], ids[3], today, month)
}

func (a *API) overviewStats(w http.ResponseWriter, r *http.Request, u auth.User) {
	a.jsonQuery(w, r, `SELECT json_build_object('on_duty',(SELECT count(*) FROM attendance_sessions a JOIN users u ON u.id=a.user_id WHERE a.check_out_at IS NULL AND u.role='staff'),'unclosed',(SELECT count(*) FROM attendance_sessions WHERE check_out_at IS NULL),'late_today',(SELECT count(*) FROM attendance_sessions a JOIN shift_assignments sa ON sa.id=a.assignment_id WHERE (a.check_in_at AT TIME ZONE 'Asia/Kolkata')::date=(now() AT TIME ZONE 'Asia/Kolkata')::date AND a.check_in_at>sa.starts_at+COALESCE((SELECT (value #>> '{}')::integer FROM settings WHERE key='late_grace_minutes'),0)*interval '1 minute' AND NOT EXISTS(SELECT 1 FROM attendance_sessions prev WHERE prev.assignment_id=a.assignment_id AND prev.id<a.id)))`)
}
func (a *API) personalSummary(w http.ResponseWriter, r *http.Request, u auth.User) {
	a.jsonQuery(w, r, `SELECT json_build_object('sales_ml',COALESCE((SELECT sum(ns.effective_closing_ml-ns.effective_opening_ml-ns.test_ml) FROM nozzle_sessions ns JOIN attendance_sessions a ON a.id=ns.attendance_id WHERE a.user_id=$1 AND ns.closed_at IS NOT NULL),0),'completed_sessions',(SELECT count(*) FROM attendance_sessions WHERE user_id=$1 AND check_out_at IS NOT NULL),'worked_seconds',COALESCE((SELECT sum(extract(epoch from (check_out_at-check_in_at)))::bigint FROM attendance_sessions WHERE user_id=$1 AND check_out_at IS NOT NULL),0))`, u.ID)
}
