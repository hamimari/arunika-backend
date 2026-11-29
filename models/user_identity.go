package models

import (
	"time"

	"github.com/google/uuid"
)

// Sign-in providers. A Google identity is keyed by the account's stable
// `sub`; a password identity by lower(email).
const (
	IdentityProviderPassword = "password"
	IdentityProviderGoogle   = "google"
)

// How an identity came to be attached to the account. Shown to support in
// the backoffice ("ditambahkan lewat …").
const (
	LinkedViaSignup          = "signup"
	LinkedViaSettings        = "settings"
	LinkedViaAutoLink        = "auto_link"
	LinkedViaPasswordConfirm = "password_confirm"
	LinkedViaMigration       = "migration"
)

// UserIdentity is one way a parent can sign in. The table never holds a
// secret: the password hash stays on parents, and Google tokens are never
// stored anywhere.
type UserIdentity struct {
	ID              uuid.UUID  `gorm:"type:uuid;default:gen_random_uuid();primaryKey" json:"id"`
	UserID          uuid.UUID  `gorm:"column:user_id;not null"                        json:"user_id"`
	Provider        string     `gorm:"column:provider;not null"                       json:"provider"`
	ProviderSubject string     `gorm:"column:provider_subject;not null"               json:"-"`
	Email           string     `gorm:"column:email"                                   json:"email"`
	EmailVerified   bool       `gorm:"column:email_verified;not null"                 json:"email_verified"`
	LinkedVia       string     `gorm:"column:linked_via;not null"                     json:"linked_via"`
	CreatedAt       time.Time  `gorm:"column:created_at;autoCreateTime"               json:"created_at"`
	LastUsedAt      *time.Time `gorm:"column:last_used_at"                            json:"last_used_at"`
}

func (UserIdentity) TableName() string { return "user_identities" }
