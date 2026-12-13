package services

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"arunika_backend/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Audit entity types and the action Huruf didn't need.
const (
	AuditEntityAngkaObject = "angka_object"
	AuditEntityAngkaNumber = "angka_number"
	AuditEntityAngkaLevel  = "angka_level"
	AuditDelete            = "delete"
	AuditUpdate            = "update"
)

// AngkaAdminService is the backoffice side of Belajar Angka: the object
// library, the Kenal Angka numbers and the Hitung Benda levels. Every write
// is audited in the same transaction.
type AngkaAdminService struct {
	db     *gorm.DB
	assets *AssetService
	audit  *AuditService
}

func NewAngkaAdminService(db *gorm.DB, assets *AssetService, audit *AuditService) *AngkaAdminService {
	return &AngkaAdminService{db: db, assets: assets, audit: audit}
}

// adminStatus is what the backoffice tables show for an item.
type adminStatus struct {
	Status                string    `json:"status"`
	HasUnpublishedChanges bool      `json:"has_unpublished_changes"`
	UpdatedBy             string    `json:"updated_by"`
	UpdatedAt             time.Time `json:"updated_at"`
}

func (s *AngkaAdminService) adminEmails(ids ...*uuid.UUID) (map[uuid.UUID]string, error) {
	var want []uuid.UUID
	for _, id := range ids {
		if id != nil {
			want = append(want, *id)
		}
	}
	out := map[uuid.UUID]string{}
	if len(want) == 0 {
		return out, nil
	}
	var rows []models.AdminUser
	if err := s.db.Where("id IN ?", want).Find(&rows).Error; err != nil {
		return nil, err
	}
	for _, r := range rows {
		out[r.ID] = r.Email
	}
	return out, nil
}

func emailOf(m map[uuid.UUID]string, id *uuid.UUID) string {
	if id == nil {
		return ""
	}
	return m[*id]
}

// levelRefs maps each object id to the levels whose draft or any version
// references it.
func levelRefs(tx *gorm.DB) (map[uuid.UUID]map[uuid.UUID]bool, error) {
	refs := map[uuid.UUID]map[uuid.UUID]bool{}
	mark := func(level uuid.UUID, raw []byte) {
		for _, o := range parseLevel(raw).ObjectIDs {
			if refs[o] == nil {
				refs[o] = map[uuid.UUID]bool{}
			}
			refs[o][level] = true
		}
	}
	var levels []models.AngkaLevel
	if err := tx.Find(&levels).Error; err != nil {
		return nil, err
	}
	for _, l := range levels {
		mark(l.ID, l.Draft)
	}
	var versions []models.AngkaLevelVersion
	if err := tx.Select("level_id, content").Find(&versions).Error; err != nil {
		return nil, err
	}
	for _, v := range versions {
		mark(v.LevelID, v.Content)
	}
	return refs, nil
}

// ─── Objects ────────────────────────────────────────────────────────────────

// AdminObjectRow is one card of the Pustaka benda tab (from the draft).
type AdminObjectRow struct {
	ID               uuid.UUID `json:"id"`
	Name             string    `json:"name"`
	QuestionText     string    `json:"question_text"`
	ImageURL         string    `json:"image_url"`
	QuestionAudioURL string    `json:"question_audio_url"`
	UsedIn           int       `json:"used_in"`
	adminStatus
}

// AdminObjectDraft is an object's editable state.
type AdminObjectDraft struct {
	AdminObjectRow
	Draft    models.AngkaObjectContent `json:"draft"`
	DraftRev int                       `json:"draft_rev"`
	Assets   map[uuid.UUID]AssetView   `json:"assets"`
}

