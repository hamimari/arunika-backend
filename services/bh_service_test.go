package services

import (
	"strings"
	"testing"
	"time"

	"arunika_backend/models"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBhOfflineToken(t *testing.T) {
	t.Setenv("JWT_SECRET", "s3cret")
	child := uuid.New()
	day := time.Date(2026, 11, 18, 0, 0, 0, 0, time.UTC)
	tok := BhOfflineToken(child, day)

	got, err := ParseBhOfflineToken(tok, child)
	require.NoError(t, err)
	assert.True(t, got.Equal(day))

	for name, bad := range map[string]string{
		"other child": BhOfflineToken(uuid.New(), day),
		"tampered":    tok[:len(tok)-2] + "xx",
		"garbage":     "nope",
		"empty":       "",
	} {
		_, err := ParseBhOfflineToken(bad, child)
		assert.ErrorIs(t, err, ErrBhInvalidToken, name)
	}
}

func TestBhJakartaDay(t *testing.T) {
	// 18:00 UTC is already the next day in Jakarta.
	at := time.Date(2026, 11, 18, 18, 0, 0, 0, time.UTC)
	assert.Equal(t, "2026-11-19", bhDay(at).Format("2006-01-02"))
	assert.Equal(t, time.Date(2026, 11, 19, 17, 0, 0, 0, time.UTC), bhNextMidnight(at).UTC())
}

func TestBhMasteryAndOutcome(t *testing.T) {
	assert.Equal(t, "lancar", bhMastery(3, 1, nil))
	assert.Equal(t, "belajar", bhMastery(3, 0, nil))
	assert.Equal(t, "belajar", bhMastery(5, 2, map[string]int{"D": 1}))
	assert.Equal(t, "belum", bhMastery(0, 0, map[string]int{"D": 1}))

	assert.Equal(t, "failed", bhOutcome("B", nil))
	assert.Equal(t, "unsafe", bhOutcome("B", &models.BhWord{Letter: "B", Unsafe: true}))
	assert.Equal(t, "right", bhOutcome("B", &models.BhWord{Letter: "B"}))
	assert.Equal(t, "other_letter", bhOutcome("B", &models.BhWord{Letter: "G"}))
}

func TestBhISOWeek(t *testing.T) {
	from, week, err := parseISOWeek("2026-W47", time.Now())
	require.NoError(t, err)
	assert.Equal(t, "2026-W47", week)
	assert.Equal(t, "2026-11-16", from.Format("2006-01-02"))
	_, _, err = parseISOWeek("47", time.Now())
	assert.ErrorIs(t, err, ErrBhInvalidRequest)
	_, week, err = parseISOWeek("", time.Date(2026, 11, 18, 0, 0, 0, 0, time.UTC))
	require.NoError(t, err)
	assert.Equal(t, "2026-W47", week)
}

func TestBhWordValidationAndCSV(t *testing.T) {
	in := BhWordInput{Word: " Bola ", Syllables: []string{"bo", "la"}, ModelLabels: []string{"Ball", "ball"}, Status: "live"}
	normalizeBhInput(&in)
	assert.Equal(t, "bola", in.Word)
	assert.Equal(t, "B", in.Letter)
	assert.Equal(t, []string{"ball"}, in.ModelLabels)
	errs := validateBhInput(in)
	require.Len(t, errs, 1)
	assert.Equal(t, "audio.word", errs[0].Path)

	in.Unsafe = true
	assert.Empty(t, validateBhInput(in), "unsafe words need no audio")

	in.Syllables = []string{"ku", "ku"}
	in.Word, in.Letter = "kuku", "K"
	assert.Empty(t, validateBhInput(in))
	in.Letter = "B"
	assert.NotEmpty(t, validateBhInput(in))

	rows, err := parseBhCSV(strings.NewReader("\ufeffword,syllables,model_labels,unsafe\nember,em-ber,bucket|pail,tidak\n"))
	require.NoError(t, err)
	require.Len(t, rows, 1)
	got := BhWordInput{}
	mergeRow(&got, rows[0])
	assert.Equal(t, []string{"em", "ber"}, got.Syllables)
	assert.Equal(t, []string{"bucket", "pail"}, got.ModelLabels)
	assert.False(t, got.Unsafe)

	_, err = parseBhCSV(strings.NewReader("huruf\nA\n"))
	assert.ErrorIs(t, err, ErrBhBadCSV)
}

func TestBhVisionAnswerAndDefault(t *testing.T) {
	r, err := parseVisionAnswer(`{"word_id": 7, "confidence": 0.9}`)
	require.NoError(t, err)
	assert.EqualValues(t, 7, *r.WordID)
	r, err = parseVisionAnswer(`{"word_id": null, "confidence": 0}`)
	require.NoError(t, err)
	assert.Nil(t, r.WordID)
	_, err = parseVisionAnswer("sorry")
	assert.Error(t, err)

	t.Setenv("BH_VISION_PROVIDER", "")
	assert.IsType(t, noneClassifier{}, VisionClassifierFromEnv())
	assert.False(t, validBhJPEG([]byte("not a jpeg")))
}
