package services

import (
	"errors"
	"fmt"
	"sort"
	"time"

	"arunika_backend/angkagen"
	"arunika_backend/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ─── Levels ─────────────────────────────────────────────────────────────────

// accuracyMinAnswers is the fewest answers in the window before the
// backoffice shows a level's first-try accuracy.
const accuracyMinAnswers = 20

// AdminLevelRow is one row of the levels table (from the draft). Number is
// its 1-based place in the draft ladder (age, then sort order); Changes is
// what differs from the row before it; After is the level that opens it.
type AdminLevelRow struct {
	ID            uuid.UUID               `json:"id"`
	Number        int                     `json:"number"`
	Name          string                  `json:"name"`
	Age           int                     `json:"age"`
	IsFree        bool                    `json:"is_free"`
	SortOrder     int                     `json:"sort_order"`
	Version       *int                    `json:"version"`
	Range         models.AngkaRange       `json:"range"`
	QuestionCount int                     `json:"question_count"`
	AnswerMode    string                  `json:"answer_mode"`
	Layout        string                  `json:"layout"`
	Distractors   models.AngkaDistractors `json:"distractors"`
	ReviewCount   int                     `json:"review_count"`
	ObjectNames   []string                `json:"object_names"`
	Stars         models.AngkaStars       `json:"stars"`
	Changes       []LevelChange           `json:"changes"`
	AfterNumber   *int                    `json:"after_number"`
	AfterName     string                  `json:"after_name"`
	Accuracy      *int                    `json:"accuracy"`
	Answers       int                     `json:"answers"`
	adminStatus
}

// AdminLevelDraft is a level's editable state.
type AdminLevelDraft struct {
	AdminLevelRow
	Draft    models.AngkaLevelContent `json:"draft"`
	DraftRev int                      `json:"draft_rev"`
}

type levelRow struct {
	models.AngkaLevel
	Version *int
	Content models.JSONB
}

func (s *AngkaAdminService) levelRows(tx *gorm.DB) ([]AdminLevelDraft, error) {
	var rows []levelRow
	if err := tx.Table("angka_levels AS l").
		Select("l.*, v.version, v.content").
		Joins("LEFT JOIN angka_level_versions v ON v.id = l.published_version_id").
		Order("l.sort_order ASC, l.id ASC").Scan(&rows).Error; err != nil {
		return nil, err
	}
	var objs []models.AngkaObject
	if err := tx.Find(&objs).Error; err != nil {
		return nil, err
	}
	names := map[uuid.UUID]string{}
	for _, o := range objs {
		names[o.ID] = parseObject(o.Draft).Name
	}
	var acc []struct {
		LevelID uuid.UUID
		N       int
		OK      int
	}
	if err := tx.Model(&models.AngkaQuestionResult{}).
		Select("level_id, COUNT(*) AS n, SUM(CASE WHEN first_correct THEN 1 ELSE 0 END) AS ok").
		Where("answered_at > ?", time.Now().Add(-reportWindow)).
		Group("level_id").Scan(&acc).Error; err != nil {
		return nil, err
	}
	accuracy := map[uuid.UUID][2]int{}
	for _, a := range acc {
		accuracy[a.LevelID] = [2]int{a.N, a.OK}
	}
	drafts := make([]models.AngkaLevelContent, len(rows))
	var by []*uuid.UUID
	for i, r := range rows {
		drafts[i] = parseLevel(r.Draft)
		by = append(by, r.UpdatedBy)
	}
	// Draft ladder order: age, then sort order (rows are already by sort
	// order, so a stable sort keeps it within an age).
	order := make([]int, len(rows))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool { return drafts[order[a]].Age < drafts[order[b]].Age })
	emails, err := s.adminEmails(by...)
	if err != nil {
		return nil, err
	}
	out := make([]AdminLevelDraft, 0, len(rows))
	for k, i := range order {
		r, d := rows[i], drafts[i]
		on := make([]string, 0, len(d.ObjectIDs))
		for _, id := range d.ObjectIDs {
			if n, ok := names[id]; ok {
				on = append(on, n)
			}
		}
		var prev *models.AngkaLevelContent
		if k > 0 {
			prev = &drafts[order[k-1]]
		}
		row := AdminLevelRow{
			ID: r.ID, Number: k + 1, Name: d.Name, Age: d.Age, IsFree: r.IsFree, SortOrder: r.SortOrder,
			Version: r.Version, Range: d.Range, QuestionCount: d.QuestionCount,
			AnswerMode: d.AnswerMode, Layout: d.Layout, Distractors: d.Distractors,
			ReviewCount: d.Review.Count, ObjectNames: on, Stars: d.Stars,
			Changes: levelChanges(prev, d),
			adminStatus: adminStatus{
				Status:                r.Status,
				HasUnpublishedChanges: r.Version == nil || !sameJSON[models.AngkaLevelContent](r.Draft, r.Content),
				UpdatedBy:             emailOf(emails, r.UpdatedBy),
				UpdatedAt:             r.UpdatedAt,
			},
		}
		// Every level opens after the one before it, unless the child starts
		// at its age or it's for a younger age than the child's.
		if k > 0 {
			n := k
			row.AfterNumber = &n
			row.AfterName = drafts[order[k-1]].Name
		}
		if a, ok := accuracy[r.ID]; ok {
			row.Answers = a[0]
			if a[0] >= accuracyMinAnswers {
				row.Accuracy = pct(a[1], a[0])
			}
		}
		out = append(out, AdminLevelDraft{AdminLevelRow: row, Draft: d, DraftRev: r.DraftRev})
	}
	return out, nil
}

