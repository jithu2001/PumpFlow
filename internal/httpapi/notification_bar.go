package httpapi

import (
	"log/slog"
	"net/http"

	"pumpflow/internal/auth"
)

// notificationSummary returns the exact unread count and prioritizes unread
// notifications in the bounded list, scoped to the signed-in administrator.
func (a *API) notificationSummary(w http.ResponseWriter, r *http.Request, u auth.User) {
	a.jsonQuery(w, r, `SELECT json_build_object(
  'unread_count',(SELECT count(*) FROM notifications WHERE user_id=$1 AND read_at IS NULL),
  'items',COALESCE((SELECT json_agg(row_to_json(q) ORDER BY q.read_at IS NOT NULL,q.id DESC) FROM
   (SELECT id,message,created_at,read_at FROM notifications WHERE user_id=$1 ORDER BY (read_at IS NOT NULL),id DESC LIMIT 100) q),'[]'::json))`, u.ID)
}
func (a *API) notificationRead(w http.ResponseWriter, r *http.Request, u auth.User) {
	id, err := pathID(r)
	if err != nil || id <= 0 {
		failure(w, 400, "invalid notification")
		return
	}
	tag, err := a.DB.Exec(r.Context(), `UPDATE notifications SET read_at=COALESCE(read_at,now()) WHERE id=$1 AND user_id=$2`, id, u.ID)
	if err != nil {
		slog.Error("mark notification read failed", "error", err)
		failure(w, 500, "database request failed")
		return
	}
	if tag.RowsAffected() == 0 {
		failure(w, 404, "notification not found")
		return
	}
	respond(w, 200, map[string]bool{"ok": true})
}
func (a *API) notificationsReadAll(w http.ResponseWriter, r *http.Request, u auth.User) {
	_, err := a.DB.Exec(r.Context(), `UPDATE notifications SET read_at=now() WHERE user_id=$1 AND read_at IS NULL`, u.ID)
	if err != nil {
		slog.Error("mark notifications read failed", "error", err)
		failure(w, 500, "database request failed")
		return
	}
	respond(w, 200, map[string]bool{"ok": true})
}
