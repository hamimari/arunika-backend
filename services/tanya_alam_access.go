package services

import (
	"errors"
	"strings"

	"arunika_backend/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// TanyaAlamTermsVersion is the current version of the Tanya Alam terms. Raise
// it when the terms change materially: accounts that accepted an older version
// are asked again, the next time they open Tanya Alam. It is not part of
// CurrentConsentVersions, so no other user is ever asked.
const TanyaAlamTermsVersion = "2026-12-01"

// Reasons Tanya Alam access is refused.
var (
	// ErrPurchaseRequired: the account has no active Akses Premium subscription.
	ErrPurchaseRequired = errors.New("Tanya Alam needs an active Akses Premium subscription")
	// ErrTanyaAlamConsentRequired: the account has not accepted the current terms.
	ErrTanyaAlamConsentRequired = errors.New("the Tanya Alam terms have not been accepted")
	ErrTanyaAlamTermsVersion    = errors.New("terms_version is required")
)

// TanyaAlamAccess decides whether an account may use Tanya Alam.
//
// Tanya Alam has no product of its own: it is part of the monthly Akses
// Premium subscription. Access therefore needs (1) an active subscription and
// (2) the current Tanya Alam terms accepted. Consent is checked second, so a
// non-subscriber is sent to the Premium screen rather than to a terms screen.
type TanyaAlamAccess struct {
	db           *gorm.DB
	entitlements *EntitlementService
}

func NewTanyaAlamAccess(db *gorm.DB, entitlements *EntitlementService) *TanyaAlamAccess {
	return &TanyaAlamAccess{db: db, entitlements: entitlements}
}

// Check returns nil when userID may upload and identify, else
// ErrPurchaseRequired or ErrTanyaAlamConsentRequired.
func (a *TanyaAlamAccess) Check(userID uuid.UUID) error {
	ok, err := a.entitlements.HasActiveSubscription(userID)
	if err != nil {
		return err
	}
	if !ok {
		return ErrPurchaseRequired
	}
	accepted, err := a.HasConsent(userID)
	if err != nil {
		return err
	}
	if !accepted {
		return ErrTanyaAlamConsentRequired
	}
	return nil
}

// HasConsent reports whether the account's latest accepted Tanya Alam terms
// are the current version.
func (a *TanyaAlamAccess) HasConsent(userID uuid.UUID) (bool, error) {
	var version string
	err := a.db.Model(&models.UserConsent{}).
		Where("user_id = ? AND document = ?", userID, models.ConsentDocTanyaAlam).
		Order("accepted_at DESC").Limit(1).Pluck("version", &version).Error
	if err != nil {
		return false, err
	}
	return version == TanyaAlamTermsVersion, nil
}

// Accept records that userID accepted the terms version the app showed. The
// stored version is what the client sent, so the record shows what the parent
// actually saw; an out-of-date version is stored but does not grant access.
func (a *TanyaAlamAccess) Accept(userID uuid.UUID, version, ip, userAgent string) error {
	version = strings.TrimSpace(version)
	if version == "" {
		return ErrTanyaAlamTermsVersion
	}
	return a.db.Create(&models.UserConsent{
		UserID:    userID,
		Document:  models.ConsentDocTanyaAlam,
		Version:   version,
		IPAddress: ip,
		UserAgent: userAgent,
	}).Error
}
