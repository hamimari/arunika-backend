package api_test

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"arunika_backend/models"
	"arunika_backend/tests/fixtures"
)

// Masuk dengan Google, end to end: real routes, middleware, verifier (against
// fixtures.FakeGoogle's keys) and PostgreSQL.

func googleEnv(t *testing.T) *Env {
	t.Helper()
	env := NewAPIEnv(t)
	require.NoError(t, env.DB.Exec(
		`UPDATE app_feature_flags SET is_enabled = TRUE WHERE key = 'google_login'`).Error)
	return env
}

func googleSub() string { return fmt.Sprintf("1101%012d", fixtures.NextSeq()) }

func currentConsentBody() map[string]string {
	return map[string]string{"terms_version": "2026-10-01", "privacy_version": "2026-10-01", "parental_version": "2026-10-01"}
}

func completeBody(ticket string) map[string]interface{} {
	return map[string]interface{}{
		"signup_ticket": ticket,
		"full_name":     "Rahma Putri",
		"child":         map[string]string{"name": "Hamiz", "gender": "M", "date_of_birth": "2022-05-01"},
		"consent":       currentConsentBody(),
	}
}

func TestGoogle_NewParent_SignsUpThenSignsInWithOneTap(t *testing.T) {
	t.Parallel()
	env := googleEnv(t)
	sub := googleSub()
	email := fmt.Sprintf("rahma-%d@gmail.com", fixtures.NextSeq())
	idToken := fakeGoogle.IDToken(sub, email, "Rahma Putri")

	res := env.POST("/auth/google", "", map[string]string{"id_token": idToken})
	require.Equal(t, http.StatusOK, res.Code, string(res.Body))
	body := res.JSON()
	require.Equal(t, true, body["needs_profile"])
	ticket := body["signup_ticket"].(string)
	assert.Equal(t, map[string]interface{}{"name": "Rahma Putri", "email": email}, body["prefill"])

	var parents int64
	env.DB.Model(&models.Parent{}).Where("email_address = ?", email).Count(&parents)
	assert.Zero(t, parents, "nothing is saved before Lengkapi profil is submitted (PRD R3.6)")

	res = env.POST("/auth/complete-signup", "", completeBody(ticket))
	require.Equal(t, http.StatusCreated, res.Code, string(res.Body))
	session := res.JSON()
	token := session["access_token"].(string)
	userID := session["user_id"].(string)

	// The session works like any other.
	profile := env.GET("/user/"+userID, token)
	require.Equal(t, http.StatusOK, profile.Code, string(profile.Body))

	var consents []models.UserConsent
	require.NoError(t, env.DB.Where("user_id = ?", userID).Find(&consents).Error)
	require.Len(t, consents, 3)
	for _, c := range consents {
		assert.Equal(t, models.ConsentChannelGoogleSignup, c.Channel)
	}

	// Replaying the ticket is refused.
	res = env.POST("/auth/complete-signup", "", completeBody(ticket))
	assert.Equal(t, http.StatusConflict, res.Code)
	assert.Equal(t, "TICKET_USED", res.JSON()["code"])

	// Returning user: one call, straight to a session.
	res = env.POST("/auth/google", "", map[string]string{"id_token": fakeGoogle.IDToken(sub, email, "Rahma Putri")})
	require.Equal(t, http.StatusOK, res.Code, string(res.Body))
	assert.Equal(t, userID, res.JSON()["user_id"])
	assert.Equal(t, false, res.JSON()["linked"])

	// Keamanan akun lists the one method, which cannot be removed.
	res = env.GET("/user/login-methods", token)
	require.Equal(t, http.StatusOK, res.Code, string(res.Body))
	methods := res.JSON()["data"].([]interface{})
	require.Len(t, methods, 1)
	m := methods[0].(map[string]interface{})
	assert.Equal(t, "google", m["provider"])
	assert.Equal(t, false, m["removable"])
	assert.NotContains(t, string(res.Body), sub, "the Google account id is never sent to the app")
}

