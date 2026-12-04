package services

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sort"
	"time"

	"arunika_backend/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// AngkaService is the app side of Belajar Angka: the manifest, published
// number and level content, play sessions, per-child progress, settings and
// the parent report. Access is the existing Akses Premium subscription; free
// numbers and levels (is_free, set in the backoffice) are open to everyone.
type AngkaService struct {
	db          *gorm.DB
	assets      *AssetService
	entitlement *EntitlementService
	now         func() time.Time
}

func NewAngkaService(db *gorm.DB, assets *AssetService, entitlement *EntitlementService) *AngkaService {
	return &AngkaService{db: db, assets: assets, entitlement: entitlement, now: time.Now}
}

// ManifestNumber is one Kenal Angka tile. Tracing is set when the number
// can be traced (0–10; 10 is traced as 1 then 0).
type ManifestNumber struct {
	Value   int                  `json:"value"`
	Name    string               `json:"name"`
	IsFree  bool                 `json:"is_free"`
	Locked  bool                 `json:"locked"`
	Tracing *ManifestNumberTrace `json:"tracing"`
}

// ManifestNumberTrace is when a number's Tebalkan tab shows.
type ManifestNumberTrace struct {
	MinAge int `json:"min_age"`
}

// ManifestAgeGroup is one Hitung Benda age group that has visible levels.
// RangeMax is the highest count its levels ask.
type ManifestAgeGroup struct {
	Age        int `json:"age"`
	LevelCount int `json:"level_count"`
	RangeMax   int `json:"range_max"`
}

// LevelChange is one way a level differs from the level before it: the
// range ({min,max}), layout, answer_mode or distractors (enabled).
type LevelChange struct {
	Field string      `json:"field"`
	From  interface{} `json:"from"`
	To    interface{} `json:"to"`
}

// levelChanges is what cur changes from prev (none for the first level).
func levelChanges(prev *models.AngkaLevelContent, cur models.AngkaLevelContent) []LevelChange {
	out := []LevelChange{}
	if prev == nil {
		return out
	}
	if prev.Range != cur.Range {
		out = append(out, LevelChange{Field: "range", From: prev.Range, To: cur.Range})
	}
	if prev.Layout != cur.Layout {
		out = append(out, LevelChange{Field: "layout", From: prev.Layout, To: cur.Layout})
	}
	if prev.AnswerMode != cur.AnswerMode {
		out = append(out, LevelChange{Field: "answer_mode", From: prev.AnswerMode, To: cur.AnswerMode})
	}
	if prev.Distractors.Enabled != cur.Distractors.Enabled {
		out = append(out, LevelChange{Field: "distractors", From: prev.Distractors.Enabled, To: cur.Distractors.Enabled})
	}
	return out
}

// ManifestLevel is one Hitung Benda level row. PrerequisiteID is the level
// that must be completed first (the previous level in the caller's chain),
// or nil when the level is open by its age. Number is its 1-based place in
// the ladder ("Level 5"); Changes is what it adds to the level before it.
type ManifestLevel struct {
	ID             uuid.UUID         `json:"id"`
	Number         int               `json:"number"`
	Name           string            `json:"name"`
	Age            int               `json:"age"`
	Range          models.AngkaRange `json:"range"`
	QuestionCount  int               `json:"question_count"`
	AnswerMode     string            `json:"answer_mode"`
	Layout         string            `json:"layout"`
	Distractors    bool              `json:"distractors"`
	Changes        []LevelChange     `json:"changes"`
	PrerequisiteID *uuid.UUID        `json:"prerequisite_id"`
	IsFree         bool              `json:"is_free"`
	Locked         bool              `json:"locked"`
	Version        int               `json:"version"`
}

// AngkaManifest is the published numbers, age groups and levels for one
// user and (optionally) child. StartLevelID is the child's starting level.
type AngkaManifest struct {
	Premium      bool               `json:"premium"`
	StartAge     int                `json:"start_age"`
	StartLevelID *uuid.UUID         `json:"start_level_id"`
	AgeGroups    []ManifestAgeGroup `json:"age_groups"`
	Numbers      []ManifestNumber   `json:"numbers"`
	Levels       []ManifestLevel    `json:"levels"`
	// The child's age in years (nil when unknown) and the digits traced.
	ChildAge    *int  `json:"child_age"`
	TracingDone []int `json:"tracing_done"`
}

