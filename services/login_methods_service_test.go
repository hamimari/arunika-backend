package services

import (
	"errors"
	"regexp"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"arunika_backend/models"
)

func passwordAndGoogleUser(t *testing.T, f *authFixture) *models.Parent {
	t.Helper()
	p := f.store.addParent(&models.Parent{Name: "Bunda", EmailAddress: "bunda@gmail.com",
		EmailVerified: true, Password: hashPassword(t, "rahasia123"), BaseModel: models.BaseModel{CreatedAt: time.Now()}})
	f.store.addIdentity(models.UserIdentity{UserID: p.ID, Provider: "password", ProviderSubject: "bunda@gmail.com",
		Email: "bunda@gmail.com", LinkedVia: models.LinkedViaMigration})
	f.store.addIdentity(models.UserIdentity{UserID: p.ID, Provider: "google", ProviderSubject: "110000000001234",
		Email: "bunda@gmail.com", LinkedVia: models.LinkedViaAutoLink})
	return p
}

func googleOnlyUser(f *authFixture) *models.Parent {
	p := f.store.addParent(&models.Parent{Name: "Ayah", EmailAddress: "ayah@gmail.com", EmailVerified: true})
	f.store.addIdentity(models.UserIdentity{UserID: p.ID, Provider: "google", ProviderSubject: "sub-ayah",
		Email: "ayah@gmail.com", LinkedVia: models.LinkedViaSignup})
	return p
}

func reauthToken(t *testing.T, f *authFixture, userID uuid.UUID, password string) string {
	t.Helper()
	tok, err := f.lm.Reauth(ctx, userID, password, "", testMeta)
	require.NoError(t, err)
	return tok
}

func TestLoginMethods_List(t *testing.T) {
	f := newAuthFixture(t)
	p := passwordAndGoogleUser(t, f)

	methods, err := f.lm.List(p.ID)

	require.NoError(t, err)
	require.Len(t, methods, 2)
	assert.Equal(t, "password", methods[0].Provider)
	assert.Equal(t, "google", methods[1].Provider)
	assert.True(t, methods[0].Removable)
	assert.Empty(t, methods[1].SubjectMasked, "the app never sees the Google id")

	admin, err := f.lm.AdminList(p.ID)
	require.NoError(t, err)
	assert.Equal(t, "••••1234", admin[1].SubjectMasked)
}

// Accounts created by an older build have a password but no identity row.
func TestLoginMethods_List_PasswordWithoutIdentityRow(t *testing.T) {
	f := newAuthFixture(t)
	p := f.store.addParent(&models.Parent{EmailAddress: "lama@gmail.com", Password: "hash"})

	methods, err := f.lm.List(p.ID)

	require.NoError(t, err)
	require.Len(t, methods, 1)
	assert.Equal(t, "password", methods[0].Provider)
	assert.False(t, methods[0].Removable, "the last method is never removable")
}

func TestLoginMethods_UnknownAccount(t *testing.T) {
	f := newAuthFixture(t)
	_, err := f.lm.List(uuid.New())
	assert.ErrorIs(t, err, ErrAccountNotFound)
}

func TestLoginMethods_Unlink_NeedsFreshReauth(t *testing.T) {
	f := newAuthFixture(t)
	p := passwordAndGoogleUser(t, f)

	assert.ErrorIs(t, f.lm.Unlink(p.ID, "google", ""), ErrReauthRequired)
	assert.ErrorIs(t, f.lm.Unlink(p.ID, "google", "garbage"), ErrReauthRequired)

	other := reauthToken(t, f, passwordUser(t, f, "lain@gmail.com").ID, "rahasia123")
	assert.ErrorIs(t, f.lm.Unlink(p.ID, "google", other), ErrReauthRequired, "a re-auth token is bound to its user")

	expired, err := signPurposeToken(purposeReauth, purposeClaims{UserID: p.ID.String()}, -time.Second)
	require.NoError(t, err)
	assert.ErrorIs(t, f.lm.Unlink(p.ID, "google", expired), ErrReauthRequired)
}