// An email account verified by token after this release auto-links.
func TestGoogle_VerifiedEmailAccount_AutoLinks(t *testing.T) {
	t.Parallel()
	env := googleEnv(t)
	acc := env.Register(t)
	require.NoError(t, models.MarkEmailVerified(env.DB, uuidOf(t, acc.ID)))

	sub := googleSub()
	res := env.POST("/auth/google", "", map[string]string{"id_token": fakeGoogle.IDToken(sub, acc.Email, "Bunda")})

	require.Equal(t, http.StatusOK, res.Code, string(res.Body))
	assert.Equal(t, acc.ID, res.JSON()["user_id"])
	assert.Equal(t, true, res.JSON()["linked"])

	res = env.GET("/user/login-methods", acc.Token)
	require.Equal(t, http.StatusOK, res.Code)
	assert.Len(t, res.JSON()["data"], 2, "password (from sign-up) and Google")
}

// A grandfathered account (verified flag, no proof) must confirm its password.
func TestGoogle_UnprovenEmailAccount_LinksOnlyWithPassword(t *testing.T) {
	t.Parallel()
	env := googleEnv(t)
	acc := env.Register(t)
	require.NoError(t, env.DB.Model(&models.Parent{}).Where("id = ?", acc.ID).
		Update("email_verified", true).Error)

	sub := googleSub()
	idToken := fakeGoogle.IDToken(sub, acc.Email, "Bunda")
	res := env.POST("/auth/google", "", map[string]string{"id_token": idToken})
	require.Equal(t, http.StatusConflict, res.Code, string(res.Body))
	body := res.JSON()
	require.Equal(t, "NEEDS_PASSWORD_TO_LINK", body["code"])
	linkTicket := body["link_ticket"].(string)

	res = env.POST("/auth/google/link", "", map[string]string{"link_ticket": linkTicket, "password": "wrong-password"})
	assert.Equal(t, http.StatusUnauthorized, res.Code)

	res = env.POST("/auth/google/link", "", map[string]string{"link_ticket": linkTicket, "password": acc.Password})
	require.Equal(t, http.StatusOK, res.Code, string(res.Body))
	assert.Equal(t, acc.ID, res.JSON()["user_id"])
	assert.Equal(t, true, res.JSON()["linked"])

	res = env.POST("/auth/google", "", map[string]string{"id_token": idToken})
	require.Equal(t, http.StatusOK, res.Code)
	assert.Equal(t, acc.ID, res.JSON()["user_id"])
}

func TestGoogle_RejectsBadTokens(t *testing.T) {
	t.Parallel()
	env := googleEnv(t)
	sub := googleSub()

	for name, tc := range map[string]struct {
		token string
		code  string
	}{
		"other app's token": {fakeGoogle.IDToken(sub, "a@gmail.com", "A", fixtures.WithAudience("evil.apps.googleusercontent.com")), "GOOGLE_TOKEN_INVALID"},
		"unverified email":  {fakeGoogle.IDToken(sub, "a@gmail.com", "A", fixtures.UnverifiedEmail()), "GOOGLE_EMAIL_UNVERIFIED"},
		"garbage":           {"not-a-token", "GOOGLE_TOKEN_INVALID"},
	} {
		res := env.POST("/auth/google", "", map[string]string{"id_token": tc.token})
		assert.Equal(t, http.StatusUnauthorized, res.Code, name)
		assert.Equal(t, tc.code, res.JSON()["code"], name)
	}
}

func TestGoogle_FlagOff_EndpointsRefuse(t *testing.T) {
	t.Parallel()
	env := NewAPIEnv(t) // google_login stays off, as shipped

	res := env.POST("/auth/google", "", map[string]string{"id_token": fakeGoogle.IDToken(googleSub(), "a@gmail.com", "A")})
	assert.Equal(t, http.StatusForbidden, res.Code)
	assert.Equal(t, "FEATURE_DISABLED", res.JSON()["code"])

	// Account deletion keeps working without re-auth for today's app.
	acc := env.Register(t)
	res = env.DELETE("/user/me", acc.Token)
	assert.Equal(t, http.StatusOK, res.Code, string(res.Body))
}

