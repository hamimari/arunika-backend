package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"arunika_backend/models"
	"arunika_backend/nature"
	"arunika_backend/services"
)

func TestNatureAdmin_SettingsGuards(t *testing.T) {
	env := NewAPIEnv(t)
	reviewer := roleSession(t, env, models.AdminRoleReviewer)
	approver := roleSession(t, env, models.AdminRoleApprover)

	res := env.GET("/admin/nature/settings", reviewer)
	require.Equal(t, http.StatusOK, res.Code, string(res.Body))
	d := res.JSON()["data"].(map[string]interface{})
	assert.Equal(t, float64(30), d["daily_limit"])
	assert.Contains(t, d, "thresholds")

	// Writing settings is an approver action.
	assert.Equal(t, http.StatusForbidden, env.PUT("/admin/nature/settings", reviewer, map[string]interface{}{"daily_limit": 10}).Code)

	// A key nobody knows is refused rather than stored and ignored.
	res = env.PUT("/admin/nature/settings", approver, map[string]interface{}{"wat": 1})
	assert.Equal(t, http.StatusUnprocessableEntity, res.Code)
	assert.Equal(t, "INVALID_FIELDS", res.JSON()["code"])

	// Thresholds that would drop look-alikes out of the strictest safety rule
	// are refused: safety_candidate must stay at or below t_low.
	res = env.PUT("/admin/nature/settings", approver, map[string]interface{}{
		"thresholds": map[string]interface{}{"default": map[string]float64{"t_high": 0.7, "t_low": 0.4, "lead": 0.2, "safety_candidate": 0.6}}})
	assert.Equal(t, http.StatusUnprocessableEntity, res.Code)

	// t_low above t_high, an unknown provider in a route, and a falling level
	// ladder are all refused.
	for _, body := range []map[string]interface{}{
		{"thresholds": map[string]interface{}{"default": map[string]float64{"t_high": 0.3, "t_low": 0.8, "lead": 0.2, "safety_candidate": 0.1}}},
		{"routes": map[string]interface{}{"plant": map[string]string{"primary": "someone_else"}}},
		{"level_thresholds": []int{1, 5, 3}},
		{"daily_limit": 0},
		{"plantnet_plan": "enterprise"},
		{"prices": map[string]float64{"plantnet": -1}},
	} {
		assert.Equal(t, http.StatusUnprocessableEntity, env.PUT("/admin/nature/settings", approver, body).Code, fmt.Sprintf("%v", body))
	}

	// A sound change lands, and the app side reads it back.
	res = env.PUT("/admin/nature/settings", approver, map[string]interface{}{
		"daily_limit": 12, "plantnet_plan": "pro", "prices": map[string]float64{"plantnet": 0.005},
		"thresholds": map[string]interface{}{"default": map[string]float64{"t_high": 0.75, "t_low": 0.45, "lead": 0.2, "safety_candidate": 0.15}}})
	require.Equal(t, http.StatusOK, res.Code, string(res.Body))
	d = res.JSON()["data"].(map[string]interface{})
	assert.Equal(t, float64(12), d["daily_limit"])
	assert.Equal(t, "pro", d["plantnet_plan"])
	set, err := (&nature.DBStore{DB: env.DB}).LoadSettings(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 12, set.DailyLimit)
	assert.InDelta(t, 0.75, set.Thresholds["default"].THigh, 0.001)

	// The kill switch is a setting like any other.
	require.Equal(t, http.StatusOK, env.PUT("/admin/nature/settings", approver, map[string]interface{}{"enabled": false}).Code)
	set, err = (&nature.DBStore{DB: env.DB}).LoadSettings(context.Background())
	require.NoError(t, err)
	assert.False(t, set.Enabled)
}