func passwordUser(t *testing.T, f *authFixture, email string) *models.Parent {
	t.Helper()
	return f.store.addParent(&models.Parent{EmailAddress: email, Password: hashPassword(t, "rahasia123")})
}

func TestLoginMethods_Unlink_Google(t *testing.T) {
	f := newAuthFixture(t)
	p := passwordAndGoogleUser(t, f)
	tok := reauthToken(t, f, p.ID, "rahasia123")

	require.NoError(t, f.lm.Unlink(p.ID, "google", tok))

	methods, _ := f.lm.List(p.ID)
	require.Len(t, methods, 1)
	assert.Equal(t, "password", methods[0].Provider)
	assert.Equal(t, []sentMail{{"removed", "bunda@gmail.com", "google"}}, f.mail.sent)
}

func TestLoginMethods_Unlink_PasswordClearsHash(t *testing.T) {
	f := newAuthFixture(t)
	p := passwordAndGoogleUser(t, f)
	tok := reauthToken(t, f, p.ID, "rahasia123")

	require.NoError(t, f.lm.Unlink(p.ID, "password", tok))

	stored, _ := f.store.FindParent(p.ID)
	assert.False(t, stored.HasPassword())
}

func TestLoginMethods_Unlink_LastMethodRefused(t *testing.T) {
	f := newAuthFixture(t)
	p := passwordAndGoogleUser(t, f)
	tok := reauthToken(t, f, p.ID, "rahasia123")
	require.NoError(t, f.lm.Unlink(p.ID, "google", tok))

	assert.ErrorIs(t, f.lm.Unlink(p.ID, "password", tok), ErrLastLoginMethod)
}

func TestLoginMethods_Unlink_UnknownProvider(t *testing.T) {
	f := newAuthFixture(t)
	p := passwordAndGoogleUser(t, f)
	tok := reauthToken(t, f, p.ID, "rahasia123")

	assert.ErrorIs(t, f.lm.Unlink(p.ID, "facebook", tok), ErrLoginMethodNotFound)
}

func TestLoginMethods_LinkGoogle(t *testing.T) {
	f := newAuthFixture(t)
	p := f.store.addParent(&models.Parent{EmailAddress: "bunda@yahoo.com", Password: "hash"})
	f.googleUser("tok", "sub-new", "bunda@gmail.com")

	require.NoError(t, f.lm.LinkGoogle(ctx, p.ID, "tok", testMeta))

	ids, _ := f.store.ListIdentities(p.ID)
	require.Len(t, ids, 1)
	assert.Equal(t, models.LinkedViaSettings, ids[0].LinkedVia)
	assert.Equal(t, "bunda@gmail.com", ids[0].Email, "the Google email may differ from the account email")
	assert.Equal(t, []sentMail{{"added", "bunda@yahoo.com", "google"}}, f.mail.sent)

	assert.NoError(t, f.lm.LinkGoogle(ctx, p.ID, "tok", testMeta), "linking the same account again is a no-op")
}

func TestLoginMethods_LinkGoogle_Conflicts(t *testing.T) {
	f := newAuthFixture(t)
	googleOnlyUser(f)
	p := passwordAndGoogleUser(t, f)
	f.googleUser("tok-owner", "sub-ayah", "ayah@gmail.com")
	f.googleUser("tok-second", "sub-second", "kedua@gmail.com")

	assert.ErrorIs(t, f.lm.LinkGoogle(ctx, p.ID, "tok-owner", testMeta), ErrGoogleAccountInUse)
	assert.ErrorIs(t, f.lm.LinkGoogle(ctx, p.ID, "tok-second", testMeta), ErrGoogleAlreadyLinked)

	f.flags.on = false
	assert.ErrorIs(t, f.lm.LinkGoogle(ctx, p.ID, "tok-second", testMeta), ErrFeatureDisabled)
}

