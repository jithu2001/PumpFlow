package httpapi

import (
	"net/http"
	"pumpflow/internal/auth"
)

func (a *API) settingsGet(w http.ResponseWriter, r *http.Request, u auth.User) {
	a.jsonQuery(w, r, `SELECT json_build_object('late_grace_minutes',COALESCE((SELECT (value #>> '{}')::integer FROM settings WHERE key='late_grace_minutes'),0))`)
}
func (a *API) settingsUpdate(w http.ResponseWriter, r *http.Request, u auth.User) {
	var v struct {
		LateGraceMinutes int `json:"late_grace_minutes"`
	}
	if !decode(w, r, &v) {
		return
	}
	if v.LateGraceMinutes < 0 || v.LateGraceMinutes > 120 {
		failure(w, 400, "grace period must be between 0 and 120 minutes")
		return
	}
	tx, e := a.DB.Begin(r.Context())
	if e != nil {
		failure(w, 500, "database request failed")
		return
	}
	defer tx.Rollback(r.Context())
	_, e = tx.Exec(r.Context(), `INSERT INTO settings(key,value) VALUES('late_grace_minutes',to_jsonb($1::integer)) ON CONFLICT(key) DO UPDATE SET value=EXCLUDED.value`, v.LateGraceMinutes)
	if e == nil {
		_, e = tx.Exec(r.Context(), `INSERT INTO audit_logs(actor_id,action,entity_type,details) VALUES($1,'update','settings',jsonb_build_object('late_grace_minutes',$2::integer))`, u.ID, v.LateGraceMinutes)
	}
	if e == nil {
		e = tx.Commit(r.Context())
	}
	if e != nil {
		failure(w, 500, "database request failed")
		return
	}
	respond(w, 200, map[string]bool{"ok": true})
}
