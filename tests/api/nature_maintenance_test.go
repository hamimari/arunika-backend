package api_test

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"arunika_backend/models"
	"arunika_backend/nature"
)

func mediaFile(key string) string {
	return filepath.Join(os.Getenv("MEDIA_LOCAL_DIR"), filepath.FromSlash(key))
}

func TestNaturePhotosAreDeletedAfterAnswerAndByThePurgeJob(t *testing.T) {
	c := newNatureCase(t, true, true)
	c.bio.set([]nature.Candidate{cand(nature.ProviderBioCLIP, 0, "Unknownus", 0.9, nature.Lineage{Class: "Insecta"})}, nil)

	// Answered: object and tracking row are gone at once.
	key := c.upload(t)
	_, err := os.Stat(mediaFile(key))
	require.NoError(t, err, "the upload exists before identify")
	require.Equal(t, http.StatusOK, c.env.POST(c.path("/identify"), c.acc.Token, map[string]interface{}{"photo_key": key, "group_hint": "insect"}).Code)
	_, err = os.Stat(mediaFile(key))
	assert.True(t, os.IsNotExist(err), "deleted once answered")
	var tracked int
	require.NoError(t, c.env.DB.Raw(`SELECT COUNT(*) FROM nature_uploads WHERE photo_key = ?`, key).Scan(&tracked).Error)
	assert.Zero(t, tracked)

	// Never identified, and kept for a retry: both stay until 24 h, then the job removes them.
	orphan := c.upload(t)
	c.bio.set(nil, nature.ErrProviderUnavailable)
	kept := c.upload(t)
	require.Equal(t, http.StatusOK, c.env.POST(c.path("/identify"), c.acc.Token, map[string]interface{}{"photo_key": kept, "group_hint": "insect"}).Code)
	n, err := c.env.Nature().PurgeExpiredPhotos(context.Background())
	require.NoError(t, err)
	assert.Zero(t, n, "nothing is older than 24 hours yet")
	for _, k := range []string{orphan, kept} {
		_, err = os.Stat(mediaFile(k))
		require.NoError(t, err)
	}

	require.NoError(t, c.env.DB.Exec(`UPDATE nature_uploads SET created_at = NOW() - INTERVAL '25 hours'`).Error)
	n, err = c.env.Nature().PurgeExpiredPhotos(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 2, n)
	for _, k := range []string{orphan, kept} {
		_, err = os.Stat(mediaFile(k))
		assert.True(t, os.IsNotExist(err), k)
	}
	var withKey int
	require.NoError(t, c.env.DB.Raw(`SELECT COUNT(*) FROM nature_identifications WHERE photo_key IS NOT NULL`).Scan(&withKey).Error)
	assert.Zero(t, withKey, "the kept photo's key is cleared")
}

func TestNaturePurgeStillFindsPhotosAfterAccountDeletion(t *testing.T) {
	c := newNatureCase(t, true, true)
	key := c.upload(t)
	require.NoError(t, c.env.DB.Exec(`DELETE FROM children WHERE id = ?`, c.child).Error)
	require.NoError(t, c.env.DB.Exec(`UPDATE nature_uploads SET created_at = NOW() - INTERVAL '25 hours'`).Error)
	n, err := c.env.Nature().PurgeExpiredPhotos(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 1, n, "no foreign key hides the object from the job")
	_, err = os.Stat(mediaFile(key))
	assert.True(t, os.IsNotExist(err))
}

func TestNatureOldCandidateListsAreReduced(t *testing.T) {
	c := newNatureCase(t, true, true)
	c.bio.set([]nature.Candidate{cand(nature.ProviderBioCLIP, 0, "Unknownus", 0.9, nature.Lineage{Class: "Insecta"})}, nil)
	fresh := c.identify(t, "insect").Data()["identification_id"].(string)
	old := c.identify(t, "insect").Data()["identification_id"].(string)
	require.NoError(t, c.env.DB.Exec(`UPDATE nature_identifications SET created_at = NOW() - INTERVAL '91 days' WHERE id = ?`, old).Error)

	n, err := c.env.Nature().ReduceOldCandidates()
	require.NoError(t, err)
	assert.EqualValues(t, 1, n)
	var rows []models.NatureIdentification
	require.NoError(t, c.env.DB.Find(&rows).Error)
	for _, r := range rows {
		if r.ID.String() == old {
			assert.JSONEq(t, `[]`, string(r.Candidates))
			assert.Equal(t, "high", r.Band, "what the quality page needs stays")
		}
		if r.ID.String() == fresh {
			assert.NotEqual(t, `[]`, string(r.Candidates))
		}
	}
}

func TestNatureCostAlertSendsOncePerDay(t *testing.T) {
	c := newNatureCase(t, true, true)
	require.NoError(t, c.env.DB.Exec(`INSERT INTO admin_users (email, password_hash, role) VALUES ('ops@example.test', 'x', 'admin')`).Error)
	var sent []string
	send := func(to, subject, body string) error { sent = append(sent, to); return nil }

	yesterday := time.Now().In(time.FixedZone("WIB", 7*3600)).AddDate(0, 0, -1)
	noon := time.Date(yesterday.Year(), yesterday.Month(), yesterday.Day(), 12, 0, 0, 0, time.FixedZone("WIB", 7*3600))
	insert := func(cost float64) {
		require.NoError(t, c.env.DB.Exec(`INSERT INTO nature_identifications (child_id, user_id, band, cost_eur, created_at) VALUES (?, ?, 'high', ?, ?)`,
			c.child, c.acc.ID, cost, noon).Error)
	}

	insert(3)
	ok, err := c.env.Nature().CostAlert(context.Background(), send)
	require.NoError(t, err)
	assert.False(t, ok, "€3 is under the €5 default")

	insert(3)
	ok, err = c.env.Nature().CostAlert(context.Background(), send)
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, []string{"ops@example.test"}, sent)

	ok, err = c.env.Nature().CostAlert(context.Background(), send)
	require.NoError(t, err)
	assert.False(t, ok, "already alerted for that day")
	assert.Len(t, sent, 1)
}
