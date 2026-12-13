package services

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"arunika_backend/angkagen"
	"arunika_backend/hurufpath"
	"arunika_backend/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// Belajar Angka errors.
var (
	ErrAngkaObjectNotFound  = errors.New("object not found")
	ErrAngkaNumberNotFound  = errors.New("number not found")
	ErrAngkaLevelNotFound   = errors.New("level not found")
	ErrAngkaSessionNotFound = errors.New("session not found")
	// ErrLevelLocked means the level before it isn't completed (409).
	ErrLevelLocked = errors.New("complete the previous level first")
	// ErrInvalidTry rejects a try that doesn't fit the session (422).
	ErrInvalidTry = errors.New("try does not fit this session")
	// ErrSessionIncomplete means complete was called before every question
	// was finished (422).
	ErrSessionIncomplete = errors.New("session has unfinished questions")
	// ErrObjectInUse refuses deleting an object a level references (409).
	ErrObjectInUse = errors.New("object is used by a level")
	// ErrObjectLastInLevel refuses hiding a published level's last visible
	// object (409).
	ErrObjectLastInLevel = errors.New("object is the last visible object of a published level")
	// ErrLevelInUse refuses deleting a published level (409).
	ErrLevelInUse = errors.New("level was published")
)

// Publish limits (PRD BO-2, BO-3; design D6).
const (
	angkaMaxNumber    = 20 // highest count a level can ask
	angkaMinQuestions = 5
	angkaMaxQuestions = 20
	// Wrong tries kept per question; after that only the right answer is
	// stored, so a child can always finish.
	angkaMaxWrongTries    = 50
	angkaObjectNameRunes  = 30
	angkaQuestionRunes    = 80
	angkaNumberNameRunes  = 20
	angkaLevelNameRunes   = 40
	angkaObjectImageBytes = 300 * 1024
	angkaQuestionAudioMs  = 5000
)

// Default level feedback; {benda} becomes the question's object name.
const (
	AngkaDefaultSuccess = "Hebat! Benar!"
	AngkaDefaultRetry   = "Hampir benar!"
	AngkaDefaultHint    = "Sentuh {benda} satu per satu sambil menyebut 1, 2, 3…"
)

// Default stars per answer method: a random guess on Pilih dari 3 is right
// one time in three, so it needs more first-try answers.
func defaultStars(mode string) models.AngkaStars {
	if mode == models.AngkaAnswerPick3 {
		return models.AngkaStars{Three: 10, Two: 8}
	}
	return models.AngkaStars{Three: 9, Two: 7}
}

// defaultMaxWrongTries is "Percobaan sebelum jawaban ditunjukkan".
const defaultMaxWrongTries = 2

// Age groups: levels are recommended for ages 3, 4, 5 and 6 (and up).
const (
	angkaMinAge = 3
	angkaMaxAge = 6
)

// ageDefaultRange is the count range a new level for an age starts with.
var ageDefaultRange = map[int]models.AngkaRange{
	3: {Min: 1, Max: 3},
	4: {Min: 1, Max: 5},
	5: {Min: 6, Max: 10},
	6: {Min: 11, Max: 20},
}

func clampAge(a int) int {
	if a < angkaMinAge {
		return angkaMinAge
	}
	if a > angkaMaxAge {
		return angkaMaxAge
	}
	return a
}

func defaultLevelContent(name string, age int) models.AngkaLevelContent {
	age = clampAge(age)
	mode := models.AngkaAnswerPad
	if age <= 4 {
		mode = models.AngkaAnswerPick3
	}
	return models.AngkaLevelContent{
		Name:          name,
		Age:           age,
		Range:         ageDefaultRange[age],
		QuestionCount: 10,
		AnswerMode:    mode,
		ObjectIDs:     []uuid.UUID{},
		Layout:        angkagen.LayoutRow,
		Distractors:   models.AngkaDistractors{Min: 2, Max: 3, ObjectIDs: []uuid.UUID{}},
		EasyFirst:     true,
		WeakWeighting: true,
		MaxWrongTries: defaultMaxWrongTries,
		Stars:         defaultStars(mode),
		Feedback: models.AngkaLevelFeedback{
			Success: AngkaDefaultSuccess, Retry: AngkaDefaultRetry, Hint: AngkaDefaultHint,
		},
	}
}

