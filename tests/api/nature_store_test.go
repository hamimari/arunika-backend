package api_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"arunika_backend/models"
	"arunika_backend/nature"
)

func TestNatureStoreReadsOnlyLiveContentAndSettings(t *testing.T) {
	env := NewAPIEnv(t)
	ctx := context.Background()
	st := &nature.DBStore{DB: env.DB}

	live := liveSpecies(t, env.DB, "flower", "Rosa testa", "Mawar")
	require.NoError(t, env.DB.Exec(`UPDATE nature_species SET gbif_key = 777 WHERE id = ?`, live.ID).Error)

	// A draft with a version must not serve content.
	draft := liveSpecies(t, env.DB, "insect", "Draftus", "Rahasia")
	require.NoError(t, env.DB.Exec(`UPDATE nature_species SET status = 'draft' WHERE id = ?`, draft.ID).Error)

	got, err := st.ByGBIF(ctx, 777)
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, live.ID, got.ID)
	assert.True(t, got.Live)
	assert.Equal(t, "flower", got.Group)

	byName, err := st.ByName(ctx, "rosa TESTA "+live.ScientificName[len("Rosa testa "):], "species")
	require.NoError(t, err)
	require.NotNil(t, byName, "name match ignores case")

	miss, err := st.ByGBIF(ctx, 999999)
	require.NoError(t, err)
	assert.Nil(t, miss)

	v, err := st.CurrentVersion(ctx, live.ID)
	require.NoError(t, err)
	require.NotNil(t, v)
	assert.Equal(t, "Mawar", v.ChildName)

	v, err = st.CurrentVersion(ctx, draft.ID)
	require.NoError(t, err)
	assert.Nil(t, v, "a draft has no servable version")

	// Look-alikes are symmetric.
	require.NoError(t, env.DB.Exec(`INSERT INTO nature_species_lookalikes (species_id, lookalike_id) VALUES (?, ?)`, live.ID, draft.ID).Error)
	l1, err := st.Lookalikes(ctx, live.ID)
	require.NoError(t, err)
	require.Len(t, l1, 1)
	assert.Equal(t, draft.ID, l1[0].ID)
	l2, err := st.Lookalikes(ctx, draft.ID)
	require.NoError(t, err)
	require.Len(t, l2, 1)
	assert.Equal(t, live.ID, l2[0].ID)

	// Seeded templates.
	tmpl, err := st.Template(ctx, "mushroom")
	require.NoError(t, err)
	require.NotNil(t, tmpl)
	assert.Equal(t, models.SafetyPoisonEat, tmpl.Safety)
	assert.True(t, tmpl.NeverSafe)
	none, err := st.Template(ctx, "nope")
	require.NoError(t, err)
	assert.Nil(t, none)

	// Seeded settings equal the defaults; an edited value is picked up.
	set, err := st.LoadSettings(ctx)
	require.NoError(t, err)
	assert.True(t, set.Enabled)
	assert.Equal(t, 30, set.DailyLimit)
	assert.Equal(t, nature.ProviderPlantNet, set.Routes[nature.RoutePlant].Primary)
	assert.InDelta(t, 0.7, set.ThresholdsFor("").THigh, 1e-9)
	require.NoError(t, env.DB.Exec(`UPDATE nature_settings SET value = '12' WHERE key = 'daily_limit'`).Error)
	require.NoError(t, env.DB.Exec(`UPDATE nature_settings SET value = '"garbage"' WHERE key = 'plantnet_guard'`).Error)
	set, err = st.LoadSettings(ctx)
	require.NoError(t, err)
	assert.Equal(t, 12, set.DailyLimit)
	assert.EqualValues(t, 450, set.PlantNetGuard, "a bad value keeps its default")

	// Calibration.
	cal, err := st.LoadCalibrations(ctx)
	require.NoError(t, err)
	assert.InDelta(t, 0.8, cal("plantnet").Apply(0.8), 1e-9, "no row means identity")
	require.NoError(t, env.DB.Exec(`INSERT INTO provider_calibrations (provider, group_code, curve)
		VALUES ('plantnet', '*', '[{"raw":0,"calibrated":0},{"raw":1,"calibrated":0.5}]')`).Error)
	cal, err = st.LoadCalibrations(ctx)
	require.NoError(t, err)
	assert.InDelta(t, 0.4, cal("plantnet").Apply(0.8), 1e-9)
}