func (s *AngkaAdminService) objectRows(tx *gorm.DB, where string, args ...interface{}) ([]AdminObjectRow, []models.AngkaObject, error) {
	var objs []models.AngkaObject
	q := tx.Order("created_at ASC, id ASC")
	if where != "" {
		q = q.Where(where, args...)
	}
	if err := q.Find(&objs).Error; err != nil {
		return nil, nil, err
	}
	refs, err := levelRefs(tx)
	if err != nil {
		return nil, nil, err
	}
	drafts := make([]models.AngkaObjectContent, len(objs))
	var ids []uuid.UUID
	var by []*uuid.UUID
	for i, o := range objs {
		drafts[i] = parseObject(o.Draft)
		ids = append(ids, objectAssetIDs(drafts[i])...)
		by = append(by, o.UpdatedBy)
	}
	assets, err := s.assets.Find(tx, ids)
	if err != nil {
		return nil, nil, err
	}
	emails, err := s.adminEmails(by...)
	if err != nil {
		return nil, nil, err
	}
	out := make([]AdminObjectRow, len(objs))
	for i, o := range objs {
		d := drafts[i]
		out[i] = AdminObjectRow{
			ID: o.ID, Name: d.Name, QuestionText: d.QuestionText,
			ImageURL:         mediaURL(assets, d.ImageAssetID, d.ImageURL),
			QuestionAudioURL: mediaURL(assets, d.QuestionAudioID, d.QuestionAudioURL),
			UsedIn:           len(refs[o.ID]),
			adminStatus: adminStatus{
				Status:                o.Status,
				HasUnpublishedChanges: !sameJSON[models.AngkaObjectContent](o.Draft, o.Content),
				UpdatedBy:             emailOf(emails, o.UpdatedBy),
				UpdatedAt:             o.UpdatedAt,
			},
		}
	}
	return out, objs, nil
}

// ListObjects returns the object library.
func (s *AngkaAdminService) ListObjects() ([]AdminObjectRow, error) {
	rows, _, err := s.objectRows(s.db, "")
	return rows, err
}

// GetObjectDraft returns an object's draft and its assets.
func (s *AngkaAdminService) GetObjectDraft(id uuid.UUID) (*AdminObjectDraft, error) {
	return s.objectDraft(s.db, id)
}

func (s *AngkaAdminService) objectDraft(tx *gorm.DB, id uuid.UUID) (*AdminObjectDraft, error) {
	rows, objs, err := s.objectRows(tx, "id = ?", id)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, ErrAngkaObjectNotFound
	}
	d := parseObject(objs[0].Draft)
	assets, err := s.assets.Find(tx, objectAssetIDs(d))
	if err != nil {
		return nil, err
	}
	return &AdminObjectDraft{AdminObjectRow: rows[0], Draft: d, DraftRev: objs[0].DraftRev, Assets: assets}, nil
}

// CreateObject adds a draft object named name.
func (s *AngkaAdminService) CreateObject(adminID uuid.UUID, name string) (*AdminObjectDraft, error) {
	var out *AdminObjectDraft
	err := s.db.Transaction(func(tx *gorm.DB) error {
		c := models.AngkaObjectContent{Name: name}
		normalizeObject(&c)
		o := models.AngkaObject{Draft: models.ToJSONB(c), UpdatedBy: &adminID}
		if err := tx.Create(&o).Error; err != nil {
			return err
		}
		if err := s.audit.Record(tx, adminID, AuditDraftSave, AuditEntityAngkaObject, o.ID.String(), nil, c); err != nil {
			return err
		}
		var err error
		out, err = s.objectDraft(tx, o.ID)
		return err
	})
	return out, err
}

func lockObject(tx *gorm.DB, id uuid.UUID) (*models.AngkaObject, error) {
	var o models.AngkaObject
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", id).First(&o).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrAngkaObjectNotFound
	}
	return &o, err
}