type visibleLevel struct {
	ID        uuid.UUID
	IsFree    bool
	SortOrder int
	VersionID uuid.UUID
	Version   int
	Content   models.JSONB
}

// visibleLevels are published (not hidden) levels with their live version,
// by sort order.
func visibleLevels(tx *gorm.DB, where string, args ...interface{}) ([]visibleLevel, error) {
	var rows []visibleLevel
	q := tx.Table("angka_levels AS l").
		Select("l.id, l.is_free, l.sort_order, v.id AS version_id, v.version, v.content").
		Joins("JOIN angka_level_versions v ON v.id = l.published_version_id").
		Where("l.status = ?", models.AngkaStatusPublished).
		Order("l.sort_order ASC, l.id ASC")
	if where != "" {
		q = q.Where(where, args...)
	}
	err := q.Scan(&rows).Error
	return rows, err
}

func visibleNumbers(tx *gorm.DB, where string, args ...interface{}) ([]models.AngkaNumber, error) {
	var rows []models.AngkaNumber
	q := tx.Where("status = ? AND content IS NOT NULL", models.AngkaStatusPublished).Order("value ASC")
	if where != "" {
		q = q.Where(where, args...)
	}
	err := q.Find(&rows).Error
	return rows, err
}

// ─── The ladder ─────────────────────────────────────────────────────────────

type ladderLevel struct {
	visibleLevel
	content models.AngkaLevelContent
}

// ladder is the visible levels in play order — by published age, then sort
// order — seen from a starting age by a caller with or without Akses
// Premium.
type ladder struct {
	levels []ladderLevel
	// start is the effective starting age: the child's when it has a visible
	// level, else the nearest older group that has one, else the nearest
	// younger one.
	start int
	// premium callers can play every level; others only free ones, and
	// paid levels are left out of their chain.
	premium bool
}

func loadLadder(tx *gorm.DB, startAge int, premium bool) (*ladder, error) {
	rows, err := visibleLevels(tx, "")
	if err != nil {
		return nil, err
	}
	l := &ladder{levels: make([]ladderLevel, len(rows)), premium: premium}
	for i, r := range rows {
		l.levels[i] = ladderLevel{visibleLevel: r, content: parseLevel(r.Content)}
	}
	sort.SliceStable(l.levels, func(i, j int) bool { return l.levels[i].content.Age < l.levels[j].content.Age })
	present := map[int]bool{}
	for _, lv := range l.levels {
		present[lv.content.Age] = true
	}
	l.start = startAge
	if !present[startAge] {
		for a := startAge + 1; a <= angkaMaxAge; a++ {
			if present[a] {
				l.start = a
				break
			}
		}
		if l.start == startAge {
			for a := startAge - 1; a >= angkaMinAge; a-- {
				if present[a] {
					l.start = a
					break
				}
			}
		}
	}
	return l, nil
}

func (l *ladder) index(id uuid.UUID) int {
	for i, lv := range l.levels {
		if lv.ID == id {
			return i
		}
	}
	return -1
}

// accessible reports whether the caller may play level i.
func (l *ladder) accessible(i int) bool {
	return l.premium || l.levels[i].IsFree
}

// startIndex is the child's starting level: the first level of the
// starting age group (-1 with no levels).
func (l *ladder) startIndex() int {
	for i, lv := range l.levels {
		if lv.content.Age == l.start {
			return i
		}
	}
	return -1
}

// prerequisite is the level that must be completed before level i: the
// nearest earlier level of the caller's chain (accessible levels from the
// starting level on). Nil when i is open by its age (a younger group, or
// the starting level) or no chain level comes before it.
func (l *ladder) prerequisite(i int) *uuid.UUID {
	start := l.startIndex()
	if start < 0 || i <= start {
		return nil
	}
	for j := i - 1; j >= start; j-- {
		if l.accessible(j) {
			id := l.levels[j].ID
			return &id
		}
	}
	return nil
}

