package shifts

import (
	"testing"
	"time"
)

func TestBoundsOvernight(t *testing.T) {
	a, b, e := Bounds("2026-12-29", "22:00", "06:00")
	if e != nil {
		t.Fatal(e)
	}
	if b.Sub(a) != 8*time.Hour || a.Format(time.RFC3339) != "2026-12-29T16:30:00Z" || b.Format(time.RFC3339) != "2026-12-30T00:30:00Z" {
		t.Fatalf("got %s to %s", a, b)
	}
}
func TestOvertimeLateArrival(t *testing.T) {
	base := time.Date(2026, 1, 1, 8, 0, 0, 0, time.UTC)
	if got := Overtime(base.Add(time.Hour), base.Add(9*time.Hour), base, base.Add(8*time.Hour)); got != 0 {
		t.Fatal(got)
	}
	if got := Overtime(base.Add(time.Hour), base.Add(10*time.Hour), base, base.Add(8*time.Hour)); got != time.Hour {
		t.Fatal(got)
	}
}
