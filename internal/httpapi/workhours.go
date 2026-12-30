package httpapi

import (
	"encoding/csv"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"pumpflow/internal/auth"
	"pumpflow/internal/workhours"
)

func (a *API) workHoursReport(w http.ResponseWriter, r *http.Request) (workhours.Report, bool) {
	var now time.Time
	if err := a.DB.QueryRow(r.Context(), `SELECT clock_timestamp()`).Scan(&now); err != nil {
		slog.Error("work hours clock failed", "error", err)
		failure(w, 500, "database request failed")
		return workhours.Report{}, false
	}
	period, err := workhours.Bounds(r.URL.Query().Get("period"), r.URL.Query().Get("date"), now)
	if err != nil {
		failure(w, 400, err.Error())
		return workhours.Report{}, false
	}
	var shiftID int64
	if raw := r.URL.Query().Get("shift_id"); raw != "" {
		if raw == "unassigned" {
			shiftID = -1
		} else {
			shiftID, err = strconv.ParseInt(raw, 10, 64)
			if err != nil || shiftID <= 0 {
				failure(w, 400, "invalid shift_id")
				return workhours.Report{}, false
			}
		}
	}
	report, err := (workhours.Service{DB: a.DB}).Report(r.Context(), period, now, shiftID)
	if err != nil {
		slog.Error("work hours report failed", "error", err)
		failure(w, 500, "database request failed")
		return workhours.Report{}, false
	}
	return report, true
}
func (a *API) workHours(w http.ResponseWriter, r *http.Request, _ auth.User) {
	report, ok := a.workHoursReport(w, r)
	if ok {
		respond(w, 200, report)
	}
}
func (a *API) workHoursCSV(w http.ResponseWriter, r *http.Request, _ auth.User) {
	report, ok := a.workHoursReport(w, r)
	if !ok {
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="pumpflow-work-hours.csv"`)
	w.Header().Set("Cache-Control", "no-store")
	out := csv.NewWriter(w)
	_ = out.Write([]string{"Employee", "Username", "Period start", "Period end", "Shift ID or selection", "Worked seconds", "Active session included", "As of"})
	for _, staff := range report.Staff {
		_ = out.Write([]string{csvText(staff.Name), csvText(staff.Username), report.StartDate, report.EndDate, report.Shift, strconv.FormatInt(staff.Seconds, 10), strconv.FormatBool(staff.Ongoing), report.AsOf.Format(time.RFC3339)})
	}
	out.Flush()
	if err := out.Error(); err != nil {
		slog.Error("work hours CSV export failed", "error", err)
	}
}
