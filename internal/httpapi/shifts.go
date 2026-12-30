package httpapi

import (
	"net/http"
	"strings"
	"time"

	"pumpflow/internal/auth"
	"pumpflow/internal/shifts"
)

func (a *API) shiftList(w http.ResponseWriter, r *http.Request, u auth.User) {
	a.jsonQuery(w, r, `SELECT COALESCE(json_agg(row_to_json(q)),'[]'::json) FROM (SELECT id,name,to_char(start_time,'HH24:MI') AS start_time,to_char(end_time,'HH24:MI') AS end_time,required_employees,enabled FROM shifts ORDER BY start_time,id) q`)
}
func (a *API) shiftCreate(w http.ResponseWriter, r *http.Request, u auth.User) {
	var v struct {
		Name     string `json:"name"`
		Start    string `json:"start_time"`
		End      string `json:"end_time"`
		Required *int   `json:"required_employees"`
	}
	if !decode(w, r, &v) {
		return
	}
	v.Name = strings.TrimSpace(v.Name)
	if v.Name == "" || len(v.Name) > 100 || (v.Required != nil && (*v.Required < 1 || *v.Required > 1000)) {
		failure(w, 400, "enter a name and a valid required employee count")
		return
	}
	if _, _, e := shifts.Bounds("2026-01-01", v.Start, v.End); e != nil {
		failure(w, 400, e.Error())
		return
	}
	a.create(w, r, u, "shift", `INSERT INTO shifts(name,start_time,end_time,required_employees) VALUES($1,$2::time,$3::time,$4) RETURNING id`, v.Name, v.Start, v.End, v.Required)
}
func (a *API) assignmentList(w http.ResponseWriter, r *http.Request, u auth.User) {
	fromRaw, toRaw := r.URL.Query().Get("from"), r.URL.Query().Get("to")
	if fromRaw != "" || toRaw != "" {
		from, e := time.Parse("2006-01-02", fromRaw)
		if e != nil {
			failure(w, 400, "invalid from date")
			return
		}
		to, e := time.Parse("2006-01-02", toRaw)
		if e != nil || from.After(to) || to.Sub(from) > 62*24*time.Hour {
			failure(w, 400, "invalid calendar date range")
			return
		}
		userID := u.ID
		if u.Role == "admin" {
			userID = 0
		}
		a.jsonQuery(w, r, `SELECT COALESCE(json_agg(row_to_json(q)),'[]'::json) FROM (SELECT a.id,a.user_id,u.name AS employee,a.shift_id,s.name AS shift,a.starts_at,a.ends_at,a.cancelled_at,EXISTS(SELECT 1 FROM attendance_sessions used WHERE used.assignment_id=a.id) AS has_sessions FROM shift_assignments a JOIN users u ON u.id=a.user_id JOIN shifts s ON s.id=a.shift_id WHERE ($1::bigint=0 OR a.user_id=$1) AND (a.starts_at AT TIME ZONE 'Asia/Kolkata')::date BETWEEN $2::date AND $3::date ORDER BY a.starts_at,a.id LIMIT 10000) q`, userID, from, to)
		return
	}
	if u.Role == "admin" {
		a.jsonQuery(w, r, `SELECT COALESCE(json_agg(row_to_json(q)),'[]'::json) FROM (SELECT a.id,a.user_id,u.name AS employee,a.shift_id,s.name AS shift,a.starts_at,a.ends_at,a.cancelled_at,EXISTS(SELECT 1 FROM attendance_sessions used WHERE used.assignment_id=a.id) AS has_sessions FROM shift_assignments a JOIN users u ON u.id=a.user_id JOIN shifts s ON s.id=a.shift_id ORDER BY a.starts_at DESC LIMIT 500) q`)
		return
	}
	a.jsonQuery(w, r, `SELECT COALESCE(json_agg(row_to_json(q)),'[]'::json) FROM (SELECT a.id,a.user_id,u.name AS employee,a.shift_id,s.name AS shift,a.starts_at,a.ends_at,a.cancelled_at,EXISTS(SELECT 1 FROM attendance_sessions used WHERE used.assignment_id=a.id) AS has_sessions FROM shift_assignments a JOIN users u ON u.id=a.user_id JOIN shifts s ON s.id=a.shift_id WHERE a.user_id=$1 ORDER BY CASE WHEN a.ends_at>=now() AND a.cancelled_at IS NULL THEN 0 ELSE 1 END,CASE WHEN a.ends_at>=now() AND a.cancelled_at IS NULL THEN a.starts_at END ASC,CASE WHEN a.ends_at<now() OR a.cancelled_at IS NOT NULL THEN a.starts_at END DESC LIMIT 500) q`, u.ID)
}
func (a *API) assignmentCreate(w http.ResponseWriter, r *http.Request, u auth.User) {
	var v struct {
		UserID  int64  `json:"user_id"`
		ShiftID int64  `json:"shift_id"`
		Date    string `json:"date"`
	}
	if !decode(w, r, &v) {
		return
	}
	if v.UserID <= 0 || v.ShiftID <= 0 {
		failure(w, 400, "select an employee and shift")
		return
	}
	ctx := r.Context()
	tx, e := a.DB.Begin(ctx)
	if e != nil {
		failure(w, 500, "database request failed")
		return
	}
	defer tx.Rollback(ctx)
	var start, end string
	var ok bool
	e = tx.QueryRow(ctx, `SELECT to_char(s.start_time,'HH24:MI'),to_char(s.end_time,'HH24:MI'),s.enabled AND u.enabled AND u.role='staff' FROM shifts s CROSS JOIN users u WHERE s.id=$1 AND u.id=$2 FOR SHARE OF s,u`, v.ShiftID, v.UserID).Scan(&start, &end, &ok)
	if e != nil || !ok {
		failure(w, 400, "select an active staff account and shift")
		return
	}
	aTime, bTime, e := shifts.Bounds(v.Date, start, end)
	if e != nil {
		failure(w, 400, e.Error())
		return
	}
	var id int64
	e = tx.QueryRow(ctx, `INSERT INTO shift_assignments(user_id,shift_id,starts_at,ends_at) VALUES($1,$2,$3,$4) RETURNING id`, v.UserID, v.ShiftID, aTime, bTime).Scan(&id)
	if e != nil {
		failure(w, 400, "could not create assignment; check for a duplicate")
		return
	}
	_, e = tx.Exec(ctx, `INSERT INTO audit_logs(actor_id,action,entity_type,entity_id) VALUES($1,'create','shift_assignment',$2)`, u.ID, id)
	if e == nil {
		e = tx.Commit(ctx)
	}
	if e != nil {
		failure(w, 500, "database request failed")
		return
	}
	respond(w, 201, map[string]int64{"id": id})
}