// ListLevels returns every level for the backoffice table, in ladder order.
func (s *AngkaAdminService) ListLevels() ([]AdminLevelRow, error) {
	rows, err := s.levelRows(s.db)
	if err != nil {
		return nil, err
	}
	out := make([]AdminLevelRow, len(rows))
	for i, r := range rows {
		out[i] = r.AdminLevelRow
	}
	return out, nil
}

// GetLevelDraft returns a level's draft.
func (s *AngkaAdminService) GetLevelDraft(id uuid.UUID) (*AdminLevelDraft, error) {
	return s.levelDraft(s.db, id)
}

func (s *AngkaAdminService) levelDraft(tx *gorm.DB, id uuid.UUID) (*AdminLevelDraft, error) {
	rows, err := s.levelRows(tx)
	if err != nil {
		return nil, err
	}
	for i := range rows {
		if rows[i].ID == id {
			return &rows[i], nil
		}
	}
	return nil, ErrAngkaLevelNotFound
}

// CreateLevel adds a draft level at the end of an age group (0: the oldest
// group that has levels, or 3), with that age's default range and settings.
func (s *AngkaAdminService) CreateLevel(adminID uuid.UUID, age int) (*AdminLevelDraft, error) {
	if age != 0 && (age < angkaMinAge || age > angkaMaxAge) {
		return nil, &ValidationFailedError{Fields: []FieldError{{Path: "age", Code: "OUT_OF_RANGE"}}}
	}
	var out *AdminLevelDraft
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var all []models.AngkaLevel
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Order("sort_order ASC").Find(&all).Error; err != nil {
			return err
		}
		order := 1
		last := angkaMinAge
		for _, l := range all {
			if l.SortOrder >= order {
				order = l.SortOrder + 1
			}
			if a := parseLevel(l.Draft).Age; a > last {
				last = a
			}
		}
		if age == 0 {
			age = last
		}
		c := defaultLevelContent(fmt.Sprintf("Level %d", len(all)+1), age)
		l := models.AngkaLevel{SortOrder: order, Draft: models.ToJSONB(c), UpdatedBy: &adminID}
		if err := tx.Create(&l).Error; err != nil {
			return err
		}
		if err := s.audit.Record(tx, adminID, AuditDraftSave, AuditEntityAngkaLevel, l.ID.String(), nil, c); err != nil {
			return err
		}
		d, err := s.levelDraft(tx, l.ID)
		out = d
		return err
	})
	return out, err
}

func lockLevel(tx *gorm.DB, id uuid.UUID) (*models.AngkaLevel, error) {
	var l models.AngkaLevel
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", id).First(&l).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrAngkaLevelNotFound
	}
	return &l, err
}

// prepareLevel normalises a draft and fills its review range from its range.
func prepareLevel(_ *gorm.DB, c *models.AngkaLevelContent) error {
	normalizeLevel(c)
	fillReview(c)
	return nil
}