func TestGoogle_SensitiveActionsNeedReauth(t *testing.T) {
	t.Parallel()
	env := googleEnv(t)
	acc := env.Register(t)
	sub := googleSub()
	require.Equal(t, http.StatusNoContent, env.POST("/user/login-methods/google", acc.Token,
		map[string]string{"id_token": fakeGoogle.IDToken(sub, "kedua@gmail.com", "Bunda")}).Code)

	// No re-auth: refused.
	res := env.DELETE("/user/login-methods/google", acc.Token)
	assert.Equal(t, http.StatusUnauthorized, res.Code)
	assert.Equal(t, "REAUTH_REQUIRED", res.JSON()["code"])
	res = env.DELETE("/user/me", acc.Token)
	assert.Equal(t, http.StatusUnauthorized, res.Code, "deleting needs re-auth while google_login is on")

	// Re-auth with the linked Google account, then unlink.
	res = env.POST("/auth/reauth", acc.Token, map[string]string{"id_token": fakeGoogle.IDToken(sub, "kedua@gmail.com", "Bunda")})
	require.Equal(t, http.StatusOK, res.Code, string(res.Body))
	reauth := res.JSON()["reauth_token"].(string)
	headers := map[string]string{"X-Reauth-Token": reauth}

	res = env.doWithHeaders(http.MethodDelete, "/user/login-methods/google", acc.Token, nil, headers)
	require.Equal(t, http.StatusNoContent, res.Code, string(res.Body))

	// The password is now the last method.
	res = env.doWithHeaders(http.MethodDelete, "/user/login-methods/password", acc.Token, nil, headers)
	assert.Equal(t, http.StatusConflict, res.Code)
	assert.Equal(t, "LAST_LOGIN_METHOD", res.JSON()["code"])

	// The re-auth token is not an access token.
	assert.Equal(t, http.StatusUnauthorized, env.GET("/user/login-methods", reauth).Code)

	res = env.doWithHeaders(http.MethodDelete, "/user/me", acc.Token, nil, headers)
	assert.Equal(t, http.StatusOK, res.Code, string(res.Body))
}

func TestGoogle_GoogleOnlyParentCreatesPassword(t *testing.T) {
	t.Parallel()
	env := googleEnv(t)
	sub := googleSub()
	email := fmt.Sprintf("ayah-%d@gmail.com", fixtures.NextSeq())
	res := env.POST("/auth/google", "", map[string]string{"id_token": fakeGoogle.IDToken(sub, email, "Ayah")})
	require.Equal(t, http.StatusOK, res.Code)
	res = env.POST("/auth/complete-signup", "", completeBody(res.JSON()["signup_ticket"].(string)))
	require.Equal(t, http.StatusCreated, res.Code, string(res.Body))
	token := res.JSON()["access_token"].(string)

	assert.Equal(t, http.StatusUnauthorized, env.Login(t, email, "passwordbaru").Code)

	res = env.POST("/user/password", token, map[string]string{"new_password": "passwordbaru"})
	require.Equal(t, http.StatusNoContent, res.Code, string(res.Body))

	assert.Equal(t, http.StatusOK, env.Login(t, email, "passwordbaru").Code)
}

