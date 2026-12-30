package meter

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
)

type Correction struct {
	SessionID    int64  `json:"session_id"`
	Litres       string `json:"litres"`
	Reason       string `json:"reason"`
	ConfirmNext  bool   `json:"confirm_next"`
	PreviewToken string `json:"preview_token,omitempty"`
}
type Impact struct {
	SessionID            int64  `json:"session_id"`
	NozzleID             int64  `json:"nozzle_id"`
	NozzleIdentifier     string `json:"nozzle_identifier"`
	NextSessionID        *int64 `json:"next_session_id"`
	NextEventID          *int64 `json:"next_event_id"`
	NextEventType        string `json:"next_event_type"`
	NextEventNewML       *int64 `json:"next_event_new_ml"`
	OriginalOpeningML    int64  `json:"original_opening_ml"`
	OriginalClosingML    int64  `json:"original_closing_ml"`
	PreviousClosingML    int64  `json:"previous_closing_ml"`
	CorrectedClosingML   int64  `json:"corrected_closing_ml"`
	PreviousSalesML      int64  `json:"previous_sales_ml"`
	CorrectedSalesML     int64  `json:"corrected_sales_ml"`
	NextPreviousSalesML  *int64 `json:"next_previous_sales_ml"`
	NextCorrectedSalesML *int64 `json:"next_corrected_sales_ml"`
	NextIsActive         bool   `json:"next_is_active"`
	ExpectedOpeningML    int64  `json:"expected_opening_ml"`
	PreviewToken         string `json:"preview_token"`
}

