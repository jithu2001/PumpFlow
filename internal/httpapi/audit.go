package httpapi

import (
	"net/http"
	"pumpflow/internal/auth"
)

func (a *API) auditList(w http.ResponseWriter, r *http.Request, u auth.User) {
	offset, e := readOffset(r)
	if e != nil {
		failure(w, 400, e.Error())
		return
	}
	a.jsonQuery(w, r, `SELECT COALESCE(json_agg(row_to_json(q)),'[]'::json) FROM (SELECT l.id,l.created_at,usr.name AS actor,l.action,l.entity_type,l.entity_id,l.details FROM audit_logs l LEFT JOIN users usr ON usr.id=l.actor_id ORDER BY l.id DESC LIMIT 500 OFFSET $1) q`, offset)
}
func (a *API) correctionList(w http.ResponseWriter, r *http.Request, u auth.User) {
	offset, e := readOffset(r)
	if e != nil {
		failure(w, 400, e.Error())
		return
	}
	a.jsonQuery(w, r, `SELECT COALESCE(json_agg(row_to_json(q)),'[]'::json) FROM (SELECT c.id,c.created_at,admin.name AS admin,employee.name AS employee,n.identifier,p.name AS product,c.session_id,c.next_session_id,c.next_event_id,c.original_closing_ml,c.previous_closing_ml,c.corrected_closing_ml,c.previous_sales_ml,c.corrected_sales_ml,c.next_previous_sales_ml,c.next_corrected_sales_ml,c.reason FROM meter_corrections c JOIN users admin ON admin.id=c.admin_id JOIN nozzle_sessions ns ON ns.id=c.session_id JOIN attendance_sessions a ON a.id=ns.attendance_id JOIN users employee ON employee.id=a.user_id JOIN nozzles n ON n.id=c.nozzle_id JOIN products p ON p.id=ns.product_id ORDER BY c.id DESC LIMIT 500 OFFSET $1) q`, offset)
}
func (a *API) eventList(w http.ResponseWriter, r *http.Request, u auth.User) {
	offset, e := readOffset(r)
	if e != nil {
		failure(w, 400, e.Error())
		return
	}
	a.jsonQuery(w, r, `SELECT COALESCE(json_agg(row_to_json(q)),'[]'::json) FROM (SELECT e.id,e.created_at,usr.name AS admin,n.identifier,e.event_type,e.previous_ml,e.effective_previous_ml,e.new_ml,e.reason FROM meter_events e JOIN users usr ON usr.id=e.admin_id JOIN nozzles n ON n.id=e.nozzle_id ORDER BY e.id DESC LIMIT 500 OFFSET $1) q`, offset)
}
func (a *API) nozzleHistory(w http.ResponseWriter, r *http.Request, u auth.User) {
	id, e := pathID(r)
	if e != nil || id <= 0 {
		failure(w, 400, "invalid nozzle")
		return
	}
	offset, e := readOffset(r)
	if e != nil {
		failure(w, 400, e.Error())
		return
	}
	a.jsonQuery(w, r, `SELECT COALESCE(json_agg(row_to_json(q)),'[]'::json) FROM (SELECT ns.id,employee.name AS employee,p.name AS product,a.check_in_at,a.check_out_at,ns.submitted_opening_ml,ns.effective_opening_ml,ns.submitted_closing_ml,ns.effective_closing_ml,ns.test_ml,ns.price_paise_per_litre,CASE WHEN ns.closed_at IS NOT NULL THEN ns.effective_closing_ml-ns.effective_opening_ml-ns.test_ml END AS sales_ml FROM nozzle_sessions ns JOIN attendance_sessions a ON a.id=ns.attendance_id JOIN users employee ON employee.id=a.user_id JOIN products p ON p.id=ns.product_id WHERE ns.nozzle_id=$1 ORDER BY ns.id DESC LIMIT 500 OFFSET $2) q`, id, offset)
}