// SaveLevelDraft stores a level's draft when rev matches.
func (s *AngkaAdminService) SaveLevelDraft(adminID, id uuid.UUID, draft models.AngkaLevelContent, rev int) (*AdminLevelDraft, error) {
	var out *AdminLevelDraft
	err := s.db.Transaction(func(tx *gorm.DB) error {
		l, err := lockLevel(tx, id)
		if err != nil {
			return err
		}
		if l.DraftRev != rev {
			return ErrDraftConflict
		}
		if err := prepareLevel(tx, &draft); err != nil {
			return err
		}
		if err := saveDraft(tx, l, adminID, draft); err != nil {
			return err
		}
		if err := s.audit.Record(tx, adminID, AuditDraftSave, AuditEntityAngkaLevel, id.String(), parseLevel(l.Draft), draft); err != nil {
			return err
		}
		out, err = s.levelDraft(tx, id)
		return err
	})
	return out, err
}

// levelChecks loads what level validation needs.
func (s *AngkaAdminService) levelChecks(tx *gorm.DB) (levelChecks, error) {
	chk := levelChecks{
		objects:    map[uuid.UUID]models.AngkaObject{},
		countAudio: map[int]bool{},
	}
	var objs []models.AngkaObject
	if err := tx.Find(&objs).Error; err != nil {
		return chk, err
	}
	for _, o := range objs {
		chk.objects[o.ID] = o
	}
	audio, err := countAudio(tx, s.assets, angkaMaxNumber)
	if err != nil {
		return chk, err
	}
	for v := 1; v <= angkaMaxNumber; v++ {
		chk.countAudio[v] = audio[fmt.Sprint(v)] != ""
	}
	return chk, nil
}

// PublishLevel validates the draft and publishes it as the next version.
// The review range is refreshed from the level's range first.
func (s *AngkaAdminService) PublishLevel(adminID, id uuid.UUID) (*models.AngkaLevelVersion, error) {
	var out *models.AngkaLevelVersion
	err := s.db.Transaction(func(tx *gorm.DB) error {
		l, err := lockLevel(tx, id)
		if err != nil {
			return err
		}
		c := parseLevel(l.Draft)
		if err := prepareLevel(tx, &c); err != nil {
			return err
		}
		chk, err := s.levelChecks(tx)
		if err != nil {
			return err
		}
		if errs := validateLevel(c, chk); len(errs) > 0 {
			return &ValidationFailedError{Fields: errs}
		}
		content := models.ToJSONB(c)
		if !sameJSON[models.AngkaLevelContent](l.Draft, content) {
			if err := tx.Model(l).Updates(map[string]interface{}{
				"draft": string(content), "draft_rev": gorm.Expr("draft_rev + 1"),
			}).Error; err != nil {
				return err
			}
		}
		v, err := s.newLevelVersion(tx, adminID, l, content)
		if err != nil {
			return err
		}
		out = v
		return s.audit.Record(tx, adminID, AuditPublish, AuditEntityAngkaLevel, id.String(), nil,
			map[string]interface{}{"version": v.Version})
	})
	return out, err
}

func (s *AngkaAdminService) newLevelVersion(tx *gorm.DB, adminID uuid.UUID, l *models.AngkaLevel, content models.JSONB) (*models.AngkaLevelVersion, error) {
	var next int
	if err := tx.Model(&models.AngkaLevelVersion{}).Where("level_id = ?", l.ID).
		Select("COALESCE(MAX(version), 0) + 1").Scan(&next).Error; err != nil {
		return nil, err
	}
	v := models.AngkaLevelVersion{LevelID: l.ID, Version: next, Content: content, PublishedBy: adminID}
	if err := tx.Create(&v).Error; err != nil {
		return nil, err
	}
	status := models.AngkaStatusPublished
	if l.Status == models.AngkaStatusHidden {
		status = models.AngkaStatusHidden
	}
	err := tx.Model(l).Updates(map[string]interface{}{
		"published_version_id": v.ID,
		"status":               status,
		"updated_by":           adminID,
		"updated_at":           time.Now(),
	}).Error
	return &v, err
}

// LevelVersions lists a level's versions, newest first.
func (s *AngkaAdminService) LevelVersions(id uuid.UUID) ([]VersionView, error) {
	var l models.AngkaLevel
	if err := s.db.Where("id = ?", id).First(&l).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrAngkaLevelNotFound
		}
		return nil, err
	}
	out := []VersionView{}
	err := s.db.Table("angka_level_versions AS v").
		Select("v.id, v.version, a.email AS published_by, v.published_at").
		Joins("JOIN admin_users a ON a.id = v.published_by").
		Where("v.level_id = ?", id).Order("v.version DESC").Scan(&out).Error
	for i := range out {
		out[i].IsCurrent = l.PublishedVersionID != nil && out[i].ID == *l.PublishedVersionID
	}
	return out, err
}