func correctionImpact(ctx context.Context, tx pgx.Tx, c Correction) (Impact, int64, error) {
	var out Impact
	v, e := ParseLitres(c.Litres)
	if e != nil {
		return out, 0, e
	}
	if c.SessionID <= 0 {
		return out, 0, errors.New("invalid session")
	}
	var nozzle int64
	e = tx.QueryRow(ctx, "SELECT nozzle_id FROM nozzle_sessions WHERE id=$1", c.SessionID).Scan(&nozzle)
	if errors.Is(e, pgx.ErrNoRows) {
		return out, 0, errors.New("session not found")
	}
	if e != nil {
		return out, 0, e
	}
	var current int64
	e = tx.QueryRow(ctx, "SELECT current_ml,identifier FROM nozzles WHERE id=$1 FOR UPDATE", nozzle).Scan(&current, &out.NozzleIdentifier)
	if e != nil {
		return out, 0, e
	}
	var effectiveOpening, testML int64
	var closed bool
	e = tx.QueryRow(ctx, "SELECT id,nozzle_id,submitted_opening_ml,submitted_closing_ml,effective_opening_ml,effective_closing_ml,closed_at IS NOT NULL,test_ml FROM nozzle_sessions WHERE id=$1 AND closed_at IS NOT NULL FOR UPDATE", c.SessionID).Scan(&out.SessionID, &out.NozzleID, &out.OriginalOpeningML, &out.OriginalClosingML, &effectiveOpening, &out.PreviousClosingML, &closed, &testML)
	if errors.Is(e, pgx.ErrNoRows) {
		return out, 0, errors.New("only completed sessions can be corrected")
	}
	if e != nil {
		return out, 0, e
	}
	if v < effectiveOpening || v-effectiveOpening < testML {
		return out, 0, errors.New("corrected reading would produce negative sales")
	}
	out.CorrectedClosingML = v
	out.PreviousSalesML = out.PreviousClosingML - effectiveOpening - testML
	out.CorrectedSalesML = v - effectiveOpening - testML
	out.ExpectedOpeningML = current
	// A reset immediately after this session starts a new independent meter epoch.
	// Its original previous reading remains immutable; only its effective boundary changes.
	var eventID, eventPrevious, eventNew int64
	var eventType string
	e = tx.QueryRow(ctx, "SELECT id,event_type,effective_previous_ml,new_ml FROM meter_events WHERE nozzle_id=$1 AND previous_session_id=$2 ORDER BY id LIMIT 1 FOR UPDATE", nozzle, c.SessionID).Scan(&eventID, &eventType, &eventPrevious, &eventNew)
	if e != nil && !errors.Is(e, pgx.ErrNoRows) {
		return out, 0, e
	}
	if e == nil {
		if eventPrevious != out.PreviousClosingML {
			return out, 0, errors.New("meter event history is inconsistent")
		}
		out.NextEventID = &eventID
		out.NextEventType = eventType
		out.NextEventNewML = &eventNew
		raw, _ := json.Marshal(out)
		digest := sha256.Sum256(raw)
		out.PreviewToken = hex.EncodeToString(digest[:])
		return out, 0, nil
	}

	var nextID, nextOpening, nextUser, nextTest int64
	var nextClosing *int64
	e = tx.QueryRow(ctx, "SELECT ns.id,ns.effective_opening_ml,ns.effective_closing_ml,a.user_id,ns.test_ml FROM nozzle_sessions ns JOIN attendance_sessions a ON a.id=ns.attendance_id WHERE ns.nozzle_id=$1 AND ns.id>$2 ORDER BY ns.id LIMIT 1 FOR UPDATE OF ns", nozzle, c.SessionID).Scan(&nextID, &nextOpening, &nextClosing, &nextUser, &nextTest)
	if e != nil && !errors.Is(e, pgx.ErrNoRows) {
		return out, 0, e
	}
	if e == nil {
		if nextOpening != out.PreviousClosingML {
			return out, 0, errors.New("meter history is inconsistent")
		}
		if nextClosing != nil && (v > *nextClosing || *nextClosing-v < nextTest) {
			return out, 0, errors.New("corrected reading would make the next session negative")
		}
		out.NextSessionID = &nextID
		out.NextIsActive = nextClosing == nil
		if out.NextIsActive {
			if current != out.PreviousClosingML {
				return out, 0, errors.New("current meter reading does not match session history")
			}
			out.ExpectedOpeningML = v
		}
		if nextClosing != nil {
			before := *nextClosing - nextOpening - nextTest
			after := *nextClosing - v - nextTest
			out.NextPreviousSalesML = &before
			out.NextCorrectedSalesML = &after
		}
	} else {
		if current != out.PreviousClosingML {
			return out, 0, errors.New("current meter reading does not match session history")
		}
		out.ExpectedOpeningML = v
	}
	raw, _ := json.Marshal(out)
	digest := sha256.Sum256(raw)
	out.PreviewToken = hex.EncodeToString(digest[:])
	return out, nextUser, nil
}
func (s Service) PreviewCorrection(ctx context.Context, c Correction) (Impact, error) {
	tx, e := s.DB.Begin(ctx)
	if e != nil {
		return Impact{}, e
	}
	defer tx.Rollback(ctx)
	out, _, e := correctionImpact(ctx, tx, c)
	return out, e
}
func (s Service) Correct(ctx context.Context, admin int64, key string, c Correction) (Impact, error) {
	if strings.TrimSpace(c.Reason) == "" || len(c.Reason) > 2000 {
		return Impact{}, errors.New("a correction reason is required")
	}
	tx, old, hash, e := begin(ctx, s.DB, admin, key, "correction", c)
	if e != nil {
		return Impact{}, e
	}
	if old != nil {
		var saved Impact
		if json.Unmarshal(old, &saved) != nil {
			return Impact{}, errors.New("invalid saved response")
		}
		return saved, nil
	}
	defer tx.Rollback(ctx)
	var isAdmin bool
	if e = tx.QueryRow(ctx, "SELECT role = 'admin' FROM users WHERE id=$1", admin).Scan(&isAdmin); e != nil || !isAdmin {
		return Impact{}, errors.New("administrator access required")
	}
	out, nextUser, e := correctionImpact(ctx, tx, c)
	if e != nil {
		return Impact{}, e
	}
	if c.PreviewToken == "" || c.PreviewToken != out.PreviewToken {
		return Impact{}, errors.New("correction impact has changed; preview it again")
	}
	if (out.NextSessionID != nil || out.NextEventID != nil) && !c.ConfirmNext {
		return Impact{}, errors.New("explicit confirmation is required to adjust the following boundary")
	}
	_, e = tx.Exec(ctx, "UPDATE nozzle_sessions SET effective_closing_ml=$1 WHERE id=$2", out.CorrectedClosingML, out.SessionID)
	if e != nil {
		return Impact{}, e
	}
	if out.NextSessionID != nil {
		_, e = tx.Exec(ctx, "UPDATE nozzle_sessions SET effective_opening_ml=$1 WHERE id=$2", out.CorrectedClosingML, *out.NextSessionID)
		if e != nil {
			return Impact{}, e
		}
		if out.NextIsActive {
			if _, e = tx.Exec(ctx, "UPDATE nozzles SET current_ml=$1 WHERE id=$2", out.CorrectedClosingML, out.NozzleID); e != nil {
				return Impact{}, e
			}
			_, e = tx.Exec(ctx, "INSERT INTO notifications(user_id,message) VALUES($1,$2)", nextUser, fmt.Sprintf("An administrator corrected the opening reading for nozzle %s. Please contact an administrator for details.", out.NozzleIdentifier))
			if e != nil {
				return Impact{}, e
			}
		}
	} else if out.NextEventID != nil {
		_, e = tx.Exec(ctx, "UPDATE meter_events SET effective_previous_ml=$1 WHERE id=$2", out.CorrectedClosingML, *out.NextEventID)
		if e != nil {
			return Impact{}, e
		}
	} else {
		_, e = tx.Exec(ctx, "UPDATE nozzles SET current_ml=$1 WHERE id=$2", out.CorrectedClosingML, out.NozzleID)
		if e != nil {
			return Impact{}, e
		}
	}
	var correctionID int64
	e = tx.QueryRow(ctx, "INSERT INTO meter_corrections(admin_id,nozzle_id,session_id,next_session_id,original_closing_ml,previous_closing_ml,corrected_closing_ml,previous_sales_ml,corrected_sales_ml,next_previous_sales_ml,next_corrected_sales_ml,reason,next_event_id) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13) RETURNING id", admin, out.NozzleID, out.SessionID, out.NextSessionID, out.OriginalClosingML, out.PreviousClosingML, out.CorrectedClosingML, out.PreviousSalesML, out.CorrectedSalesML, out.NextPreviousSalesML, out.NextCorrectedSalesML, c.Reason, out.NextEventID).Scan(&correctionID)
	if e != nil {
		return Impact{}, e
	}
	_, e = tx.Exec(ctx, "INSERT INTO audit_logs(actor_id,action,entity_type,entity_id,details) VALUES($1,'correct','meter_correction',$2,jsonb_build_object('session_id',$3::bigint,'reason',$4::text))", admin, correctionID, c.SessionID, c.Reason)
	if e != nil {
		return Impact{}, e
	}
	if e = finish(ctx, tx, admin, key, "correction", hash, out); e != nil {
		return Impact{}, e
	}
	return out, nil
}