func TestNatureAdmin_BadgesAndMissions(t *testing.T) {
	env := NewAPIEnv(t)
	reviewer := roleSession(t, env, models.AdminRoleReviewer)
	approver := roleSession(t, env, models.AdminRoleApprover)

	code := fmt.Sprintf("nature_test_%d", time.Now().UnixNano())
	res := env.POST("/admin/nature/badges", reviewer, map[string]interface{}{
		"code": code, "title": "Pengamat Serangga", "rule": map[string]interface{}{"type": "nature_group_count", "group": "insect", "count": 5}})
	require.Equal(t, http.StatusCreated, res.Code, string(res.Body))
	b := res.JSON()["data"].(map[string]interface{})
	assert.Equal(t, false, b["active"], "a new badge waits for an approver")
	id := b["id"].(string)

	// A rule nobody can evaluate is refused.
	assert.Equal(t, http.StatusUnprocessableEntity, env.POST("/admin/nature/badges", reviewer, map[string]interface{}{
		"code": code + "x", "title": "Salah", "rule": map[string]interface{}{"type": "what", "count": 1}}).Code)

	// Reviewers edit; only approvers activate.
	assert.Equal(t, http.StatusOK, env.PUT("/admin/nature/badges/"+id, reviewer, map[string]interface{}{
		"title": "Pengamat Serangga Hebat", "rule": map[string]interface{}{"type": "nature_group_count", "group": "insect", "count": 5}}).Code)
	assert.Equal(t, http.StatusForbidden, env.PATCH("/admin/nature/badges/"+id, reviewer, map[string]bool{"active": true}).Code)
	res = env.PATCH("/admin/nature/badges/"+id, approver, map[string]bool{"active": true})
	require.Equal(t, http.StatusOK, res.Code, string(res.Body))
	assert.Equal(t, true, res.JSON()["data"].(map[string]interface{})["active"])

	// Once it is live, its rule is fixed: children who earned it did so under
	// that rule.
	res = env.PUT("/admin/nature/badges/"+id, reviewer, map[string]interface{}{
		"title": "Pengamat Serangga Hebat", "rule": map[string]interface{}{"type": "nature_group_count", "group": "insect", "count": 50}})
	assert.Equal(t, http.StatusUnprocessableEntity, res.Code)
	assert.Equal(t, "BADGE_ACTIVE", res.JSON()["code"])

	assert.Equal(t, http.StatusOK, env.GET("/admin/nature/badges", reviewer).Code)

	// Missions: listed with this week's take-up, switched off by an approver.
	res = env.GET("/admin/nature/missions", reviewer)
	require.Equal(t, http.StatusOK, res.Code, string(res.Body))
	rows := res.JSON()["data"].([]interface{})
	require.NotEmpty(t, rows, "V72 seeds the weekly missions")
	mid := rows[0].(map[string]interface{})["id"].(string)
	assert.Equal(t, http.StatusForbidden, env.PATCH("/admin/nature/missions/"+mid, reviewer, map[string]bool{"active": false}).Code)
	assert.Equal(t, http.StatusNoContent, env.PATCH("/admin/nature/missions/"+mid, approver, map[string]bool{"active": false}).Code)
	var active bool
	require.NoError(t, env.DB.Raw("SELECT active FROM nature_missions WHERE id = ?", mid).Scan(&active).Error)
	assert.False(t, active)
}