// SaveObjectDraft stores draft when rev matches.
func (s *AngkaAdminService) SaveObjectDraft(adminID, id uuid.UUID, draft models.AngkaObjectContent, rev int) (*AdminObjectDraft, error) {
	var out *AdminObjectDraft
	err := s.db.Transaction(func(tx *gorm.DB) error {
		o, err := lockObject(tx, id)
		if err != nil {
			return err
		}
		if o.DraftRev != rev {
			return ErrDraftConflict
		}
		normalizeObject(&draft)
		if err := saveDraft(tx, o, adminID, draft); err != nil {
			return err
		}
		if err := s.audit.Record(tx, adminID, AuditDraftSave, AuditEntityAngkaObject, id.String(), parseObject(o.Draft), draft); err != nil {
			return err
		}
		out, err = s.objectDraft(tx, id)
		return err
	})
	return out, err
}

// saveDraft writes a new draft on model and bumps draft_rev.
// scoped is tx.Model(model), filtered by value for numbers: number 0 has
// gorm's zero primary key, which Model alone would leave unfiltered (and
// gorm then refuses the update).
func scoped(tx *gorm.DB, model interface{}) *gorm.DB {
	if n, ok := model.(*models.AngkaNumber); ok {
		return tx.Model(&models.AngkaNumber{}).Where("value = ?", n.Value)
	}
	return tx.Model(model)
}

func saveDraft(tx *gorm.DB, model interface{}, adminID uuid.UUID, draft interface{}) error {
	raw, err := json.Marshal(draft)
	if err != nil {
		return err
	}
	return scoped(tx, model).Updates(map[string]interface{}{
		"draft":      string(raw),
		"draft_rev":  gorm.Expr("draft_rev + 1"),
		"updated_by": adminID,
		"updated_at": time.Now(),
	}).Error
}

// publishCopy makes the draft the published copy. A hidden item stays hidden.
func publishCopy(tx *gorm.DB, model interface{}, status string, draft []byte, adminID uuid.UUID) error {
	if status != models.AngkaStatusHidden {
		status = models.AngkaStatusPublished
	}
	return scoped(tx, model).Updates(map[string]interface{}{
		"content":    string(draft),
		"status":     status,
		"updated_by": adminID,
		"updated_at": time.Now(),
	}).Error
}

// PublishObject validates the draft and makes it the published copy.
func (s *AngkaAdminService) PublishObject(adminID, id uuid.UUID) error {
	return s.db.Transaction(func(tx *gorm.DB) error {
		o, err := lockObject(tx, id)
		if err != nil {
			return err
		}
		c := parseObject(o.Draft)
		assets, err := s.assets.Find(tx, objectAssetIDs(c))
		if err != nil {
			return err
		}
		if errs := validateObject(c, assets); len(errs) > 0 {
			return &ValidationFailedError{Fields: errs}
		}
		if err := publishCopy(tx, o, o.Status, o.Draft, adminID); err != nil {
			return err
		}
		return s.audit.Record(tx, adminID, AuditPublish, AuditEntityAngkaObject, id.String(), parseObject(o.Content), c)
	})
}

// SetObjectHidden hides or unhides an object. Hiding is refused when a
// published, visible level would be left with no visible object.
func (s *AngkaAdminService) SetObjectHidden(adminID, id uuid.UUID, hidden bool) error {
	return s.db.Transaction(func(tx *gorm.DB) error {
		o, err := lockObject(tx, id)
		if err != nil {
			return err
		}
		if hidden {
			if err := s.checkNotLastObject(tx, id); err != nil {
				return err
			}
		}
		return s.setStatus(tx, o, AuditEntityAngkaObject, id.String(), o.Status, len(o.Content) > 0, hidden, adminID)
	})
}

// setStatus hides, or unhides back to published (or draft when never
// published), and audits it.
func (s *AngkaAdminService) setStatus(tx *gorm.DB, model interface{}, entity, entityID, before string,
	published, hidden bool, adminID uuid.UUID) error {
	status, action := models.AngkaStatusHidden, AuditHide
	if !hidden {
		action = AuditUnhide
		status = models.AngkaStatusDraft
		if published {
			status = models.AngkaStatusPublished
		}
	}
	if err := scoped(tx, model).Updates(map[string]interface{}{
		"status": status, "updated_by": adminID, "updated_at": time.Now(),
	}).Error; err != nil {
		return err
	}
	return s.audit.Record(tx, adminID, action, entity, entityID,
		map[string]string{"status": before}, map[string]string{"status": status})
}

