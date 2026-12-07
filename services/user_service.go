package services

import (
	"arunika_backend/models"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

type UserService struct {
	db *gorm.DB
}

func NewUserService(db *gorm.DB) *UserService {
	return &UserService{db: db}
}

// SubscriptionDetail is the client-facing view of a user's active
// subscription — plan name (resolved from premium_packages, falling back to
// a generic label for admin manual-grants that have no package_id), status,
// and days remaining so the profile screen can show "N hari lagi" and a
// pay/extend CTA.
type SubscriptionDetail struct {
	PlanName  string     `json:"plan_name"`
	Status    string     `json:"status"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
	DaysLeft  *int       `json:"days_left,omitempty"`
	// Renewal state, computed server-side so the app does no date math:
	// Provider is midtrans|google_play; CanRenew is true only inside the
	// last RenewalWindowDays of a subscription that won't auto-renew.
	// PlayProductID is set for Play subscriptions so the app can open that
	// subscription's page in Google Play.
	Provider      string     `json:"provider"`
	AutoRenew     bool       `json:"auto_renew"`
	RenewableFrom *time.Time `json:"renewable_from,omitempty"`
	CanRenew      bool       `json:"can_renew"`
	PlayProductID *string    `json:"play_product_id,omitempty"`
}

func (s *UserService) GetUserByID(id string) (*models.Parent, string, *SubscriptionDetail, error) {
	var user models.Parent
	if err := s.db.Preload("Children").First(&user, "id = ?", id).Error; err != nil {
		return nil, "", nil, err
	}

	// Fetch subscription status; default to "free" if not found or expired.
	// A lapsed subscription must not keep reporting "premium" — this is
	// consulted by the client to decide whether to show the premium upsell.
	var sub models.UserSubscription
	status := "free"
	var detail *SubscriptionDetail
	if err := s.db.Where("user_id = ?", id).First(&sub).Error; err == nil {
		if sub.Status == "premium" && (sub.ExpiresAt == nil || sub.ExpiresAt.After(time.Now())) {
			status = "premium"
			detail = s.buildSubscriptionDetail(&sub)
		}
	}

	// Ensure Children is never nil so JSON serialises as [] not null
	if user.Children == nil {
		user.Children = []models.Children{}
	}

	return &user, status, detail, nil
}

func (s *UserService) buildSubscriptionDetail(sub *models.UserSubscription) *SubscriptionDetail {
	planName := "Langganan Premium"
	var playProductID *string
	if sub.PackageID != nil {
		var pkg models.PremiumPackage
		if err := s.db.Select("name", "play_product_id").Where("id = ?", sub.PackageID.String()).First(&pkg).Error; err == nil {
			if pkg.Name != "" {
				planName = pkg.Name
			}
			playProductID = pkg.PlayProductID
		}
	}

	provider := sub.Provider
	if provider == "" {
		provider = models.OrderProviderMidtrans
	}
	renewal := RenewalFor(sub, time.Now())
	// A Midtrans subscription can only be renewed in-app through the
	// Midtrans checkout, which is closed while alternative billing is off.
	if renewal.CanRenew && provider != models.OrderProviderGooglePlay && !s.alternativeBillingEnabled() {
		renewal.CanRenew = false
	}
	detail := &SubscriptionDetail{
		PlanName:      planName,
		Status:        sub.Status,
		ExpiresAt:     sub.ExpiresAt,
		Provider:      provider,
		AutoRenew:     sub.AutoRenew,
		RenewableFrom: renewal.RenewableFrom,
		CanRenew:      renewal.CanRenew,
	}
	if provider == models.OrderProviderGooglePlay {
		detail.PlayProductID = playProductID
	}
	if sub.ExpiresAt != nil {
		days := int(math.Ceil(time.Until(*sub.ExpiresAt).Hours() / 24))
		if days < 0 {
			days = 0
		}
		detail.DaysLeft = &days
	}
	return detail
}

// ErrEmailTaken is returned when a profile update would move an account onto
// an address another account already uses (case-insensitive).
var ErrEmailTaken = errors.New("email address already taken")

func (s *UserService) UpdateUser(req *models.Parent) (*models.Parent, error) {
	return s.updateUserTx(req)
}

func (s *UserService) updateUserTx(req *models.Parent) (*models.Parent, error) {
	var parent models.Parent

	err := s.db.Transaction(func(tx *gorm.DB) error {
		// 1. Load parent + children
		if err := tx.Preload("Children").
			First(&parent, req.ID).Error; err != nil {
			return err
		}

		// 2. Update parent fields
		//
		// A new address is unproven, whatever was true of the old one. If the
		// verification state carried over, an account could take any unused
		// address and then capture that person's Google sign-in through
		// automatic linking (and its password reset mail would go there).
		emailChanged := !strings.EqualFold(strings.TrimSpace(parent.EmailAddress), strings.TrimSpace(req.EmailAddress))
		parent.Name = req.Name
		parent.PhoneNumber = req.PhoneNumber
		parent.EmailAddress = req.EmailAddress
		parent.City = req.City
		parent.Address = req.Address
		if emailChanged {
			taken, err := models.EmailTaken(tx, req.EmailAddress)
			if err != nil {
				return err
			}
			if taken {
				return ErrEmailTaken
			}
			parent.EmailVerified = false
			parent.EmailVerifiedAt = nil
			if err := tx.Model(&models.UserIdentity{}).
				Where("user_id = ? AND provider = ?", parent.ID, models.IdentityProviderPassword).
				Updates(map[string]interface{}{
					"provider_subject": strings.ToLower(strings.TrimSpace(req.EmailAddress)),
					"email":            req.EmailAddress,
					"email_verified":   false,
				}).Error; err != nil {
				return err
			}
		}

		// 3. Diff children
		existing := make(map[uuid.UUID]*models.Children)
		for i := range parent.Children {
			child := &parent.Children[i]
			existing[child.ID] = child
		}

		var newChildren []models.Children
		var keepIDs []uuid.UUID

		for _, c := range req.Children {
			dob := c.DateOfBirth

			if c.ID != uuid.Nil {
				// update existing
				child, ok := existing[c.ID]
				if !ok {
					return fmt.Errorf("child %d not found", c.ID)
				}
				// Growth categories depend on birth date and sex.
				profileChanged := !sameDate(child.DateOfBirth, dob) || child.Gender != c.Gender
				child.Name = c.Name
				child.DateOfBirth = dob
				child.Gender = c.Gender
				child.UpdatedAt = time.Now()
				keepIDs = append(keepIDs, c.ID)
				if err := tx.Save(child).Error; err != nil {
					return err
				}
				if profileChanged {
					if err := RecomputeChildGrowth(tx, child); err != nil {
						return err
					}
				}
			} else {
				// add new
				newChildren = append(newChildren, models.Children{
					ParentId:    parent.ID.String(),
					Name:        c.Name,
					DateOfBirth: dob,
					Gender:      c.Gender,
				})
			}
		}

		// 4. Delete removed children
		if err := tx.
			Where("parent_id = ? AND id NOT IN ?", parent.ID, keepIDs).
			Delete(&models.Children{}).Error; err != nil {
			return err
		}

		// 5. Insert new children
		if len(newChildren) > 0 {
			if err := tx.Create(&newChildren).Error; err != nil {
				return err
			}
		}

		// 6. Save parent
		return tx.Save(&parent).Error
	})

	if err != nil {
		return nil, err
	}

	return &parent, nil
}

// alternativeBillingEnabled reports whether the Midtrans checkout is open
// (the alternative_billing flag). Unknown or unreadable means off.
func (s *UserService) alternativeBillingEnabled() bool {
	var flag models.FeatureFlag
	if err := s.db.Where("key = ?", models.FeatureFlagAlternativeBilling).First(&flag).Error; err != nil {
		return false
	}
	return flag.IsEnabled
}

// sameDate compares calendar dates, ignoring time of day and zone.
func sameDate(a, b time.Time) bool {
	ay, am, ad := a.Date()
	by, bm, bd := b.Date()
	return ay == by && am == bm && ad == bd
}
