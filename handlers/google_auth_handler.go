package handlers

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"arunika_backend/services"
)

// GoogleAuthHandler serves Masuk dengan Google (docs/rfc/masuk-dengan-google.md).
type GoogleAuthHandler struct {
	svc *services.GoogleAuthService
}

func NewGoogleAuthHandler(svc *services.GoogleAuthService) *GoogleAuthHandler {
	return &GoogleAuthHandler{svc: svc}
}

type googleSignInRequest struct {
	IDToken string `json:"id_token"`
}

func sessionJSON(s *services.AuthSession) gin.H {
	return gin.H{
		"access_token":  s.AccessToken,
		"refresh_token": s.RefreshToken,
		"user_id":       s.UserID,
		"linked":        s.Linked,
	}
}

// SignIn handles POST /auth/google. 200 with a session, or 200 with
// needs_profile and a sign-up ticket; 409 NEEDS_PASSWORD_TO_LINK with a link
// ticket when the email matches an account that must confirm its password.
func (h *GoogleAuthHandler) SignIn(c *gin.Context) {
	var req googleSignInRequest
	if err := c.ShouldBindJSON(&req); err != nil || strings.TrimSpace(req.IDToken) == "" {
		badRequest(c, "id_token is required")
		return
	}
	res, err := h.svc.SignIn(c.Request.Context(), req.IDToken, clientMeta(c))
	if err != nil {
		writeAuthError(c, err)
		return
	}
	if res.Session != nil {
		c.JSON(http.StatusOK, sessionJSON(res.Session))
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"needs_profile": true,
		"signup_ticket": res.SignupTicket,
		"expires_in":    int(15 * 60),
		"prefill":       res.Prefill,
	})
}

// CompleteSignup handles POST /auth/complete-signup (Lengkapi profil).
func (h *GoogleAuthHandler) CompleteSignup(c *gin.Context) {
	var req services.CompleteSignupInput
	if err := c.ShouldBindJSON(&req); err != nil {
		badRequest(c, "invalid request body")
		return
	}
	if strings.TrimSpace(req.SignupTicket) == "" {
		badRequest(c, "signup_ticket is required")
		return
	}
	session, err := h.svc.CompleteSignup(c.Request.Context(), req, clientMeta(c))
	if err != nil {
		writeAuthError(c, err)
		return
	}
	c.JSON(http.StatusCreated, sessionJSON(session))
}

type googleLinkRequest struct {
	LinkTicket string `json:"link_ticket"`
	Password   string `json:"password"`
}

// Link handles POST /auth/google/link: confirm the matched account's
// password once, then link Google to it (PRD R2.4).
func (h *GoogleAuthHandler) Link(c *gin.Context) {
	var req googleLinkRequest
	if err := c.ShouldBindJSON(&req); err != nil || req.LinkTicket == "" || req.Password == "" {
		badRequest(c, "link_ticket and password are required")
		return
	}
	session, err := h.svc.LinkWithPassword(c.Request.Context(), req.LinkTicket, req.Password, clientMeta(c))
	if err != nil {
		writeAuthError(c, err)
		return
	}
	c.JSON(http.StatusOK, sessionJSON(session))
}