// ─── Children, stages and settings ──────────────────────────────────────────

// startAge is the age group a child starts at: their age clamped to 3–6,
// and 3 when the date of birth is unknown.
func startAge(dob, now time.Time) int {
	a := childAge(dob, now)
	if a == nil {
		return angkaMinAge
	}
	return clampAge(*a)
}

func (s *AngkaService) ownedChild(userID, childID uuid.UUID) error {
	_, err := s.child(userID, childID)
	return err
}

func (s *AngkaService) child(userID, childID uuid.UUID) (*models.Children, error) {
	var c models.Children
	err := s.db.Where("id = ? AND parent_id = ? AND is_deleted = false", childID, userID).First(&c).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrChildNotFound
	}
	if err != nil {
		return nil, err
	}
	return &c, nil
}

// childProgress is the child's progress rows keyed by level.
func childProgress(tx *gorm.DB, childID uuid.UUID) (map[uuid.UUID]models.AngkaLevelProgress, error) {
	var rows []models.AngkaLevelProgress
	if err := tx.Where("child_id = ?", childID).Find(&rows).Error; err != nil {
		return nil, err
	}
	out := map[uuid.UUID]models.AngkaLevelProgress{}
	for _, r := range rows {
		out[r.LevelID] = r
	}
	return out, nil
}

// ─── Manifest and content ───────────────────────────────────────────────────

// Manifest returns the stages, numbers and levels for the caller and, when
// childID is set, that child's starting stage; and an ETag over the body.
func (s *AngkaService) Manifest(userID uuid.UUID, childID *uuid.UUID) (*AngkaManifest, string, error) {
	premium, err := s.entitlement.HasActiveSubscription(userID)
	if err != nil {
		return nil, "", err
	}
	start := angkaMinAge
	var age *int
	done := []int{}
	if childID != nil {
		c, err := s.child(userID, *childID)
		if err != nil {
			return nil, "", err
		}
		start = startAge(c.DateOfBirth, s.now())
		age = childAge(c.DateOfBirth, s.now())
		if done, err = tracedDigits(s.db, *childID); err != nil {
			return nil, "", err
		}
	}
	nums, err := visibleNumbers(s.db, "")
	if err != nil {
		return nil, "", err
	}
	l, err := loadLadder(s.db, start, premium)
	if err != nil {
		return nil, "", err
	}
	m := &AngkaManifest{
		Premium: premium, StartAge: l.start,
		AgeGroups: []ManifestAgeGroup{},
		Numbers:   make([]ManifestNumber, len(nums)),
		Levels:    make([]ManifestLevel, len(l.levels)),
		ChildAge:  age, TracingDone: done,
	}
	if i := l.startIndex(); i >= 0 {
		id := l.levels[i].ID
		m.StartLevelID = &id
	}
	contents := map[int]models.AngkaNumberContent{}
	for _, n := range nums {
		contents[n.Value] = parseNumber(n.Content)
	}
	for i, n := range nums {
		c := contents[n.Value]
		m.Numbers[i] = ManifestNumber{
			Value: n.Value, Name: c.Name,
			IsFree: n.IsFree, Locked: !n.IsFree && !premium,
		}
		if first := tracingSettings(n.Value, contents); first != nil {
			m.Numbers[i].Tracing = &ManifestNumberTrace{MinAge: first.MinAge}
		}
	}
	for i, lv := range l.levels {
		c := lv.content
		var prev *models.AngkaLevelContent
		if i > 0 {
			prev = &l.levels[i-1].content
		}
		m.Levels[i] = ManifestLevel{
			ID: lv.ID, Number: i + 1, Name: c.Name, Age: c.Age, Range: c.Range,
			QuestionCount: c.QuestionCount, AnswerMode: c.AnswerMode, Layout: c.Layout,
			Distractors: c.Distractors.Enabled, Changes: levelChanges(prev, c),
			PrerequisiteID: l.prerequisite(i), IsFree: lv.IsFree, Locked: !l.accessible(i),
			Version: lv.Version,
		}
		g := len(m.AgeGroups) - 1
		if g < 0 || m.AgeGroups[g].Age != c.Age {
			m.AgeGroups = append(m.AgeGroups, ManifestAgeGroup{Age: c.Age})
			g++
		}
		m.AgeGroups[g].LevelCount++
		if c.Range.Max > m.AgeGroups[g].RangeMax {
			m.AgeGroups[g].RangeMax = c.Range.Max
		}
	}
	body, err := json.Marshal(m)
	if err != nil {
		return nil, "", err
	}
	sum := sha256.Sum256(body)
	return m, `"` + hex.EncodeToString(sum[:16]) + `"`, nil
}