func (s *AngkaAdminService) checkNotLastObject(tx *gorm.DB, id uuid.UUID) error {
	var rows []struct {
		Content models.JSONB
	}
	if err := tx.Table("angka_levels AS l").Select("v.content").
		Joins("JOIN angka_level_versions v ON v.id = l.published_version_id").
		Where("l.status = ?", models.AngkaStatusPublished).Scan(&rows).Error; err != nil {
		return err
	}
	var objs []models.AngkaObject
	if err := tx.Find(&objs).Error; err != nil {
		return err
	}
	visible := map[uuid.UUID]bool{}
	for _, o := range objs {
		visible[o.ID] = visibleObject(o) && o.ID != id
	}
	for _, r := range rows {
		ids := parseLevel(r.Content).ObjectIDs
		uses, others := false, false
		for _, oid := range ids {
			uses = uses || oid == id
			others = others || visible[oid]
		}
		if uses && !others {
			return ErrObjectLastInLevel
		}
	}
	return nil
}

// DeleteObject removes an object no level draft or version references.
func (s *AngkaAdminService) DeleteObject(adminID, id uuid.UUID) error {
	return s.db.Transaction(func(tx *gorm.DB) error {
		o, err := lockObject(tx, id)
		if err != nil {
			return err
		}
		refs, err := levelRefs(tx)
		if err != nil {
			return err
		}
		if len(refs[id]) > 0 {
			return ErrObjectInUse
		}
		var numbers int64
		if err := tx.Model(&models.AngkaNumber{}).
			Where("draft->>'object_id' = ? OR content->>'object_id' = ?", id.String(), id.String()).
			Count(&numbers).Error; err != nil {
			return err
		}
		if numbers > 0 {
			return ErrObjectInUse
		}
		if err := tx.Delete(o).Error; err != nil {
			return err
		}
		return s.audit.Record(tx, adminID, AuditDelete, AuditEntityAngkaObject, id.String(), parseObject(o.Draft), nil)
	})
}

// ─── Numbers ────────────────────────────────────────────────────────────────

// AdminNumberRow is one row of the Kenal Angka tab (from the draft).
type AdminNumberRow struct {
	Value          int        `json:"value"`
	Name           string     `json:"name"`
	AudioURL       string     `json:"audio_url"`
	ObjectID       *uuid.UUID `json:"object_id"`
	ObjectName     string     `json:"object_name"`
	ObjectImageURL string     `json:"object_image_url"`
	IsFree         bool       `json:"is_free"`
	// Tracing (digits 0–9): whether the draft enables it, and its strokes.
	TracingEnabled bool `json:"tracing_enabled"`
	StrokeCount    int  `json:"stroke_count"`
	adminStatus
}

// AdminNumberDraft is a number's editable state.
type AdminNumberDraft struct {
	AdminNumberRow
	Draft    models.AngkaNumberContent `json:"draft"`
	DraftRev int                       `json:"draft_rev"`
	Assets   map[uuid.UUID]AssetView   `json:"assets"`
}

