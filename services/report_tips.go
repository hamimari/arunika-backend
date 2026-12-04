package services

import (
	"regexp"
	"sort"
	"strconv"
	"strings"

	"arunika_backend/models"
)

// TipContext is what a tip's rule matches on and what fills its placeholders.
type TipContext struct {
	ChildName    string
	ChildAge     *int
	WeekNumber   int
	Letter       string
	ConfusedWith string
	Examples     []string
	AngkaAge     int
	Jumlah, Maks int
}

// Built-in texts, used when no live tip matches.
var defaultTips = map[string]string{
	models.TipRuleHurufConfusion:  "{nama} sering tertukar {huruf_kecil} dan {tertukar_kecil}. Ajak ia mengucapkan bunyi keduanya bergantian.",
	models.TipRuleHurufNextLetter: "Minggu depan, ajak {nama} berburu benda berawalan {huruf} di rumah.",
	models.TipRuleAngkaAge:        "Saat makan, ajak {nama} menghitung {jumlah} sendok sambil menyentuhnya satu per satu.",
	models.TipRuleUmum:            "Ajak {nama} bercerita tentang permainan favoritnya minggu ini.",
}

// AllowedPlaceholders are the tokens a tip of this rule may use.
func AllowedPlaceholders(rule string) []string {
	out := []string{"{nama}"}
	switch rule {
	case models.TipRuleHurufConfusion:
		out = append(out, "{huruf}", "{huruf_kecil}", "{tertukar}", "{tertukar_kecil}", "{contoh}")
	case models.TipRuleHurufNextLetter:
		out = append(out, "{huruf}", "{huruf_kecil}", "{contoh}")
	case models.TipRuleAngkaAge:
		out = append(out, "{jumlah}", "{maks}")
	}
	return out
}

var placeholderRe = regexp.MustCompile(`\{[^{}]*\}`)

func renderTip(text string, c TipContext) string {
	return strings.NewReplacer(
		"{nama}", c.ChildName,
		"{huruf}", c.Letter, "{huruf_kecil}", strings.ToLower(c.Letter),
		"{tertukar}", c.ConfusedWith, "{tertukar_kecil}", strings.ToLower(c.ConfusedWith),
		"{contoh}", strings.Join(c.Examples, ", "),
		"{jumlah}", strconv.Itoa(c.Jumlah), "{maks}", strconv.Itoa(c.Maks),
	).Replace(text)
}

// matches reports whether a live tip applies, and whether it is specific.
func tipMatches(t models.ReportTip, c TipContext) (ok, specific bool) {
	if c.ChildAge != nil {
		if (t.MinAge != nil && *c.ChildAge < *t.MinAge) || (t.MaxAge != nil && *c.ChildAge > *t.MaxAge) {
			return false, false
		}
	}
	if len(c.Examples) == 0 && strings.Contains(t.Text, "{contoh}") {
		return false, false
	}
	switch t.RuleKind {
	case models.TipRuleHurufConfusion:
		if len(t.Letters) == 0 {
			return true, false
		}
		a, b := c.Letter, c.ConfusedWith
		return len(t.Letters) == 2 && ((t.Letters[0] == a && t.Letters[1] == b) || (t.Letters[0] == b && t.Letters[1] == a)), true
	case models.TipRuleHurufNextLetter:
		if len(t.Letters) == 0 {
			return true, false
		}
		return t.Letters[0] == c.Letter, true
	case models.TipRuleAngkaAge:
		if t.Age == nil {
			return true, false
		}
		return *t.Age == c.AngkaAge, true
	}
	return true, false
}

// pickTip chooses among live rows: specific beats generic, ties rotate by week.
func pickTip(rows []models.ReportTip, feature, rule string, c TipContext) *string {
	var specific, generic []models.ReportTip
	for _, t := range rows {
		if t.Feature != feature || t.RuleKind != rule {
			continue
		}
		ok, spec := tipMatches(t, c)
		switch {
		case !ok:
		case spec:
			specific = append(specific, t)
		default:
			generic = append(generic, t)
		}
	}
	best := specific
	if len(best) == 0 {
		best = generic
	}
	if len(best) == 0 {
		return nil
	}
	sort.Slice(best, func(i, j int) bool { return best[i].ID < best[j].ID })
	out := renderTip(best[c.WeekNumber%len(best)].Text, c)
	return &out
}

