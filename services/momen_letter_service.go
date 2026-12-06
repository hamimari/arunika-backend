package services

import (
	"errors"
	"time"

	"arunika_backend/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// MomenLetterService holds the sealed-letter time lock. It is a courtesy
// lock inside one account (design D3), enforced by label and date.
type MomenLetterService struct {
	db  *gorm.DB
	now func() time.Time
}

func NewMomenLetterService(db *gorm.DB) *MomenLetterService {
	return &MomenLetterService{db: db, now: time.Now}
}

// SetClock replaces the clock (tests).
func (s *MomenLetterService) SetClock(f func() time.Time) { s.now = momenNowOrDefault(f) }

// LockInput is the body of PUT /momen/letters/:id/lock.
type LockInput struct {
	OpenOn     string `json:"open_on"`
	WrappedKey []byte `json:"wrapped_key"`
	KeyVersion int    `json:"key_version"`
}

// LockView is a lock without its key.
type LockView struct {
	RecordID    uuid.UUID `json:"record_id"`
	WriterLabel string    `json:"writer_label"`
	OpenOn      string    `json:"open_on"`
	Released    bool      `json:"released"`
}

// Lock creates or updates the lock of a letter.
func (s *MomenLetterService) Lock(userID uuid.UUID, device *models.MomenDevice, recordID uuid.UUID, in LockInput) (*LockView, error) {
	open, err := time.Parse("2006-01-02", in.OpenOn)
	if err != nil {
		return nil, momenInvalid("open_on", "must be YYYY-MM-DD")
	}
	if !open.After(bhDay(s.now())) {
		return nil, momenInvalid("open_on", "must be after today")
	}
	if len(in.WrappedKey) < 40 || len(in.WrappedKey) > 200 {
		return nil, momenInvalid("wrapped_key", "must be 40 to 200 bytes")
	}
	if in.KeyVersion < 1 {
		return nil, momenInvalid("key_version", "must be at least 1")
	}
	var out LockView
	err = s.db.Transaction(func(tx *gorm.DB) error {
		var rec models.MomenRecord
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND user_id = ? AND kind = ? AND deleted_at IS NULL", recordID, userID, models.MomenRecordLetter).First(&rec).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrMomenRecordNotFound
		}
		if err != nil {
			return err
		}
		var lock models.MomenLetterLock
		err = tx.Where("record_id = ?", recordID).First(&lock).Error
		switch {
		case errors.Is(err, gorm.ErrRecordNotFound):
			lock = models.MomenLetterLock{
				RecordID: recordID, UserID: userID, WriterLabel: device.AuthorLabel,
				OpenOn: open, WrappedKey: in.WrappedKey, KeyVersion: in.KeyVersion,
			}
			if err := tx.Create(&lock).Error; err != nil {
				return err
			}
		case err != nil:
			return err
		default:
			if lock.WriterLabel != device.AuthorLabel {
				return ErrMomenNotWriter
			}
			lock.OpenOn, lock.WrappedKey, lock.KeyVersion, lock.UpdatedAt = open, in.WrappedKey, in.KeyVersion, s.now()
			lock.ReleasedAt = nil
			if err := tx.Save(&lock).Error; err != nil {
				return err
			}
		}
		out = LockView{RecordID: recordID, WriterLabel: lock.WriterLabel, OpenOn: in.OpenOn, Released: lock.ReleasedAt != nil}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// LetterKey is the response of GET /momen/letters/:id/key.
type LetterKey struct {
	WrappedKey []byte `json:"wrapped_key"`
	KeyVersion int    `json:"key_version"`
	OpenOn     string `json:"open_on"`
	Released   bool   `json:"released"`
}

// Key returns the wrapped letter key to the writer's devices at any time and
// to the others from the open date (Asia/Jakarta).
func (s *MomenLetterService) Key(userID uuid.UUID, device *models.MomenDevice, recordID uuid.UUID) (*LetterKey, error) {
	var lock models.MomenLetterLock
	err := s.db.Where("record_id = ? AND user_id = ?", recordID, userID).First(&lock).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrMomenLetterNotFound
	}
	if err != nil {
		return nil, err
	}
	open := lock.OpenOn.Format("2006-01-02")
	if device.AuthorLabel != lock.WriterLabel && bhDay(s.now()).Before(lock.OpenOn) {
		return nil, &MomenSealedError{OpenOn: open}
	}
	return &LetterKey{WrappedKey: lock.WrappedKey, KeyVersion: lock.KeyVersion, OpenOn: open, Released: lock.ReleasedAt != nil}, nil
}