func (s *AngkaService) canAccess(userID uuid.UUID, isFree bool) error {
	if isFree {
		return nil
	}
	premium, err := s.entitlement.HasActiveSubscription(userID)
	if err != nil {
		return err
	}
	if !premium {
		return ErrPremiumRequired
	}
	return nil
}

// AngkaNumberView is a Kenal Angka card. Tebalkan is its tracing guide; a
// two-digit number is traced as Parts, its digits in order.
type AngkaNumberView struct {
	Value      int                `json:"value"`
	Name       string             `json:"name"`
	AudioURL   string             `json:"audio_url"`
	Object     *AngkaObjectView   `json:"object"`
	CountAudio map[string]string  `json:"count_audio"`
	Tebalkan   *AngkaTebalkanView `json:"tebalkan"`
}

// AngkaTebalkanView is a number's tracing as the app plays it.
type AngkaTebalkanView struct {
	Strokes          []models.LetterStroke        `json:"strokes"`
	Parts            []AngkaTracePart             `json:"parts,omitempty"`
	Tolerance        string                       `json:"tolerance"`
	MirrorOK         bool                         `json:"mirror_ok"`
	EnforceDirection bool                         `json:"enforce_direction"`
	MinAge           int                          `json:"min_age"`
	Feedback         models.AngkaTebalkanFeedback `json:"feedback"`
}

// AngkaTracePart is one digit of a two-digit trace.
type AngkaTracePart struct {
	Digit   int                   `json:"digit"`
	Strokes []models.LetterStroke `json:"strokes"`
}

// digitsOf is the tens and units digit of a two-digit number.
func digitsOf(value int) []int { return []int{value / 10, value % 10} }

// tracingSettings is the guide whose settings value is traced with: its own
// for a digit, its first digit's for a two-digit number. Nil when value can't
// be traced. contents holds the published numbers by value.
func tracingSettings(value int, contents map[int]models.AngkaNumberContent) *models.AngkaTebalkan {
	if value < 10 {
		if c, ok := contents[value]; ok && tracingOn(value, c) {
			return c.Tebalkan
		}
		return nil
	}
	for _, d := range digitsOf(value) {
		if c, ok := contents[d]; !ok || !tracingOn(d, c) {
			return nil
		}
	}
	return contents[value/10].Tebalkan
}

// digitContents is the published content value's tracing is drawn from.
func (s *AngkaService) digitContents(value int) (map[int]models.AngkaNumberContent, error) {
	values := []int{value}
	if value >= 10 {
		values = digitsOf(value)
	}
	nums, err := visibleNumbers(s.db, "value IN ?", values)
	if err != nil {
		return nil, err
	}
	out := map[int]models.AngkaNumberContent{}
	for _, n := range nums {
		out[n.Value] = parseNumber(n.Content)
	}
	return out, nil
}

// tebalkanView is the tracing of value, or nil when it can't be traced. A
// two-digit number is composed from the guides of its digits.
func (s *AngkaService) tebalkanView(value int) (*AngkaTebalkanView, error) {
	contents, err := s.digitContents(value)
	if err != nil {
		return nil, err
	}
	t := tracingSettings(value, contents)
	if t == nil {
		return nil, nil
	}
	v := &AngkaTebalkanView{
		Strokes: t.Strokes, Tolerance: t.Tolerance, MirrorOK: t.MirrorOK,
		EnforceDirection: t.EnforceDirection, MinAge: t.MinAge, Feedback: t.Feedback,
	}
	if value >= 10 {
		v.Strokes = []models.LetterStroke{}
		for _, d := range digitsOf(value) {
			v.Parts = append(v.Parts, AngkaTracePart{Digit: d, Strokes: contents[d].Tebalkan.Strokes})
		}
	}
	return v, nil
}

