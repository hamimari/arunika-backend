package services

import (
	"testing"
	"time"

	"arunika_backend/angkagen"
	"arunika_backend/models"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
)

func TestStarsFor(t *testing.T) {
	s := models.AngkaStars{Three: 9, Two: 7}
	for first, want := range map[int]int{10: 3, 9: 3, 8: 2, 7: 2, 6: 1, 0: 1} {
		assert.Equal(t, want, starsFor(first, s), "first-try correct %d", first)
	}
}

func codesOf(errs []FieldError) map[string]string {
	out := map[string]string{}
	for _, f := range errs {
		out[f.Path] = f.Code
	}
	return out
}

func TestDefaultLevelContent(t *testing.T) {
	c := defaultLevelContent("Level 1", 4)
	assert.Equal(t, models.AngkaAnswerPick3, c.AnswerMode)
	assert.Equal(t, models.AngkaStars{Three: 10, Two: 8}, c.Stars)
	assert.Equal(t, models.AngkaRange{Min: 1, Max: 5}, c.Range)
	assert.Equal(t, 2, c.MaxWrongTries)

	c = defaultLevelContent("Level 7", 5)
	assert.Equal(t, models.AngkaAnswerPad, c.AnswerMode)
	assert.Equal(t, models.AngkaStars{Three: 9, Two: 7}, c.Stars)
}

func TestValidateLevelShapeAndRules(t *testing.T) {
	obj := models.AngkaObject{ID: uuid.New(), Status: models.AngkaStatusPublished, Content: models.JSONB(`{}`)}
	banana := models.AngkaObject{ID: uuid.New(), Status: models.AngkaStatusPublished, Content: models.JSONB(`{}`)}
	hidden := models.AngkaObject{ID: uuid.New(), Status: models.AngkaStatusHidden, Content: models.JSONB(`{}`)}
	audio := map[int]bool{}
	for v := 1; v <= 20; v++ {
		audio[v] = true
	}
	chk := levelChecks{
		objects:    map[uuid.UUID]models.AngkaObject{obj.ID: obj, banana.ID: banana, hidden.ID: hidden},
		countAudio: audio,
	}
	c := defaultLevelContent("Berjajar", 4)
	c.ObjectIDs = []uuid.UUID{obj.ID}
	assert.Empty(t, validateLevel(c, chk))

	c.ObjectIDs = []uuid.UUID{obj.ID, hidden.ID}
	c.Range = models.AngkaRange{Min: 4, Max: 3}
	c.Stars = models.AngkaStars{Three: 11, Two: 2}
	codes := codesOf(validateLevel(c, chk))
	assert.Equal(t, "NOT_PUBLISHED", codes["object_ids"])
	assert.Equal(t, "LESS_THAN_MIN", codes["range.max"])
	assert.Equal(t, "GREATER_THAN_QUESTIONS", codes["stars.three"])

	t.Run("layout limits", func(t *testing.T) {
		c := defaultLevelContent("Dadu", 4)
		c.ObjectIDs = []uuid.UUID{obj.ID}
		c.Layout = angkagen.LayoutDice
		c.Range.Max = 8
		assert.Equal(t, "LAYOUT_RANGE", codesOf(validateLevel(c, chk))["layout"])
		c.Layout = "stars"
		assert.Equal(t, "INVALID", codesOf(validateLevel(c, chk))["layout"])
	})

	t.Run("distractors", func(t *testing.T) {
		c := defaultLevelContent("Campur", 4)
		c.ObjectIDs = []uuid.UUID{obj.ID}
		c.Distractors.Enabled = true
		assert.Equal(t, "LAYOUT_ONLY_MIXED", codesOf(validateLevel(c, chk))["distractors.enabled"])

		c.Layout = angkagen.LayoutMixed
		c.Distractors.ObjectIDs = []uuid.UUID{obj.ID}
		assert.Equal(t, "SAME_AS_OBJECT", codesOf(validateLevel(c, chk))["distractors.object_ids"])
		c.Distractors.ObjectIDs = []uuid.UUID{banana.ID}
		assert.Empty(t, validateLevel(c, chk))

		c.Distractors.Enabled = false
		assert.Equal(t, "REQUIRED", codesOf(validateLevel(c, chk))["distractors.enabled"])
		c.Distractors = models.AngkaDistractors{Enabled: true, Min: 4, Max: 2, ObjectIDs: []uuid.UUID{banana.ID}}
		assert.Equal(t, "LESS_THAN_MIN", codesOf(validateLevel(c, chk))["distractors.max"])
		c.Range = models.AngkaRange{Min: 11, Max: 20}
		c.AnswerMode = models.AngkaAnswerPad
		c.Distractors = models.AngkaDistractors{Enabled: true, Min: 4, Max: 6, ObjectIDs: []uuid.UUID{banana.ID}}
		assert.Equal(t, "OUT_OF_RANGE", codesOf(validateLevel(c, chk))["distractors.max"])
	})

	t.Run("review and tries", func(t *testing.T) {
		c := defaultLevelContent("Berjajar sampai 10", 5)
		c.ObjectIDs = []uuid.UUID{obj.ID}
		c.Review.Count = 2
		fillReview(&c)
		assert.Equal(t, models.AngkaReview{Count: 2, Min: 1, Max: 5}, c.Review)
		assert.Empty(t, validateLevel(c, chk))

		c.Review.Count = 4 // MaxReview(10) = 3
		assert.Equal(t, "OUT_OF_RANGE", codesOf(validateLevel(c, chk))["review.count"])

		c = defaultLevelContent("Tersebar", 4)
		c.ObjectIDs = []uuid.UUID{obj.ID}
		c.Review.Count = 1
		fillReview(&c)
		assert.Equal(t, "NO_EARLIER_RANGE", codesOf(validateLevel(c, chk))["review.count"])

		c.Review.Count = 0
		c.MaxWrongTries = 0
		assert.Equal(t, "OUT_OF_RANGE", codesOf(validateLevel(c, chk))["max_wrong_tries"])
	})

	t.Run("pick3 needs room for answer + 1", func(t *testing.T) {
		c := defaultLevelContent("Pilih", 4)
		c.ObjectIDs = []uuid.UUID{obj.ID}
		c.Layout = angkagen.LayoutTenFrame
		c.Range = models.AngkaRange{Min: 11, Max: 20}
		assert.Equal(t, "PICK3_MAX", codesOf(validateLevel(c, chk))["range.max"])
	})
}

