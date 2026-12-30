package meter

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
)

type MeterEvent struct {
	NozzleID int64  `json:"nozzle_id"`
	Type     string `json:"type"`
	Litres   string `json:"litres"`
	Reason   string `json:"reason"`
}

// RecordEvent starts a new meter epoch and is never interpreted as sales.
func (s Service) RecordEvent(ctx context.Context, admin int64, key string, v MeterEvent) (Result, error) {
	if v.NozzleID <= 0 || (v.Type != "reset" && v.Type != "replacement") || strings.TrimSpace(v.Reason) == "" || len(v.Reason) > 2000 {
		return Result{}, errors.New("nozzle, event type and reason are required")
	}
	reading, e := ParseLitres(v.Litres)
	if e != nil {
		return Result{}, e
	}
	tx, old, hash, e := begin(ctx, s.DB, admin, key, "meter-event", v)
	if e != nil {
		return Result{}, e
	}
	if old != nil {
		var saved Result
		if json.Unmarshal(old, &saved) != nil {
			return Result{}, errors.New("invalid saved response")
		}
		return saved, nil
	}
	defer tx.Rollback(ctx)
	var adminRole bool
	e = tx.QueryRow(ctx, "SELECT role='admin' FROM users WHERE id=$1", admin).Scan(&adminRole)
	if e != nil || !adminRole {
		return Result{}, errors.New("administrator access required")
	}
	var previous int64
	e = tx.QueryRow(ctx, "SELECT current_ml FROM nozzles WHERE id=$1 FOR UPDATE", v.NozzleID).Scan(&previous)
	if e != nil {
		return Result{}, errors.New("nozzle not found")
	}
	var active bool
	e = tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM nozzle_sessions WHERE nozzle_id=$1 AND closed_at IS NULL)", v.NozzleID).Scan(&active)
	if e != nil {
		return Result{}, e
	}
	if active {
		return Result{}, errors.New("cannot reset or replace a meter while the nozzle is in use")
	}
	var res Result
	e = tx.QueryRow(ctx, "INSERT INTO meter_events(admin_id,nozzle_id,event_type,previous_ml,effective_previous_ml,new_ml,reason,previous_session_id) VALUES($1,$2,$3,$4,$4,$5,$6,(SELECT max(id) FROM nozzle_sessions WHERE nozzle_id=$2)) RETURNING id", admin, v.NozzleID, v.Type, previous, reading, v.Reason).Scan(&res.AttendanceID)
	if e != nil {
		return Result{}, e
	}
	_, e = tx.Exec(ctx, "UPDATE nozzles SET current_ml=$1 WHERE id=$2", reading, v.NozzleID)
	if e != nil {
		return Result{}, e
	}
	_, e = tx.Exec(ctx, "INSERT INTO audit_logs(actor_id,action,entity_type,entity_id,details) VALUES($1,$2,'meter_event',$3,jsonb_build_object('nozzle_id',$4::bigint,'reason',$5::text))", admin, v.Type, res.AttendanceID, v.NozzleID, v.Reason)
	if e != nil {
		return Result{}, e
	}
	if e = finish(ctx, tx, admin, key, "meter-event", hash, res); e != nil {
		return Result{}, e
	}
	return res, nil
}