// childAge is a child's age in whole years, or nil when unknown.
func childAge(dob, now time.Time) *int {
	if dob.IsZero() {
		return nil
	}
	age := now.Year() - dob.Year()
	if now.Month() < dob.Month() || (now.Month() == dob.Month() && now.Day() < dob.Day()) {
		age--
	}
	return &age
}

func tracedDigits(tx *gorm.DB, childID uuid.UUID) ([]int, error) {
	out := []int{}
	err := tx.Model(&models.AngkaTracingProgress{}).Where("child_id = ?", childID).
		Order("digit ASC").Pluck("digit", &out).Error
	return out, err
}

// ErrNotTraceable is a number with no published tracing (404).
var ErrNotTraceable = errors.New("this number cannot be traced")

// CompleteTracing records that the child traced value, and only that number.
// It must be visible, traceable and accessible to the caller.
func (s *AngkaService) CompleteTracing(userID, childID uuid.UUID, value int) ([]int, error) {
	if err := s.ownedChild(userID, childID); err != nil {
		return nil, err
	}
	nums, err := visibleNumbers(s.db, "value = ?", value)
	if err != nil {
		return nil, err
	}
	if len(nums) == 0 {
		return nil, ErrNotTraceable
	}
	contents, err := s.digitContents(value)
	if err != nil {
		return nil, err
	}
	if tracingSettings(value, contents) == nil {
		return nil, ErrNotTraceable
	}
	if err := s.canAccess(userID, nums[0].IsFree); err != nil {
		return nil, err
	}
	if err := s.db.Clauses(clause.OnConflict{DoNothing: true}).Create(&models.AngkaTracingProgress{
		ChildID: childID, Digit: value, CompletedAt: s.now(),
	}).Error; err != nil {
		return nil, err
	}
	return tracedDigits(s.db, childID)
}

// Number returns a visible number's card, with the audio to count 1..value.
func (s *AngkaService) Number(userID uuid.UUID, value int) (*AngkaNumberView, error) {
	nums, err := visibleNumbers(s.db, "value = ?", value)
	if err != nil {
		return nil, err
	}
	if len(nums) == 0 {
		return nil, ErrAngkaNumberNotFound
	}
	n := nums[0]
	if err := s.canAccess(userID, n.IsFree); err != nil {
		return nil, err
	}
	c := parseNumber(n.Content)
	var ids []uuid.UUID
	if c.AudioAssetID != nil {
		ids = append(ids, *c.AudioAssetID)
	}
	assets, err := s.assets.Find(s.db, ids)
	if err != nil {
		return nil, err
	}
	v := &AngkaNumberView{Value: n.Value, Name: c.Name, AudioURL: mediaURL(assets, c.AudioAssetID, c.AudioURL)}
	if c.ObjectID != nil {
		objs, err := objectViews(s.db, s.assets, []uuid.UUID{*c.ObjectID}, false)
		if err != nil {
			return nil, err
		}
		if len(objs) == 1 {
			v.Object = &objs[0]
		}
	}
	if v.CountAudio, err = countAudio(s.db, s.assets, n.Value); err != nil {
		return nil, err
	}
	v.Tebalkan, err = s.tebalkanView(n.Value)
	return v, err
}

// AngkaLevelView is a level's published content with its media resolved.
type AngkaLevelView struct {
	ID      uuid.UUID `json:"id"`
	Version int       `json:"version"`
	models.AngkaLevelContent
	Objects    []AngkaObjectView `json:"objects"`
	CountAudio map[string]string `json:"count_audio"`
}

// levelView resolves the given objects (counted and distractor) and the
// count audio up to the highest count the level can ask.
func (s *AngkaService) levelView(tx *gorm.DB, id uuid.UUID, version int, c models.AngkaLevelContent, objectIDs []uuid.UUID) (*AngkaLevelView, error) {
	objs, err := objectViews(tx, s.assets, objectIDs, false)
	if err != nil {
		return nil, err
	}
	top := c.Range.Max
	if c.Review.Count > 0 && c.Review.Max > top {
		top = c.Review.Max
	}
	audio, err := countAudio(tx, s.assets, top)
	if err != nil {
		return nil, err
	}
	return &AngkaLevelView{ID: id, Version: version, AngkaLevelContent: c, Objects: objs, CountAudio: audio}, nil
}