func TestLoginMethods_SetPassword_GoogleOnlyNeedsNoReauth(t *testing.T) {
	f := newAuthFixture(t)
	p := googleOnlyUser(f)

	require.NoError(t, f.lm.SetPassword(p.ID, "passwordbaru", ""))

	stored, _ := f.store.FindParent(p.ID)
	assert.True(t, models.CheckPassword(stored.Password, "passwordbaru"))
	methods, _ := f.lm.List(p.ID)
	require.Len(t, methods, 2)
	assert.Equal(t, "password", methods[0].Provider)
	assert.Equal(t, models.LinkedViaSettings, methods[0].LinkedVia)
	assert.Equal(t, []sentMail{{"added", "ayah@gmail.com", "password"}}, f.mail.sent)
}

func TestLoginMethods_SetPassword_ChangeNeedsReauth(t *testing.T) {
	f := newAuthFixture(t)
	p := passwordAndGoogleUser(t, f)

	assert.ErrorIs(t, f.lm.SetPassword(p.ID, "passwordbaru", ""), ErrReauthRequired)

	tok := reauthToken(t, f, p.ID, "rahasia123")
	require.NoError(t, f.lm.SetPassword(p.ID, "passwordbaru", tok))
	stored, _ := f.store.FindParent(p.ID)
	assert.True(t, models.CheckPassword(stored.Password, "passwordbaru"))
	assert.Empty(t, f.mail.sent, "changing a password is not a new method")
}

func TestLoginMethods_SetPassword_Validation(t *testing.T) {
	f := newAuthFixture(t)
	p := googleOnlyUser(f)
	var invalid *AuthInputError
	assert.True(t, errors.As(f.lm.SetPassword(p.ID, "pendek", ""), &invalid))
	long := make([]byte, 73)
	for i := range long {
		long[i] = 'a'
	}
	assert.True(t, errors.As(f.lm.SetPassword(p.ID, string(long), ""), &invalid))
}

func TestReauth_Password(t *testing.T) {
	f := newAuthFixture(t)
	p := passwordAndGoogleUser(t, f)

	_, err := f.lm.Reauth(ctx, p.ID, "salah", "", testMeta)
	assert.ErrorIs(t, err, ErrInvalidPassword)

	tok, err := f.lm.Reauth(ctx, p.ID, "rahasia123", "", testMeta)
	require.NoError(t, err)
	assert.NoError(t, f.lm.VerifyReauth(tok, p.ID))
	assert.Contains(t, f.events.results(), "password:wrong_password")
	assert.Contains(t, f.events.results(), "password:success")
}

// PRD R7.2: Google users must pick the same Google account again.
func TestReauth_Google_MustBeTheLinkedAccount(t *testing.T) {
	f := newAuthFixture(t)
	p := googleOnlyUser(f)
	f.googleUser("tok-same", "sub-ayah", "ayah@gmail.com")
	f.googleUser("tok-other", "sub-someone-else", "lain@gmail.com")

	_, err := f.lm.Reauth(ctx, p.ID, "", "tok-other", testMeta)
	assert.ErrorIs(t, err, ErrInvalidPassword)

	tok, err := f.lm.Reauth(ctx, p.ID, "", "tok-same", testMeta)
	require.NoError(t, err)
	assert.NoError(t, f.lm.VerifyReauth(tok, p.ID))
}

func TestReauth_LockedAfterFiveFailures(t *testing.T) {
	f := newAuthFixture(t)
	p := passwordAndGoogleUser(t, f)

	for i := 0; i < ReauthMaxFailures; i++ {
		_, err := f.lm.Reauth(ctx, p.ID, "salah", "", testMeta)
		require.ErrorIs(t, err, ErrInvalidPassword)
	}
	_, err := f.lm.Reauth(ctx, p.ID, "rahasia123", "", testMeta)
	assert.ErrorIs(t, err, ErrLoginLocked)
}

