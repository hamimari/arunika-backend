package api_test

import (
	"net/http"
	"testing"
	"time"

	"arunika_backend/models"
	"arunika_backend/services"
	"arunika_backend/tests/fixtures"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func playEvent(feature, device, kind string, ago time.Duration, seconds int) map[string]interface{} {
	return map[string]interface{}{
		"id": uuid.NewString(), "device_id": device, "device_kind": kind, "feature": feature,
		"kind": "session", "started_at": time.Now().Add(-ago).Format(time.RFC3339), "duration_s": seconds,
	}
}

// bhCheck seeds one right Berburu Huruf check just now.
func seedCheck(t *testing.T, env *Env, child string, wordID int64, built, reported bool) {
	t.Helper()
	require.NoError(t, env.DB.Create(&models.BhCheck{
		ID: uuid.New(), ChildID: uuid.MustParse(child), Letter: "B", Level: 1, Source: "device",
		WordID: &wordID, Outcome: "right", Built: built, Reported: reported,
	}).Error)
}

func wordID(t *testing.T, env *Env, word string) int64 {
	t.Helper()
	var w models.BhWord
	require.NoError(t, env.DB.Where("word = ?", word).First(&w).Error)
	return w.ID
}

func TestReport_IngestIsIdempotentAndOwned(t *testing.T) {
	env := NewAPIEnv(t)
	user, other := env.Register(t), env.Register(t)
	child := firstChild(t, env, user)
	device := uuid.NewString()
	events := []map[string]interface{}{
		playEvent("angka", device, "phone", time.Minute, 420),
		playEvent("huruf", device, "phone", 72*time.Hour, 60),
		playEvent("angka", device, "phone", time.Minute, 5000),
	}
	path := "/children/" + child + "/play-events"

	res := env.POST(path, user.Token, map[string]interface{}{"events": events})
	require.Equal(t, http.StatusOK, res.Code, string(res.Body))
	assert.EqualValues(t, 2, res.Data()["accepted"])
	assert.Len(t, res.Data()["rejected"], 1)

	first := env.GET("/children/"+child+"/report", user.Token).Data()
	res = env.POST(path, user.Token, map[string]interface{}{"events": []interface{}{events[1], events[0]}})
	assert.EqualValues(t, 2, res.Data()["duplicates"])
	assert.EqualValues(t, 0, res.Data()["accepted"])
	again := env.GET("/children/"+child+"/report", user.Token).Data()
	delete(first, "generated_at")
	delete(again, "generated_at")
	assert.Equal(t, first, again, "replays change nothing")

	assert.Equal(t, http.StatusNotFound, env.POST(path, other.Token, map[string]interface{}{"events": events}).Code)
	assert.Equal(t, http.StatusNotFound, env.GET("/children/"+child+"/report", other.Token).Code)
	assert.Equal(t, http.StatusBadRequest, env.POST(path, user.Token, map[string]interface{}{"events": []interface{}{}}).Code)

	res = env.GET("/children/"+child+"/report?week=2020-W01", user.Token)
	assert.Equal(t, http.StatusBadRequest, res.Code)
	assert.Contains(t, string(res.Body), "INVALID_WEEK")
}

func TestReport_ParityPremiumCutAndSummary(t *testing.T) {
	env := NewAPIEnv(t)
	user := env.Register(t)
	child := firstChild(t, env, user)
	base := "/children/" + child + "/report"

	empty := env.GET(base, user.Token)
	require.Equal(t, http.StatusOK, empty.Code, string(empty.Body))
	assert.Empty(t, empty.Data()["features"])
	assert.Equal(t, false, empty.Data()["weekly"].(map[string]interface{})["has_activity"])

	bola := wordID(t, env, "bola")
	seedCheck(t, env, child, bola, true, false)
	seedCheck(t, env, child, bola, false, false)
	seedCheck(t, env, child, bola, false, false)
	seedCheck(t, env, child, wordID(t, env, "buku"), false, true)
	require.Equal(t, http.StatusOK, env.POST("/children/"+child+"/play-events", user.Token, map[string]interface{}{
		"events": []interface{}{
			playEvent("berburu_huruf", uuid.NewString(), "tablet", time.Second, 1560),
			playEvent("angka", uuid.NewString(), "phone", time.Second, 960),
		},
	}).Code)

	// Free: Premium keys are absent.
	free := env.GET(base, user.Token).Data()
	for _, f := range free["features"].([]interface{}) {
		card := f.(map[string]interface{})
		assert.Nil(t, card["tip"])
		assert.Equal(t, true, card["tip_locked"])
	}
	huruf := env.GET(base+"/huruf", user.Token).Data()
	for _, key := range []string{"window", "mastery", "goals", "tip"} {
		assert.NotContains(t, huruf, key)
	}
	angka := env.GET(base+"/angka", user.Token).Data()
	for _, key := range []string{"per_count", "weak_counts", "per_method", "digits", "tip"} {
		assert.NotContains(t, angka, key)
	}
	old := env.GET("/children/"+child+"/angka/report", user.Token).Data()
	assert.Equal(t, false, old["full"])
	assert.Empty(t, old["per_count"])

	fixtures.NewSubscription(t, env.DB, parentOf(t, env, user))
	weekly := env.GET(base, user.Token).Data()
	numbers := weekly["weekly"].(map[string]interface{})
	assert.EqualValues(t, 42, numbers["minutes"])
	assert.EqualValues(t, 1, numbers["found"], "the reported check is ignored")
	assert.Equal(t, "berburu_huruf", numbers["favourite"])
	huruf = env.GET(base+"/huruf", user.Token).Data()
	assert.EqualValues(t, numbers["found"], huruf["totals"].(map[string]interface{})["found"])
	assert.NotNil(t, huruf["tip"])
	require.Len(t, huruf["mastery"], 26)
	strong := 0
	for _, m := range huruf["mastery"].([]interface{}) {
		if m.(map[string]interface{})["state"] == "strong" {
			strong++
		}
	}
	card := weekly["features"].([]interface{})[0].(map[string]interface{})
	assert.EqualValues(t, strong, card["strong_letters"])
	assert.NotNil(t, card["tip"])
	angka = env.GET(base+"/angka", user.Token).Data()
	for _, key := range []string{"per_count", "weak_counts", "per_method", "digits", "tip"} {
		assert.Contains(t, angka, key)
	}
	assert.Len(t, angka["digits"], 10)
	oldBh := env.GET("/children/"+child+"/bh/report", user.Token).Data()
	assert.EqualValues(t, numbers["found"], oldBh["found"])

	// The Sunday summary says the same numbers, once.
	rdb := redis.NewClient(&redis.Options{Addr: env.Redis.Addr()})
	notif := services.NewNotificationService(env.DB)
	flags := services.NewFeatureFlagService(env.DB)
	ent := services.NewEntitlementService(env.DB)
	svc := services.NewReportService(env.DB, rdb, ent, services.NewBhService(env.DB, rdb, nil, ent, nil), flags, notif)
	week, err := services.ParseReportWeek("", time.Now())
	require.NoError(t, err)
	sunday := week.To.Add(-5*time.Hour + 5*time.Minute)

	sent, _, _, err := svc.RunSummary(sunday)
	require.NoError(t, err)
	assert.Zero(t, sent, "flag off")
	_, err = flags.SetEnabled("report_v1", true)
	require.NoError(t, err)
	sent, _, _, err = svc.RunSummary(sunday)
	require.NoError(t, err)
	assert.Equal(t, 1, sent)
	sent, skipped, _, err := svc.RunSummary(sunday)
	require.NoError(t, err)
	assert.Zero(t, sent+skipped)
	var rows []models.Notification
	require.NoError(t, env.DB.Where("user_id = ? AND type = ?", user.ID, "weekly_summary").Find(&rows).Error)
	require.Len(t, rows, 1)
	assert.Equal(t, "Budi main 42 menit minggu ini dan menemukan 1 benda.", rows[0].Body)
}

func TestReport_PreferencesAdminAndDeletion(t *testing.T) {
	env := NewAPIEnv(t)
	_, admin := adminSession(t, env)
	user := env.Register(t)
	child := firstChild(t, env, user)

	assert.Equal(t, true, env.GET("/notifications/preferences", user.Token).Data()["weekly_summary"])
	res := env.PATCH("/notifications/preferences", user.Token, map[string]interface{}{"weekly_summary": false})
	require.Equal(t, http.StatusOK, res.Code, string(res.Body))
	assert.Equal(t, false, env.GET("/notifications/preferences", user.Token).Data()["weekly_summary"])
	assert.Equal(t, http.StatusBadRequest, env.PATCH("/notifications/preferences", user.Token, map[string]interface{}{}).Code)

	tips := env.GET("/admin/report/tips", admin)
	require.Equal(t, http.StatusOK, tips.Code, string(tips.Body))
	assert.EqualValues(t, 4, tips.Data()["total"])

	tip := map[string]interface{}{"feature": "umum", "rule": "umum", "text": "Ajak {nama} bercerita hari ini.", "status": "live"}
	res = env.POST("/admin/report/tips", admin, tip)
	require.Equal(t, http.StatusCreated, res.Code, string(res.Body))
	assert.NotNil(t, res.Data()["reviewed_by"])
	tip["text"] = "Ukur {tinggi} badan anak hari ini."
	res = env.POST("/admin/report/tips", admin, tip)
	assert.Equal(t, http.StatusUnprocessableEntity, res.Code)
	assert.Contains(t, string(res.Body), `"field":"text"`)

	require.NoError(t, env.DB.Model(&models.AdminUser{}).Where("1 = 1").Update("role", models.AdminRoleEditor).Error)
	tip["text"] = "Ajak {nama} bercerita hari ini."
	res = env.POST("/admin/report/tips", admin, tip)
	assert.Equal(t, http.StatusForbidden, res.Code)
	assert.Contains(t, string(res.Body), "PUBLISHER_REQUIRED")

	require.Equal(t, http.StatusOK, env.POST("/children/"+child+"/play-events", user.Token, map[string]interface{}{
		"events": []interface{}{playEvent("dongeng", uuid.NewString(), "phone", time.Second, 120)},
	}).Code)
	health := env.GET("/admin/report/health?days=7", admin)
	require.Equal(t, http.StatusOK, health.Code, string(health.Body))
	assert.Len(t, health.Data()["events"], 7)
	assert.EqualValues(t, 1, health.Data()["summary_off_users"])
	assert.Equal(t, http.StatusBadRequest, env.GET("/admin/report/health?days=9", admin).Code)
	state := env.GET("/admin/users/"+user.ID+"/report-state", admin)
	require.Equal(t, http.StatusOK, state.Code, string(state.Body))
	assert.NotContains(t, string(state.Body), "name")
	assert.NotContains(t, string(state.Body), "Budi")

	require.NoError(t, services.NewAccountDeletionService(env.DB).DeleteAccount(uuid.MustParse(user.ID)))
	for _, table := range []string{"play_events", "notification_preferences", "report_summary_log"} {
		var n int64
		require.NoError(t, env.DB.Table(table).Count(&n).Error)
		assert.Zero(t, n, table)
	}
}