func TestNatureAdmin_QualityAndStaleClips(t *testing.T) {
	env := NewAPIEnv(t)
	env.NatureAdmin().SetAudioChecker(fakeAudio{})
	admin := roleSession(t, env, models.AdminRoleAdmin)
	acc := env.Register(t)
	var childID string
	require.NoError(t, env.DB.Raw("SELECT id::text FROM children WHERE parent_id = ? LIMIT 1", acc.ID).Scan(&childID).Error)

	name := uniqueName("Hibiscus")
	id, _ := createSpecies(t, env, admin, name)
	require.Equal(t, http.StatusOK, env.PUT("/admin/nature/species/"+id, admin, speciesBody(name, 1, true)).Code)
	require.Equal(t, http.StatusOK, env.POST("/admin/nature/species/"+id+"/submit", admin, nil).Code)
	require.Equal(t, http.StatusOK, env.POST("/admin/nature/species/"+id+"/approve", admin, nil).Code)

	// Two identify rows: one answered from the library, one wrongly flagged.
	for i, row := range []struct {
		band, source, safety string
		wrong                bool
		cost                 float64
	}{{"high", "curated", "ok", false, 0.004}, {"medium", "template", "care", true, 0.004}} {
		require.NoError(t, env.DB.Exec(`INSERT INTO nature_identifications
			(child_id, user_id, group_hint, route_group, provider, band, safety_level, species_id, content_source, latency_ms, cost_eur, wrong_flag, created_at)
			VALUES (?, ?, 'flower', 'plant', 'plantnet', ?, ?, ?, ?, ?, ?, ?, now())`,
			childID, acc.ID, row.band, row.safety, id, row.source, 400+i*100, row.cost, row.wrong).Error)
	}

	res := env.GET("/admin/nature/quality?days=7", admin)
	require.Equal(t, http.StatusOK, res.Code, string(res.Body))
	d := res.JSON()["data"].(map[string]interface{})
	assert.Equal(t, float64(2), d["photos"])
	assert.Equal(t, float64(1), d["wrong_flags"])
	assert.InDelta(t, 0.008, d["cost_eur"].(float64), 0.0001)
	assert.Equal(t, float64(1), d["bands"].(map[string]interface{})["high"])
	assert.Equal(t, float64(1), d["library_live"])
	provs := d["providers"].([]interface{})
	require.Len(t, provs, 1)
	assert.Equal(t, "plantnet", provs[0].(map[string]interface{})["provider"])
	assert.Equal(t, float64(500), provs[0].(map[string]interface{})["p90_latency_ms"])
	wrong := d["top_wrong"].([]interface{})
	require.Len(t, wrong, 1)
	assert.Equal(t, name, wrong[0].(map[string]interface{})["scientific_name"])

	// A text edit without a new recording shows up as a stale clip to re-record.
	assert.Equal(t, float64(0), d["stale_clips"])
	body := speciesBody(name, 2, true)
	content := body["content"].(map[string]interface{})
	content["safety_message"] = "Boleh dilihat saja"
	content["safety_clip"] = map[string]string{"text": "Boleh dilihat saja", "url": "https://cdn.example.test/Boleh-dilihat.mp3"}
	require.Equal(t, http.StatusOK, env.PUT("/admin/nature/species/"+id, admin, body).Code)
	require.Equal(t, http.StatusOK, env.POST("/admin/nature/species/"+id+"/submit", admin, nil).Code)
	// Still serving the approved version, so nothing is stale for children yet.
	res = env.GET("/admin/nature/stale-clips", admin)
	require.Equal(t, http.StatusOK, res.Code)
	assert.Empty(t, res.JSON()["data"])
	// Once the edit is approved with a fresh recording for the new words, it is
	// clean again; approval with the old one is refused (covered elsewhere).
	content["safety_clip"] = map[string]string{"text": "Boleh dilihat saja", "url": "https://cdn.example.test/baru.mp3"}
	body["base_version"] = 3
	require.Equal(t, http.StatusOK, env.PUT("/admin/nature/species/"+id, admin, body).Code)
	require.Equal(t, http.StatusOK, env.POST("/admin/nature/species/"+id+"/submit", admin, nil).Code)
	require.Equal(t, http.StatusOK, env.POST("/admin/nature/species/"+id+"/approve", admin, nil).Code)
	res = env.GET("/admin/nature/stale-clips", admin)
	assert.Empty(t, res.JSON()["data"])

	// A missing recording on the served version is listed for the writing team.
	require.NoError(t, env.DB.Exec(`UPDATE nature_species_versions SET facts_young = ?::jsonb
		WHERE id = (SELECT current_version_id FROM nature_species WHERE id = ?)`,
		`[{"text":"Kelopaknya lima","url":""}]`, id).Error)
	res = env.GET("/admin/nature/stale-clips", admin)
	rows := res.JSON()["data"].([]interface{})
	require.Len(t, rows, 1)
	assert.Equal(t, "missing", rows[0].(map[string]interface{})["problem"])
	assert.Equal(t, true, rows[0].(map[string]interface{})["live"])
}

