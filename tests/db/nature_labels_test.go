package db_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"arunika_backend/nature"
	"arunika_backend/tests/fixtures"
)

// The label set nature-clip classifies against is built from the live library:
// a draft species is not in it, and a never-safe group arrives with the lineage
// its safety rule keys on.
func TestLabelSet_BuiltFromLiveLibrary(t *testing.T) {
	db := fixtures.FreshDB(t)
	nature.ResetLabelCacheForTest()
	store := &nature.DBStore{DB: db}
	ctx := context.Background()

	require.NoError(t, db.Exec(`INSERT INTO nature_species (scientific_name, rank, group_code, gbif_key, safety_level, status)
		VALUES ('Rosa canina', 'species', 'flower', 3010441, 'ok', 'live'),
		       ('Amanita muscaria', 'species', 'mushroom', NULL, 'poison_eat', 'live'),
		       ('Draftus draftus', 'species', 'insect', NULL, 'care', 'draft')`).Error)

	set, err := store.LabelSet(ctx, nature.RoutePlant)
	require.NoError(t, err)
	require.NotEmpty(t, set.Version)

	byKey := map[string]nature.Label{}
	for _, l := range set.Labels {
		byKey[l.Key] = l
	}
	rose, ok := byKey["gbif:3010441"]
	require.True(t, ok, "a live species with a GBIF key is keyed by it")
	assert.Equal(t, "Plantae", rose.Kingdom)
	assert.Equal(t, "Rosa", rose.Genus)
	assert.Contains(t, rose.Prompt, "Rosa canina")

	fungus, ok := byKey["Amanita muscaria"]
	require.True(t, ok, "a live species without a GBIF key is keyed by name")
	assert.Equal(t, "Fungi", fungus.Kingdom, "the never-safe rule keys on this")

	assert.NotContains(t, byKey, "Draftus draftus", "a draft is never classified against")

	// Group prompts are always there, so a photo of something unwritten lands
	// on its group and gets the reviewed group template.
	assert.Contains(t, byKey, "group:mushroom")
	assert.Contains(t, byKey, "group:insect")
	assert.Equal(t, "Insecta", byKey["group:insect"].Class)

	// The version follows the live set: approving another species changes it.
	before := set.Version
	require.NoError(t, db.Exec(`INSERT INTO nature_species (scientific_name, rank, group_code, safety_level, status)
		VALUES ('Nerium oleander', 'species', 'plant', 'poison_eat', 'live')`).Error)
	after, err := store.LabelSet(ctx, nature.RoutePlant)
	require.NoError(t, err)
	assert.NotEqual(t, before, after.Version)
	assert.Len(t, after.Labels, len(set.Labels)+1)

	// Same library, same version: the set is not rebuilt per photo.
	again, err := store.LabelSet(ctx, nature.RouteUnknown)
	require.NoError(t, err)
	assert.Equal(t, after.Version, again.Version)
}