func TestNormalizeLevel(t *testing.T) {
	a, p := uuid.New(), uuid.New()
	c := models.AngkaLevelContent{
		Name: "  Level  ", ObjectIDs: []uuid.UUID{a, a}, PrerequisiteID: &p, Layout: "rows",
		Distractors: models.AngkaDistractors{ObjectIDs: []uuid.UUID{a, a}},
	}
	normalizeLevel(&c)
	assert.Equal(t, "Level", c.Name)
	assert.Equal(t, []uuid.UUID{a}, c.ObjectIDs)
	assert.Equal(t, []uuid.UUID{a}, c.Distractors.ObjectIDs)
	assert.Nil(t, c.PrerequisiteID)
	assert.Equal(t, angkagen.LayoutRow, c.Layout)
	assert.Equal(t, models.AngkaAnswerPad, c.AnswerMode)
}

func TestParseLevelReadsV1Content(t *testing.T) {
	c := parseLevel([]byte(`{"name":"Hitung","layout":"rows","range":{"min":1,"max":5}}`))
	assert.Equal(t, angkagen.LayoutRow, c.Layout)
	assert.Equal(t, models.AngkaAnswerPad, c.AnswerMode)
	assert.Equal(t, 0, c.MaxWrongTries, "v1 never reveals the answer")
}

func TestQuestionFinished(t *testing.T) {
	assert.True(t, questionFinished(4, []int{4}, 2))
	assert.False(t, questionFinished(4, []int{5}, 2))
	assert.True(t, questionFinished(4, []int{5, 3}, 2), "out of tries: revealed")
	assert.False(t, questionFinished(4, []int{5, 3, 6}, 0), "v1: open until right")
}

func TestStartAge(t *testing.T) {
	now := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
	for dob, want := range map[string]int{
		"":           3,
		"2023-12-01": 3, // 2 years
		"2022-12-01": 3, // 3 years, a day short of 4
		"2022-11-30": 4, // 4 today
		"2021-06-01": 5,
		"2020-01-01": 6,
		"2017-01-01": 6,
	} {
		var d time.Time
		if dob != "" {
			d, _ = time.Parse("2006-01-02", dob)
		}
		assert.Equal(t, want, startAge(d, now), dob)
	}
}

func TestParseLevelLegacyStage(t *testing.T) {
	assert.Equal(t, 5, parseLevel([]byte(`{"stage":3}`)).Age)
	assert.Equal(t, 4, parseLevel([]byte(`{"age":4}`)).Age)
	assert.Equal(t, 3, parseLevel([]byte(`{}`)).Age, "no age: the youngest group")
}

func level(age int, free bool) ladderLevel {
	return ladderLevel{visibleLevel: visibleLevel{ID: uuid.New(), IsFree: free}, content: models.AngkaLevelContent{Age: age}}
}

