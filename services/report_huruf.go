package services

import (
	"time"

	"arunika_backend/models"

	"github.com/google/uuid"
)

// HurufTotals are the week's three numbers.
type HurufTotals struct {
	Found             int `json:"found"`
	LettersRecognised int `json:"letters_recognised"`
	Built             int `json:"built"`
}

// ReportWindowDates is the mastery window.
type ReportWindowDates struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// LetterMastery is one tile of the A–Z grid.
type LetterMastery struct {
	Letter     string         `json:"letter"`
	State      string         `json:"state"`
	Found      int            `json:"found"`
	Built      int            `json:"built"`
	Attempts   int            `json:"attempts"`
	Words      []string       `json:"words"`
	Confusions map[string]int `json:"confusions"`
}

// ReportGoal is a PAUD goal; Level is set for the level-bound ones.
type ReportGoal struct {
	Key      string `json:"key"`
	Status   string `json:"status"`
	Progress int    `json:"progress"`
	Level    *int   `json:"level"`
}

// HurufReport is the letter detail. Premium fields are nil, and so absent
// from the JSON, for a free account.
type HurufReport struct {
	ReportPeriod
	Totals    HurufTotals        `json:"totals"`
	TipLocked bool               `json:"tip_locked"`
	Window    *ReportWindowDates `json:"window,omitempty"`
	Mastery   *[]LetterMastery   `json:"mastery,omitempty"`
	Goals     *[]ReportGoal      `json:"goals,omitempty"`
	// Tip is **string so premium can send null and free can omit the key.
	Tip **string `json:"tip,omitempty"`
}

var goalLevels = map[string]int{"bunyi_awal": 1, "suku_kata": 2, "susun_huruf": 3}

func reportState(mastery string) string {
	switch mastery {
	case models.BhMasteryLancar:
		return models.ReportStateStrong
	case models.BhMasteryBelajar:
		return models.ReportStateNearly
	default:
		return models.ReportStatePractice
	}
}

// hurufWindow is the 14 days before until, per letter.
func (s *ReportService) hurufWindow(childID uuid.UUID, until time.Time) (map[string]*bhLetterAgg, error) {
	return bhLetterWindow(s.db, childID, until.Add(-bhMasteryWindowDays*24*time.Hour), until, "")
}

func hurufMastery(window map[string]*bhLetterAgg) []LetterMastery {
	out := make([]LetterMastery, 0, reportTotalLetters)
	for l := 'A'; l <= 'Z'; l++ {
		a := window[string(l)]
		if a == nil {
			a = newBhLetterAgg()
		}
		out = append(out, LetterMastery{
			Letter: string(l), State: reportState(bhMastery(a.Found, a.Built, a.Confusions)),
			Found: a.Found, Built: a.Built, Attempts: a.Attempts, Words: a.Words, Confusions: a.Confusions,
		})
	}
	return out
}

func (s *ReportService) fillHurufCard(card *FeatureCard, c *models.Children, w ReportWeek, premium bool) error {
	window, err := s.hurufWindow(c.ID, s.until(w))
	if err != nil {
		return err
	}
	strong := 0
	for _, m := range hurufMastery(window) {
		if m.State == models.ReportStateStrong {
			strong++
		}
	}
	total := reportTotalLetters
	card.StrongLetters, card.TotalLetters = &strong, &total
	if premium {
		card.Tip, err = s.hurufTip(c, w, window)
	}
	return err
}

// Huruf builds the letter detail page.
func (s *ReportService) Huruf(userID, childID uuid.UUID, week string) (*HurufReport, error) {
	c, w, premium, err := s.open(userID, childID, week)
	if err != nil {
		return nil, err
	}
	r := &HurufReport{ReportPeriod: s.period(w, premium), TipLocked: !premium}
	if r.Totals.Found, r.Totals.LettersRecognised, r.Totals.Built, err = bhWeekTotals(s.db, childID, w.From, w.To); err != nil {
		return nil, err
	}
	if !premium {
		return r, nil
	}

	until := s.until(w)
	window, err := s.hurufWindow(childID, until)
	if err != nil {
		return nil, err
	}
	mastery := hurufMastery(window)
	r.Mastery = &mastery
	r.Window = &ReportWindowDates{
		From: until.Add(-bhMasteryWindowDays * 24 * time.Hour).In(reportZone).Format("2006-01-02"),
		To:   until.Add(-time.Nanosecond).In(reportZone).Format("2006-01-02"),
	}
	stored, err := bhGoals(s.db, childID)
	if err != nil {
		return nil, err
	}
	goals := make([]ReportGoal, 0, len(stored))
	for _, g := range stored {
		out := ReportGoal{Key: g.Key, Status: g.Status, Progress: g.Progress}
		if level, ok := goalLevels[g.Key]; ok {
			out.Level = &level
		}
		goals = append(goals, out)
	}
	r.Goals = &goals
	tip, err := s.hurufTip(c, w, window)
	if err != nil {
		return nil, err
	}
	r.Tip = &tip
	return r, nil
}