func parseObject(raw []byte) models.AngkaObjectContent {
	var c models.AngkaObjectContent
	_ = json.Unmarshal(raw, &c)
	return c
}

func parseNumber(raw []byte) models.AngkaNumberContent {
	var c models.AngkaNumberContent
	_ = json.Unmarshal(raw, &c)
	return c
}

// parseLevel reads level content, filling what older content lacks: the
// number pad, the v1 layout names, empty lists, and the age from v1.1's
// stage (1 → 3 … 4 → 6).
func parseLevel(raw []byte) models.AngkaLevelContent {
	var c models.AngkaLevelContent
	_ = json.Unmarshal(raw, &c)
	if c.ObjectIDs == nil {
		c.ObjectIDs = []uuid.UUID{}
	}
	if c.Distractors.ObjectIDs == nil {
		c.Distractors.ObjectIDs = []uuid.UUID{}
	}
	if c.AnswerMode == "" {
		c.AnswerMode = models.AngkaAnswerPad
	}
	c.Layout = angkagen.NormalizeLayout(c.Layout)
	if c.Age == 0 && c.LegacyStage > 0 {
		c.Age = c.LegacyStage + angkaMinAge - 1
	}
	c.LegacyStage = 0
	c.Age = clampAge(c.Age)
	return c
}

// sameJSON compares two stored documents by value through their typed shape.
func sameJSON[T any](a, b []byte) bool {
	if len(b) == 0 {
		return false
	}
	var x, y T
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return string(a) == string(b)
	}
	ja, _ := json.Marshal(x)
	jb, _ := json.Marshal(y)
	return string(ja) == string(jb)
}

func trimMedia(id *uuid.UUID, u *string) {
	*u = strings.TrimSpace(*u)
	if id != nil {
		*u = ""
	}
}

func normalizeObject(c *models.AngkaObjectContent) {
	c.Name = strings.TrimSpace(c.Name)
	c.QuestionText = strings.TrimSpace(c.QuestionText)
	trimMedia(c.ImageAssetID, &c.ImageURL)
	trimMedia(c.QuestionAudioID, &c.QuestionAudioURL)
}

func normalizeNumber(c *models.AngkaNumberContent) {
	c.Name = strings.TrimSpace(c.Name)
	trimMedia(c.AudioAssetID, &c.AudioURL)
	if t := c.Tebalkan; t != nil {
		if t.Strokes == nil {
			t.Strokes = []models.LetterStroke{}
		}
		sortStrokes(t.Strokes)
		if t.Tolerance == "" {
			t.Tolerance = models.AngkaToleranceLoose
		}
		t.Feedback.Title = strings.TrimSpace(t.Feedback.Title)
		t.Feedback.WrongDirection = strings.TrimSpace(t.Feedback.WrongDirection)
		t.Feedback.Body = strings.TrimSpace(t.Feedback.Body)
	}
}

// Tebalkan defaults: loose, mirror writing accepted, direction guided only,
// from age 4.
const (
	AngkaTebalkanTitle          = "Rapi sekali!"
	AngkaTebalkanWrongDirection = "Hampir! Yuk mulai dari titik 1 di atas."
	AngkaTebalkanBody           = "Angka {n} sudah kamu tebalkan sendiri. Besok coba angka {next}, ya."
	angkaTebalkanMinAge         = 4
	angkaMaxStrokes             = 6
)

// defaultTebalkan is a digit's tracing settings before any guide is drawn.
func defaultTebalkan() *models.AngkaTebalkan {
	return &models.AngkaTebalkan{
		Strokes: []models.LetterStroke{}, Tolerance: models.AngkaToleranceLoose,
		MirrorOK: true, MinAge: angkaTebalkanMinAge,
		Feedback: models.AngkaTebalkanFeedback{
			Title: AngkaTebalkanTitle, WrongDirection: AngkaTebalkanWrongDirection, Body: AngkaTebalkanBody,
		},
	}
}

// tracingOn reports whether a number's published content can be traced.
func tracingOn(value int, c models.AngkaNumberContent) bool {
	return value >= 0 && value <= 9 && c.Tebalkan != nil && c.Tebalkan.Enabled && len(c.Tebalkan.Strokes) > 0
}