// selectTipFrom is pickTip with the umum and built-in fallbacks.
func selectTipFrom(rows []models.ReportTip, feature, rule string, c TipContext) *string {
	if out := pickTip(rows, feature, rule, c); out != nil {
		return out
	}
	if out := pickTip(rows, models.TipFeatureUmum, models.TipRuleUmum, c); out != nil {
		return out
	}
	text := defaultTips[rule]
	if text == "" {
		return nil
	}
	out := renderTip(text, c)
	return &out
}

func (s *ReportService) selectTip(feature, rule string, c TipContext) (*string, error) {
	var rows []models.ReportTip
	if err := s.db.Where("status = ? AND feature IN ?", models.TipStatusLive,
		[]string{feature, models.TipFeatureUmum}).Find(&rows).Error; err != nil {
		return nil, err
	}
	return selectTipFrom(rows, feature, rule, c), nil
}

func (s *ReportService) tipContext(child *models.Children, w ReportWeek) TipContext {
	_, n := w.From.ISOWeek()
	return TipContext{ChildName: reportChildName(child), ChildAge: reportAge(child, s.now()), WeekNumber: n}
}

func (s *ReportService) examples(letter string) ([]string, error) {
	words, err := s.bh.liveSafeWords(letter)
	if err != nil {
		return nil, err
	}
	out := []string{}
	for i := 0; i < len(words) && i < 2; i++ {
		out = append(out, strings.ToLower(words[i].Word))
	}
	return out, nil
}

// nextLetter is the first letter being learnt, else the first one with
// nothing found that has a word to hunt.
func (s *ReportService) nextLetter(window map[string]*bhLetterAgg) (string, []string, error) {
	mastery := hurufMastery(window)
	for _, m := range mastery {
		if m.State == models.ReportStateNearly {
			ex, err := s.examples(m.Letter)
			return m.Letter, ex, err
		}
	}
	for _, m := range mastery {
		if m.Found > 0 {
			continue
		}
		ex, err := s.examples(m.Letter)
		if err != nil {
			return "", nil, err
		}
		if len(ex) > 0 {
			return m.Letter, ex, nil
		}
	}
	return "", nil, nil
}

func (s *ReportService) hurufTip(child *models.Children, w ReportWeek, window map[string]*bhLetterAgg) (*string, error) {
	c := s.tipContext(child, w)
	rule := models.TipRuleUmum
	var err error
	if focus := bhFocus(window); focus != nil {
		rule, c.Letter, c.ConfusedWith = models.TipRuleHurufConfusion, focus.Letter, focus.ConfusedWith
		if c.Examples, err = s.examples(focus.ConfusedWith); err != nil {
			return nil, err
		}
	} else if len(window) > 0 {
		letter, ex, err := s.nextLetter(window)
		if err != nil {
			return nil, err
		}
		if letter != "" {
			rule, c.Letter, c.Examples = models.TipRuleHurufNextLetter, letter, ex
		}
	}
	feature := models.TipFeatureHuruf
	if rule == models.TipRuleUmum {
		feature = models.TipFeatureUmum
	}
	return s.selectTip(feature, rule, c)
}

func (s *ReportService) angkaTip(child *models.Children, w ReportWeek, core *AngkaReport, weak []int) (*string, error) {
	c := s.tipContext(child, w)
	c.AngkaAge, c.Maks, c.Jumlah = core.Age, core.Range.Max, core.Range.Max
	if len(weak) > 0 {
		c.Jumlah = weak[len(weak)-1]
	}
	return s.selectTip(models.TipFeatureAngka, models.TipRuleAngkaAge, c)
}

func unknownPlaceholders(text, rule string) []string {
	allowed := map[string]bool{}
	for _, p := range AllowedPlaceholders(rule) {
		allowed[p] = true
	}
	var out []string
	for _, p := range placeholderRe.FindAllString(text, -1) {
		if !allowed[p] {
			out = append(out, p)
		}
	}
	return out
}