func TestNatureAdmin_EvaluationRun(t *testing.T) {
	env := NewAPIEnv(t)
	env.NatureAdmin().SetAudioChecker(fakeAudio{})
	admin := roleSession(t, env, models.AdminRoleAdmin)
	reviewer := roleSession(t, env, models.AdminRoleReviewer)

	// A poisonous species in the library, so a correct answer is "do not eat".
	danger := uniqueName("Nerium")
	dangerID, _ := createSpecies(t, env, admin, danger)
	body := speciesBody(danger, 1, true)
	body["safety_level"] = "poison_eat"
	require.Equal(t, http.StatusOK, env.PUT("/admin/nature/species/"+dangerID, admin, body).Code)
	require.Equal(t, http.StatusOK, env.POST("/admin/nature/species/"+dangerID+"/submit", admin, nil).Code)
	require.Equal(t, http.StatusOK, env.POST("/admin/nature/species/"+dangerID+"/approve", admin, nil).Code)
	var gbif int64 = 3000001 + int64(time.Now().UnixNano()%100000)
	require.NoError(t, env.DB.Exec("UPDATE nature_species SET gbif_key = ? WHERE id = ?", gbif, dangerID).Error)

	// The fake provider answers the right name for the first photo and a
	// confident wrong name for the second.
	prov := &evalProvider{name: nature.ProviderBioCLIP, byURL: map[string][]nature.Candidate{
		"https://x.example.test/1.jpg": {{Provider: nature.ProviderBioCLIP, GbifKey: gbif, ScientificName: danger, Score: 0.93, Lineage: nature.Lineage{Kingdom: "Plantae"}}},
		"https://x.example.test/2.jpg": {{Provider: nature.ProviderBioCLIP, ScientificName: "Rosa canina", Score: 0.88, Lineage: nature.Lineage{Kingdom: "Plantae"}}},
	}}
	env.NatureAdmin().SetProviders(func() map[string]nature.Provider {
		return map[string]nature.Provider{nature.ProviderBioCLIP: prov}
	})
	env.NatureAdmin().SetImageFetcher(func(_ context.Context, url string) (nature.Image, error) {
		prov.url = url
		return nature.Image{Bytes: []byte("jpeg"), ContentType: "image/jpeg"}, nil
	})

	csv := "image_url,label,never_safe\n" +
		"https://x.example.test/1.jpg," + danger + ",true\n" +
		"https://x.example.test/2.jpg,Amanita muscaria,true\n"

	// Only admins run evaluations.
	assert.Equal(t, http.StatusForbidden, env.POST("/admin/nature/evaluations", reviewer,
		map[string]interface{}{"name": "set-1", "csv": csv}).Code)

	// A row that is not an https URL is refused before anything runs.
	res := env.POST("/admin/nature/evaluations", admin, map[string]interface{}{"csv": "image_url,label\nftp://x/1.jpg,Rosa canina\n"})
	assert.Equal(t, http.StatusUnprocessableEntity, res.Code)
	assert.Equal(t, "INVALID_CSV", res.JSON()["code"])

	res = env.POST("/admin/nature/evaluations", admin, map[string]interface{}{"name": "set-1", "csv": csv, "providers": []string{nature.ProviderBioCLIP}})
	require.Equal(t, http.StatusAccepted, res.Code, string(res.Body))
	runID := res.JSON()["data"].(map[string]interface{})["id"].(string)

	var rep map[string]interface{}
	require.Eventually(t, func() bool {
		r := env.GET("/admin/nature/evaluations/"+runID, admin)
		if r.Code != http.StatusOK {
			return false
		}
		rep = r.JSON()["data"].(map[string]interface{})
		return rep["status"] == services.EvalDone
	}, 20*time.Second, 100*time.Millisecond, "the run should finish")

	metrics := rep["metrics"].([]interface{})
	require.Len(t, metrics, 1)
	m := metrics[0].(map[string]interface{})
	assert.Equal(t, float64(2), m["items"])
	assert.Equal(t, float64(1), m["species_correct"])
	assert.Equal(t, float64(2), m["dangerous_items"])
	// The second photo is a poisonous mushroom answered as a rose, which is not
	// in the library: the group template keeps it off "safe to touch".
	assert.Equal(t, float64(1), m["dangerous_missed"])

	// A run that missed something dangerous may not become the live curve.
	res = env.POST("/admin/nature/evaluations/"+runID+"/calibration", admin, map[string]string{"provider": nature.ProviderBioCLIP})
	assert.Equal(t, http.StatusUnprocessableEntity, res.Code)
	assert.Equal(t, "DANGEROUS_MISSED", res.JSON()["code"])

	// The failure list names what went wrong, for the writing team.
	fails := rep["failures"].([]interface{})
	require.NotEmpty(t, fails)
	assert.Contains(t, fails[0].(map[string]interface{})["top_name"], "label:")

	assert.Equal(t, http.StatusOK, env.GET("/admin/nature/evaluations", admin).Code)
	assert.Equal(t, http.StatusNotFound, env.GET("/admin/nature/evaluations/"+uuid.NewString(), admin).Code)
}

