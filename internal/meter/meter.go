// Package meter implements atomic nozzle handovers and reading corrections.
package meter

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Service struct{ DB *pgxpool.Pool }
type Reading struct {
	NozzleID int64  `json:"nozzle_id"`
	Litres   string `json:"litres"`
}
type CheckIn struct {
	Readings []Reading `json:"readings"`
}
type ProductPrice struct {
	ProductID int64  `json:"product_id"`
	Price     string `json:"price"`
}
type CheckOut struct {
	Readings     []Reading      `json:"readings"`
	Tests        []Reading      `json:"tests,omitempty"`
	Prices       []ProductPrice `json:"prices,omitempty"`
	PreviewToken string         `json:"preview_token,omitempty"`
}
type Result struct {
	AttendanceID int64 `json:"attendance_id"`
}

// OpeningMismatchError identifies the nozzle without revealing its confirmed reading.
type OpeningMismatchError struct {
	NozzleID   int64
	Identifier string
}

func (e *OpeningMismatchError) Error() string {
	return fmt.Sprintf("Nozzle %s: opening reading does not match. Check the reading or contact a manager.", e.Identifier)
}

// ParseLitres converts an unsigned decimal to integer millilitres without floating point.
func ParseLitres(s string) (int64, error) {
	if s == "" || strings.TrimSpace(s) != s {
		return 0, invalid("reading must be a non-negative decimal with at most three decimal places")
	}
	p := strings.Split(s, ".")
	if len(p) > 2 || p[0] == "" || (len(p) == 2 && (len(p[1]) == 0 || len(p[1]) > 3)) {
		return 0, invalid("reading must have at most three decimal places")
	}
	for _, part := range p {
		for _, c := range part {
			if c < '0' || c > '9' {
				return 0, invalid("reading must be non-negative")
			}
		}
	}
	whole, e := strconv.ParseInt(p[0], 10, 64)
	if e != nil || whole > (int64(^uint64(0)>>1)-999)/1000 {
		return 0, invalid("reading is too large")
	}
	fraction := int64(0)
	if len(p) == 2 {
		fraction, _ = strconv.ParseInt(p[1]+strings.Repeat("0", 3-len(p[1])), 10, 64)
	}
	return whole*1000 + fraction, nil
}
func normalized(rs []Reading) ([]Reading, map[int64]int64, error) {
	if len(rs) == 0 {
		return nil, nil, invalid("at least one nozzle reading is required")
	}
	cp := append([]Reading(nil), rs...)
	sort.Slice(cp, func(i, j int) bool { return cp[i].NozzleID < cp[j].NozzleID })
	vals := map[int64]int64{}
	for _, r := range cp {
		if r.NozzleID <= 0 {
			return nil, nil, invalid("invalid nozzle")
		}
		if _, ok := vals[r.NozzleID]; ok {
			return nil, nil, invalidf("nozzle %d appears more than once", r.NozzleID)
		}
		v, e := ParseLitres(r.Litres)
		if e != nil {
			return nil, nil, invalidf("nozzle %d: %w", r.NozzleID, e)
		}
		vals[r.NozzleID] = v
	}
	return cp, vals, nil
}
func begin(ctx context.Context, db *pgxpool.Pool, user int64, key, op string, payload any) (pgx.Tx, []byte, []byte, error) {
	if len(key) < 8 || len(key) > 128 {
		return nil, nil, nil, invalid("an idempotency key of 8 to 128 characters is required")
	}
	data, _ := json.Marshal(payload)
	h := sha256.Sum256(data)
	tx, e := db.Begin(ctx)
	if e != nil {
		return nil, nil, nil, e
	}
	var enabled bool
	e = tx.QueryRow(ctx, "SELECT enabled FROM users WHERE id=$1 FOR NO KEY UPDATE", user).Scan(&enabled)
	if errors.Is(e, pgx.ErrNoRows) || (e == nil && !enabled) {
		tx.Rollback(ctx)
		return nil, nil, nil, invalid("account unavailable")
	}
	if e != nil {
		tx.Rollback(ctx)
		return nil, nil, nil, e
	}
	var oldhash []byte
	var oldop string
	var response []byte
	e = tx.QueryRow(ctx, "SELECT operation,request_hash,response FROM idempotency_keys WHERE user_id=$1 AND key=$2", user, key).Scan(&oldop, &oldhash, &response)
	if e == nil {
		tx.Rollback(ctx)
		if oldop != op || string(oldhash) != string(h[:]) {
			return nil, nil, nil, invalid("idempotency key already used for a different request")
		}
		return nil, response, nil, nil
	}
	if !errors.Is(e, pgx.ErrNoRows) {
		tx.Rollback(ctx)
		return nil, nil, nil, e
	}
	return tx, nil, h[:], nil
}
func finish(ctx context.Context, tx pgx.Tx, user int64, key, op string, hash []byte, res any) error {
	b, err := json.Marshal(res)
	if err != nil {
		return err
	}
	_, e := tx.Exec(ctx, "INSERT INTO idempotency_keys(user_id,key,operation,request_hash,response) VALUES($1,$2,$3,$4,$5)", user, key, op, hash, b)
	if e != nil {
		return e
	}
	return tx.Commit(ctx)
}
func (s Service) CheckIn(ctx context.Context, user int64, key string, in CheckIn) (Result, error) {
	rs, vals, e := normalized(in.Readings)
	if e != nil {
		return Result{}, e
	}
	in.Readings = rs
	tx, old, hash, e := begin(ctx, s.DB, user, key, "check-in", in)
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
	var active bool
	e = tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM attendance_sessions WHERE user_id=$1 AND check_out_at IS NULL)", user).Scan(&active)
	if e != nil {
		return Result{}, e
	}
	if active {
		return Result{}, invalid("you already have an active attendance session")
	}

	type nrow struct{ id, product int64 }
	ns := make([]nrow, 0, len(rs))
	for _, r := range rs {
		var identifier string
		var n nrow
		var current int64
		var enabled, productEnabled bool
		e = tx.QueryRow(ctx, "SELECT n.id,n.identifier,n.product_id,n.current_ml,n.enabled,p.enabled FROM nozzles n JOIN products p ON p.id=n.product_id WHERE n.id=$1 FOR UPDATE OF n", r.NozzleID).Scan(&n.id, &identifier, &n.product, &current, &enabled, &productEnabled)
		if errors.Is(e, pgx.ErrNoRows) {
			return Result{}, invalidf("nozzle %d not found", r.NozzleID)
		}
		if e != nil {
			return Result{}, e
		}
		if !enabled || !productEnabled {
			return Result{}, invalidf("nozzle %s is disabled", identifier)
		}
		var occupied bool
		e = tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM nozzle_sessions WHERE nozzle_id=$1 AND closed_at IS NULL)", n.id).Scan(&occupied)
		if e != nil {
			return Result{}, e
		}
		if occupied {
			return Result{}, invalidf("nozzle %s is occupied", identifier)
		}
		if vals[n.id] != current {
			return Result{}, &OpeningMismatchError{NozzleID: n.id, Identifier: identifier}
		}
		ns = append(ns, n)
	}
	var checkedInAt time.Time
	if e = tx.QueryRow(ctx, "SELECT clock_timestamp()").Scan(&checkedInAt); e != nil {
		return Result{}, e
	}
	var assignmentID *int64
	var match int64
	e = tx.QueryRow(ctx, `SELECT a.id FROM shift_assignments a JOIN shifts s ON s.id=a.shift_id
 WHERE a.user_id=$1 AND s.enabled AND a.cancelled_at IS NULL AND a.starts_at-interval '30 minutes' <= $2::timestamptz AND a.ends_at>$2::timestamptz
 AND (a.starts_at<=$2::timestamptz OR NOT EXISTS (SELECT 1 FROM attendance_sessions used WHERE used.assignment_id=a.id))
 ORDER BY CASE WHEN NOT EXISTS (SELECT 1 FROM attendance_sessions used WHERE used.assignment_id=a.id) AND a.starts_at<=$2::timestamptz THEN 0 WHEN NOT EXISTS (SELECT 1 FROM attendance_sessions used WHERE used.assignment_id=a.id) THEN 1 ELSE 2 END, abs(extract(epoch from (a.starts_at-$2::timestamptz))),a.id LIMIT 1`, user, checkedInAt).Scan(&match)
	if e != nil && !errors.Is(e, pgx.ErrNoRows) {
		return Result{}, e
	}
	if e == nil {
		assignmentID = &match
	}

	var res Result
	e = tx.QueryRow(ctx, "INSERT INTO attendance_sessions(user_id,assignment_id,check_in_at) VALUES($1,$2,$3) RETURNING id", user, assignmentID, checkedInAt).Scan(&res.AttendanceID)
	if e != nil {
		return Result{}, e
	}
	for _, n := range ns {
		_, e = tx.Exec(ctx, "INSERT INTO nozzle_sessions(attendance_id,nozzle_id,product_id,submitted_opening_ml,effective_opening_ml,opened_at) VALUES($1,$2,$3,$4,$4,$5)", res.AttendanceID, n.id, n.product, vals[n.id], checkedInAt)
		if e != nil {
			return Result{}, e
		}
	}

	if e = finish(ctx, tx, user, key, "check-in", hash, res); e != nil {
		return Result{}, e
	}
	return res, nil
}
