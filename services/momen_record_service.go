package services

import (
	"errors"
	"time"

	"arunika_backend/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

const (
	momenMaxCiphertext = 65536
	momenNonceBytes    = 24
	momenPullDefault   = 500
	momenPullMax       = 1000
	momenTombstoneDays = 30
)

// MomenRecordService stores encrypted moment and letter records.
type MomenRecordService struct {
	db  *gorm.DB
	now func() time.Time
}

func NewMomenRecordService(db *gorm.DB) *MomenRecordService {
	return &MomenRecordService{db: db, now: time.Now}
}

// SetClock replaces the clock (tests).
func (s *MomenRecordService) SetClock(f func() time.Time) { s.now = momenNowOrDefault(f) }

// RecordView is a record as the app sees it. Ciphertext and nonce are
// omitted for a tombstone.
type RecordView struct {
	ID              uuid.UUID  `json:"id"`
	ChildID         uuid.UUID  `json:"child_id"`
	Kind            string     `json:"kind"`
	Tag             *string    `json:"tag"`
	Source          string     `json:"source"`
	MomentDate      string     `json:"moment_date"`
	Ciphertext      []byte     `json:"ciphertext,omitempty"`
	Nonce           []byte     `json:"nonce,omitempty"`
	KeyVersion      int        `json:"key_version"`
	Version         int        `json:"version"`
	ChangeSeq       int64      `json:"change_seq"`
	UpdatedByDevice *uuid.UUID `json:"updated_by_device"`
	UpdatedAt       time.Time  `json:"updated_at"`
	Deleted         bool       `json:"deleted"`
	OpenOn          *string    `json:"open_on,omitempty"`
	WriterLabel     *string    `json:"writer_label,omitempty"`
}

type momenRecordRow struct {
	models.MomenRecord
	LockOpenOn      *time.Time `gorm:"column:lock_open_on"`
	LockWriterLabel *string    `gorm:"column:lock_writer_label"`
}

func momenView(r momenRecordRow) RecordView {
	v := RecordView{
		ID: r.ID, ChildID: r.ChildID, Kind: r.Kind, Tag: r.Tag, Source: r.Source,
		MomentDate: r.MomentDate.Format("2006-01-02"), KeyVersion: r.KeyVersion, Version: r.Version,
		ChangeSeq: r.ChangeSeq, UpdatedByDevice: r.UpdatedByDevice, UpdatedAt: r.UpdatedAt, Deleted: r.DeletedAt != nil,
	}
	if r.DeletedAt == nil {
		v.Ciphertext, v.Nonce = r.Ciphertext, r.Nonce
	}
	if r.LockOpenOn != nil && r.DeletedAt == nil {
		d := r.LockOpenOn.Format("2006-01-02")
		v.OpenOn, v.WriterLabel = &d, r.LockWriterLabel
	}
	return v
}

// PullResult is the response of GET /momen/records.
type PullResult struct {
	Records    []RecordView `json:"records"`
	NextCursor int64        `json:"next_cursor"`
	HasMore    bool         `json:"has_more"`
	FullResync bool         `json:"full_resync"`
}

const momenRecordSelect = `SELECT r.*, l.open_on AS lock_open_on, l.writer_label AS lock_writer_label
	FROM momen_records r LEFT JOIN momen_letter_locks l ON l.record_id = r.id`

// Pull returns changes after the cursor in write order.
func (s *MomenRecordService) Pull(userID uuid.UUID, since int64, limit int) (*PullResult, error) {
	if since < 0 {
		return nil, ErrMomenRequest
	}
	if limit <= 0 {
		limit = momenPullDefault
	}
	if limit > momenPullMax {
		limit = momenPullMax
	}
	var watermark int64
	if err := s.db.Raw(`SELECT watermark FROM momen_purge_state WHERE id = 1`).Scan(&watermark).Error; err != nil {
		return nil, err
	}
	full := false
	if since > 0 && since < watermark {
		full, since = true, 0
	}
	q := momenRecordSelect + ` WHERE r.user_id = ? AND r.change_seq > ?`
	if full {
		q += ` AND r.deleted_at IS NULL`
	}
	q += ` ORDER BY r.change_seq LIMIT ?`
	var rows []momenRecordRow
	if err := s.db.Raw(q, userID, since, limit+1).Scan(&rows).Error; err != nil {
		return nil, err
	}
	out := &PullResult{Records: []RecordView{}, NextCursor: since, FullResync: full}
	if len(rows) > limit {
		out.HasMore, rows = true, rows[:limit]
	}
	for _, r := range rows {
		out.Records = append(out.Records, momenView(r))
		out.NextCursor = r.ChangeSeq
	}
	return out, nil
}

// PutRecordInput is the body of PUT /momen/records/:id.
type PutRecordInput struct {
	ChildID     string  `json:"child_id"`
	Kind        string  `json:"kind"`
	Tag         *string `json:"tag"`
	Source      string  `json:"source"`
	MomentDate  string  `json:"moment_date"`
	Ciphertext  []byte  `json:"ciphertext"`
	Nonce       []byte  `json:"nonce"`
	KeyVersion  int     `json:"key_version"`
	BaseVersion int     `json:"base_version"`
}

func inList(v string, list []string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// validate checks everything that does not need the database.
func (in *PutRecordInput) validate() (child uuid.UUID, date time.Time, err error) {
	child, perr := uuid.Parse(in.ChildID)
	if perr != nil {
		return child, date, momenInvalid("child_id", "must be a UUID")
	}
	if in.Kind != models.MomenRecordMoment && in.Kind != models.MomenRecordLetter {
		return child, date, momenInvalid("kind", "must be moment or letter")
	}
	if in.Kind == models.MomenRecordLetter {
		if in.Tag != nil {
			return child, date, momenInvalid("tag", "a letter has no tag")
		}
	} else if in.Tag == nil || !inList(*in.Tag, models.MomenTags) {
		return child, date, momenInvalid("tag", "must be a known tag")
	}
	if in.Source == "" {
		in.Source = "manual"
	}
	if !inList(in.Source, models.MomenSources) {
		return child, date, momenInvalid("source", "must be a known source")
	}
	if len(in.Ciphertext) > momenMaxCiphertext {
		return child, date, ErrMomenRecordTooLarge
	}
	if len(in.Ciphertext) == 0 {
		return child, date, momenInvalid("ciphertext", "must not be empty")
	}
	if len(in.Nonce) != momenNonceBytes {
		return child, date, momenInvalid("nonce", "must be 24 bytes")
	}
	if in.KeyVersion < 1 {
		return child, date, momenInvalid("key_version", "must be at least 1")
	}
	if in.BaseVersion < 0 {
		return child, date, momenInvalid("base_version", "must not be negative")
	}
	date, perr = time.Parse("2006-01-02", in.MomentDate)
	if perr != nil {
		return child, date, momenInvalid("moment_date", "must be YYYY-MM-DD")
	}
	return child, date, nil
}

func (s *MomenRecordService) ownedChild(tx *gorm.DB, userID, childID uuid.UUID) (*models.Children, error) {
	var c models.Children
	err := tx.Where("id = ? AND parent_id = ? AND is_deleted = false", childID, userID).First(&c).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrChildNotFound
	}
	if err != nil {
		return nil, err
	}
	return &c, nil
}

func (s *MomenRecordService) load(tx *gorm.DB, id uuid.UUID, lock bool) (*momenRecordRow, error) {
	var rows []momenRecordRow
	q := momenRecordSelect + ` WHERE r.id = ?`
	if lock {
		q += ` FOR UPDATE OF r`
	}
	if err := tx.Raw(q, id).Scan(&rows).Error; err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}
	return &rows[0], nil
}