// validateTebalkan checks a number's tracing guide when it is enabled.
func (f *fieldErrors) tebalkan(value int, t *models.AngkaTebalkan) {
	if t == nil || !t.Enabled {
		return
	}
	if value < 0 || value > 9 {
		f.add("tebalkan.enabled", "DIGITS_ONLY")
		return
	}
	switch {
	case len(t.Strokes) == 0:
		f.add("tebalkan.strokes", "REQUIRED")
	case len(t.Strokes) > angkaMaxStrokes:
		f.add("tebalkan.strokes", "TOO_MANY")
	default:
		for i, s := range t.Strokes {
			if s.Order != i+1 {
				f.add("tebalkan.strokes", "ORDER_INVALID")
				break
			}
		}
		for i, s := range t.Strokes {
			if _, err := hurufpath.Parse(s.Path); err != nil {
				f.add(fmt.Sprintf("tebalkan.strokes[%d].path", i), "INVALID_PATH")
			}
		}
	}
	switch t.Tolerance {
	case models.AngkaToleranceLoose, models.AngkaToleranceMedium, models.AngkaToleranceStrict:
	default:
		f.add("tebalkan.tolerance", "INVALID")
	}
	if t.MinAge < 2 || t.MinAge > 7 {
		f.add("tebalkan.min_age", "OUT_OF_RANGE")
	}
	f.text("tebalkan.feedback.title", t.Feedback.Title, maxFeedbackRunes)
	f.text("tebalkan.feedback.wrong_direction", t.Feedback.WrongDirection, maxFeedbackRunes)
	f.text("tebalkan.feedback.body", t.Feedback.Body, maxHintRunes)
}

