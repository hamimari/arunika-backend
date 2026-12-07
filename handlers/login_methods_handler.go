package handlers

import (
	"log/slog"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"

	"arunika_backend/services"
)

// ReauthHeader carries the token from POST /auth/reauth to the sensitive
// endpoint it authorises.
const ReauthHeader = "X-Reauth-Token"

// LoginMethodsHandler serves Profil › Keamanan akun and the re-auth step.
type LoginMethodsHandler struct {
	svc *services.LoginMethodsService
}

func NewLoginMethodsHandler(svc *services.LoginMethodsService) *LoginMethodsHandler {
	return &LoginMethodsHandler{svc: svc}
}

func (h *LoginMethodsHandler) user(c *gin.Context) (uuid.UUID, bool) {
	id, err := requireUserID(c)
	if err != nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return uuid.Nil, false
	}
	return id, true
}

// List handles GET /user/login-methods.
func (h *LoginMethodsHandler) List(c *gin.Context) {
	userID, ok := h.user(c)
	if !ok {
		return
	}
	methods, err := h.svc.List(userID)
	if err != nil {
		writeAuthError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": methods})
}

// LinkGoogle handles POST /user/login-methods/google.
func (h *LoginMethodsHandler) LinkGoogle(c *gin.Context) {
	userID, ok := h.user(c)
	if !ok {
		return
	}
	var req googleSignInRequest
	if err := c.ShouldBindJSON(&req); err != nil || req.IDToken == "" {
		badRequest(c, "id_token is required")
		return
	}
	if err := h.svc.LinkGoogle(c.Request.Context(), userID, req.IDToken, clientMeta(c)); err != nil {
		writeAuthError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// Unlink handles DELETE /user/login-methods/:provider (needs X-Reauth-Token).
func (h *LoginMethodsHandler) Unlink(c *gin.Context) {
	userID, ok := h.user(c)
	if !ok {
		return
	}
	if err := h.svc.Unlink(userID, c.Param("provider"), c.GetHeader(ReauthHeader)); err != nil {
		writeAuthError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

type setPasswordRequest struct {
	NewPassword string `json:"new_password"`
}

// SetPassword handles POST /user/password. Changing an existing password
// needs X-Reauth-Token; creating the first one does not.
func (h *LoginMethodsHandler) SetPassword(c *gin.Context) {
	userID, ok := h.user(c)
	if !ok {
		return
	}
	var req setPasswordRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		badRequest(c, "new_password is required")
		return
	}
	if err := h.svc.SetPassword(userID, req.NewPassword, c.GetHeader(ReauthHeader)); err != nil {
		writeAuthError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

type reauthRequest struct {
	Password string `json:"password"`
	IDToken  string `json:"id_token"`
}

// Reauth handles POST /auth/reauth.
func (h *LoginMethodsHandler) Reauth(c *gin.Context) {
	userID, ok := h.user(c)
	if !ok {
		return
	}
	var req reauthRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		badRequest(c, "password or id_token is required")
		return
	}
	token, err := h.svc.Reauth(c.Request.Context(), userID, req.Password, req.IDToken, clientMeta(c))
	if err != nil {
		writeAuthError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"reauth_token": token, "expires_in": 5 * 60})
}

// ─── Backoffice: Akun pengguna ───────────────────────────────────────────────

// AdminAccountHandler serves the backoffice Akun pengguna page (PRD B2–B5).
// Nothing it returns is a secret: no password hash, no token, and Google
// account ids are masked.
type AdminAccountHandler struct {
	methods  *services.LoginMethodsService
	consents *services.ConsentService
	events   *services.AuthEventService
	auth     passwordResetSender
	audit    adminAuditRecorder
}

type passwordResetSender interface {
	SendPasswordResetFor(userID uuid.UUID) error
}

type adminAuditRecorder interface {
	Record(tx *gorm.DB, adminID uuid.UUID, action, entityType, entityID string, before, after interface{}) error
}

func NewAdminAccountHandler(m *services.LoginMethodsService, cs *services.ConsentService, ev *services.AuthEventService) *AdminAccountHandler {
	return &AdminAccountHandler{methods: m, consents: cs, events: ev}
}

// WithPasswordReset enables POST /admin/users/:id/password-reset.
func (h *AdminAccountHandler) WithPasswordReset(auth passwordResetSender, audit adminAuditRecorder) *AdminAccountHandler {
	h.auth = auth
	h.audit = audit
	return h
}

// SendPasswordReset handles POST /admin/users/:id/password-reset (PRD B3,
// "Kirim reset password"). It sends what the user would get from "Lupa
// password", so it never reveals or sets a password, and it is audited.
func (h *AdminAccountHandler) SendPasswordReset(c *gin.Context) {
	userID, ok := pathUserID(c)
	if !ok {
		return
	}
	adminID, ok := adminIDFrom(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return
	}
	if err := h.auth.SendPasswordResetFor(userID); err != nil {
		writeAuthError(c, err)
		return
	}
	if h.audit != nil {
		if err := h.audit.Record(nil, adminID, "user.password_reset_sent", "user", userID.String(), nil, nil); err != nil {
			slog.Warn("audit password reset", "error", err)
		}
	}
	c.Status(http.StatusAccepted)
}

func pathUserID(c *gin.Context) (uuid.UUID, bool) {
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		badRequest(c, "invalid user id")
		return uuid.Nil, false
	}
	return id, true
}

// ListLoginMethods handles GET /admin/users/:id/login-methods.
func (h *AdminAccountHandler) ListLoginMethods(c *gin.Context) {
	userID, ok := pathUserID(c)
	if !ok {
		return
	}
	methods, err := h.methods.AdminList(userID)
	if err != nil {
		writeAuthError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": methods})
}

// ListConsents handles GET /admin/users/:id/consents (PRD B4).
func (h *AdminAccountHandler) ListConsents(c *gin.Context) {
	userID, ok := pathUserID(c)
	if !ok {
		return
	}
	history, err := h.consents.History(userID)
	if err != nil {
		writeAuthError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": history})
}

// ListAuthEvents handles GET /admin/users/:id/auth-events?limit= (PRD B5).
func (h *AdminAccountHandler) ListAuthEvents(c *gin.Context) {
	userID, ok := pathUserID(c)
	if !ok {
		return
	}
	limit, _ := strconv.Atoi(c.Query("limit"))
	events, err := h.events.ListForUser(userID, limit)
	if err != nil {
		writeAuthError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": events})
}

type adminUnlinkRequest struct {
	Reason string `json:"reason"`
}

// UnlinkGoogle handles DELETE /admin/users/:id/login-methods/google (PRD B3).
func (h *AdminAccountHandler) UnlinkGoogle(c *gin.Context) {
	userID, ok := pathUserID(c)
	if !ok {
		return
	}
	adminID, ok := adminIDFrom(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return
	}
	var req adminUnlinkRequest
	_ = c.ShouldBindJSON(&req)
	if err := h.methods.AdminUnlinkGoogle(adminID, userID, req.Reason); err != nil {
		writeAuthError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}
