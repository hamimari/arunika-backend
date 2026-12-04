package services

import (
	"errors"
	"fmt"
	"time"
)

// ErrInvalidWeek is a malformed or out-of-range ?week= (400 INVALID_WEEK).
var ErrInvalidWeek = errors.New("invalid week")

// reportWeeksBack is how many past weeks a parent can step back to.
const reportWeeksBack = 11

// reportZone is the report's calendar (WIB for everyone).
var reportZone = bhJakarta

func reportLocalDay(t time.Time) time.Time { return bhDay(t) }

// ReportWeek is one Monday-to-Sunday week. To is the next Monday 00:00.
type ReportWeek struct {
	ISO      string
	From, To time.Time
	current  time.Time // Monday of the week containing "now"
}

func (w ReportWeek) FromDate() string { return w.From.Format("2006-01-02") }
func (w ReportWeek) ToDate() string   { return w.To.AddDate(0, 0, -1).Format("2006-01-02") }

// IsCurrent reports whether this is the running week.
func (w ReportWeek) IsCurrent() bool { return w.From.Equal(w.current) }

// Prev is the week before, or nil when it is out of range.
func (w ReportWeek) Prev() *string {
	p := w.From.AddDate(0, 0, -7)
	if p.Before(w.current.AddDate(0, 0, -7*reportWeeksBack)) {
		return nil
	}
	s := isoWeekString(p)
	return &s
}

// Next is the week after, or nil for the current week.
func (w ReportWeek) Next() *string {
	if !w.From.Before(w.current) {
		return nil
	}
	s := isoWeekString(w.From.AddDate(0, 0, 7))
	return &s
}

func isoWeekString(t time.Time) string {
	y, n := t.ISOWeek()
	return fmt.Sprintf("%d-W%02d", y, n)
}

func mondayOf(t time.Time) time.Time {
	l := t.In(reportZone)
	d := time.Date(l.Year(), l.Month(), l.Day(), 0, 0, 0, 0, reportZone)
	return d.AddDate(0, 0, -((int(d.Weekday()) + 6) % 7))
}

// ParseReportWeek reads "YYYY-Www"; empty means the current week.
func ParseReportWeek(week string, now time.Time) (ReportWeek, error) {
	current := mondayOf(now)
	from := current
	if week != "" {
		var y, n int
		if _, err := fmt.Sscanf(week, "%d-W%d", &y, &n); err != nil || y < 2000 || y > 9999 || n < 1 || n > 53 {
			return ReportWeek{}, ErrInvalidWeek
		}
		// Jan 4 is always in ISO week 1.
		from = mondayOf(time.Date(y, 1, 4, 12, 0, 0, 0, reportZone)).AddDate(0, 0, 7*(n-1))
		if gy, gn := from.ISOWeek(); gy != y || gn != n || isoWeekString(from) != week {
			return ReportWeek{}, ErrInvalidWeek
		}
	}
	if from.After(current) || from.Before(current.AddDate(0, 0, -7*reportWeeksBack)) {
		return ReportWeek{}, ErrInvalidWeek
	}
	return ReportWeek{ISO: isoWeekString(from), From: from, To: from.AddDate(0, 0, 7), current: current}, nil
}