// Email sign-up without phone, address or city (PRD R4.1), twice, so empty
// phones do not collide.
func TestAuth_Signup_WithoutPhoneAddressCity(t *testing.T) {
	t.Parallel()
	env := NewAPIEnv(t)
	for i := 0; i < 2; i++ {
		res := env.POST("/auth/signup", "", map[string]interface{}{
			"name":          "Tanpa Alamat",
			"email_address": fmt.Sprintf("noaddr-%d@example.test", fixtures.NextSeq()),
			"password":      "secret123",
			"child":         []map[string]string{{"name": "Budi", "gender": "M", "date_of_birth": "2020-01-02T00:00:00.000"}},
			"consent":       currentConsentBody(),
		})
		require.Equal(t, http.StatusCreated, res.Code, string(res.Body))
	}
}

func TestAdmin_AkunPengguna(t *testing.T) {
	t.Parallel()
	env := googleEnv(t)
	_, admin := adminSession(t, env)
	acc := env.Register(t)
	sub := googleSub()
	require.Equal(t, http.StatusNoContent, env.POST("/user/login-methods/google", acc.Token,
		map[string]string{"id_token": fakeGoogle.IDToken(sub, "bunda@gmail.com", "Bunda")}).Code)
	env.Login(t, acc.Email, "wrong-password")

	res := env.GET("/admin/users/"+acc.ID+"/login-methods", admin)
	require.Equal(t, http.StatusOK, res.Code, string(res.Body))
	assert.Contains(t, string(res.Body), `"subject_masked":"••••`+sub[len(sub)-4:]+`"`)
	assert.NotContains(t, string(res.Body), sub, "the full Google id is never shown")

	res = env.GET("/admin/users/"+acc.ID+"/auth-events", admin)
	require.Equal(t, http.StatusOK, res.Code)
	assert.Contains(t, string(res.Body), "wrong_password")
	assert.NotContains(t, string(res.Body), "ip_hash")

	res = env.GET("/admin/users/"+acc.ID+"/consents", admin)
	require.Equal(t, http.StatusOK, res.Code)

	// A reason is required; then it unlinks and writes an audit row.
	res = env.doWithHeaders(http.MethodDelete, "/admin/users/"+acc.ID+"/login-methods/google", admin,
		map[string]string{"reason": ""}, nil)
	assert.Equal(t, http.StatusBadRequest, res.Code)
	res = env.doWithHeaders(http.MethodDelete, "/admin/users/"+acc.ID+"/login-methods/google", admin,
		map[string]string{"reason": "Pengguna kehilangan akses ke akun Google lama"}, nil)
	require.Equal(t, http.StatusNoContent, res.Code, string(res.Body))

	var audits int64
	env.DB.Model(&models.AdminAuditLog{}).Where("action = ? AND entity_id = ?", "login_method.unlink", acc.ID).Count(&audits)
	assert.EqualValues(t, 1, audits)

	// "Kirim reset password" is accepted and audited.
	res = env.POST("/admin/users/"+acc.ID+"/password-reset", admin, nil)
	require.Equal(t, http.StatusAccepted, res.Code, string(res.Body))
	env.DB.Model(&models.AdminAuditLog{}).Where("action = ? AND entity_id = ?", "user.password_reset_sent", acc.ID).Count(&audits)
	assert.EqualValues(t, 1, audits)
	assert.Equal(t, http.StatusNotFound,
		env.POST("/admin/users/"+uuid.NewString()+"/password-reset", admin, nil).Code)

	// B1: search finds the account by its user ID.
	res = env.GET("/admin/users?search="+acc.ID, admin)
	require.Equal(t, http.StatusOK, res.Code)
	assert.Contains(t, string(res.Body), acc.ID)
	assert.Contains(t, string(res.Body), `"total":1`)

	// Users cannot reach the admin API.
	assert.Equal(t, http.StatusForbidden, env.GET("/admin/users/"+acc.ID+"/login-methods", acc.Token).Code)
	assert.Equal(t, http.StatusForbidden, env.POST("/admin/users/"+acc.ID+"/password-reset", acc.Token, nil).Code)
}

func uuidOf(t *testing.T, id string) uuid.UUID {
	t.Helper()
	u, err := uuid.Parse(id)
	require.NoError(t, err)
	return u
}