func (a *API) shiftUpdate(w http.ResponseWriter, r *http.Request, u auth.User) {
	id, e := pathID(r)
	var v struct {
		Name     string `json:"name"`
		Start    string `json:"start_time"`
		End      string `json:"end_time"`
		Required *int   `json:"required_employees"`
		Enabled  bool   `json:"enabled"`
	}
	if e != nil || id <= 0 {
		failure(w, 400, "invalid shift")
		return
	}
	if !decode(w, r, &v) {
		return
	}
	v.Name = strings.TrimSpace(v.Name)
	if v.Name == "" || len(v.Name) > 100 || (v.Required != nil && (*v.Required < 1 || *v.Required > 1000)) {
		failure(w, 400, "enter a valid shift name and employee count")
		return
	}
	if _, _, e = shifts.Bounds("2026-01-01", v.Start, v.End); e != nil {
		failure(w, 400, e.Error())
		return
	}
	tx, e := a.DB.Begin(r.Context())
	if e != nil {
		failure(w, 500, "database request failed")
		return
	}
	defer tx.Rollback(r.Context())
	tag, e := tx.Exec(r.Context(), "UPDATE shifts SET name=$1,start_time=$2::time,end_time=$3::time,required_employees=$4,enabled=$5 WHERE id=$6", v.Name, v.Start, v.End, v.Required, v.Enabled, id)
	if e != nil || tag.RowsAffected() != 1 {
		failure(w, 400, "shift could not be updated")
		return
	}
	_, e = tx.Exec(r.Context(), "INSERT INTO audit_logs(actor_id,action,entity_type,entity_id,details) VALUES($1,'update','shift',$2,jsonb_build_object('name',$3::text,'start',$4::text,'end',$5::text,'enabled',$6::boolean))", u.ID, id, v.Name, v.Start, v.End, v.Enabled)
	if e == nil {
		e = tx.Commit(r.Context())
	}
	if e != nil {
		failure(w, 500, "database request failed")
		return
	}
	respond(w, 200, map[string]bool{"ok": true})
}

func (a *API) assignmentCancel(w http.ResponseWriter, r *http.Request, u auth.User) {
	id, e := pathID(r)
	if e != nil || id <= 0 {
		failure(w, 400, "invalid assignment")
		return
	}
	ctx := r.Context()
	tx, e := a.DB.Begin(ctx)
	if e != nil {
		failure(w, 500, "database request failed")
		return
	}
	defer tx.Rollback(ctx)
	var userID int64
	if e = tx.QueryRow(ctx, "SELECT user_id FROM shift_assignments WHERE id=$1", id).Scan(&userID); e != nil {
		failure(w, 400, "assignment not found")
		return
	}
	var lockedID int64
	if e = tx.QueryRow(ctx, "SELECT id FROM users WHERE id=$1 FOR NO KEY UPDATE", userID).Scan(&lockedID); e != nil {
		failure(w, 500, "database request failed")
		return
	}
	var cancelled bool
	if e = tx.QueryRow(ctx, "SELECT cancelled_at IS NOT NULL FROM shift_assignments WHERE id=$1 FOR UPDATE", id).Scan(&cancelled); e != nil || cancelled {
		failure(w, 400, "assignment already cancelled or missing")
		return
	}
	var used bool
	if e = tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM attendance_sessions WHERE assignment_id=$1)", id).Scan(&used); e != nil {
		failure(w, 500, "database request failed")
		return
	}
	if used {
		failure(w, 400, "an assignment with attendance history cannot be cancelled")
		return
	}
	_, e = tx.Exec(ctx, "UPDATE shift_assignments SET cancelled_at=clock_timestamp(),cancelled_by=$1 WHERE id=$2", u.ID, id)
	if e == nil {
		_, e = tx.Exec(ctx, "INSERT INTO audit_logs(actor_id,action,entity_type,entity_id) VALUES($1,'cancel','shift_assignment',$2)", u.ID, id)
	}
	if e == nil {
		e = tx.Commit(ctx)
	}
	if e != nil {
		failure(w, 500, "database request failed")
		return
	}
	respond(w, 200, map[string]bool{"ok": true})
}
