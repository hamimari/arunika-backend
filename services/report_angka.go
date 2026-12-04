package services

import (
	"time"

	"arunika_backend/models"

	"github.com/google/uuid"
)

// AngkaHeader is the current level summary (shown to everyone).
type AngkaHeader struct {
	Age            int               `json:"age"`
	Level          int               `json:"level"`
	Range          models.AngkaRange `json:"range"`
	LevelsDone     int               `json:"levels_done"`
	LevelsTotal    int               `json:"levels_total"`
	Stars          int               `json:"stars"`
	StarsMax       int               `json:"stars_max"`
	DaysPlayedWeek int               `json:"days_played_week"`
}

// ReportCountAccuracy is one count with its state (nil with no answers).
type ReportCountAccuracy struct {
	AngkaCountAccuracy
	State *string `json:"state"`
}

// ReportDigit is one Tebalkan digit.
type ReportDigit struct {
	Digit int  `json:"digit"`
	Done  bool `json:"done"`
}

// AngkaWeekReport is the number detail. Premium fields are nil, and so
// absent from the JSON, for a free account.
type AngkaWeekReport struct {
	ReportPeriod
	Header     AngkaHeader            `json:"header"`
	TipLocked  bool                   `json:"tip_locked"`
	PerCount   *[]ReportCountAccuracy `json:"per_count,omitempty"`
	WeakCounts *[]int                 `json:"weak_counts,omitempty"`
	PerMethod  *[]AngkaModeAccuracy   `json:"per_method,omitempty"`
	Digits     *[]ReportDigit         `json:"digits,omitempty"`
	Tip        **string               `json:"tip,omitempty"`
}

func angkaState(pct *int) *string {
	if pct == nil {
		return nil
	}
	s := models.ReportStatePractice
	switch {
	case *pct >= 85:
		s = models.ReportStateStrong
	case *pct >= 60:
		s = models.ReportStateNearly
	}
	return &s
}

func (s *ReportService) angkaCore(c *models.Children, w ReportWeek) (*AngkaReport, []int, error) {
	until := s.until(w)
	core, err := angkaReportCore(s.db, c, s.now(), until, &w.From, &w.To)
	if err != nil {
		return nil, nil, err
	}
	weak, err := weakCounts(s.db, c.ID, core.Range.Min, core.Range.Max, until.Add(-reportWindow), until)
	return core, weak, err
}

func (s *ReportService) fillAngkaCard(card *FeatureCard, c *models.Children, w ReportWeek, premium bool) error {
	core, weak, err := s.angkaCore(c, w)
	if err != nil {
		return err
	}
	rng, done, total := core.Range, core.LevelsDone, core.LevelsTotal
	card.Range, card.LevelsDone, card.LevelsTotal = &rng, &done, &total
	if premium {
		card.Tip, err = s.angkaTip(c, w, core, weak)
	}
	return err
}

// Angka builds the number detail page.
func (s *ReportService) Angka(userID, childID uuid.UUID, week string) (*AngkaWeekReport, error) {
	c, w, premium, err := s.open(userID, childID, week)
	if err != nil {
		return nil, err
	}
	core, weak, err := s.angkaCore(c, w)
	if err != nil {
		return nil, err
	}
	r := &AngkaWeekReport{
		ReportPeriod: s.period(w, premium), TipLocked: !premium,
		Header: AngkaHeader{
			Age: core.Age, Level: core.Level, Range: core.Range, LevelsDone: core.LevelsDone,
			LevelsTotal: core.LevelsTotal, Stars: core.Stars, StarsMax: core.StarsMax, DaysPlayedWeek: core.DaysPlayedWeek,
		},
	}
	if !premium {
		return r, nil
	}
	perCount := make([]ReportCountAccuracy, 0, len(core.PerCount))
	for _, a := range core.PerCount {
		perCount = append(perCount, ReportCountAccuracy{AngkaCountAccuracy: a, State: angkaState(a.Pct)})
	}
	done := map[int]bool{}
	for _, d := range core.TracingDone {
		done[d] = true
	}
	digits := make([]ReportDigit, 0, 10)
	for d := 0; d <= 9; d++ {
		digits = append(digits, ReportDigit{Digit: d, Done: done[d]})
	}
	tip, err := s.angkaTip(c, w, core, weak)
	if err != nil {
		return nil, err
	}
	methods := core.PerMode
	r.PerCount, r.WeakCounts, r.PerMethod, r.Digits, r.Tip = &perCount, &weak, &methods, &digits, &tip
	return r, nil
}

// reportAge is the child's age in years, or nil when unknown.
func reportAge(c *models.Children, now time.Time) *int { return childAge(c.DateOfBirth, now) }
