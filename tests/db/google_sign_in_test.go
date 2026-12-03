package db_test

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"arunika_backend/models"
	"arunika_backend/services"
	"arunika_backend/tests/fixtures"
)

func migrationFile(t *testing.T, prefix string) string {
	t.Helper()
	paths, err := fixtures.VersionedMigrationFiles()
	require.NoError(t, err)
	for _, p := range paths {
		if strings.HasPrefix(filepath.Base(p), prefix) {
			return p
		}
	}
	t.Fatalf("no migration %s", prefix)
	return ""
}

// V75 backfills one password identity per live account, copies the
// grandfathered verification flag, never sets email_verified_at, and is
// safe to re-run.
func TestMigrations_V75_BackfillsPasswordIdentities(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := fixtures.EmptyDB(t)
	paths, err := fixtures.VersionedMigrationFiles()
	require.NoError(t, err)
	v75 := migrationFile(t, "V75__")

	// Apply everything before V75, then create accounts as the old code did.
	for _, p := range paths {
		if p == v75 {
			break
		}
		require.NoError(t, fixtures.ApplyFile(ctx, db, p), filepath.Base(p))
	}
	_, err = db.ExecContext(ctx, `
		INSERT INTO parents (name, phone_number, email_address, password, city, email_verified, is_deleted) VALUES
		  ('Lama', '0811', 'Lama@Example.test', 'hash', 'Jakarta', true,  false),
		  ('Baru', '0812', 'baru@example.test', 'hash', 'Bandung', false, false),
		  ('Hapus', '',    'deleted-x@arunika.invalid', 'hash', '', false, true)`)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `
		INSERT INTO user_consents (user_id, document, version)
		SELECT id, 'TERMS', '2026-10-01' FROM parents WHERE email_address = 'baru@example.test'`)
	require.NoError(t, err)

	require.NoError(t, fixtures.ApplyFile(ctx, db, v75))
	require.NoError(t, fixtures.ApplyFile(ctx, db, v75), "V75 must be safely re-runnable")

	rows, err := db.QueryContext(ctx, `
		SELECT i.provider_subject, i.email_verified, i.linked_via, p.email_verified_at IS NULL
		  FROM user_identities i JOIN parents p ON p.id = i.user_id ORDER BY i.provider_subject`)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	type row struct {
		subject     string
		verified    bool
		linkedVia   string
		verifiedAtN bool
	}
	var got []row
	for rows.Next() {
		var r row
		require.NoError(t, rows.Scan(&r.subject, &r.verified, &r.linkedVia, &r.verifiedAtN))
		got = append(got, r)
	}
	assert.Equal(t, []row{
		{"baru@example.test", false, "migration", true},
		{"lama@example.test", true, "migration", true},
	}, got, "one row per live account, subject lower-cased, deleted accounts skipped")

	var channel string
	require.NoError(t, db.QueryRow(`SELECT channel FROM user_consents`).Scan(&channel))
	assert.Equal(t, "email_signup", channel, "existing consents are labelled email_signup")

	var flagOn bool
	require.NoError(t, db.QueryRow(`SELECT is_enabled FROM app_feature_flags WHERE key = 'google_login'`).Scan(&flagOn))
	assert.False(t, flagOn, "Google login ships switched off")
}

func TestUserConsent_ChannelIsConstrained(t *testing.T) {
	t.Parallel()
	db := fixtures.FreshDB(t)
	user := fixtures.NewUser(t, db)

	require.NoError(t, db.Create(&models.UserConsent{UserID: user.ID, Document: "TERMS",
		Version: "2026-10-01", Channel: models.ConsentChannelGoogleSignup}).Error)
	err := db.Create(&models.UserConsent{UserID: user.ID, Document: "TERMS",
		Version: "2026-10-01", Channel: "carrier_pigeon"}).Error
	assert.Error(t, err)
}

