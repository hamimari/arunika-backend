package services

import (
	"time"

	"arunika_backend/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// Berburu Huruf numbers shared by the BH report, the parent report and the
// mastery job, so they cannot disagree.

// bhWeekTotals counts one child's week, ignoring checks reported "bukan itu".
func bhWeekTotals(tx *gorm.DB, childID uuid.UUID, from, to time.Time) (found, lettersRecognised, built int, err error) {
	var tot struct {
		Found        int
		LettersKnown int
		Built        int
	}
	err = tx.Model(&models.BhCheck{}).
		Select(`COUNT(DISTINCT word_id) FILTER (WHERE outcome IN ('right','other_letter')) AS found,
			COUNT(DISTINCT letter) FILTER (WHERE outcome = 'right') AS letters_known,
			COUNT(*) FILTER (WHERE outcome = 'right' AND built) AS built`).
		Where("child_id = ? AND created_at >= ? AND created_at < ? AND NOT reported", childID, from, to).
		Scan(&tot).Error
	return tot.Found, tot.LettersKnown, tot.Built, err
}

// bhLetterAgg is one letter's checks in a window. Found counts right checks.
type bhLetterAgg struct {
	Found      int
	Built      int
	Attempts   int
	Words      []string
	Confusions map[string]int
}

func newBhLetterAgg() *bhLetterAgg {
	return &bhLetterAgg{Words: []string{}, Confusions: map[string]int{}}
}

// bhLetterWindow aggregates a child's checks per letter in [since, until).
// A zero until leaves the window open; letter "" means every letter.
func bhLetterWindow(tx *gorm.DB, childID uuid.UUID, since, until time.Time, letter string) (map[string]*bhLetterAgg, error) {
	where := "c.child_id = ? AND c.created_at >= ?"
	args := []interface{}{childID, since}
	if !until.IsZero() {
		where += " AND c.created_at < ?"
		args = append(args, until)
	}
	if letter != "" {
		where += " AND c.letter = ?"
		args = append(args, letter)
	}
	out := map[string]*bhLetterAgg{}
	get := func(l string) *bhLetterAgg {
		if out[l] == nil {
			out[l] = newBhLetterAgg()
		}
		return out[l]
	}

	var rows []struct {
		Letter   string
		Attempts int
		Found    int
		Built    int
	}
	// #nosec G202 -- where is built from constants only.
	if err := tx.Raw(`SELECT c.letter, COUNT(*) AS attempts,
			COUNT(*) FILTER (WHERE c.outcome = 'right') AS found,
			COUNT(*) FILTER (WHERE c.outcome = 'right' AND c.built) AS built
		FROM bh_checks c WHERE `+where+` GROUP BY c.letter`, args...).Scan(&rows).Error; err != nil {
		return nil, err
	}
	for _, r := range rows {
		a := get(r.Letter)
		a.Attempts, a.Found, a.Built = r.Attempts, r.Found, r.Built
	}

	var words []struct {
		Letter string
		Word   string
	}
	// #nosec G202 -- where is built from constants only.
	if err := tx.Raw(`SELECT DISTINCT c.letter, w.word FROM bh_checks c JOIN bh_words w ON w.id = c.word_id
		WHERE `+where+` AND c.outcome = 'right' ORDER BY c.letter, w.word`, args...).Scan(&words).Error; err != nil {
		return nil, err
	}
	for _, w := range words {
		a := get(w.Letter)
		a.Words = append(a.Words, w.Word)
	}

	// Confusions: another letter's word photographed for this letter, or a
	// "bukan itu" report whose real word starts with another letter.
	var conf []struct {
		Letter string
		Other  string
		N      int
	}
	// #nosec G202 -- where is built from constants only.
	if err := tx.Raw(`SELECT c.letter AS letter, w.letter AS other, COUNT(*) AS n
		FROM bh_checks c
		JOIN bh_words w ON w.id = CASE WHEN c.reported AND c.actual_word_id IS NOT NULL THEN c.actual_word_id ELSE c.word_id END
		WHERE `+where+` AND (c.outcome = 'other_letter' OR c.reported) AND w.letter <> c.letter
		GROUP BY c.letter, w.letter`, args...).Scan(&conf).Error; err != nil {
		return nil, err
	}
	for _, c := range conf {
		get(c.Letter).Confusions[c.Other] = c.N
	}
	return out, nil
}

// bhFocus is the letter pair confused most; ties pick the alphabetically
// first confused-with letter, then the first target letter.
func bhFocus(letters map[string]*bhLetterAgg) *BhSuggestion {
	var best *BhSuggestion
	bestN := 0
	for l := 'A'; l <= 'Z'; l++ {
		a := letters[string(l)]
		if a == nil {
			continue
		}
		for other, n := range a.Confusions {
			if n > bestN || (n == bestN && best != nil && other < best.ConfusedWith) {
				bestN, best = n, &BhSuggestion{Letter: string(l), ConfusedWith: other}
			}
		}
	}
	return best
}

// bhGoals are the PAUD goals over everything the child has done.
func bhGoals(tx *gorm.DB, childID uuid.UUID) ([]BhReportGoal, error) {
	var lv []struct {
		Level  int
		Total  int
		Right  int
		Builts int
	}
	if err := tx.Model(&models.BhCheck{}).
		Select("level, COUNT(*) AS total, COUNT(*) FILTER (WHERE outcome = 'right') AS right, COUNT(*) FILTER (WHERE built) AS builts").
		Where("child_id = ?", childID).Group("level").Scan(&lv).Error; err != nil {
		return nil, err
	}
	byLevel := map[int]struct{ total, right, built int }{}
	for _, l := range lv {
		byLevel[l.Level] = struct{ total, right, built int }{l.Total, l.Right, l.Builts}
	}
	goal := func(key string, total, right int) BhReportGoal {
		switch {
		case right > 0 && total > 0 && right*100/total >= 80:
			return BhReportGoal{Key: key, Status: "done", Progress: 100}
		case right > 0 && total > 0:
			return BhReportGoal{Key: key, Status: "progress", Progress: right * 100 / total}
		default:
			return BhReportGoal{Key: key, Status: "not_started"}
		}
	}
	l1, l2, l3 := byLevel[1], byLevel[2], byLevel[3]
	return []BhReportGoal{
		goal("bentuk_nama_huruf", l1.total+l2.total+l3.total, l1.right+l2.right+l3.right),
		goal("bunyi_awal", l1.total, l1.right),
		goal("suku_kata", l2.total, l2.right),
		goal("susun_huruf", l3.total, l3.built),
	}, nil
}
