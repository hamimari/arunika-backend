package handlers

import (
	"errors"
	"log/slog"
	"net/http"

	"github.com/gin-gonic/gin"

	"arunika_backend/services"
)

// authErrorStatus maps the Google sign-in and sign-in-method errors to an
// HTTP status and a stable code the app switches on. Messages are English
// and safe to log; the app shows its own Indonesian copy per code.
var authErrorStatus = []struct {
	err    error
	status int
	code   string
}{
	{services.ErrFeatureDisabled, http.StatusForbidden, "FEATURE_DISABLED"},
	{services.ErrGoogleNotConfigured, http.StatusServiceUnavailable, "GOOGLE_NOT_CONFIGURED"},
	{services.ErrTicketStoreUnavailable, http.StatusServiceUnavailable, "TEMPORARILY_UNAVAILABLE"},
	{services.ErrGoogleTokenInvalid, http.StatusUnauthorized, "GOOGLE_TOKEN_INVALID"},
	{services.ErrGoogleEmailUnverified, http.StatusUnauthorized, "GOOGLE_EMAIL_UNVERIFIED"},
	{services.ErrTicketInvalid, http.StatusUnauthorized, "TICKET_INVALID"},
	{services.ErrInvalidPassword, http.StatusUnauthorized, "INVALID_CREDENTIAL"},
	{services.ErrReauthRequired, http.StatusUnauthorized, "REAUTH_REQUIRED"},
	{services.ErrLoginLocked, http.StatusTooManyRequests, "LOCKED"},
	{services.ErrTicketSpent, http.StatusConflict, "TICKET_USED"},
	{services.ErrSignupConflict, http.StatusConflict, "ACCOUNT_EXISTS"},
	{services.ErrGoogleAccountInUse, http.StatusConflict, "GOOGLE_ACCOUNT_IN_USE"},
	{services.ErrGoogleEmailInUse, http.StatusConflict, "GOOGLE_EMAIL_IN_USE"},
	{services.ErrGoogleAlreadyLinked, http.StatusConflict, "GOOGLE_ALREADY_LINKED"},
	{services.ErrPasswordEmailInUse, http.StatusConflict, "ACCOUNT_EXISTS"},
	{services.ErrLastLoginMethod, http.StatusConflict, "LAST_LOGIN_METHOD"},
	{services.ErrLoginMethodNotFound, http.StatusNotFound, "NOT_FOUND"},
	{services.ErrAccountNotFound, http.StatusNotFound, "NOT_FOUND"},
	{services.ErrConsentIncomplete, http.StatusBadRequest, "INVALID_INPUT"},
}

// writeAuthError answers err with its mapped status, or 500 (logged) for
// anything unexpected.
func writeAuthError(c *gin.Context, err error) {
	var needsPassword *services.NeedsPasswordError
	if errors.As(err, &needsPassword) {
		c.JSON(http.StatusConflict, gin.H{
			"code":        "NEEDS_PASSWORD_TO_LINK",
			"error":       err.Error(),
			"link_ticket": needsPassword.LinkTicket,
			"email":       needsPassword.EmailMasked,
		})
		return
	}
	var invalid *services.AuthInputError
	if errors.As(err, &invalid) {
		c.JSON(http.StatusBadRequest, gin.H{"code": "INVALID_INPUT", "error": invalid.Error()})
		return
	}
	for _, m := range authErrorStatus {
		if errors.Is(err, m.err) {
			c.JSON(m.status, gin.H{"code": m.code, "error": m.err.Error()})
			return
		}
	}
	slog.Error("auth request failed", "path", c.FullPath(), "error", err)
	c.JSON(http.StatusInternalServerError, gin.H{"code": "INTERNAL", "error": "something went wrong"})
}

func clientMeta(c *gin.Context) services.ClientMeta {
	return services.ClientMeta{IP: c.ClientIP(), UserAgent: c.Request.UserAgent()}
}

func badRequest(c *gin.Context, msg string) {
	c.JSON(http.StatusBadRequest, gin.H{"code": "INVALID_INPUT", "error": msg})
}
