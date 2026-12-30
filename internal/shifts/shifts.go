// Package shifts implements timezone-aware schedule calculations.
package shifts

import (
	"errors"
	"time"
	_ "time/tzdata"
)

// Bounds interprets a local calendar day and shift times in Asia/Kolkata.
// End times earlier than the start are on the following day.
func Bounds(day, start, end string) (time.Time, time.Time, error) {
	loc, e := time.LoadLocation("Asia/Kolkata")
	if e != nil {
		return time.Time{}, time.Time{}, e
	}
	d, e := time.ParseInLocation("2006-01-02", day, loc)
	if e != nil {
		return time.Time{}, time.Time{}, errors.New("invalid shift date")
	}
	s, e := time.Parse("15:04", start)
	if e != nil {
		return time.Time{}, time.Time{}, errors.New("invalid start time")
	}
	f, e := time.Parse("15:04", end)
	if e != nil {
		return time.Time{}, time.Time{}, errors.New("invalid end time")
	}
	if s.Hour() == f.Hour() && s.Minute() == f.Minute() {
		return time.Time{}, time.Time{}, errors.New("shift start and end cannot be equal")
	}
	a := time.Date(d.Year(), d.Month(), d.Day(), s.Hour(), s.Minute(), 0, 0, loc)
	b := time.Date(d.Year(), d.Month(), d.Day(), f.Hour(), f.Minute(), 0, 0, loc)
	if b.Before(a) {
		b = b.AddDate(0, 0, 1)
	}
	return a.UTC(), b.UTC(), nil
}

// Overtime is the time actually worked beyond the full scheduled duration.
func Overtime(checkIn, checkOut, scheduledStart, scheduledEnd time.Time) time.Duration {
	worked := checkOut.Sub(checkIn)
	scheduled := scheduledEnd.Sub(scheduledStart)
	if worked <= scheduled {
		return 0
	}
	return worked - scheduled
}