// Level returns a visible level's published content, when it is free or the
// caller has Akses Premium. Objects include hidden ones, so sessions started
// before an object was hidden still play.
func (s *AngkaService) Level(userID, id uuid.UUID) (*AngkaLevelView, error) {
	l, err := loadLadder(s.db, angkaMinAge, false)
	if err != nil {
		return nil, err
	}
	i := l.index(id)
	if i < 0 {
		return nil, ErrAngkaLevelNotFound
	}
	if err := s.canAccess(userID, l.levels[i].IsFree); err != nil {
		return nil, err
	}
	lv := l.levels[i]
	c := lv.content
	return s.levelView(s.db, lv.ID, lv.Version, c, append(append([]uuid.UUID{}, c.ObjectIDs...), c.Distractors.ObjectIDs...))
}

// ─── Progress ───────────────────────────────────────────────────────────────

// AngkaCurrentSession is a level's in-progress session, for "Lanjut".
type AngkaCurrentSession struct {
	ID            uuid.UUID            `json:"id"`
	LevelVersion  int                  `json:"level_version"`
	Seed          uint32               `json:"seed"`
	ObjectIDs     []uuid.UUID          `json:"object_ids"`
	Answers       []models.AngkaAnswer `json:"answers"`
	QuestionCount int                  `json:"question_count"`
	Answered      int                  `json:"answered"`
	UpdatedAt     time.Time            `json:"updated_at"`
}

// AngkaLevelProgressView is one level's progress.
type AngkaLevelProgressView struct {
	LevelID        uuid.UUID            `json:"level_id"`
	BestStars      int                  `json:"best_stars"`
	Completed      bool                 `json:"completed"`
	CurrentSession *AngkaCurrentSession `json:"current_session"`
}

// Progress returns the child's progress on every level they've played.
func (s *AngkaService) Progress(userID, childID uuid.UUID) ([]AngkaLevelProgressView, error) {
	if err := s.ownedChild(userID, childID); err != nil {
		return nil, err
	}
	if err := abandonStale(s.db, childID); err != nil {
		return nil, err
	}
	var rows []models.AngkaLevelProgress
	if err := s.db.Where("child_id = ?", childID).Order("updated_at DESC").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]AngkaLevelProgressView, 0, len(rows))
	for _, r := range rows {
		v := AngkaLevelProgressView{LevelID: r.LevelID, BestStars: r.BestStars, Completed: r.Completed}
		if r.CurrentSessionID != nil {
			sess, content, version, err := loadSession(s.db, childID, *r.CurrentSessionID, false)
			if err != nil && !errors.Is(err, ErrAngkaSessionNotFound) {
				return nil, err
			}
			if err == nil && sess.Status == models.AngkaSessionInProgress {
				answers := sessionAnswers(sess)
				in := sessionInput(sess)
				qs := generate(content, in)
				v.CurrentSession = &AngkaCurrentSession{
					ID: sess.ID, LevelVersion: version, Seed: uint32(sess.Seed),
					ObjectIDs: in.objectIDs, Answers: answers,
					QuestionCount: len(qs), Answered: finishedCount(qs, answers, content.MaxWrongTries),
					UpdatedAt: sess.UpdatedAt,
				}
			}
		}
		out = append(out, v)
	}
	return out, nil
}

// ─── Report ─────────────────────────────────────────────────────────────────

// AngkaCountAccuracy is first-try accuracy on one count; Pct is nil with no
// answers.
type AngkaCountAccuracy struct {
	Count    int  `json:"count"`
	Attempts int  `json:"attempts"`
	Pct      *int `json:"first_correct_pct"`
}

// AngkaModeAccuracy is first-try accuracy for one answer method, with the
// level numbers it covers.
type AngkaModeAccuracy struct {
	Mode     string `json:"mode"`
	Attempts int    `json:"attempts"`
	Pct      *int   `json:"pct"`
	Levels   []int  `json:"levels"`
}