func TestLadderUnlockRules(t *testing.T) {
	// Age 3: L1–L2, age 4: L3–L6, age 5: L7.
	levels := []ladderLevel{level(3, true), level(3, false), level(4, false), level(4, false), level(4, true), level(4, false), level(5, true)}

	t.Run("premium", func(t *testing.T) {
		l := &ladder{levels: levels, start: 4, premium: true}
		assert.Equal(t, 2, l.startIndex())
		assert.Nil(t, l.prerequisite(0), "younger levels stay open")
		assert.Nil(t, l.prerequisite(1), "younger levels stay open")
		assert.Nil(t, l.prerequisite(2), "the starting level")
		assert.Equal(t, levels[2].ID, *l.prerequisite(3))
		assert.Equal(t, levels[5].ID, *l.prerequisite(6), "the next age waits on the last level")
	})

	t.Run("free only: paid levels leave the chain", func(t *testing.T) {
		l := &ladder{levels: levels, start: 4}
		assert.False(t, l.accessible(2))
		assert.Nil(t, l.prerequisite(4), "no free level before it from the start")
		assert.Equal(t, levels[4].ID, *l.prerequisite(6), "L7 waits on the free L5, not the paid L6")
		assert.Equal(t, levels[4].ID, *l.prerequisite(5))
	})
}

func TestLevelChanges(t *testing.T) {
	a := models.AngkaLevelContent{Range: models.AngkaRange{Min: 1, Max: 5}, Layout: "row", AnswerMode: "pick3"}
	assert.Empty(t, levelChanges(nil, a))
	assert.Empty(t, levelChanges(&a, a))
	b := a
	b.Layout, b.AnswerMode = "dice", "pad"
	b.Distractors.Enabled = true
	got := levelChanges(&a, b)
	assert.Equal(t, []LevelChange{
		{Field: "layout", From: "row", To: "dice"},
		{Field: "answer_mode", From: "pick3", To: "pad"},
		{Field: "distractors", From: false, To: true},
	}, got)
}

func TestValidateNumberTebalkan(t *testing.T) {
	audio := uuid.New()
	assets := map[uuid.UUID]AssetView{audio: {ContentAsset: models.ContentAsset{Kind: models.AssetKindAudio}}}
	obj := models.AngkaObject{ID: uuid.New(), Status: models.AngkaStatusPublished, Content: models.JSONB(`{}`)}
	objects := map[uuid.UUID]models.AngkaObject{obj.ID: obj}
	c := models.AngkaNumberContent{Name: "tujuh", AudioAssetID: &audio, ObjectID: &obj.ID, Tebalkan: defaultTebalkan()}
	assert.Empty(t, validateNumber(7, c, assets, objects), "tracing off: nothing to check")

	c.Tebalkan.Enabled = true
	assert.Equal(t, "REQUIRED", codesOf(validateNumber(7, c, assets, objects))["tebalkan.strokes"])
	c.Tebalkan.Strokes = []models.LetterStroke{{Order: 1, Label: "Garis 1", Path: "M104 58 L222 58 L140 245"}}
	assert.Empty(t, validateNumber(7, c, assets, objects))

	c.Tebalkan.Strokes = append(c.Tebalkan.Strokes, models.LetterStroke{Order: 3, Path: "nonsense"})
	c.Tebalkan.Tolerance = "wobbly"
	c.Tebalkan.MinAge = 9
	codes := codesOf(validateNumber(7, c, assets, objects))
	assert.Equal(t, "ORDER_INVALID", codes["tebalkan.strokes"])
	assert.Equal(t, "INVALID_PATH", codes["tebalkan.strokes[1].path"])
	assert.Equal(t, "INVALID", codes["tebalkan.tolerance"])
	assert.Equal(t, "OUT_OF_RANGE", codes["tebalkan.min_age"])

	assert.Equal(t, "DIGITS_ONLY", codesOf(validateNumber(12, c, assets, objects))["tebalkan.enabled"])

	zero := models.AngkaNumberContent{Name: "nol", AudioAssetID: &audio}
	assert.Empty(t, validateNumber(0, zero, assets, objects), "0 shows no objects")
	assert.Equal(t, "REQUIRED", codesOf(validateNumber(1, zero, assets, objects))["object_id"])
}

func TestChildAge(t *testing.T) {
	now := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
	assert.Nil(t, childAge(time.Time{}, now))
	assert.Equal(t, 4, *childAge(time.Date(2022, 11, 30, 0, 0, 0, 0, time.UTC), now))
	assert.Equal(t, 3, *childAge(time.Date(2022, 12, 1, 0, 0, 0, 0, time.UTC), now))
}