// RollbackLevel republishes an old version's content as a new version and
// makes it the draft too.
func (s *AngkaAdminService) RollbackLevel(adminID, id uuid.UUID, version int) (*models.AngkaLevelVersion, error) {
	var out *models.AngkaLevelVersion
	err := s.db.Transaction(func(tx *gorm.DB) error {
		l, err := lockLevel(tx, id)
		if err != nil {
			return err
		}
		var old models.AngkaLevelVersion
		if err := tx.Where("level_id = ? AND version = ?", id, version).First(&old).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrVersionNotFound
			}
			return err
		}
		v, err := s.newLevelVersion(tx, adminID, l, old.Content)
		if err != nil {
			return err
		}
		if err := tx.Model(l).Updates(map[string]interface{}{
			"draft":     string(old.Content),
			"draft_rev": gorm.Expr("draft_rev + 1"),
		}).Error; err != nil {
			return err
		}
		out = v
		return s.audit.Record(tx, adminID, AuditRollback, AuditEntityAngkaLevel, id.String(),
			map[string]interface{}{"from_version": version}, map[string]interface{}{"version": v.Version})
	})
	return out, err
}

// SetLevelHidden hides or unhides a level. Progress is never touched.
func (s *AngkaAdminService) SetLevelHidden(adminID, id uuid.UUID, hidden bool) error {
	return s.db.Transaction(func(tx *gorm.DB) error {
		l, err := lockLevel(tx, id)
		if err != nil {
			return err
		}
		return s.setStatus(tx, l, AuditEntityAngkaLevel, id.String(), l.Status, l.PublishedVersionID != nil, hidden, adminID)
	})
}

// ReorderLevels sets sort_order 1..n in the order of ids, which must list
// every level exactly once. Ages still group levels; this orders them
// within (and across) age groups.
func (s *AngkaAdminService) ReorderLevels(adminID uuid.UUID, ids []uuid.UUID) error {
	return s.db.Transaction(func(tx *gorm.DB) error {
		var all []models.AngkaLevel
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Order("sort_order ASC").Find(&all).Error; err != nil {
			return err
		}
		if len(ids) != len(all) {
			return ErrInvalidOrder
		}
		known := map[uuid.UUID]bool{}
		before := make([]uuid.UUID, len(all))
		for i, l := range all {
			known[l.ID] = true
			before[i] = l.ID
		}
		seen := map[uuid.UUID]bool{}
		for _, id := range ids {
			if !known[id] || seen[id] {
				return ErrInvalidOrder
			}
			seen[id] = true
		}
		for i, id := range ids {
			if err := tx.Model(&models.AngkaLevel{}).Where("id = ?", id).
				Update("sort_order", i+1).Error; err != nil {
				return err
			}
		}
		return s.audit.Record(tx, adminID, AuditReorder, AuditEntityAngkaLevel, "order",
			map[string]interface{}{"order": before}, map[string]interface{}{"order": ids})
	})
}

// DeleteLevel removes a never-published level.
func (s *AngkaAdminService) DeleteLevel(adminID, id uuid.UUID) error {
	return s.db.Transaction(func(tx *gorm.DB) error {
		l, err := lockLevel(tx, id)
		if err != nil {
			return err
		}
		var versions int64
		if err := tx.Model(&models.AngkaLevelVersion{}).Where("level_id = ?", id).Count(&versions).Error; err != nil {
			return err
		}
		if versions > 0 {
			return ErrLevelInUse
		}
		if err := tx.Delete(l).Error; err != nil {
			return err
		}
		return s.audit.Record(tx, adminID, AuditDelete, AuditEntityAngkaLevel, id.String(), parseLevel(l.Draft), nil)
	})
}