func (s *AngkaAdminService) numberRows(tx *gorm.DB, where string, args ...interface{}) ([]AdminNumberDraft, error) {
	var nums []models.AngkaNumber
	q := tx.Order("value ASC")
	if where != "" {
		q = q.Where(where, args...)
	}
	if err := q.Find(&nums).Error; err != nil {
		return nil, err
	}
	drafts := make([]models.AngkaNumberContent, len(nums))
	var assetIDs, objectIDs []uuid.UUID
	var by []*uuid.UUID
	for i, n := range nums {
		drafts[i] = parseNumber(n.Draft)
		if id := drafts[i].AudioAssetID; id != nil {
			assetIDs = append(assetIDs, *id)
		}
		if id := drafts[i].ObjectID; id != nil {
			objectIDs = append(objectIDs, *id)
		}
		by = append(by, n.UpdatedBy)
	}
	assets, err := s.assets.Find(tx, assetIDs)
	if err != nil {
		return nil, err
	}
	objects, err := objectViews(tx, s.assets, objectIDs, true)
	if err != nil {
		return nil, err
	}
	objByID := map[uuid.UUID]AngkaObjectView{}
	for _, o := range objects {
		objByID[o.ID] = o
	}
	emails, err := s.adminEmails(by...)
	if err != nil {
		return nil, err
	}
	out := make([]AdminNumberDraft, len(nums))
	for i, n := range nums {
		d := drafts[i]
		// Digits start from the default tracing settings, so the editor has
		// something to show; the stored draft is unchanged until saved.
		if n.Value <= 9 && d.Tebalkan == nil {
			d.Tebalkan = defaultTebalkan()
		}
		row := AdminNumberRow{
			Value: n.Value, Name: d.Name, ObjectID: d.ObjectID, IsFree: n.IsFree,
			AudioURL: mediaURL(assets, d.AudioAssetID, d.AudioURL),
			adminStatus: adminStatus{
				Status:                n.Status,
				HasUnpublishedChanges: !sameJSON[models.AngkaNumberContent](n.Draft, n.Content),
				UpdatedBy:             emailOf(emails, n.UpdatedBy),
				UpdatedAt:             n.UpdatedAt,
			},
		}
		if t := d.Tebalkan; t != nil {
			row.TracingEnabled, row.StrokeCount = t.Enabled, len(t.Strokes)
		}
		if d.ObjectID != nil {
			o := objByID[*d.ObjectID]
			row.ObjectName, row.ObjectImageURL = o.Name, o.ImageURL
		}
		mine := map[uuid.UUID]AssetView{}
		if id := d.AudioAssetID; id != nil {
			if a, ok := assets[*id]; ok {
				mine[*id] = a
			}
		}
		out[i] = AdminNumberDraft{AdminNumberRow: row, Draft: d, DraftRev: n.DraftRev, Assets: mine}
	}
	return out, nil
}

// ListNumbers returns every number with its draft (the tab edits inline).
func (s *AngkaAdminService) ListNumbers() ([]AdminNumberDraft, error) {
	return s.numberRows(s.db, "")
}

// Kenal Angka has its own range: levels still count to angkaMaxNumber only.
const angkaMaxKenalNumber = 99

var (
	ErrAngkaNumberExists     = errors.New("this number already exists")
	ErrAngkaNumberOutOfRange = fmt.Errorf("a number must be from 0 to %d", angkaMaxKenalNumber)
)

// CreateNumber adds a number as an unpublished, paid draft.
func (s *AngkaAdminService) CreateNumber(adminID uuid.UUID, value int) (*AdminNumberDraft, error) {
	if value < 0 || value > angkaMaxKenalNumber {
		return nil, ErrAngkaNumberOutOfRange
	}
	var out *AdminNumberDraft
	err := s.db.Transaction(func(tx *gorm.DB) error {
		c := models.AngkaNumberContent{}
		normalizeNumber(&c)
		n := models.AngkaNumber{Value: value, Draft: models.ToJSONB(c), UpdatedBy: &adminID}
		res := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&n)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return ErrAngkaNumberExists
		}
		if err := s.audit.Record(tx, adminID, AuditDraftSave, AuditEntityAngkaNumber, fmt.Sprint(value), nil, c); err != nil {
			return err
		}
		var err error
		out, err = s.numberDraft(tx, value)
		return err
	})
	return out, err
}

