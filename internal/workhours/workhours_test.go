package workhours

import (
	"testing"
	"time"
)

func TestBounds(t *testing.T) {
	now := time.Date(2026, 12, 30, 8, 0, 0, 0, time.UTC)
	for _, tc := range []struct{ kind, date, start, end, startUTC string }{{"day", "2026-12-30", "2026-12-30", "2026-12-30", "2026-12-29T18:30:00Z"}, {"week", "2027-01-01", "2026-12-28", "2027-01-03", "2026-12-27T18:30:00Z"}, {"month", "2024-02-29", "2024-02-01", "2024-02-29", "2024-01-31T18:30:00Z"}} {
		p, e := Bounds(tc.kind, tc.date, now)
		if e != nil || p.StartDate != tc.start || p.EndDate != tc.end || p.Start.Format(time.RFC3339) != tc.startUTC {
			t.Errorf("%s %s: %+v %v", tc.kind, tc.date, p, e)
		}
	}
	if _, e := Bounds("year", "", now); e == nil {
		t.Fatal("invalid period accepted")
	}
	if _, e := Bounds("day", "2026-02-30", now); e == nil {
		t.Fatal("invalid date accepted")
	}
}