// PreviewQuestion is one generated question with its objects resolved.
type PreviewQuestion struct {
	Count            int              `json:"count"`
	Size             int              `json:"size"`
	Layout           string           `json:"layout"`
	Points           []angkagen.Point `json:"points"`
	Object           *AngkaObjectView `json:"object"`
	Distractor       *AngkaObjectView `json:"distractor"`
	DistractorPoints []angkagen.Point `json:"distractor_points"`
	Cells            []angkagen.Point `json:"cells"`
	Review           bool             `json:"review"`
	Options          []int            `json:"options"`
}

// LevelPreview is what the backoffice's Pratinjau soal renders.
type LevelPreview struct {
	Seed       uint32            `json:"seed"`
	AreaWidth  int               `json:"area_width"`
	AreaHeight int               `json:"area_height"`
	Questions  []PreviewQuestion `json:"questions"`
	CountAudio map[string]string `json:"count_audio"`
}

// PreviewLevel generates questions for an unsaved draft and seed, using the
// draft's objects that aren't hidden (draft media when never published).
func (s *AngkaAdminService) PreviewLevel(id uuid.UUID, draft models.AngkaLevelContent, seed uint32) (*LevelPreview, error) {
	var l models.AngkaLevel
	if err := s.db.Where("id = ?", id).First(&l).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrAngkaLevelNotFound
		}
		return nil, err
	}
	if err := prepareLevel(s.db, &draft); err != nil {
		return nil, err
	}
	if errs := validateLevelShape(draft); len(errs) > 0 {
		return nil, &ValidationFailedError{Fields: errs}
	}
	all := append(append([]uuid.UUID{}, draft.ObjectIDs...), draft.Distractors.ObjectIDs...)
	views, err := objectViews(s.db, s.assets, all, true)
	if err != nil {
		return nil, err
	}
	byID := map[uuid.UUID]AngkaObjectView{}
	for _, v := range views {
		if !v.Hidden {
			byID[v.ID] = v
		}
	}
	usable := func(ids []uuid.UUID) []uuid.UUID {
		out := []uuid.UUID{}
		for _, id := range ids {
			if _, ok := byID[id]; ok {
				out = append(out, id)
			}
		}
		return out
	}
	qs := generate(draft, genInput{
		objectIDs: usable(draft.ObjectIDs), distractorIDs: usable(draft.Distractors.ObjectIDs), seed: seed,
	})
	out := &LevelPreview{
		Seed: seed, AreaWidth: angkagen.AreaWidth, AreaHeight: angkagen.AreaHeight,
		Questions: make([]PreviewQuestion, len(qs)),
	}
	view := func(id string) *AngkaObjectView {
		oid, err := uuid.Parse(id)
		if err != nil {
			return nil
		}
		o, ok := byID[oid]
		if !ok {
			return nil
		}
		return &o
	}
	for i, q := range qs {
		pq := PreviewQuestion{
			Count: q.Count, Size: q.Size, Layout: q.Layout, Points: q.Points,
			Object: view(q.ObjectID), Distractor: view(q.DistractorID),
			DistractorPoints: q.DistractorPoints, Cells: q.Cells, Review: q.Review,
		}
		if pq.DistractorPoints == nil {
			pq.DistractorPoints = []angkagen.Point{}
		}
		if pq.Cells == nil {
			pq.Cells = []angkagen.Point{}
		}
		if draft.AnswerMode == models.AngkaAnswerPick3 {
			pq.Options = angkagen.PickOptions(q.Count)
		}
		out.Questions[i] = pq
	}
	top := draft.Range.Max
	if draft.Review.Max > top {
		top = draft.Review.Max
	}
	out.CountAudio, err = countAudio(s.db, s.assets, top)
	return out, err
}

// SetLevelFree marks a level free (or paid) for everyone. It isn't part of
// the versioned content, so it applies without republishing.
func (s *AngkaAdminService) SetLevelFree(adminID, id uuid.UUID, free bool) error {
	return s.db.Transaction(func(tx *gorm.DB) error {
		l, err := lockLevel(tx, id)
		if err != nil {
			return err
		}
		if err := tx.Model(&models.AngkaLevel{}).Where("id = ?", id).Updates(map[string]interface{}{
			"is_free": free, "updated_by": adminID, "updated_at": time.Now(),
		}).Error; err != nil {
			return err
		}
		action := AuditSetFree
		if !free {
			action = AuditUnsetFree
		}
		return s.audit.Record(tx, adminID, action, AuditEntityAngkaLevel, id.String(),
			map[string]bool{"is_free": l.IsFree}, map[string]bool{"is_free": free})
	})
}
