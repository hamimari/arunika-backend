package handlers

import (
	"arunika_backend/models"
	"arunika_backend/services"
	"errors"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"log/slog"
	"net/http"
	"time"
)

type UpdateUserRequest struct {
	ID   uuid.UUID `json:"id"`
	Name string    `json:"name" binding:"required"`
	// Optional, matching sign-up: accounts created without them must still
	// be able to edit their profile.
	PhoneNumber  string        `json:"phone_number"`
	EmailAddress string        `json:"email_address" binding:"required"`
	Address      string        `json:"address"`
	City         string        `json:"city"`
	Child        []UpdateChild `json:"child" binding:"required"`
}

type UpdateChild struct {
	ID        uuid.UUID `json:"id" binding:"required"`
	Name      string    `json:"name" binding:"required"`
	Gender    string    `json:"gender" binding:"required"`
	BirthDate string    `json:"date_of_birth" binding:"required"`
}

type UserHandler struct {
	service         *services.UserService
	deletionService *services.AccountDeletionService
	authService     *services.AuthService
	consentService  *services.ConsentService
	cartService     *services.CartService
	loginMethods    *services.LoginMethodsService
}

// WithCart reports cart_enabled on the profile.
func (h *UserHandler) WithCart(cs *services.CartService) *UserHandler {
	h.cartService = cs
	return h
}

func (h *UserHandler) cartEnabled(subscriptionStatus string) bool {
	return h.cartService != nil && subscriptionStatus != "premium" && h.cartService.Enabled()
}

// userResponse nests is_subscribed and subscription alongside the Parent
// fields the Flutter app's UserResponse.fromJson already expects them in
// (json["data"]), derived from the same expiry-aware subscription status
// GetUserByID computes.
type userResponse struct {
	*models.Parent
	IsSubscribed bool                         `json:"is_subscribed"`
	Subscription *services.SubscriptionDetail `json:"subscription,omitempty"`
	// ConsentRequired is true when the user has not accepted the current
	// version of every legal document; the app blocks on a consent screen.
	ConsentRequired bool `json:"consent_required"`
	// CartEnabled is false while the cart flag is off or Akses Premium is
	// active (subscribers own everything the cart sells).
	CartEnabled bool `json:"cart_enabled"`
}

// WithConsent enables the consent_required flag on the profile and the
// POST /user/consent endpoint.
// WithReauth makes account deletion ask for a fresh sign-in (PRD R7.1)
// while google_login is on.
func (h *UserHandler) WithReauth(lm *services.LoginMethodsService) *UserHandler {
	h.loginMethods = lm
	return h
}

func (h *UserHandler) WithConsent(cs *services.ConsentService) *UserHandler {
	h.consentService = cs
	return h
}

// RecordConsent handles POST /user/consent — a signed-in user accepting the
// current legal documents, at first launch after an update. Rows are
// appended, never overwritten, so earlier acceptances stay on record.
func (h *UserHandler) RecordConsent(c *gin.Context) {
	userIDVal, exists := c.Get("userID")
	if !exists {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return
	}
	userID, err := uuid.Parse(userIDVal.(string))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid user id"})
		return
	}
	var in services.ConsentInput
	if err := c.ShouldBindJSON(&in); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid input"})
		return
	}
	if err := h.consentService.Record(userID, in, c.ClientIP(), c.Request.UserAgent()); err != nil {
		if errors.Is(err, services.ErrConsentIncomplete) {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		slog.Error("RecordConsent: failed", "user_id", userID, "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to record consent"})
		return
	}
	required, err := h.consentService.IsRequired(userID)
	if err != nil {
		slog.Error("RecordConsent: consent check failed", "user_id", userID, "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to record consent"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"consent_required": required})
}

func NewUserHandler(s *services.UserService, ds *services.AccountDeletionService, as *services.AuthService) *UserHandler {
	return &UserHandler{service: s, deletionService: ds, authService: as}
}

