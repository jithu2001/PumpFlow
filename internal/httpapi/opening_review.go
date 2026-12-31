package httpapi

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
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
	key := r.Header.Get("Idempotency-Key")
	if len(key) < 8 || len(key) > 128 {
		failure(w, 400, "an idempotency key of 8 to 128 characters is required")
		return
	}
	payload, _ := json.Marshal(struct{ NozzleID, Reading int64 }{input.NozzleID, reading})
	digest := sha256.Sum256(payload)
	ctx := r.Context()
	tx, err := a.DB.Begin(ctx)
	if err != nil {
		failure(w, 500, "database request failed")
		return
	}
	defer tx.Rollback(ctx)
	var enabled bool
	err = tx.QueryRow(ctx, `SELECT enabled FROM users WHERE id=$1 FOR NO KEY UPDATE`, u.ID).Scan(&enabled)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && !enabled) {
		failure(w, 401, "account unavailable")
		return
	}
	if err != nil {
		slog.Error("opening review account lookup failed", "error", err)
		failure(w, 500, "database request failed")
		return
	}
	var previousOperation string
	var previousHash []byte
	err = tx.QueryRow(ctx, `SELECT operation,request_hash FROM idempotency_keys WHERE user_id=$1 AND key=$2`, u.ID, key).Scan(&previousOperation, &previousHash)
	if err == nil {
		if previousOperation != "opening-review" || !bytes.Equal(previousHash, digest[:]) {
			failure(w, 400, "idempotency key already used for a different request")
			return
		}
		respond(w, 200, map[string]bool{"ok": true})
		return
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		slog.Error("opening review retry lookup failed", "error", err)
		failure(w, 500, "database request failed")
		return
	}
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
		_, err = tx.Exec(ctx, `INSERT INTO idempotency_keys(user_id,key,operation,request_hash,response) VALUES($1,$2,'opening-review',$3,'{"ok":true}'::jsonb)`, u.ID, key, digest[:])
	}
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
