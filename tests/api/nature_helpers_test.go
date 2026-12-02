package api_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"arunika_backend/models"
	"arunika_backend/tests/fixtures"
)

// liveSpecies inserts a live species of group with one version.
func liveSpecies(t *testing.T, db *gorm.DB, group, scientific, childName string) *models.NatureSpecies {
	t.Helper()
	sp := models.NatureSpecies{
		ScientificName: fmt.Sprintf("%s %d", scientific, fixtures.NextSeq()),
		Rank:           "species",
		GroupCode:      group,
		SafetyLevel:    models.SafetyOK,
		Status:         models.SpeciesLive,
	}
	require.NoError(t, db.Create(&sp).Error)
	v := models.NatureSpeciesVersion{SpeciesID: sp.ID, Version: 1, ChildName: childName}
	require.NoError(t, db.Create(&v).Error)
	require.NoError(t, db.Model(&sp).Update("current_version_id", v.ID).Error)
	sp.CurrentVersionID = &v.ID
	return &sp
}

func journalEntry(t *testing.T, db *gorm.DB, child, species uuid.UUID) {
	t.Helper()
	require.NoError(t, db.Create(&models.NatureJournalEntry{
		ChildID: child, SpeciesID: species, FirstFoundAt: time.Now(), LastFoundAt: time.Now(),
	}).Error)
}