// AngkaReport is Tumbuh › Belajar › Laporan Angka. Age is the current age
// group and Level the current level's number; Range spans that group's
// levels.
type AngkaReport struct {
	Age            int                  `json:"age"`
	Level          int                  `json:"level"`
	Range          models.AngkaRange    `json:"range"`
	LevelsDone     int                  `json:"levels_done"`
	LevelsTotal    int                  `json:"levels_total"`
	Stars          int                  `json:"stars"`
	StarsMax       int                  `json:"stars_max"`
	DaysPlayedWeek int                  `json:"days_played_week"`
	PerCount       []AngkaCountAccuracy `json:"per_count"`
	PerMode        []AngkaModeAccuracy  `json:"per_mode"`
	TracingDone    []int                `json:"tracing_done"`
	// Full is false for a free account: the Premium lists are empty.
	Full bool `json:"full"`
}

// reportWindow is how far back accuracy looks.
const reportWindow = 14 * 24 * time.Hour

func pct(ok, n int) *int {
	if n == 0 {
		return nil
	}
	v := (ok*100 + n/2) / n
	return &v
}

type countRow struct {
	Count int
	N     int
	OK    int
}

// countAccuracy is first-try answers per count for a child since a time,
// optionally limited to min..max.
func countAccuracy(tx *gorm.DB, childID uuid.UUID, since, until time.Time, min, max int) ([]countRow, error) {
	var rows []countRow
	q := tx.Model(&models.AngkaQuestionResult{}).
		Select("count, COUNT(*) AS n, SUM(CASE WHEN first_correct THEN 1 ELSE 0 END) AS ok").
		Where("child_id = ? AND answered_at > ?", childID, since)
	if !until.IsZero() {
		q = q.Where("answered_at < ?", until)
	}
	if max > 0 {
		q = q.Where("count BETWEEN ? AND ?", min, max)
	}
	err := q.Group("count").Scan(&rows).Error
	return rows, err
}

// Report builds the parent report for a child. The current level is the
// first level from the starting level on that the child hasn't completed
// (the last level when every one is done); its age group is the current one.
func (s *AngkaService) Report(userID, childID uuid.UUID) (*AngkaReport, error) {
	c, err := s.child(userID, childID)
	if err != nil {
		return nil, err
	}
	premium, err := s.entitlement.HasActiveSubscription(userID)
	if err != nil {
		return nil, err
	}
	now := s.now()
	r, err := angkaReportCore(s.db, c, now, time.Time{}, nil, nil)
	if err != nil {
		return nil, err
	}
	r.Full = premium
	if !premium {
		r.PerCount, r.PerMode, r.TracingDone = []AngkaCountAccuracy{}, []AngkaModeAccuracy{}, []int{}
	}
	return r, nil
}