func googleAccount(sub, email string) *models.Parent {
	now := time.Now()
	return &models.Parent{
		Name:            "Rahma",
		EmailAddress:    email,
		EmailVerified:   true,
		EmailVerifiedAt: &now,
		Children:        []models.Children{{Name: "Hamiz", Gender: "M", DateOfBirth: now.AddDate(-4, 0, 0)}},
		Consents: []models.UserConsent{
			{Document: "TERMS", Version: "2026-10-01", Channel: models.ConsentChannelGoogleSignup},
			{Document: "PRIVACY", Version: "2026-10-01", Channel: models.ConsentChannelGoogleSignup},
			{Document: "PARENTAL", Version: "2026-10-01", Channel: models.ConsentChannelGoogleSignup},
		},
		Identities: []models.UserIdentity{{Provider: "google", ProviderSubject: sub, Email: email,
			EmailVerified: true, LinkedVia: models.LinkedViaSignup}},
	}
}

func TestIdentityStore_CreateAccount_WritesEverythingTogether(t *testing.T) {
	t.Parallel()
	db := fixtures.FreshDB(t)
	store := services.NewIdentityStore(db)

	p := googleAccount("sub-1", "rahma@gmail.com")
	require.NoError(t, store.CreateAccount(p))

	var stored models.Parent
	require.NoError(t, db.Preload("Children").Preload("Consents").Preload("Identities").First(&stored, "id = ?", p.ID).Error)
	assert.False(t, stored.HasPassword())
	assert.NotNil(t, stored.EmailVerifiedAt)
	assert.Len(t, stored.Children, 1)
	assert.Len(t, stored.Consents, 3)
	require.Len(t, stored.Identities, 1)
	assert.Equal(t, "sub-1", stored.Identities[0].ProviderSubject)
	assert.Equal(t, "google_signup", stored.Consents[0].Channel)
}

func TestIdentityStore_CreateAccount_Conflicts(t *testing.T) {
	t.Parallel()
	db := fixtures.FreshDB(t)
	store := services.NewIdentityStore(db)
	require.NoError(t, store.CreateAccount(googleAccount("sub-1", "rahma@gmail.com")))
	fixtures.NewUser(t, db, fixtures.WithEmail("Email.User@Example.test"))

	assert.ErrorIs(t, store.CreateAccount(googleAccount("sub-1", "lain@gmail.com")), services.ErrIdentityConflict,
		"same Google account")
	assert.ErrorIs(t, store.CreateAccount(googleAccount("sub-2", "RAHMA@gmail.com")), services.ErrIdentityConflict,
		"same email, different case")
	assert.ErrorIs(t, store.CreateAccount(googleAccount("sub-3", "email.user@example.test")), services.ErrIdentityConflict,
		"email of a password account")

	var parents int64
	db.Model(&models.Parent{}).Where("lower(email_address) LIKE '%gmail.com'").Count(&parents)
	assert.EqualValues(t, 1, parents, "a failed create leaves nothing behind")
}

func TestIdentityStore_LookupsAndLinking(t *testing.T) {
	t.Parallel()
	db := fixtures.FreshDB(t)
	store := services.NewIdentityStore(db)
	user := fixtures.NewUser(t, db, fixtures.WithEmail("Bunda@Example.test"))
	fixtures.NewUser(t, db, fixtures.WithEmail("gone@example.test"), fixtures.Deleted())

	found, err := store.FindParentByEmail("bunda@example.TEST")
	require.NoError(t, err)
	require.NotNil(t, found)
	assert.Equal(t, user.ID, found.ID)
	assert.Nil(t, found.EmailVerifiedAt, "fixture accounts are grandfathered, never proven")

	gone, err := store.FindParentByEmail("gone@example.test")
	require.NoError(t, err)
	assert.Nil(t, gone, "deleted accounts never match")

	none, err := store.FindIdentity("google", "nope")
	require.NoError(t, err)
	assert.Nil(t, none)

	require.NoError(t, store.LinkWithProof(&models.UserIdentity{UserID: user.ID, Provider: "google",
		ProviderSubject: "sub-9", Email: "bunda@gmail.com", EmailVerified: true,
		LinkedVia: models.LinkedViaPasswordConfirm}, time.Now()))
	linked, err := store.FindParent(user.ID)
	require.NoError(t, err)
	assert.NotNil(t, linked.EmailVerifiedAt)

	other := fixtures.NewUser(t, db)
	err = store.CreateIdentity(&models.UserIdentity{UserID: other.ID, Provider: "google",
		ProviderSubject: "sub-9", LinkedVia: models.LinkedViaSettings})
	assert.ErrorIs(t, err, services.ErrIdentityConflict, "a Google account links to one user only")
	err = store.CreateIdentity(&models.UserIdentity{UserID: user.ID, Provider: "google",
		ProviderSubject: "sub-10", LinkedVia: models.LinkedViaSettings})
	assert.ErrorIs(t, err, services.ErrIdentityConflict, "a user has at most one Google account")
}

