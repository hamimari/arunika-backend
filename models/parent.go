package models

import (
	"time"

	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
)

type Parent struct {
	BaseModel
	Name         string `json:"name"`
	PhoneNumber  string `json:"phone_number"`
	EmailAddress string `gorm:"unique" json:"email_address"`
	// Never serialized. handlers.userResponse embeds *Parent, so GET /user/:id
	// was returning the account's bcrypt hash to the client, which then
	// persisted it in the app's local profile storage. No client ever read
	// the field, and the only inbound JSON bind into Parent was SendOtp,
	// removed alongside the rest of the dead OTP flow.
	Password string     `json:"-"`
	Address  string     `json:"address"`
	City     string     `json:"city"`
	Children []Children `json:"children" gorm:"foreignKey:ParentId"`
	// Consents are inserted with the parent at signup, in the same
	// transaction, so an account never exists half-recorded. Never
	// serialized: they carry the client's IP and user agent.
	Consents []UserConsent `json:"-" gorm:"foreignKey:UserID"`
	// EmailVerified reports whether the account holder has proven control of
	// EmailAddress. It gates password-reset delivery and nothing else —
	// entitlements key off the user ID, so an unverified account still has
	// access to everything it paid for.
	EmailVerified bool `gorm:"column:email_verified;not null;default:false" json:"email_verified"`
	// EmailVerifiedAt is set only by real proof of control: a consumed
	// verification token, a Google-verified sign-up, or a password-confirmed
	// Google link. Accounts grandfathered by V55 have EmailVerified but no
	// EmailVerifiedAt, and automatic Google linking requires this field.
	EmailVerifiedAt *time.Time `gorm:"column:email_verified_at" json:"-"`
	// Identities are inserted with the parent at sign-up, in the same
	// transaction, after Children and Consents (GORM saves has-many
	// associations in field order).
	Identities []UserIdentity `json:"-" gorm:"foreignKey:UserID"`
}

// HasPassword reports whether the account can sign in with a password.
// Google-only accounts store an empty string (the column is nullable, but
// the model is a plain string), which bcrypt can never match.
func (p *Parent) HasPassword() bool { return p.Password != "" }

func FindUserByEmail(db *gorm.DB, email string) (*Parent, error) {
	var user Parent
	result := db.Where("email_address = ?", email).First(&user)
	if result.Error != nil {
		return nil, result.Error
	}
	return &user, nil
}

// EmailTaken reports whether any account uses email, ignoring case. Sign-up
// must check this way: user_identities keys password logins on
// lower(email), so a case variant of an existing address can't be a new
// account.
func EmailTaken(db *gorm.DB, email string) (bool, error) {
	var n int64
	err := db.Model(&Parent{}).Where("lower(email_address) = lower(?)", email).Count(&n).Error
	return n > 0, err
}

// FindUserById looks a user up by primary key — used when refreshing a
// session, where the refresh token is the only credential presented.
func FindUserById(db *gorm.DB, id string) (*Parent, error) {
	var user Parent
	result := db.Where("id = ?", id).First(&user)
	if result.Error != nil {
		return nil, result.Error
	}
	return &user, nil
}

func FindUserByPhoneNumber(db *gorm.DB, phone string) (*Parent, error) {
	var user Parent
	result := db.Where("phone_number = ?", phone).First(&user)
	if result.Error != nil {
		return nil, result.Error
	}
	return &user, nil
}

func CheckPassword(storedHash, password string) bool {
	err := bcrypt.CompareHashAndPassword([]byte(storedHash), []byte(password))
	return err == nil
}