// DeleteAccount handles DELETE /user/me — deletes/anonymizes the
// authenticated user's data (see AccountDeletionService) and revokes their
// current session so the token used to call this can't be reused.
func (h *UserHandler) DeleteAccount(c *gin.Context) {
	userIDVal, exists := c.Get("userID")
	if !exists {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return
	}
	userID, err := uuid.Parse(userIDVal.(string))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid user id"})
		return
	}

	if h.loginMethods != nil {
		if err := h.loginMethods.RequireReauthForDeletion(c.GetHeader(ReauthHeader), userID); err != nil {
			writeAuthError(c, err)
			return
		}
	}

	if err := h.deletionService.DeleteAccount(userID); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "account not found"})
			return
		}
		slog.Error("DeleteAccount: failed", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to delete account"})
		return
	}

	if jti, ok := c.Get("jti"); ok {
		if exp, ok := c.Get("exp"); ok {
			if expTime, ok := exp.(time.Time); ok {
				if err := h.authService.RevokeToken(c, jti.(string), expTime); err != nil {
					slog.Warn("DeleteAccount: failed to revoke current token", "error", err)
				}
			}
		}
	}

	c.JSON(http.StatusOK, gin.H{"message": "account deleted"})
}

func (h *UserHandler) GetUserByID(c *gin.Context) {
	tokenUserID, _ := c.Get("userID")
	id := c.Param("id")

	if tokenUserID != id {
		c.JSON(http.StatusForbidden, gin.H{"error": "Forbidden"})
		return
	}

	user, subscriptionStatus, subscription, err := h.service.GetUserByID(id)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
		return
	}

	consentRequired := false
	if h.consentService != nil {
		uid, err := uuid.Parse(id)
		if err == nil {
			consentRequired, err = h.consentService.IsRequired(uid)
		}
		if err != nil {
			slog.Error("GetUserByID: consent check failed", "user_id", id, "error", err)
			c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to load profile"})
			return
		}
	}

	c.JSON(http.StatusOK, gin.H{
		"data": userResponse{
			Parent:          user,
			IsSubscribed:    subscriptionStatus == "premium",
			Subscription:    subscription,
			ConsentRequired: consentRequired,
			CartEnabled:     h.cartEnabled(subscriptionStatus),
		},
		"subscription_status": subscriptionStatus,
	})
}

func (h *UserHandler) UpdateUser(c *gin.Context) {
	var req UpdateUserRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		slog.Error("UpdateUser: invalid input", "error", err)
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid input"})
		return
	}

	// The account to update always comes from the token, never the body.
	userID, err := requireUserID(c)
	if err != nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return
	}
	if req.ID != uuid.Nil && req.ID != userID {
		c.JSON(http.StatusForbidden, gin.H{"error": "forbidden"})
		return
	}

	parent := &models.Parent{
		BaseModel: models.BaseModel{
			ID:        userID,
			UpdatedAt: time.Now(),
		},
		Name:         req.Name,
		PhoneNumber:  req.PhoneNumber,
		EmailAddress: req.EmailAddress,
		City:         req.City,
		Address:      req.Address,
	}

	for _, ch := range req.Child {
		dob, err := time.Parse(time.RFC3339, ch.BirthDate)
		if err != nil {
			slog.Error("UpdateUser: invalid birth date", "error", err)
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid birth date input"})
			return
		}
		parent.Children = append(parent.Children, models.Children{
			BaseModel: models.BaseModel{
				ID:        ch.ID,
				UpdatedAt: time.Now(),
			},
			Name:        ch.Name,
			Gender:      ch.Gender,
			DateOfBirth: dob,
		})
	}

	updated, err := h.service.UpdateUser(parent)
	if err != nil {
		switch {
		case errors.Is(err, gorm.ErrRecordNotFound):
			c.JSON(http.StatusNotFound, gin.H{"error": "not found"})
		case errors.Is(err, services.ErrEmailTaken):
			c.JSON(http.StatusConflict, gin.H{"error": "email address already taken"})
		default:
			slog.Error("UpdateUser: failed", "user_id", userID, "error", err)
			c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to update user"})
		}
		return
	}

	// Re-fetch via GetUserByID to include subscription status
	user, subscriptionStatus, subscription, err := h.service.GetUserByID(updated.ID.String())
	if err != nil {
		c.JSON(http.StatusOK, gin.H{"data": updated})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"data": userResponse{
			Parent:       user,
			IsSubscribed: subscriptionStatus == "premium",
			Subscription: subscription,
			CartEnabled:  h.cartEnabled(subscriptionStatus),
		},
		"subscription_status": subscriptionStatus,
	})
}