func lockNumber(tx *gorm.DB, value int) (*models.AngkaNumber, error) {
	var n models.AngkaNumber
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("value = ?", value).First(&n).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrAngkaNumberNotFound
	}
	return &n, err
}

func (s *AngkaAdminService) numberDraft(tx *gorm.DB, value int) (*AdminNumberDraft, error) {
	rows, err := s.numberRows(tx, "value = ?", value)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, ErrAngkaNumberNotFound
	}
	return &rows[0], nil
}

// SaveNumberDraft stores a number's draft when rev matches.
func (s *AngkaAdminService) SaveNumberDraft(adminID uuid.UUID, value int, draft models.AngkaNumberContent, rev int) (*AdminNumberDraft, error) {
	var out *AdminNumberDraft
	err := s.db.Transaction(func(tx *gorm.DB) error {
		n, err := lockNumber(tx, value)
		if err != nil {
			return err
		}
		if n.DraftRev != rev {
			return ErrDraftConflict
		}
		normalizeNumber(&draft)
		if err := saveDraft(tx, n, adminID, draft); err != nil {
			return err
		}
		if err := s.audit.Record(tx, adminID, AuditDraftSave, AuditEntityAngkaNumber, fmt.Sprint(value), parseNumber(n.Draft), draft); err != nil {
			return err
		}
		out, err = s.numberDraft(tx, value)
		return err
	})
	return out, err
}

// PublishNumber validates the draft and makes it the published copy.
func (s *AngkaAdminService) PublishNumber(adminID uuid.UUID, value int) error {
	return s.db.Transaction(func(tx *gorm.DB) error {
		n, err := lockNumber(tx, value)
		if err != nil {
			return err
		}
		c := parseNumber(n.Draft)
		var ids []uuid.UUID
		if c.AudioAssetID != nil {
			ids = append(ids, *c.AudioAssetID)
		}
		assets, err := s.assets.Find(tx, ids)
		if err != nil {
			return err
		}
		objects := map[uuid.UUID]models.AngkaObject{}
		if c.ObjectID != nil {
			var o models.AngkaObject
			if err := tx.Where("id = ?", *c.ObjectID).First(&o).Error; err == nil {
				objects[o.ID] = o
			} else if !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
		}
		if errs := validateNumber(value, c, assets, objects); len(errs) > 0 {
			return &ValidationFailedError{Fields: errs}
		}
		if err := publishCopy(tx, n, n.Status, n.Draft, adminID); err != nil {
			return err
		}
		return s.audit.Record(tx, adminID, AuditPublish, AuditEntityAngkaNumber, fmt.Sprint(value), parseNumber(n.Content), c)
	})
}

// SetNumberHidden hides or unhides a number in the Kenal Angka grid. Its
// published audio still counts aloud in levels.
func (s *AngkaAdminService) SetNumberHidden(adminID uuid.UUID, value int, hidden bool) error {
	return s.db.Transaction(func(tx *gorm.DB) error {
		n, err := lockNumber(tx, value)
		if err != nil {
			return err
		}
		return s.setStatus(tx, n, AuditEntityAngkaNumber, fmt.Sprint(value), n.Status, len(n.Content) > 0, hidden, adminID)
	})
}

// SetNumberFree sets whether a number opens without Akses Premium.
func (s *AngkaAdminService) SetNumberFree(adminID uuid.UUID, value int, free bool) error {
	return s.db.Transaction(func(tx *gorm.DB) error {
		n, err := lockNumber(tx, value)
		if err != nil {
			return err
		}
		if err := scoped(tx, n).Updates(map[string]interface{}{
			"is_free": free, "updated_by": adminID, "updated_at": time.Now(),
		}).Error; err != nil {
			return err
		}
		action := AuditSetFree
		if !free {
			action = AuditUnsetFree
		}
		return s.audit.Record(tx, adminID, action, AuditEntityAngkaNumber, fmt.Sprint(value),
			map[string]bool{"is_free": n.IsFree}, map[string]bool{"is_free": free})
	})
}