func TestIdentityStore_PasswordLifecycle(t *testing.T) {
	t.Parallel()
	db := fixtures.FreshDB(t)
	store := services.NewIdentityStore(db)
	p := googleAccount("sub-pw", "ayah@gmail.com")
	require.NoError(t, store.CreateAccount(p))

	identity := func() *models.UserIdentity {
		return &models.UserIdentity{UserID: p.ID, Provider: "password", ProviderSubject: "ayah@gmail.com",
			Email: "ayah@gmail.com", EmailVerified: true, LinkedVia: models.LinkedViaSettings}
	}
	require.NoError(t, store.SetPassword(p.ID, "hash-1", identity()))
	require.NoError(t, store.SetPassword(p.ID, "hash-2", identity()), "changing it again upserts")

	ids, err := store.ListIdentities(p.ID)
	require.NoError(t, err)
	assert.Len(t, ids, 2)
	stored, _ := store.FindParent(p.ID)
	assert.Equal(t, "hash-2", stored.Password)

	audited := false
	require.NoError(t, store.DeleteIdentity(p.ID, "password", func(tx *gorm.DB) error {
		audited = tx != nil
		return nil
	}))
	assert.True(t, audited, "the audit hook runs inside the transaction")
	stored, _ = store.FindParent(p.ID)
	assert.False(t, stored.HasPassword(), "removing the password method clears the hash")
	ids, _ = store.ListIdentities(p.ID)
	assert.Len(t, ids, 1)
}

func TestAccountDeletion_RemovesIdentitiesAndAnonymisesHistory(t *testing.T) {
	t.Parallel()
	db := fixtures.FreshDB(t)
	store := services.NewIdentityStore(db)
	events := services.NewAuthEventService(db)
	p := googleAccount("sub-del", "hapus@gmail.com")
	require.NoError(t, store.CreateAccount(p))
	events.Record(services.AuthEventInput{UserID: &p.ID, Provider: "google", Result: models.AuthResultSuccess})

	require.NoError(t, services.NewAccountDeletionService(db).DeleteAccount(p.ID))

	found, err := store.FindIdentity("google", "sub-del")
	require.NoError(t, err)
	assert.Nil(t, found, "the Google account can sign up afresh")
	var linked, orphaned int64
	db.Model(&models.AuthEvent{}).Where("user_id = ?", p.ID).Count(&linked)
	db.Model(&models.AuthEvent{}).Where("user_id IS NULL").Count(&orphaned)
	assert.Zero(t, linked)
	assert.EqualValues(t, 1, orphaned, "history is kept for its retention window, anonymised")
	var consents int64
	db.Model(&models.UserConsent{}).Where("user_id = ?", p.ID).Count(&consents)
	assert.Zero(t, consents)
}