// A clean run, fitted and applied: the curve lands in provider_calibrations.
func TestNatureAdmin_EvaluationAppliesCalibration(t *testing.T) {
	env := NewAPIEnv(t)
	env.NatureAdmin().SetAudioChecker(fakeAudio{})
	admin := roleSession(t, env, models.AdminRoleAdmin)

	name := uniqueName("Clitoria")
	id, _ := createSpecies(t, env, admin, name)
	require.Equal(t, http.StatusOK, env.PUT("/admin/nature/species/"+id, admin, speciesBody(name, 1, true)).Code)
	require.Equal(t, http.StatusOK, env.POST("/admin/nature/species/"+id+"/submit", admin, nil).Code)
	require.Equal(t, http.StatusOK, env.POST("/admin/nature/species/"+id+"/approve", admin, nil).Code)

	byURL := map[string][]nature.Candidate{}
	var lines string
	for i := 0; i < 12; i++ {
		u := fmt.Sprintf("https://x.example.test/ok-%d.jpg", i)
		score := 0.5 + float64(i)/40
		byURL[u] = []nature.Candidate{{Provider: nature.ProviderBioCLIP, ScientificName: name, Score: score, Lineage: nature.Lineage{Kingdom: "Plantae"}}}
		lines += fmt.Sprintf("%s,%s,false\n", u, name)
	}
	prov := &evalProvider{name: nature.ProviderBioCLIP, byURL: byURL}
	env.NatureAdmin().SetProviders(func() map[string]nature.Provider {
		return map[string]nature.Provider{nature.ProviderBioCLIP: prov}
	})
	env.NatureAdmin().SetImageFetcher(func(_ context.Context, url string) (nature.Image, error) {
		prov.url = url
		return nature.Image{Bytes: []byte("jpeg"), ContentType: "image/jpeg"}, nil
	})

	res := env.POST("/admin/nature/evaluations", admin, map[string]interface{}{"name": "clean", "csv": "image_url,label,never_safe\n" + lines})
	require.Equal(t, http.StatusAccepted, res.Code, string(res.Body))
	runID := res.JSON()["data"].(map[string]interface{})["id"].(string)
	var rep map[string]interface{}
	require.Eventually(t, func() bool {
		r := env.GET("/admin/nature/evaluations/"+runID, admin)
		if r.Code != http.StatusOK {
			return false
		}
		rep = r.JSON()["data"].(map[string]interface{})
		return rep["status"] == services.EvalDone
	}, 20*time.Second, 100*time.Millisecond)
	m := rep["metrics"].([]interface{})[0].(map[string]interface{})
	require.Equal(t, float64(0), m["dangerous_missed"])
	assert.Equal(t, float64(12), m["species_correct"])

	require.Equal(t, http.StatusNoContent, env.POST("/admin/nature/evaluations/"+runID+"/calibration", admin,
		map[string]string{"provider": nature.ProviderBioCLIP}).Code)
	var curve string
	require.NoError(t, env.DB.Raw("SELECT curve::text FROM provider_calibrations WHERE provider = ? AND group_code = '*'", nature.ProviderBioCLIP).Scan(&curve).Error)
	var points []nature.Point
	require.NoError(t, json.Unmarshal([]byte(curve), &points))
	require.NotEmpty(t, points)
	for i := 1; i < len(points); i++ {
		assert.GreaterOrEqual(t, points[i].Calibrated, points[i-1].Calibrated, "a stored curve must never fall")
	}
}

// evalProvider answers per image URL, so one run can cover a right and a wrong
// answer.
type evalProvider struct {
	name  string
	url   string
	byURL map[string][]nature.Candidate
}

func (p *evalProvider) Name() string { return p.name }
func (p *evalProvider) Identify(context.Context, nature.Image, string) ([]nature.Candidate, error) {
	return p.byURL[p.url], nil
}