// angkaReportCore computes the Angka report numbers. Accuracy covers the 14
// days before until (zero: up to now, open ended). With weekFrom and weekTo
// the days played are that calendar week's, else the last 7 days.
func angkaReportCore(tx *gorm.DB, c *models.Children, now, until time.Time, weekFrom, weekTo *time.Time) (*AngkaReport, error) {
	childID := c.ID
	l, err := loadLadder(tx, startAge(c.DateOfBirth, now), true)
	if err != nil {
		return nil, err
	}
	progress, err := childProgress(tx, childID)
	if err != nil {
		return nil, err
	}
	traced, err := tracedDigits(tx, childID)
	if err != nil {
		return nil, err
	}
	r := &AngkaReport{Age: l.start, PerCount: []AngkaCountAccuracy{}, PerMode: []AngkaModeAccuracy{}, TracingDone: traced}
	if n := len(l.levels); n > 0 {
		cur := n - 1
		for i := max(l.startIndex(), 0); i < n; i++ {
			if !progress[l.levels[i].ID].Completed {
				cur = i
				break
			}
		}
		r.Age, r.Level = l.levels[cur].content.Age, cur+1
	}
	number := map[uuid.UUID]int{}
	for i, lv := range l.levels {
		number[lv.ID] = i + 1
		if lv.content.Age != r.Age {
			continue
		}
		if r.LevelsTotal == 0 || lv.content.Range.Min < r.Range.Min {
			r.Range.Min = lv.content.Range.Min
		}
		if lv.content.Range.Max > r.Range.Max {
			r.Range.Max = lv.content.Range.Max
		}
		r.LevelsTotal++
		r.StarsMax += 3
		if p, ok := progress[lv.ID]; ok {
			r.Stars += p.BestStars
			if p.Completed {
				r.LevelsDone++
			}
		}
	}

	var days int64
	q := tx.Model(&models.AngkaQuestionResult{}).Where("child_id = ?", childID)
	if weekFrom != nil && weekTo != nil {
		q = q.Where("answered_at >= ? AND answered_at < ?", *weekFrom, *weekTo)
	} else {
		q = q.Where("answered_at > ?", now.Add(-7*24*time.Hour))
	}
	if err := q.Select("COUNT(DISTINCT (answered_at AT TIME ZONE 'Asia/Jakarta')::date)").
		Scan(&days).Error; err != nil {
		return nil, err
	}
	r.DaysPlayedWeek = int(days)

	end := until
	if end.IsZero() {
		end = now
	}
	since := end.Add(-reportWindow)
	perCount, err := countAccuracy(tx, childID, since, until, r.Range.Min, r.Range.Max)
	if err != nil {
		return nil, err
	}
	byCount := map[int]countRow{}
	for _, row := range perCount {
		byCount[row.Count] = row
	}
	for v := r.Range.Min; v >= 1 && v <= r.Range.Max; v++ {
		a := byCount[v]
		r.PerCount = append(r.PerCount, AngkaCountAccuracy{Count: v, Attempts: a.N, Pct: pct(a.OK, a.N)})
	}

	var perMode []struct {
		AnswerMode string
		LevelID    uuid.UUID
		N          int
		OK         int
	}
	mq := tx.Model(&models.AngkaQuestionResult{}).
		Select("answer_mode, level_id, COUNT(*) AS n, SUM(CASE WHEN first_correct THEN 1 ELSE 0 END) AS ok").
		Where("child_id = ? AND answered_at > ?", childID, since)
	if !until.IsZero() {
		mq = mq.Where("answered_at < ?", until)
	}
	if err := mq.Group("answer_mode, level_id").Scan(&perMode).Error; err != nil {
		return nil, err
	}
	for _, mode := range []string{models.AngkaAnswerPick3, models.AngkaAnswerPad} {
		m := AngkaModeAccuracy{Mode: mode, Levels: []int{}}
		ok := 0
		for _, row := range perMode {
			if row.AnswerMode != mode {
				continue
			}
			m.Attempts += row.N
			ok += row.OK
			if n, found := number[row.LevelID]; found {
				m.Levels = append(m.Levels, n)
			}
		}
		if m.Attempts == 0 {
			continue
		}
		sort.Ints(m.Levels)
		m.Pct = pct(ok, m.Attempts)
		r.PerMode = append(r.PerMode, m)
	}
	return r, nil
}

// weakCounts are up to 3 counts in min..max the child often gets wrong on
// the first try: at least 2 answers in the report window and below 85%,
// weakest first.
func weakCounts(tx *gorm.DB, childID uuid.UUID, min, max int, since, until time.Time) ([]int, error) {
	rows, err := countAccuracy(tx, childID, since, until, min, max)
	if err != nil {
		return nil, err
	}
	var ws []countRow
	for _, r := range rows {
		if r.N >= 2 && r.OK*100 < 85*r.N {
			ws = append(ws, r)
		}
	}
	sort.Slice(ws, func(i, j int) bool {
		// Lower accuracy first: ok_i/n_i < ok_j/n_j.
		a, b := ws[i].OK*ws[j].N, ws[j].OK*ws[i].N
		if a != b {
			return a < b
		}
		return ws[i].Count < ws[j].Count
	})
	out := []int{}
	for i := 0; i < len(ws) && i < 3; i++ {
		out = append(out, ws[i].Count)
	}
	return out, nil
}
