package services

import (
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"arunika_backend/models"
)

// ErrIdentityConflict means a sign-in identity (or the email a new account
// would use) is already taken. Unique indexes are the final word on this, so
// races surface here too.
var ErrIdentityConflict = errors.New("sign-in identity already exists")

// IdentityStore is the persistence the Google sign-in and sign-in-method
// services need. Lookups return (nil, nil) when nothing matches. The services
// are unit-tested against a fake; gormIdentityStore is covered in tests/db.
type IdentityStore interface {
	FindIdentity(provider, subject string) (*models.UserIdentity, error)
	ListIdentities(userID uuid.UUID) ([]models.UserIdentity, error)
	// FindParent returns a live (not deleted) account.
	FindParent(id uuid.UUID) (*models.Parent, error)
	// FindParentByEmail matches case-insensitively, live accounts only.
	FindParentByEmail(email string) (*models.Parent, error)
	CreateIdentity(identity *models.UserIdentity) error
	// LinkWithProof creates identity and records that the account's email
	// is now proven, in one transaction.
	LinkWithProof(identity *models.UserIdentity, verifiedAt time.Time) error
	// CreateAccount inserts the parent with its children, consents and
	// identities in one transaction. ErrIdentityConflict when any identity
	// or the email is taken.
	CreateAccount(parent *models.Parent) error
	// DeleteIdentity removes the user's identity for provider; for
	// "password" it also clears the hash so password login stops working.
	// inTx, when set, runs in the same transaction (for audit records).
	DeleteIdentity(userID uuid.UUID, provider string, inTx func(tx *gorm.DB) error) error
	// SetPassword stores the hash and upserts the password identity.
	SetPassword(userID uuid.UUID, hash string, identity *models.UserIdentity) error
}

type gormIdentityStore struct {
	db *gorm.DB
}

// NewIdentityStore returns the PostgreSQL-backed IdentityStore.
func NewIdentityStore(db *gorm.DB) IdentityStore {
	return &gormIdentityStore{db: db}
}

func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

func (s *gormIdentityStore) FindIdentity(provider, subject string) (*models.UserIdentity, error) {
	var identity models.UserIdentity
	err := s.db.Where("provider = ? AND provider_subject = ?", provider, subject).First(&identity).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &identity, nil
}

func (s *gormIdentityStore) ListIdentities(userID uuid.UUID) ([]models.UserIdentity, error) {
	var identities []models.UserIdentity
	err := s.db.Where("user_id = ?", userID).Order("created_at, provider").Find(&identities).Error
	return identities, err
}

func (s *gormIdentityStore) FindParent(id uuid.UUID) (*models.Parent, error) {
	var parent models.Parent
	err := s.db.Where("id = ? AND is_deleted = false", id).First(&parent).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &parent, nil
}

func (s *gormIdentityStore) FindParentByEmail(email string) (*models.Parent, error) {
	var parent models.Parent
	err := s.db.Where("lower(email_address) = lower(?) AND is_deleted = false", strings.TrimSpace(email)).
		Order("created_at").First(&parent).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &parent, nil
}

func (s *gormIdentityStore) CreateIdentity(identity *models.UserIdentity) error {
	if err := s.db.Create(identity).Error; err != nil {
		if isUniqueViolation(err) {
			return ErrIdentityConflict
		}
		return err
	}
	return nil
}

func (s *gormIdentityStore) LinkWithProof(identity *models.UserIdentity, verifiedAt time.Time) error {
	err := s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(identity).Error; err != nil {
			return err
		}
		return tx.Model(&models.Parent{}).Where("id = ?", identity.UserID).Updates(map[string]interface{}{
			"email_verified":    true,
			"email_verified_at": verifiedAt,
		}).Error
	})
	if isUniqueViolation(err) {
		return ErrIdentityConflict
	}
	return err
}

func (s *gormIdentityStore) CreateAccount(parent *models.Parent) error {
	err := s.db.Transaction(func(tx *gorm.DB) error {
		// Checked again inside the transaction because time has passed since
		// the ticket was issued; the unique indexes catch any remaining race.
		var n int64
		for _, identity := range parent.Identities {
			if err := tx.Model(&models.UserIdentity{}).
				Where("provider = ? AND provider_subject = ?", identity.Provider, identity.ProviderSubject).
				Count(&n).Error; err != nil {
				return err
			}
			if n > 0 {
				return ErrIdentityConflict
			}
		}
		if err := tx.Model(&models.Parent{}).
			Where("lower(email_address) = lower(?)", parent.EmailAddress).
			Count(&n).Error; err != nil {
			return err
		}
		if n > 0 {
			return ErrIdentityConflict
		}
		return tx.Create(parent).Error
	})
	if isUniqueViolation(err) {
		return ErrIdentityConflict
	}
	return err
}

func (s *gormIdentityStore) DeleteIdentity(userID uuid.UUID, provider string, inTx func(tx *gorm.DB) error) error {
	return s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("user_id = ? AND provider = ?", userID, provider).
			Delete(&models.UserIdentity{}).Error; err != nil {
			return err
		}
		if provider == models.IdentityProviderPassword {
			if err := tx.Model(&models.Parent{}).Where("id = ?", userID).
				Update("password", "").Error; err != nil {
				return err
			}
		}
		if inTx != nil {
			return inTx(tx)
		}
		return nil
	})
}

func (s *gormIdentityStore) SetPassword(userID uuid.UUID, hash string, identity *models.UserIdentity) error {
	err := s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&models.Parent{}).Where("id = ?", userID).
			Update("password", hash).Error; err != nil {
			return err
		}
		return tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "user_id"}, {Name: "provider"}},
			DoUpdates: clause.AssignmentColumns([]string{"provider_subject", "email", "email_verified"}),
		}).Create(identity).Error
	})
	if isUniqueViolation(err) {
		return ErrIdentityConflict
	}
	return err
}
