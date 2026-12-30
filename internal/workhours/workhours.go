// Package workhours calculates staff time within local calendar periods.
package workhours

import (
	"context"
	"errors"
	"fmt"
	"time"
	_ "time/tzdata"

	"github.com/jackc/pgx/v5/pgxpool"
)

const timezone = "Asia/Kolkata"

type Period struct {
	Kind      string    `json:"period"`
	Start     time.Time `json:"-"`
	End       time.Time `json:"-"`
	StartDate string    `json:"start_date"`
	EndDate   string    `json:"end_date"`
}

type StaffTotal struct {
	ID       int64  `json:"id"`
	Username string `json:"username"`
	Name     string `json:"name"`
	Enabled  bool   `json:"enabled"`
	Seconds  int64  `json:"total_seconds"`
	Ongoing  bool   `json:"ongoing"`
}

type Report struct {
	Period    string       `json:"period"`
	StartDate string       `json:"start_date"`
	EndDate   string       `json:"end_date"`
	AsOf      time.Time    `json:"as_of"`
	Shift     string       `json:"shift"`
	Staff     []StaffTotal `json:"staff"`
}

// Bounds returns an inclusive start and exclusive end in UTC for a local day,
// Monday-Sunday week, or calendar month containing date.
func Bounds(kind, date string, now time.Time) (Period, error) {
	loc, err := time.LoadLocation(timezone)
	if err != nil {
		return Period{}, err
	}
	if kind == "" {
		kind = "month"
	}
	var day time.Time
	if date == "" {
		local := now.In(loc)
		day = time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, loc)
	} else {
		day, err = time.ParseInLocation("2006-01-02", date, loc)
		if err != nil {
			return Period{}, errors.New("date must be in YYYY-MM-DD format")
		}
	}
	var start, end time.Time
	switch kind {
	case "day":
		start = day
		end = start.AddDate(0, 0, 1)
	case "week":
		start = day.AddDate(0, 0, -(int(day.Weekday())+6)%7)
		end = start.AddDate(0, 0, 7)
	case "month":
		start = time.Date(day.Year(), day.Month(), 1, 0, 0, 0, 0, loc)
		end = start.AddDate(0, 1, 0)
	default:
		return Period{}, fmt.Errorf("period must be day, week, or month")
	}
	return Period{Kind: kind, Start: start.UTC(), End: end.UTC(), StartDate: start.Format("2006-01-02"), EndDate: end.AddDate(0, 0, -1).Format("2006-01-02")}, nil
}

type Service struct{ DB *pgxpool.Pool }

// Report clips every attendance session to the selected period and as-of time.
// It counts a session once regardless of the number of nozzles used.
func (s Service) Report(ctx context.Context, p Period, asOf time.Time, shiftID int64) (Report, error) {
	rows, err := s.DB.Query(ctx, `SELECT u.id,u.username,u.name,u.enabled,
 COALESCE(FLOOR(SUM(CASE WHEN a.id IS NOT NULL THEN EXTRACT(EPOCH FROM (LEAST(COALESCE(a.check_out_at,$3::timestamptz),$2::timestamptz,$3::timestamptz)-GREATEST(a.check_in_at,$1::timestamptz))) END)),0)::bigint AS total_seconds,
 COALESCE(BOOL_OR(a.id IS NOT NULL AND (a.check_out_at IS NULL OR a.check_out_at>$3::timestamptz)),false) AS ongoing
 FROM users u LEFT JOIN attendance_sessions a ON a.user_id=u.id AND a.check_in_at<LEAST($2::timestamptz,$3::timestamptz) AND COALESCE(a.check_out_at,$3::timestamptz)>$1::timestamptz
 AND ($4::bigint=0 OR ($4=-1 AND a.assignment_id IS NULL) OR ($4>0 AND EXISTS (SELECT 1 FROM shift_assignments sa WHERE sa.id=a.assignment_id AND sa.shift_id=$4)))
 WHERE u.role='staff' GROUP BY u.id,u.username,u.name,u.enabled ORDER BY total_seconds DESC,u.name,u.id`, p.Start, p.End, asOf.UTC(), shiftID)
	if err != nil {
		return Report{}, err
	}
	defer rows.Close()
	shift := "all"
	if shiftID == -1 {
		shift = "unassigned"
	} else if shiftID > 0 {
		shift = fmt.Sprint(shiftID)
	}
	report := Report{Shift: shift, Period: p.Kind, StartDate: p.StartDate, EndDate: p.EndDate, AsOf: asOf.UTC(), Staff: []StaffTotal{}}
	for rows.Next() {
		var row StaffTotal
		if err = rows.Scan(&row.ID, &row.Username, &row.Name, &row.Enabled, &row.Seconds, &row.Ongoing); err != nil {
			return Report{}, err
		}
		report.Staff = append(report.Staff, row)
	}
	return report, rows.Err()
}