func TestReauth_RequiresACredential(t *testing.T) {
	f := newAuthFixture(t)
	p := passwordAndGoogleUser(t, f)
	_, err := f.lm.Reauth(ctx, p.ID, "", "", testMeta)
	var invalid *AuthInputError
	assert.True(t, errors.As(err, &invalid))
}

func TestRequireReauthForDeletion_FollowsFlag(t *testing.T) {
	f := newAuthFixture(t)
	p := passwordAndGoogleUser(t, f)

	f.flags.on = false
	assert.NoError(t, f.lm.RequireReauthForDeletion("", p.ID), "today's app can still delete")

	f.flags.on = true
	assert.ErrorIs(t, f.lm.RequireReauthForDeletion("", p.ID), ErrReauthRequired)
	assert.NoError(t, f.lm.RequireReauthForDeletion(reauthToken(t, f, p.ID, "rahasia123"), p.ID))
}

type recordingAudit struct {
	action, entityID string
	after            interface{}
}

func (r *recordingAudit) Record(_ *gorm.DB, _ uuid.UUID, action, _, entityID string, _, after interface{}) error {
	r.action, r.entityID, r.after = action, entityID, after
	return nil
}

func TestAdminUnlinkGoogle(t *testing.T) {
	f := newAuthFixture(t)
	audit := &recordingAudit{}
	lm := NewLoginMethodsService(f.google, f.store, f.flags, f.events, f.mail, audit, f.rdb)
	p := passwordAndGoogleUser(t, f)
	only := googleOnlyUser(f)

	var invalid *AuthInputError
	assert.True(t, errors.As(lm.AdminUnlinkGoogle(uuid.New(), p.ID, "  "), &invalid), "a reason is required")
	assert.ErrorIs(t, lm.AdminUnlinkGoogle(uuid.New(), only.ID, "minta dilepas"), ErrLastLoginMethod)

	require.NoError(t, lm.AdminUnlinkGoogle(uuid.New(), p.ID, "Pengguna kehilangan akses ke akun Google lama"))

	methods, _ := lm.List(p.ID)
	require.Len(t, methods, 1)
	assert.Equal(t, "login_method.unlink", audit.action)
	assert.Equal(t, p.ID.String(), audit.entityID)
	assert.Equal(t, map[string]string{"reason": "Pengguna kehilangan akses ke akun Google lama"}, audit.after)
	assert.Equal(t, []sentMail{{"removed", "bunda@gmail.com", "google"}}, f.mail.sent)
}

// ─── Forgot password (PRD R5) ────────────────────────────────────────────────

// A Google-only account gets a "sign in with Google" email, not a reset
// token. The SMTP send fails fast here, which proves the email was attempted
// and that no reset token was written (no DB expectations beyond the lookup).
func TestForgotPassword_GoogleOnlyAccount_SendsGuidanceNotToken(t *testing.T) {
	gormDB, mock := setupMockDB(t)
	svc := NewAuthService(gormDB, nil)
	useUnreachableSMTP(t)

	mock.ExpectQuery(regexp.QuoteMeta(`SELECT * FROM "parents" WHERE email_address = $1`)).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "name", "email_address", "password", "email_verified",
		}).AddRow(uuid.New(), "Ayah", "ayah@gmail.com", "", true))

	err := svc.ForgotPassword("ayah@gmail.com")

	assert.Error(t, err, "the guidance email was attempted (and failed against the unreachable SMTP)")
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestForgotPassword_PerEmailLimit(t *testing.T) {
	f := newAuthFixture(t)
	gormDB, mock := setupMockDB(t)
	svc := NewAuthService(gormDB, f.rdb)

	for i := 0; i < ForgotPasswordPerEmailLimit; i++ {
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT * FROM "parents" WHERE email_address = $1`)).
			WillReturnRows(sqlmock.NewRows([]string{"id"}))
		require.NoError(t, svc.ForgotPassword("Target@Example.com"))
	}
	// Over the limit: answered the same way, without touching the database.
	require.NoError(t, svc.ForgotPassword("target@example.com "))
	assert.NoError(t, mock.ExpectationsWereMet())
}
