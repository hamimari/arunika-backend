package services

import (
	"regexp"
	"strings"
	"testing"
	"time"

	"arunika_backend/models"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func wib(y int, m time.Month, d, h, min int) time.Time {
	return time.Date(y, m, d, h, min, 0, 0, reportZone)
}

func TestParseReportWeek(t *testing.T) {
	now := wib(2026, 11, 20, 12, 0)

	w, err := ParseReportWeek("", now)
	require.NoError(t, err)
	assert.Equal(t, "2026-W47", w.ISO)
	assert.True(t, w.From.Equal(wib(2026, 11, 16, 0, 0)))
	assert.True(t, w.To.Equal(wib(2026, 11, 23, 0, 0)))
	assert.Equal(t, "2026-11-22", w.ToDate())
	assert.Nil(t, w.Next())
	require.NotNil(t, w.Prev())
	assert.Equal(t, "2026-W46", *w.Prev())

	for _, bad := range []string{"2026-W48", "2026-W35", "2026-W00", "2026-W54", "nope", "2026-47"} {
		_, err = ParseReportWeek(bad, now)
		assert.ErrorIs(t, err, ErrInvalidWeek, bad)
	}
	oldest, err := ParseReportWeek("2026-W36", now)
	require.NoError(t, err)
	assert.Nil(t, oldest.Prev())
	require.NotNil(t, oldest.Next())

	_, err = ParseReportWeek("2020-W53", wib(2021, 1, 10, 0, 0))
	require.NoError(t, err)
	// 2025 has 52 ISO weeks.
	_, err = ParseReportWeek("2025-W53", wib(2026, 1, 10, 0, 0))
	assert.ErrorIs(t, err, ErrInvalidWeek)

	sunday, err := ParseReportWeek("", wib(2026, 11, 22, 23, 30))
	require.NoError(t, err)
	monday, err := ParseReportWeek("", wib(2026, 11, 23, 0, 10))
	require.NoError(t, err)
	assert.NotEqual(t, sunday.ISO, monday.ISO)
}

func TestValidatePlayEvent(t *testing.T) {
	now := time.Date(2026, 11, 23, 1, 0, 0, 0, time.UTC)
	good := PlayEventInput{
		ID: uuid.NewString(), DeviceID: uuid.NewString(), DeviceKind: "phone", Feature: "angka",
		Kind: "session", StartedAt: "2026-11-22T23:30:00Z", DurationS: 420,
	}
	row, reason := validatePlayEvent(uuid.New(), good, now)
	require.Empty(t, reason)
	assert.Equal(t, "2026-11-23", row.LocalDay.Format("2006-01-02"))

	cases := map[string]func(*PlayEventInput){
		"invalid_id":       func(e *PlayEventInput) { e.ID = "x" },
		"invalid_device":   func(e *PlayEventInput) { e.DeviceKind = "tv" },
		"invalid_feature":  func(e *PlayEventInput) { e.Feature = "peta" },
		"invalid_kind":     func(e *PlayEventInput) { e.Kind = "trace" },
		"invalid_duration": func(e *PlayEventInput) { e.DurationS = 3601 },
		"invalid_time":     func(e *PlayEventInput) { e.StartedAt = "2026-11-23T01:06:00Z" },
	}
	for want, mutate := range cases {
		in := good
		mutate(&in)
		_, reason = validatePlayEvent(uuid.New(), in, now)
		assert.Equal(t, want, reason)
	}
	old := good
	old.StartedAt = "2026-10-01T00:00:00Z"
	_, reason = validatePlayEvent(uuid.New(), old, now)
	assert.Equal(t, "invalid_time", reason)
}

func TestSelectTip(t *testing.T) {
	two, five := 2, 5
	rows := []models.ReportTip{
		{ID: 1, Feature: "huruf", RuleKind: "huruf_confusion", Text: "generic {nama}"},
		{ID: 2, Feature: "huruf", RuleKind: "huruf_confusion", Letters: models.TextArray{"D", "B"}, Text: "pair {huruf}{huruf_kecil} {tertukar}{tertukar_kecil}"},
		{ID: 3, Feature: "angka", RuleKind: "angka_age", Text: "first {jumlah}/{maks}"},
		{ID: 4, Feature: "angka", RuleKind: "angka_age", Text: "second tip"},
		{ID: 5, Feature: "huruf", RuleKind: "huruf_next_letter", Text: "with {contoh}"},
		{ID: 6, Feature: "umum", RuleKind: "umum", Text: "umum {nama}", MinAge: &two, MaxAge: &five},
	}
	c := TipContext{ChildName: "hamiz", Letter: "B", ConfusedWith: "D", Jumlah: 5, Maks: 10}
	assert.Equal(t, "pair Bb Dd", *selectTipFrom(rows, "huruf", "huruf_confusion", c))
	c.ConfusedWith = "P"
	assert.Equal(t, "generic hamiz", *selectTipFrom(rows, "huruf", "huruf_confusion", c))

	c.WeekNumber = 46
	assert.Equal(t, "first 5/10", *selectTipFrom(rows, "angka", "angka_age", c))
	c.WeekNumber = 47
	assert.Equal(t, "second tip", *selectTipFrom(rows, "angka", "angka_age", c))

	// No examples: the {contoh} tip is skipped for the umum one.
	assert.Equal(t, "umum hamiz", *selectTipFrom(rows, "huruf", "huruf_next_letter", c))
	c.Examples = []string{"dompet", "daun"}
	assert.Equal(t, "with dompet, daun", *selectTipFrom(rows, "huruf", "huruf_next_letter", c))

	seven := 7
	c.ChildAge, c.Examples = &seven, nil
	assert.Equal(t, defaultTips["huruf_next_letter"][:10], (*selectTipFrom(rows, "huruf", "huruf_next_letter", c))[:10])

	assert.NotEmpty(t, unknownPlaceholders("x {tertukar}", "huruf_next_letter"))
	assert.NotEmpty(t, unknownPlaceholders("x {huruf}", "umum"))
	assert.Empty(t, unknownPlaceholders("x {nama}", "umum"))
}

func TestValidateTip(t *testing.T) {
	ok := TipInput{Feature: "huruf", Rule: "huruf_confusion", Letters: []string{"b", "d"}, Text: "Ajak {nama} bermain.", Status: "draft"}
	assert.Empty(t, validateTip(&ok))
	assert.Equal(t, []string{"B", "D"}, ok.Letters)

	bad := TipInput{Feature: "umum", Rule: "umum", Text: "Tinggi {nama} {tinggi}", Status: "draft"}
	errs := validateTip(&bad)
	require.Len(t, errs, 1)
	assert.Equal(t, "text", errs[0].Path)
}

func TestSummaryBody(t *testing.T) {
	child := func(name string, m, f int) summaryChild {
		return summaryChild{Name: name, Numbers: WeeklyNumbers{Minutes: m, Found: f, ActiveDays: 5}}
	}
	assert.Equal(t, "hamiz main 42 menit minggu ini dan menemukan 9 benda.", summaryBody([]summaryChild{child("hamiz", 42, 9)}))
	assert.Equal(t, "hamiz main 42 menit minggu ini, 5 hari aktif.", summaryBody([]summaryChild{child("hamiz", 42, 0)}))
	assert.Equal(t, "hamiz menemukan 9 benda minggu ini, 5 hari aktif.", summaryBody([]summaryChild{child("hamiz", 0, 9)}))
	assert.Equal(t, "hamiz belajar 5 hari minggu ini. Lihat perkembangannya.", summaryBody([]summaryChild{child("hamiz", 0, 0)}))
	assert.Equal(t, "Laporan belajar A dan B minggu ini sudah siap.", summaryBody([]summaryChild{child("A", 1, 1), child("B", 1, 1)}))
	assert.Equal(t, "Laporan belajar A, B dan 1 anak lainnya minggu ini sudah siap.",
		summaryBody([]summaryChild{child("A", 1, 1), child("B", 1, 1), child("C", 1, 1)}))

	banned := regexp.MustCompile(`(?i)\bkg\b|\bcm\b|tinggi|berat|foto|bahaya|wajah`)
	for key, tpl := range summaryTemplates {
		assert.False(t, banned.MatchString(tpl), key)
		numbers := strings.Count(tpl, "{m}") + strings.Count(tpl, "{f}") + strings.Count(tpl, "{d}") + strings.Count(tpl, "{k}")
		assert.LessOrEqual(t, numbers, 2, key)
	}
}

func TestRunSummaryOnlySundayEvening(t *testing.T) {
	assert.False(t, summaryDue(wib(2026, 11, 22, 18, 59)))
	assert.True(t, summaryDue(wib(2026, 11, 22, 19, 0)))
	assert.False(t, summaryDue(wib(2026, 11, 23, 19, 0)))
	// Outside the window nothing is touched, so no database is needed.
	sent, skipped, failed, err := (&ReportService{}).RunSummary(wib(2026, 11, 22, 18, 59))
	require.NoError(t, err)
	assert.Zero(t, sent+skipped+failed)
}
