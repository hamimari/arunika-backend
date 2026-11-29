package handlers

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"arunika_backend/services"
)

func errorResponse(t *testing.T, err error) (int, map[string]interface{}) {
	t.Helper()
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/", nil)
	writeAuthError(c, err)
	var body map[string]interface{}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	return w.Code, body
}

// The app switches on these codes, so they are part of the API contract.
func TestWriteAuthError_StatusAndCode(t *testing.T) {
	cases := []struct {
		err    error
		status int
		code   string
	}{
		{services.ErrFeatureDisabled, 403, "FEATURE_DISABLED"},
		{services.ErrGoogleNotConfigured, 503, "GOOGLE_NOT_CONFIGURED"},
		{services.ErrTicketStoreUnavailable, 503, "TEMPORARILY_UNAVAILABLE"},
		{fmt.Errorf("%w: boom", services.ErrGoogleTokenInvalid), 401, "GOOGLE_TOKEN_INVALID"},
		{services.ErrGoogleEmailUnverified, 401, "GOOGLE_EMAIL_UNVERIFIED"},
		{services.ErrTicketInvalid, 401, "TICKET_INVALID"},
		{services.ErrInvalidPassword, 401, "INVALID_CREDENTIAL"},
		{services.ErrReauthRequired, 401, "REAUTH_REQUIRED"},
		{services.ErrLoginLocked, 429, "LOCKED"},
		{services.ErrTicketSpent, 409, "TICKET_USED"},
		{services.ErrSignupConflict, 409, "ACCOUNT_EXISTS"},
		{services.ErrGoogleAccountInUse, 409, "GOOGLE_ACCOUNT_IN_USE"},
		{services.ErrGoogleEmailInUse, 409, "GOOGLE_EMAIL_IN_USE"},
		{services.ErrGoogleAlreadyLinked, 409, "GOOGLE_ALREADY_LINKED"},
		{services.ErrLastLoginMethod, 409, "LAST_LOGIN_METHOD"},
		{services.ErrLoginMethodNotFound, 404, "NOT_FOUND"},
		{services.ErrAccountNotFound, 404, "NOT_FOUND"},
		{services.ErrConsentIncomplete, 400, "INVALID_INPUT"},
		{&services.AuthInputError{Msg: "child is required"}, 400, "INVALID_INPUT"},
		{errors.New("db exploded"), 500, "INTERNAL"},
	}
	for _, tc := range cases {
		t.Run(tc.code+"/"+tc.err.Error(), func(t *testing.T) {
			status, body := errorResponse(t, tc.err)
			assert.Equal(t, tc.status, status)
			assert.Equal(t, tc.code, body["code"])
		})
	}
}

func TestWriteAuthError_InternalErrorsAreNotLeaked(t *testing.T) {
	_, body := errorResponse(t, errors.New(`pq: relation "user_identities" does not exist`))
	assert.NotContains(t, body["error"], "user_identities")
}

func TestWriteAuthError_NeedsPassword_CarriesTicket(t *testing.T) {
	status, body := errorResponse(t, &services.NeedsPasswordError{LinkTicket: "tkt", EmailMasked: "r•••@gmail.com"})

	assert.Equal(t, http.StatusConflict, status)
	assert.Equal(t, "NEEDS_PASSWORD_TO_LINK", body["code"])
	assert.Equal(t, "tkt", body["link_ticket"])
	assert.Equal(t, "r•••@gmail.com", body["email"])
}

func postJSON(handler gin.HandlerFunc, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	handler(c)
	return w
}

// Malformed requests are refused before the service is touched (it is nil).
func TestGoogleAuthHandler_RejectsMalformedBodies(t *testing.T) {
	h := NewGoogleAuthHandler(nil)
	for name, tc := range map[string]struct {
		handler gin.HandlerFunc
		body    string
	}{
		"sign-in without token":   {h.SignIn, `{}`},
		"sign-in blank token":     {h.SignIn, `{"id_token":"  "}`},
		"sign-in not JSON":        {h.SignIn, `id_token=x`},
		"complete without ticket": {h.CompleteSignup, `{"full_name":"Rahma"}`},
		"complete not JSON":       {h.CompleteSignup, `[`},
		"link without password":   {h.Link, `{"link_ticket":"t"}`},
		"link without ticket":     {h.Link, `{"password":"p"}`},
	} {
		t.Run(name, func(t *testing.T) {
			w := postJSON(tc.handler, tc.body)
			assert.Equal(t, http.StatusBadRequest, w.Code)
			assert.Contains(t, w.Body.String(), "INVALID_INPUT")
		})
	}
}

func TestLoginMethodsHandler_RequiresUser(t *testing.T) {
	h := NewLoginMethodsHandler(nil)
	for _, handler := range []gin.HandlerFunc{h.List, h.LinkGoogle, h.Unlink, h.SetPassword, h.Reauth} {
		w := postJSON(handler, `{}`)
		assert.Equal(t, http.StatusUnauthorized, w.Code)
	}
}

func TestAdminAccountHandler_RejectsBadUserID(t *testing.T) {
	h := NewAdminAccountHandler(nil, nil, nil)
	for _, handler := range []gin.HandlerFunc{h.ListLoginMethods, h.ListConsents, h.ListAuthEvents, h.UnlinkGoogle} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodGet, "/", nil)
		c.Params = gin.Params{{Key: "id", Value: "not-a-uuid"}}
		handler(c)
		assert.Equal(t, http.StatusBadRequest, w.Code)
	}
}

// Sign-up no longer requires phone, address or city (PRD R4.1). The request
// gets past binding and fails later only because the mocked DB has no
// expectations; a binding failure would answer 400 "Invalid input".
func TestAuthHandler_SignUp_PhoneAddressCityOptional(t *testing.T) {
	gormDB, _ := setupHandlerDB(t)
	h := NewAuthHandler(services.NewAuthService(gormDB, nil))

	w := postJSON(h.SignUp, `{
		"name": "Rahma", "email_address": "rahma@example.com", "password": "secret123",
		"child": [{"name": "Hamiz", "gender": "M", "date_of_birth": "2022-01-02T00:00:00.000"}]
	}`)

	assert.NotContains(t, w.Body.String(), "Invalid input")
}