func TestAuthEvents_RecordResolveTouchAndPrune(t *testing.T) {
	t.Parallel()
	db := fixtures.FreshDB(t)
	events := services.NewAuthEventService(db)
	user := fixtures.NewUser(t, db)
	require.NoError(t, db.Create(&models.UserIdentity{UserID: user.ID, Provider: "password",
		ProviderSubject: strings.ToLower(user.EmailAddress), LinkedVia: models.LinkedViaMigration}).Error)

	events.Record(services.AuthEventInput{Email: user.EmailAddress, Provider: "password",
		Result: models.AuthResultWrongPassword, IP: "10.0.0.1", UserAgent: "Arunika/2.0"})
	events.Record(services.AuthEventInput{UserID: &user.ID, Provider: "password",
		Result: models.AuthResultSuccess, IP: "10.0.0.1"})
	events.Record(services.AuthEventInput{Email: "nobody@example.test", Provider: "password",
		Result: models.AuthResultWrongPassword})

	list, err := events.ListForUser(user.ID, 0)
	require.NoError(t, err)
	require.Len(t, list, 2, "a failed login is attributed to the account by email")
	assert.NotEqual(t, "10.0.0.1", list[0].IPHash)
	assert.Len(t, list[0].IPHash, 64)

	var identity models.UserIdentity
	require.NoError(t, db.First(&identity, "user_id = ?", user.ID).Error)
	assert.NotNil(t, identity.LastUsedAt, "a successful sign-in stamps last used")

	require.NoError(t, db.Model(&models.AuthEvent{}).Where("user_id = ?", user.ID).
		Update("created_at", time.Now().Add(-91*24*time.Hour)).Error)
	n, err := events.Prune()
	require.NoError(t, err)
	assert.EqualValues(t, 2, n)
}

func TestMarkEmailVerified_StampsProof(t *testing.T) {
	t.Parallel()
	db := fixtures.FreshDB(t)
	user := fixtures.NewUser(t, db, fixtures.WithEmailVerified(false))

	require.NoError(t, models.MarkEmailVerified(db, user.ID))

	var stored models.Parent
	require.NoError(t, db.First(&stored, "id = ?", user.ID).Error)
	assert.True(t, stored.EmailVerified)
	assert.NotNil(t, stored.EmailVerifiedAt)
}

// Changing the account email must drop its proven status; otherwise an
// account could adopt someone's unused address and capture their later
// Google sign-in through automatic linking.
func TestUpdateUser_EmailChangeResetsVerification(t *testing.T) {
	t.Parallel()
	db := fixtures.FreshDB(t)
	user := fixtures.NewUser(t, db)
	require.NoError(t, models.MarkEmailVerified(db, user.ID))
	require.NoError(t, db.Create(&models.UserIdentity{UserID: user.ID, Provider: "password",
		ProviderSubject: strings.ToLower(user.EmailAddress), Email: user.EmailAddress,
		EmailVerified: true, LinkedVia: models.LinkedViaMigration}).Error)
	svc := services.NewUserService(db)

	// Same address, different case: still proven.
	_, err := svc.UpdateUser(&models.Parent{BaseModel: models.BaseModel{ID: user.ID}, Name: "Same",
		EmailAddress: strings.ToUpper(user.EmailAddress)})
	require.NoError(t, err)
	var stored models.Parent
	require.NoError(t, db.First(&stored, "id = ?", user.ID).Error)
	assert.NotNil(t, stored.EmailVerifiedAt)

	_, err = svc.UpdateUser(&models.Parent{BaseModel: models.BaseModel{ID: user.ID}, Name: "Changed",
		EmailAddress: "Someone.Else@Example.test"})
	require.NoError(t, err)
	var changed models.Parent // fresh struct: GORM does not reset pointers on reuse
	require.NoError(t, db.First(&changed, "id = ?", user.ID).Error)
	assert.False(t, changed.EmailVerified)
	assert.Nil(t, changed.EmailVerifiedAt)
	var identity models.UserIdentity
	require.NoError(t, db.First(&identity, "user_id = ? AND provider = 'password'", user.ID).Error)
	assert.Equal(t, "someone.else@example.test", identity.ProviderSubject)
	assert.False(t, identity.EmailVerified)
}
