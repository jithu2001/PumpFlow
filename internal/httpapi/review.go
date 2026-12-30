package httpapi

import (
	"net/http"
	"pumpflow/internal/auth"
	"strconv"
)

func (a *API) reviewList(w http.ResponseWriter, r *http.Request, u auth.User) {
	a.jsonQuery(w, r, `SELECT COALESCE(json_agg(row_to_json(q)),'[]'::json) FROM (SELECT a.id,u.name AS employee,a.check_in_at,a.check_out_at,(a.check_out_at IS NULL) AS active FROM attendance_sessions a JOIN users u ON u.id=a.user_id WHERE (a.requires_review AND a.reviewed_at IS NULL) OR (a.check_out_at IS NULL AND now() AT TIME ZONE 'Asia/Kolkata' > date_trunc('day',a.check_in_at AT TIME ZONE 'Asia/Kolkata')+interval '1 day') ORDER BY a.check_in_at LIMIT 500) q`)
}
func (a *API) reviewComplete(w http.ResponseWriter, r *http.Request, u auth.User) {
	id, e := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if e != nil || id <= 0 {
		failure(w, 400, "invalid attendance session")
		return
	}
	tx, e := a.DB.Begin(r.Context())
	if e != nil {
		failure(w, 500, "database request failed")
		return
	}
	defer tx.Rollback(r.Context())
	tag, e := tx.Exec(r.Context(), `UPDATE attendance_sessions SET reviewed_at=now(),reviewed_by=$1 WHERE id=$2 AND requires_review AND reviewed_at IS NULL AND check_out_at IS NOT NULL`, u.ID, id)
	if e != nil {
		failure(w, 500, "database request failed")
		return
	}
	if tag.RowsAffected() != 1 {
		failure(w, 400, "only completed sessions needing review can be acknowledged")
		return
	}
	_, e = tx.Exec(r.Context(), `INSERT INTO audit_logs(actor_id,action,entity_type,entity_id) VALUES($1,'review','attendance',$2)`, u.ID, id)
	if e == nil {
		e = tx.Commit(r.Context())
	}
	if e != nil {
		failure(w, 500, "database request failed")
		return
	}
	respond(w, 200, map[string]bool{"ok": true})
}
