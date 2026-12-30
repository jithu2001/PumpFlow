package httpapi

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/jackc/pgx/v5"
	"pumpflow/internal/auth"
	"pumpflow/internal/meter"
)

// requestOpeningReview sends the worker's own entered value to administrators.
// It does not disclose the confirmed reading or change any meter or sales data.
func (a *API) requestOpeningReview(w http.ResponseWriter, r *http.Request, u auth.User) {
	var input struct {
		NozzleID int64  `json:"nozzle_id"`
		Litres   string `json:"litres"`
	}
	if !decode(w, r, &input) {
		return
	}
	reading, err := meter.ParseLitres(input.Litres)
	if err != nil || input.NozzleID <= 0 {
		failure(w, 400, "enter a valid nozzle and opening reading")
		return
	}
	ctx := r.Context()
	tx, err := a.DB.Begin(ctx)
	if err != nil {
		failure(w, 500, "database request failed")
		return
	}
	defer tx.Rollback(ctx)
	var identifier string
	var current int64
	var available bool
	err = tx.QueryRow(ctx, `SELECT n.identifier,n.current_ml,n.enabled AND p.enabled AND NOT EXISTS(SELECT 1 FROM nozzle_sessions s WHERE s.nozzle_id=n.id AND s.closed_at IS NULL) FROM nozzles n JOIN products p ON p.id=n.product_id WHERE n.id=$1 FOR SHARE OF n`, input.NozzleID).Scan(&identifier, &current, &available)
	if errors.Is(err, pgx.ErrNoRows) {
		failure(w, 400, "nozzle not found")
		return
	}
	if err != nil {
		slog.Error("opening review lookup failed", "error", err)
		failure(w, 500, "database request failed")
		return
	}
	if !available {
		failure(w, 400, "this nozzle is no longer available")
		return
	}
	if current == reading {
		failure(w, 400, "This reading now matches. Please try check-in again.")
		return
	}
	message := fmt.Sprintf("%s requests an opening reading review for nozzle %s. Entered opening: %d.%03d L. Open Nozzles → Correct reading to compare with the last closing reading.", u.Name, identifier, reading/1000, reading%1000)
	tag, err := tx.Exec(ctx, `INSERT INTO notifications(user_id,message) SELECT id,$1 FROM users WHERE role='admin' AND enabled`, message)
	if err != nil {
		slog.Error("opening review notification failed", "error", err)
		failure(w, 500, "database request failed")
		return
	}
	if tag.RowsAffected() == 0 {
		failure(w, 400, "no manager account is available")
		return
	}
	_, err = tx.Exec(ctx, `INSERT INTO audit_logs(actor_id,action,entity_type,entity_id,details) VALUES($1,'request_opening_review','nozzle',$2,jsonb_build_object('entered_opening_ml',$3::bigint))`, u.ID, input.NozzleID, reading)
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		slog.Error("opening review request failed", "error", err)
		failure(w, 500, "database request failed")
		return
	}
	respond(w, 200, map[string]bool{"ok": true})
}
