package api_test

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"arunika_backend/models"
	"arunika_backend/services"
)

func setPremium(t *testing.T, env *Env, userID uuid.UUID, expires time.Time) {
	t.Helper()
	require.NoError(t, env.DB.Exec(`INSERT INTO user_subscriptions (user_id, status, expires_at)
		VALUES (?, 'premium', ?)
		ON CONFLICT (user_id) DO UPDATE SET status = 'premium', expires_at = EXCLUDED.expires_at`,
		userID, expires).Error)
}

func TestTanyaAlamAccess(t *testing.T) {
	env := NewAPIEnv(t)
	access := services.NewTanyaAlamAccess(env.DB, services.NewEntitlementService(env.DB))
	acc := env.Register(t)
	user := uuid.MustParse(acc.ID)

	// Not a subscriber: sent to the Premium screen, whatever the consent says.
	assert.ErrorIs(t, access.Check(user), services.ErrPurchaseRequired)

	// Subscriber who never saw the terms.
	setPremium(t, env, user, time.Now().Add(24*time.Hour))
	assert.ErrorIs(t, access.Check(user), services.ErrTanyaAlamConsentRequired)

	// Accepting the current terms opens access.
	require.NoError(t, access.Accept(user, services.TanyaAlamTermsVersion, "1.2.3.4", "test"))
	assert.NoError(t, access.Check(user))

	// A newer terms version asks again, only this account.
	var older models.UserConsent
	require.NoError(t, env.DB.Where("user_id = ? AND document = ?", user, models.ConsentDocTanyaAlam).First(&older).Error)
	require.NoError(t, env.DB.Model(&older).Update("version", "2020-01-01").Error)
	assert.ErrorIs(t, access.Check(user), services.ErrTanyaAlamConsentRequired)
	require.NoError(t, access.Accept(user, services.TanyaAlamTermsVersion, "", ""))
	assert.NoError(t, access.Check(user))

	// Premium lapses: access ends, the consent row stays.
	setPremium(t, env, user, time.Now().Add(-time.Hour))
	assert.ErrorIs(t, access.Check(user), services.ErrPurchaseRequired)
	ok, err := access.HasConsent(user)
	require.NoError(t, err)
	assert.True(t, ok)
}

func TestTanyaAlamAccess_RejectsEmptyVersion(t *testing.T) {
	env := NewAPIEnv(t)
	access := services.NewTanyaAlamAccess(env.DB, services.NewEntitlementService(env.DB))
	user := uuid.MustParse(env.Register(t).ID)
	assert.ErrorIs(t, access.Accept(user, "  ", "", ""), services.ErrTanyaAlamTermsVersion)
}

// The terms must never reach users who don't use Tanya Alam: accepting them
// changes nothing in the sign-up consent check, and the check does not ask
// anyone for them.
func TestTanyaAlamConsent_DoesNotAffectSignupConsent(t *testing.T) {
	env := NewAPIEnv(t)
	consent := services.NewConsentService(env.DB)
	access := services.NewTanyaAlamAccess(env.DB, services.NewEntitlementService(env.DB))
	user := uuid.MustParse(env.Register(t).ID)

	before, err := consent.IsRequired(user)
	require.NoError(t, err)
	require.NoError(t, access.Accept(user, services.TanyaAlamTermsVersion, "", ""))
	after, err := consent.IsRequired(user)
	require.NoError(t, err)
	assert.Equal(t, before, after)

	_, has := services.CurrentConsentVersions[models.ConsentDocTanyaAlam]
	assert.False(t, has, "TANYA_ALAM must not be a sign-up consent document")
}

func TestAccountDeletion_RemovesTanyaAlamData(t *testing.T) {
	env := NewAPIEnv(t)
	acc := env.Register(t)
	user := uuid.MustParse(acc.ID)
	child := uuid.MustParse(firstChild(t, env, acc))
	sp := liveSpecies(t, env.DB, "insect", "Insecta", "Kupu-kupu")

	journalEntry(t, env.DB, child, sp.ID)
	require.NoError(t, env.DB.Create(&models.NatureIdentification{
		ChildID: child, UserID: user, Band: models.BandHigh, Candidates: models.JSONB("[]"),
	}).Error)
	require.NoError(t, env.DB.Exec(`INSERT INTO nature_quota (child_id, day, used) VALUES (?, CURRENT_DATE, 3)`, child).Error)
	require.NoError(t, env.DB.Exec(`INSERT INTO nature_journal_saves (client_id, child_id, response) VALUES (?, ?, '{}')`, uuid.New(), child).Error)
	require.NoError(t, env.DB.Exec(`INSERT INTO nature_capture_refusals (child_id, reason) VALUES (?, 'face')`, child).Error)
	require.NoError(t, env.DB.Exec(`INSERT INTO child_badges (child_id, badge_id) SELECT ?, id FROM badges LIMIT 1`, child).Error)
	require.NoError(t, services.NewTanyaAlamAccess(env.DB, services.NewEntitlementService(env.DB)).
		Accept(user, services.TanyaAlamTermsVersion, "1.1.1.1", "ua"))

	require.NoError(t, services.NewAccountDeletionService(env.DB).DeleteAccount(user))

	for _, table := range []string{
		"nature_journal_entries", "nature_identifications", "nature_quota",
		"nature_journal_saves", "nature_capture_refusals", "child_badges",
	} {
		var n int64
		require.NoError(t, env.DB.Table(table).Where("child_id = ?", child).Count(&n).Error, table)
		assert.Zero(t, n, table)
	}
	var consents int64
	require.NoError(t, env.DB.Model(&models.UserConsent{}).Where("user_id = ?", user).Count(&consents).Error)
	assert.Zero(t, consents, "consent rows carry IP and user agent and go with the account")
	// The reviewed species library is not personal data and stays.
	var species int64
	require.NoError(t, env.DB.Model(&models.NatureSpecies{}).Where("id = ?", sp.ID).Count(&species).Error)
	assert.EqualValues(t, 1, species)
}