// Put creates or updates a record with optimistic concurrency.
func (s *MomenRecordService) Put(userID uuid.UUID, device *models.MomenDevice, id uuid.UUID, in PutRecordInput) (*RecordView, error) {
	childID, date, err := in.validate()
	if err != nil {
		return nil, err
	}
	var out RecordView
	err = s.db.Transaction(func(tx *gorm.DB) error {
		child, err := s.ownedChild(tx, userID, childID)
		if err != nil {
			return err
		}
		dob := time.Date(child.DateOfBirth.Year(), child.DateOfBirth.Month(), child.DateOfBirth.Day(), 0, 0, 0, 0, time.UTC)
		if date.Before(dob) || date.After(bhDay(s.now()).AddDate(0, 0, 1)) {
			return momenInvalid("moment_date", "must be between birth and today")
		}
		var n int64
		if err := tx.Model(&models.MomenFamilyKey{}).Where("user_id = ? AND key_version = ?", userID, in.KeyVersion).Count(&n).Error; err != nil {
			return err
		}
		if n == 0 {
			return momenInvalid("key_version", "unknown key version")
		}
		cur, err := s.load(tx, id, true)
		if err != nil {
			return err
		}
		now := s.now()
		switch {
		case cur == nil && in.BaseVersion > 0:
			return ErrMomenRecordNotFound
		case cur == nil:
			if err := tx.Exec(`INSERT INTO momen_records
				(id, user_id, child_id, kind, tag, source, moment_date, ciphertext, nonce, key_version, version, updated_by_device, created_at, updated_at)
				VALUES (?,?,?,?,?,?,?,?,?,?,1,?,?,?)`,
				id, userID, childID, in.Kind, in.Tag, in.Source, date.Format("2006-01-02"), in.Ciphertext, in.Nonce,
				in.KeyVersion, device.ID, now, now).Error; err != nil {
				return err
			}
		case cur.UserID != userID:
			return ErrMomenRecordNotFound
		case cur.DeletedAt != nil:
			return ErrMomenRecordDeleted
		case cur.Version != in.BaseVersion:
			v := momenView(*cur)
			return &MomenConflictError{Server: &v}
		case cur.ChildID != childID || cur.Kind != in.Kind:
			return momenInvalid("child_id", "a record keeps its child and kind")
		default:
			if err := tx.Exec(`UPDATE momen_records SET tag = ?, source = ?, moment_date = ?, ciphertext = ?, nonce = ?,
				key_version = ?, version = version + 1, change_seq = nextval('momen_change_seq'),
				updated_by_device = ?, updated_at = ? WHERE id = ?`,
				in.Tag, in.Source, date.Format("2006-01-02"), in.Ciphertext, in.Nonce, in.KeyVersion, device.ID, now, id).Error; err != nil {
				return err
			}
		}
		row, err := s.load(tx, id, false)
		if err != nil {
			return err
		}
		out = momenView(*row)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// Delete turns a record into a tombstone. Deleting twice is fine.
func (s *MomenRecordService) Delete(userID uuid.UUID, device *models.MomenDevice, id uuid.UUID, baseVersion int) (*RecordView, error) {
	var out RecordView
	err := s.db.Transaction(func(tx *gorm.DB) error {
		cur, err := s.load(tx, id, true)
		if err != nil {
			return err
		}
		if cur == nil || cur.UserID != userID {
			return ErrMomenRecordNotFound
		}
		if cur.DeletedAt != nil {
			out = momenView(*cur)
			return nil
		}
		if cur.Version != baseVersion {
			v := momenView(*cur)
			return &MomenConflictError{Server: &v}
		}
		now := s.now()
		if err := tx.Exec(`UPDATE momen_records SET ciphertext = ''::bytea, nonce = ''::bytea, deleted_at = ?,
			version = version + 1, change_seq = nextval('momen_change_seq'), updated_by_device = ?, updated_at = ?
			WHERE id = ?`, now, device.ID, now, id).Error; err != nil {
			return err
		}
		if err := tx.Where("record_id = ?", id).Delete(&models.MomenLetterLock{}).Error; err != nil {
			return err
		}
		row, err := s.load(tx, id, false)
		if err != nil {
			return err
		}
		out = momenView(*row)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// PurgeTombstones removes tombstones older than 30 days and raises the
// watermark to the highest purged change_seq.
func (s *MomenRecordService) PurgeTombstones(now time.Time) (int64, error) {
	cut := now.Add(-momenTombstoneDays * 24 * time.Hour)
	var count int64
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var max *int64
		if err := tx.Model(&models.MomenRecord{}).Where("deleted_at < ?", cut).Select("MAX(change_seq)").Scan(&max).Error; err != nil {
			return err
		}
		if max == nil {
			return nil
		}
		if err := tx.Exec(`UPDATE momen_purge_state SET watermark = GREATEST(watermark, ?) WHERE id = 1`, *max).Error; err != nil {
			return err
		}
		res := tx.Where("deleted_at < ?", cut).Delete(&models.MomenRecord{})
		count = res.RowsAffected
		return res.Error
	})
	return count, err
}