func uniqueIDs(in []uuid.UUID) []uuid.UUID {
	out := []uuid.UUID{}
	seen := map[uuid.UUID]bool{}
	for _, id := range in {
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

// normalizeLevel trims and de-duplicates, drops v1's prerequisite and maps
// v1 names. Review min/max are filled separately (fillReview).
func normalizeLevel(c *models.AngkaLevelContent) {
	c.Name = strings.TrimSpace(c.Name)
	c.ObjectIDs = uniqueIDs(c.ObjectIDs)
	c.Distractors.ObjectIDs = uniqueIDs(c.Distractors.ObjectIDs)
	c.PrerequisiteID = nil
	c.Layout = angkagen.NormalizeLayout(c.Layout)
	if c.AnswerMode == "" {
		c.AnswerMode = models.AngkaAnswerPad
	}
}

// fillReview sets the review range below the level's own range: 1 … min − 1.
func fillReview(c *models.AngkaLevelContent) {
	if c.Review.Count <= 0 || c.Range.Min <= 1 {
		c.Review.Min, c.Review.Max = 0, 0
		return
	}
	c.Review.Min, c.Review.Max = 1, c.Range.Min-1
}

func objectAssetIDs(c models.AngkaObjectContent) []uuid.UUID {
	var ids []uuid.UUID
	for _, id := range []*uuid.UUID{c.ImageAssetID, c.QuestionAudioID} {
		if id != nil {
			ids = append(ids, *id)
		}
	}
	return ids
}

// fieldErrors collects publish validation failures.
type fieldErrors []FieldError

func (f *fieldErrors) add(path, code string) { *f = append(*f, FieldError{Path: path, Code: code}) }

func (f *fieldErrors) text(path, v string, max int) {
	switch {
	case strings.TrimSpace(v) == "":
		f.add(path, "REQUIRED")
	case utf8.RuneCountInString(v) > max:
		f.add(path, "TOO_LONG")
	}
}

// mediaLimits are extra checks on an uploaded asset; zero means none.
type mediaLimits struct {
	maxBytes    int
	maxMs       int
	transparent bool
}

// media checks one slot: an uploaded asset of kind within limits, or else an
// https URL (which can't be measured, so it passes the limits).
func (f *fieldErrors) media(path, urlPath string, id *uuid.UUID, external, kind string,
	assets map[uuid.UUID]AssetView, lim mediaLimits) {
	if id == nil {
		if external == "" {
			f.add(path, "REQUIRED")
		} else if code := externalMediaProblem(external, kind); code != "" {
			f.add(urlPath, code)
		}
		return
	}
	a, ok := assets[*id]
	switch {
	case !ok:
		f.add(path, "NOT_FOUND")
	case a.Kind != kind:
		f.add(path, "WRONG_KIND")
	case lim.maxBytes > 0 && a.Bytes > lim.maxBytes:
		f.add(path, "TOO_LARGE")
	case lim.maxMs > 0 && a.DurationMs != nil && *a.DurationMs > lim.maxMs:
		f.add(path, "TOO_LONG")
	case lim.transparent && a.HasAlpha != nil && !*a.HasAlpha:
		f.add(path, "NOT_TRANSPARENT")
	}
}

func validateObject(c models.AngkaObjectContent, assets map[uuid.UUID]AssetView) []FieldError {
	var f fieldErrors
	f.text("name", c.Name, angkaObjectNameRunes)
	f.text("question_text", c.QuestionText, angkaQuestionRunes)
	f.media("image_asset_id", "image_url", c.ImageAssetID, c.ImageURL, models.AssetKindImage, assets,
		mediaLimits{maxBytes: angkaObjectImageBytes, transparent: true})
	f.media("question_audio_id", "question_audio_url", c.QuestionAudioID, c.QuestionAudioURL, models.AssetKindAudio, assets,
		mediaLimits{maxMs: angkaQuestionAudioMs})
	return f
}

// visibleObject reports whether an object can be used in new questions.
func visibleObject(o models.AngkaObject) bool {
	return o.Status == models.AngkaStatusPublished && len(o.Content) > 0
}

// validateNumber checks a number for publish. 0 shows no objects, so it
// needs none.
func validateNumber(value int, c models.AngkaNumberContent, assets map[uuid.UUID]AssetView, objects map[uuid.UUID]models.AngkaObject) []FieldError {
	var f fieldErrors
	f.text("name", c.Name, angkaNumberNameRunes)
	f.media("audio_asset_id", "audio_url", c.AudioAssetID, c.AudioURL, models.AssetKindAudio, assets, mediaLimits{})
	f.tebalkan(value, c.Tebalkan)
	if value == 0 && c.ObjectID == nil {
		return f
	}
	if c.ObjectID == nil {
		f.add("object_id", "REQUIRED")
	} else if o, ok := objects[*c.ObjectID]; !ok || !visibleObject(o) {
		f.add("object_id", "NOT_PUBLISHED")
	}
	return f
}

// levelChecks is what level validation needs from the database.
type levelChecks struct {
	objects map[uuid.UUID]models.AngkaObject
	// countAudio holds the values 1–20 that have published audio.
	countAudio map[int]bool
}

// Layout limits: the largest count each layout can show legibly.
var layoutMax = map[string]int{
	angkagen.LayoutDice:     6,
	angkagen.LayoutRow:      10,
	angkagen.LayoutCircle:   10,
	angkagen.LayoutScatter:  15,
	angkagen.LayoutTwoRows:  20,
	angkagen.LayoutTenFrame: 20,
	angkagen.LayoutMixed:    20,
}

// Distractor limits per question, and the most pictures a mixed question
// may show in total.
const (
	angkaMaxDistractors  = 5
	angkaMaxMixedPicture = 25
	angkaMaxWrongLimit   = 5
)

// validateLevelShape checks the rules that need no database: what preview
// requires to generate questions.
func validateLevelShape(c models.AngkaLevelContent) []FieldError {
	var f fieldErrors
	if c.Age < angkaMinAge || c.Age > angkaMaxAge {
		f.add("age", "OUT_OF_RANGE")
	}
	if c.Range.Min < 1 || c.Range.Min > angkaMaxNumber {
		f.add("range.min", "OUT_OF_RANGE")
	}
	if c.Range.Max < 1 || c.Range.Max > angkaMaxNumber {
		f.add("range.max", "OUT_OF_RANGE")
	} else if c.Range.Max < c.Range.Min {
		f.add("range.max", "LESS_THAN_MIN")
	}
	if c.QuestionCount < angkaMinQuestions || c.QuestionCount > angkaMaxQuestions {
		f.add("question_count", "OUT_OF_RANGE")
	}
	switch c.AnswerMode {
	case models.AngkaAnswerPick3:
		if c.Range.Max >= angkaMaxNumber {
			f.add("range.max", "PICK3_MAX")
		}
	case models.AngkaAnswerPad:
	default:
		f.add("answer_mode", "INVALID")
	}
	limit, ok := layoutMax[c.Layout]
	if !ok {
		f.add("layout", "INVALID")
	} else if c.Range.Max > limit {
		f.add("layout", "LAYOUT_RANGE")
	}
	d := c.Distractors
	switch {
	case c.Layout == angkagen.LayoutMixed && !d.Enabled:
		f.add("distractors.enabled", "REQUIRED")
	case c.Layout != angkagen.LayoutMixed && d.Enabled:
		f.add("distractors.enabled", "LAYOUT_ONLY_MIXED")
	case d.Enabled:
		if d.Min < 1 || d.Min > angkaMaxDistractors {
			f.add("distractors.min", "OUT_OF_RANGE")
		}
		if d.Max < 1 || d.Max > angkaMaxDistractors {
			f.add("distractors.max", "OUT_OF_RANGE")
		} else if d.Max < d.Min {
			f.add("distractors.max", "LESS_THAN_MIN")
		} else if c.Range.Max+d.Max > angkaMaxMixedPicture {
			f.add("distractors.max", "TOO_MANY_PICTURES")
		}
	}
	if c.Review.Count < 0 || c.Review.Count > angkagen.MaxReview(c.QuestionCount) {
		f.add("review.count", "OUT_OF_RANGE")
	} else if c.Review.Count > 0 && c.Review.Min < 1 {
		f.add("review.count", "NO_EARLIER_RANGE")
	}
	if c.MaxWrongTries < 1 || c.MaxWrongTries > angkaMaxWrongLimit {
		f.add("max_wrong_tries", "OUT_OF_RANGE")
	}
	return f
}

func validateLevel(c models.AngkaLevelContent, chk levelChecks) []FieldError {
	f := fieldErrors(validateLevelShape(c))
	f.text("name", c.Name, angkaLevelNameRunes)
	if len(c.ObjectIDs) == 0 {
		f.add("object_ids", "REQUIRED")
	}
	counted := map[uuid.UUID]bool{}
	for _, oid := range c.ObjectIDs {
		counted[oid] = true
		if o, ok := chk.objects[oid]; !ok || !visibleObject(o) {
			f.add("object_ids", "NOT_PUBLISHED")
			break
		}
	}
	if c.Distractors.Enabled && c.Layout == angkagen.LayoutMixed {
		if len(c.Distractors.ObjectIDs) == 0 {
			f.add("distractors.object_ids", "REQUIRED")
		}
		for _, oid := range c.Distractors.ObjectIDs {
			if counted[oid] {
				f.add("distractors.object_ids", "SAME_AS_OBJECT")
				break
			}
			if o, ok := chk.objects[oid]; !ok || !visibleObject(o) {
				f.add("distractors.object_ids", "NOT_PUBLISHED")
				break
			}
		}
	}
	switch {
	case c.Stars.Two < 1:
		f.add("stars.two", "OUT_OF_RANGE")
	case c.Stars.Two > c.Stars.Three:
		f.add("stars.two", "GREATER_THAN_THREE")
		f.add("stars.three", "LESS_THAN_TWO")
	}
	if c.Stars.Three > c.QuestionCount {
		f.add("stars.three", "GREATER_THAN_QUESTIONS")
	}
	f.text("feedback.success", c.Feedback.Success, maxFeedbackRunes)
	f.text("feedback.retry", c.Feedback.Retry, maxFeedbackRunes)
	f.text("feedback.hint", c.Feedback.Hint, maxHintRunes)
	top := c.Range.Max
	if c.Review.Count > 0 && c.Review.Max > top {
		top = c.Review.Max
	}
	if top >= 1 && top <= angkaMaxNumber {
		missing := false
		for v := 1; v <= top; v++ {
			if !chk.countAudio[v] {
				// One error per number, so the backoffice can say which ones.
				f.add("numbers."+strconv.Itoa(v), "NUMBER_AUDIO_MISSING")
				missing = true
			}
		}
		if missing {
			f.add("range.max", "NUMBER_AUDIO_MISSING")
		}
	}
	return f
}

// AngkaObjectView is an object as the app renders it.
type AngkaObjectView struct {
	ID               uuid.UUID `json:"id"`
	Name             string    `json:"name"`
	QuestionText     string    `json:"question_text"`
	ImageURL         string    `json:"image_url"`
	QuestionAudioURL string    `json:"question_audio_url"`
	Hidden           bool      `json:"hidden"`
}

// objectViews resolves objects (in ids order) from their published copy, or
// from the draft when useDraft is set and nothing is published yet (preview).
func objectViews(tx *gorm.DB, as *AssetService, ids []uuid.UUID, useDraft bool) ([]AngkaObjectView, error) {
	if len(ids) == 0 {
		return []AngkaObjectView{}, nil
	}
	var rows []models.AngkaObject
	if err := tx.Where("id IN ?", ids).Find(&rows).Error; err != nil {
		return nil, err
	}
	byID := map[uuid.UUID]models.AngkaObject{}
	contents := map[uuid.UUID]models.AngkaObjectContent{}
	var assetIDs []uuid.UUID
	for _, r := range rows {
		raw := r.Content
		if len(raw) == 0 {
			if !useDraft {
				continue
			}
			raw = r.Draft
		}
		byID[r.ID] = r
		c := parseObject(raw)
		contents[r.ID] = c
		assetIDs = append(assetIDs, objectAssetIDs(c)...)
	}
	assets, err := as.Find(tx, assetIDs)
	if err != nil {
		return nil, err
	}
	out := make([]AngkaObjectView, 0, len(ids))
	for _, id := range ids {
		c, ok := contents[id]
		if !ok {
			continue
		}
		out = append(out, AngkaObjectView{
			ID: id, Name: c.Name, QuestionText: c.QuestionText,
			ImageURL:         mediaURL(assets, c.ImageAssetID, c.ImageURL),
			QuestionAudioURL: mediaURL(assets, c.QuestionAudioID, c.QuestionAudioURL),
			Hidden:           byID[id].Status == models.AngkaStatusHidden,
		})
	}
	return out, nil
}

// countAudio returns the published audio URL of each number 1..max, hidden
// numbers included, keyed by the number as a string.
func countAudio(tx *gorm.DB, as *AssetService, max int) (map[string]string, error) {
	var rows []models.AngkaNumber
	if err := tx.Where("value BETWEEN 1 AND ? AND content IS NOT NULL", max).
		Order("value ASC").Find(&rows).Error; err != nil {
		return nil, err
	}
	contents := make([]models.AngkaNumberContent, len(rows))
	var ids []uuid.UUID
	for i, r := range rows {
		contents[i] = parseNumber(r.Content)
		if id := contents[i].AudioAssetID; id != nil {
			ids = append(ids, *id)
		}
	}
	assets, err := as.Find(tx, ids)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for i, r := range rows {
		if u := mediaURL(assets, contents[i].AudioAssetID, contents[i].AudioURL); u != "" {
			out[strconv.Itoa(r.Value)] = u
		}
	}
	return out, nil
}

func idStrings(in []uuid.UUID) []string {
	out := make([]string, len(in))
	for i, id := range in {
		out[i] = id.String()
	}
	return out
}

// genInput is a session's (or preview's) snapshot the generator runs on.
type genInput struct {
	objectIDs     []uuid.UUID
	distractorIDs []uuid.UUID
	weak          []int
	seed          uint32
}

// generate runs the shared question generator for a level and snapshot.
func generate(c models.AngkaLevelContent, in genInput) []angkagen.Question {
	p := angkagen.Params{
		Min: c.Range.Min, Max: c.Range.Max, Count: c.QuestionCount,
		ObjectIDs: idStrings(in.objectIDs), Layout: c.Layout, Seed: in.seed,
		ReviewCount: c.Review.Count, ReviewMin: c.Review.Min, ReviewMax: c.Review.Max,
		EasyFirst: c.EasyFirst,
	}
	if c.Layout == angkagen.LayoutMixed && c.Distractors.Enabled {
		p.DistractorIDs = idStrings(in.distractorIDs)
		p.DistractorMin, p.DistractorMax = c.Distractors.Min, c.Distractors.Max
	}
	if c.WeakWeighting {
		p.Weak = in.weak
	}
	return angkagen.Generate(p)
}

// questionFinished reports whether a question is done: answered right, or
// out of tries (maxWrong > 0) and the answer shown.
func questionFinished(count int, tries []int, maxWrong int) bool {
	wrong := 0
	for _, t := range tries {
		if t == count {
			return true
		}
		wrong++
	}
	return maxWrong > 0 && wrong >= maxWrong
}

// starsFor turns first-try correct answers into 1–3 stars.
func starsFor(firstCorrect int, s models.AngkaStars) int {
	switch {
	case firstCorrect >= s.Three:
		return 3
	case firstCorrect >= s.Two:
		return 2
	default:
		return 1
	}
}
