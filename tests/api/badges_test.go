package api_test

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"arunika_backend/models"
	"arunika_backend/services"
)

func TestBadges_EvaluateAwardsOnceAndOnlyWhenMet(t *testing.T) {
	env := NewAPIEnv(t)
	acc := env.Register(t)
	child := uuid.MustParse(firstChild(t, env, acc))
	svc := services.NewBadgeService(env.DB)

	eval := func() []models.Badge {
		var out []models.Badge
		require.NoError(t, env.DB.Transaction(func(tx *gorm.DB) error {
			var err error
			out, err = svc.Evaluate(tx, child, "nature")
			return err
		}))
		return out
	}

	for i := 0; i < 9; i++ {
		sp := liveSpecies(t, env.DB, "insect", "Insecta", "Serangga")
		journalEntry(t, env.DB, child, sp.ID)
	}
	assert.Empty(t, eval(), "nine insects is not enough")

	sp := liveSpecies(t, env.DB, "insect", "Insecta", "Serangga")
	journalEntry(t, env.DB, child, sp.ID)
	got := eval()
	require.Len(t, got, 1)
	assert.Equal(t, "nature_insect_10", got[0].Code)

	assert.Empty(t, eval(), "a badge is reported as new only once")
	earned, err := svc.BadgesOf(child, "nature")
	require.NoError(t, err)
	assert.Len(t, earned, 1)
}

func TestBadges_InactiveAndOtherChildrenAndCardFinds(t *testing.T) {
	env := NewAPIEnv(t)
	acc := env.Register(t)
	child := uuid.MustParse(firstChild(t, env, acc))
	svc := services.NewBadgeService(env.DB)
	eval := func(c uuid.UUID) []models.Badge {
		var out []models.Badge
		require.NoError(t, env.DB.Transaction(func(tx *gorm.DB) error {
			var err error
			out, err = svc.Evaluate(tx, c, "nature")
			return err
		}))
		return out
	}

	require.NoError(t, env.DB.Model(&models.Badge{}).Where("code = ?", "nature_bird_5").Update("active", false).Error)
	for i := 0; i < 5; i++ {
		journalEntry(t, env.DB, child, liveSpecies(t, env.DB, "bird", "Aves", "Burung").ID)
	}
	assert.Empty(t, eval(child), "inactive badge is not awarded")

	// Card finds: three finds earn "Kartu Nyata".
	for i := 0; i < 3; i++ {
		var cardID uuid.UUID
		require.NoError(t, env.DB.Raw(`INSERT INTO ar_cards (title, type, file_url, short_code)
			VALUES ('Kartu', 'animal', 'x', ?) RETURNING id`, uuid.NewString()[:8]).Row().Scan(&cardID))
		require.NoError(t, env.DB.Create(&models.ChildCardFind{ChildID: child, ARCardID: cardID}).Error)
	}
	got := eval(child)
	require.Len(t, got, 1)
	assert.Equal(t, "nature_cards_3", got[0].Code)

	other := uuid.MustParse(firstChild(t, env, env.Register(t)))
	assert.Empty(t, eval(other), "another child's finds do not count")
}
