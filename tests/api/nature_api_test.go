package api_test

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"arunika_backend/models"
	"arunika_backend/nature"
	"arunika_backend/registry"
	"arunika_backend/services"
)

// natureProvider is a fake identification provider.
type natureProvider struct {
	name  string
	mu    sync.Mutex
	cands []nature.Candidate
	err   error
	calls int
}

func (p *natureProvider) Name() string { return p.name }
func (p *natureProvider) Identify(context.Context, nature.Image, string) ([]nature.Candidate, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls++
	if p.err != nil {
		return nil, p.err
	}
	out := make([]nature.Candidate, len(p.cands))
	copy(out, p.cands)
	return out, nil
}

func (p *natureProvider) set(c []nature.Candidate, err error) {
	p.mu.Lock()
	p.cands, p.err = c, err
	p.mu.Unlock()
}

type natureCase struct {
	env   *Env
	acc   *Account
	child uuid.UUID
	bio   *natureProvider
	plant *natureProvider
}

// newNatureCase registers a subscriber who has accepted the terms.
func newNatureCase(t *testing.T, subscribed, consented bool) *natureCase {
	t.Helper()
	env := NewAPIEnv(t)
	// The registry is rebuilt by NewAPIEnv; reach its Nature service through a
	// second registry bound to the same DB so providers can be injected.
	acc := env.Register(t)
	var raw string
	require.NoError(t, env.DB.Raw("SELECT id::text FROM children WHERE parent_id = ? LIMIT 1", acc.ID).Scan(&raw).Error)
	c := &natureCase{env: env, acc: acc, child: uuid.MustParse(raw),
		bio: &natureProvider{name: nature.ProviderBioCLIP}, plant: &natureProvider{name: nature.ProviderPlantNet}}
	env.Nature().SetProvider(c.bio)
	env.Nature().SetProvider(c.plant)
	if subscribed {
		setPremium(t, env, uuid.MustParse(acc.ID), time.Now().Add(24*time.Hour))
	}
	if consented {
		res := env.POST(c.path("/consent"), acc.Token, map[string]string{"terms_version": services.TanyaAlamTermsVersion})
		require.Equal(t, http.StatusOK, res.Code, string(res.Body))
	}
	return c
}

func (c *natureCase) path(rest string) string {
	return fmt.Sprintf("/children/%s/nature%s", c.child, rest)
}

// upload stores a tiny "photo" through the API and returns its key.
func (c *natureCase) upload(t *testing.T) string {
	t.Helper()
	res := c.env.POST(c.path("/uploads"), c.acc.Token, nil)
	require.Equal(t, http.StatusOK, res.Code, string(res.Body))
	key := res.Data()["photo_key"].(string)
	req := httptest.NewRequest(http.MethodPost, c.path("/uploads/data")+"?key="+key, bytes.NewReader([]byte("\xff\xd8photo\xff\xd9")))
	req.Header.Set("Authorization", "Bearer "+c.acc.Token)
	w := httptest.NewRecorder()
	c.env.Router.ServeHTTP(w, req)
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	return key
}

func (c *natureCase) identify(t *testing.T, hint string) *Response {
	t.Helper()
	return c.env.POST(c.path("/identify"), c.acc.Token, map[string]interface{}{"photo_key": c.upload(t), "group_hint": hint})
}

// liveFlower makes a live species with its own GBIF key and safety level.
func liveGBIF(t *testing.T, env *Env, group, name string, gbif int64, safety string) *models.NatureSpecies {
	t.Helper()
	sp := liveSpecies(t, env.DB, group, name, name)
	require.NoError(t, env.DB.Exec(`UPDATE nature_species SET gbif_key = ?, safety_level = ? WHERE id = ?`, gbif, safety, sp.ID).Error)
	sp.SafetyLevel = safety
	return sp
}

func cand(provider string, gbif int64, name string, score float64, l nature.Lineage) nature.Candidate {
	return nature.Candidate{Provider: provider, GbifKey: gbif, ScientificName: name, Score: score, Lineage: l}
}

func TestNatureAccessGates(t *testing.T) {
	// Not a subscriber: 402 on upload, identify, journal. Config and consent need no purchase.
	c := newNatureCase(t, false, false)
	assert.Equal(t, http.StatusPaymentRequired, c.env.POST(c.path("/uploads"), c.acc.Token, nil).Code)
	res := c.env.POST(c.path("/identify"), c.acc.Token, map[string]string{"photo_key": "x"})
	assert.Equal(t, http.StatusPaymentRequired, res.Code)
	assert.Equal(t, "PURCHASE_REQUIRED", res.JSON()["code"])
	assert.Equal(t, http.StatusPaymentRequired, c.env.GET(c.path("/journal"), c.acc.Token).Code)
	assert.Zero(t, c.bio.calls+c.plant.calls, "no provider is called")

	cfg := c.env.GET(c.path("/config"), c.acc.Token)
	require.Equal(t, http.StatusOK, cfg.Code, string(cfg.Body))
	assert.Equal(t, false, cfg.Data()["purchased"])
	assert.Equal(t, false, cfg.Data()["consent_accepted"])

	// Subscriber without the terms: 403.
	setPremium(t, c.env, uuid.MustParse(c.acc.ID), time.Now().Add(time.Hour))
	res = c.env.POST(c.path("/uploads"), c.acc.Token, nil)
	assert.Equal(t, http.StatusForbidden, res.Code)
	assert.Equal(t, "CONSENT_REQUIRED", res.JSON()["code"])

	// An old terms version does not count; the current one does.
	old := c.env.POST(c.path("/consent"), c.acc.Token, map[string]string{"terms_version": "2020-01-01"})
	assert.Equal(t, http.StatusOK, old.Code)
	assert.Equal(t, http.StatusForbidden, c.env.POST(c.path("/uploads"), c.acc.Token, nil).Code)
	c.env.POST(c.path("/consent"), c.acc.Token, map[string]string{"terms_version": services.TanyaAlamTermsVersion})
	assert.Equal(t, http.StatusOK, c.env.POST(c.path("/uploads"), c.acc.Token, nil).Code)

	// Someone else's child answers like a missing one.
	other := c.env.Register(t)
	assert.Equal(t, http.StatusNotFound, c.env.GET(c.path("/config"), other.Token).Code)
	assert.Equal(t, http.StatusUnauthorized, c.env.GET(c.path("/config"), "").Code)
}

func TestNatureIdentifyCuratedAnswer(t *testing.T) {
	c := newNatureCase(t, true, true)
	sp := liveGBIF(t, c.env, "flower", "Rosa", 3010441, models.SafetyOK)
	c.plant.set([]nature.Candidate{cand(nature.ProviderPlantNet, 3010441, "Rosa canina", 0.93, nature.Lineage{Kingdom: "Plantae"})}, nil)

	res := c.identify(t, "flower")
	require.Equal(t, http.StatusOK, res.Code, string(res.Body))
	d := res.Data()
	ans := d["answer"].(map[string]interface{})
	assert.Equal(t, "high", ans["band"])
	assert.Equal(t, "curated", ans["content_source"])
	assert.Equal(t, sp.ID.String(), ans["species_id"])
	assert.EqualValues(t, 29, d["remaining_today"])
	assert.NotContains(t, string(res.Body), "0.93", "no provider score reaches the app")
	assert.NotContains(t, string(res.Body), "scientific")

	var row models.NatureIdentification
	require.NoError(t, c.env.DB.First(&row, "id = ?", d["identification_id"]).Error)
	assert.Equal(t, nature.ProviderPlantNet, row.Provider)
	assert.Equal(t, "high", row.Band)
	assert.Nil(t, row.PhotoKey, "the temp photo is deleted once answered")

	cfg := c.env.GET(c.path("/config"), c.acc.Token).Data()
	assert.EqualValues(t, 29, cfg["remaining_today"])
	assert.Equal(t, true, cfg["purchased"])
	assert.Equal(t, true, cfg["consent_accepted"])
}

func TestNatureProviderFailureRefundsQuotaAndKeepsPhotoForRetry(t *testing.T) {
	c := newNatureCase(t, true, true)
	c.bio.set(nil, nature.ErrProviderUnavailable)

	res := c.identify(t, "insect")
	require.Equal(t, http.StatusOK, res.Code, string(res.Body))
	d := res.Data()
	assert.Equal(t, true, d["retry"])
	assert.Equal(t, "template", d["answer"].(map[string]interface{})["content_source"])
	assert.EqualValues(t, 30, d["remaining_today"], "no quota was used")

	var row models.NatureIdentification
	require.NoError(t, c.env.DB.First(&row, "id = ?", d["identification_id"]).Error)
	assert.Equal(t, "provider_failed", row.Error)
	require.NotNil(t, row.PhotoKey, "kept so the app can repeat the call")
}

func TestNatureDailyLimitHoldsUnderParallelCalls(t *testing.T) {
	c := newNatureCase(t, true, true)
	require.NoError(t, c.env.DB.Exec(`UPDATE nature_settings SET value = '3' WHERE key = 'daily_limit'`).Error)
	c.bio.set([]nature.Candidate{cand(nature.ProviderBioCLIP, 0, "Unknownus", 0.9, nature.Lineage{Class: "Insecta"})}, nil)

	const n = 10
	keys := make([]string, n)
	for i := range keys {
		keys[i] = c.upload(t)
	}
	codes := make([]int, n)
	var wg sync.WaitGroup
	for i := range keys {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			codes[i] = c.env.POST(c.path("/identify"), c.acc.Token, map[string]interface{}{"photo_key": keys[i], "group_hint": "insect"}).Code
		}(i)
	}
	wg.Wait()
	ok, limited := 0, 0
	for _, code := range codes {
		switch code {
		case http.StatusOK:
			ok++
		case http.StatusTooManyRequests:
			limited++
		}
	}
	assert.Equal(t, 3, ok, "exactly the limit is served")
	assert.Equal(t, n-3, limited)
	assert.Equal(t, 3, c.bio.calls, "a limited call never reaches a provider")
	var used int
	require.NoError(t, c.env.DB.Raw(`SELECT used FROM nature_quota WHERE child_id = ?`, c.child).Scan(&used).Error)
	assert.Equal(t, 3, used)
}

func TestNatureKillSwitchAndAbuseCap(t *testing.T) {
	c := newNatureCase(t, true, true)
	c.bio.set([]nature.Candidate{cand(nature.ProviderBioCLIP, 0, "Unknownus", 0.9, nature.Lineage{Class: "Insecta"})}, nil)

	require.NoError(t, c.env.DB.Exec(`UPDATE nature_settings SET value = '2' WHERE key = 'device_cap'`).Error)
	for i := 0; i < 2; i++ {
		require.Equal(t, http.StatusOK, c.identify(t, "insect").Code)
	}
	res := c.identify(t, "insect")
	assert.Equal(t, http.StatusTooManyRequests, res.Code)
	assert.Equal(t, "RATE_LIMITED", res.JSON()["code"])

	require.NoError(t, c.env.DB.Exec(`UPDATE nature_settings SET value = 'false' WHERE key = 'enabled'`).Error)
	assert.Equal(t, false, c.env.GET(c.path("/config"), c.acc.Token).Data()["enabled"])
	res = c.identify(t, "insect")
	assert.Equal(t, http.StatusServiceUnavailable, res.Code)
	assert.Equal(t, "PAUSED", res.JSON()["code"])
}

func TestNaturePhotoKeysAreScopedToTheChild(t *testing.T) {
	c := newNatureCase(t, true, true)
	res := c.env.POST(c.path("/identify"), c.acc.Token, map[string]string{"photo_key": "nature/tmp/" + uuid.NewString() + "/x.jpg"})
	assert.Equal(t, http.StatusBadRequest, res.Code)
	res = c.env.POST(c.path("/identify"), c.acc.Token, map[string]string{"photo_key": "../../etc/passwd"})
	assert.Equal(t, http.StatusBadRequest, res.Code)
	res = c.env.POST(c.path("/identify"), c.acc.Token, map[string]string{"photo_key": fmt.Sprintf("nature/tmp/%s/%s.jpg", c.child, uuid.New())})
	assert.Equal(t, http.StatusUnprocessableEntity, res.Code, "a key nobody uploaded to")
}

func TestNaturePickLookalikeAndWrongFlag(t *testing.T) {
	c := newNatureCase(t, true, true)
	a := liveGBIF(t, c.env, "insect", "Lalat bunga", 1001, models.SafetyOK)
	b := liveGBIF(t, c.env, "insect", "Lebah madu", 1002, models.SafetyNoTouch)
	c.bio.set([]nature.Candidate{
		cand(nature.ProviderBioCLIP, 1001, "A a", 0.62, nature.Lineage{Class: "Insecta"}),
		cand(nature.ProviderBioCLIP, 1002, "B b", 0.45, nature.Lineage{Class: "Insecta"}),
	}, nil)
	res := c.identify(t, "insect")
	require.Equal(t, http.StatusOK, res.Code, string(res.Body))
	d := res.Data()
	ans := d["answer"].(map[string]interface{})
	assert.Equal(t, "medium", ans["band"])
	assert.Len(t, ans["options"], 2)
	assert.Equal(t, "no_touch", ans["safety"].(map[string]interface{})["level"], "the bee candidate raises it")
	id := d["identification_id"].(string)

	// The child picks the harmless one: it still carries the stricter level.
	pick := c.env.POST(c.path("/identify/"+id+"/pick"), c.acc.Token, map[string]interface{}{"species_id": a.ID})
	require.Equal(t, http.StatusOK, pick.Code, string(pick.Body))
	picked := pick.Data()["answer"].(map[string]interface{})
	assert.Equal(t, a.ID.String(), picked["species_id"])
	assert.Equal(t, "no_touch", picked["safety"].(map[string]interface{})["level"], "a pick cannot lower the safety the child saw")

	// A species that was never offered is refused.
	other := liveGBIF(t, c.env, "insect", "Kumbang", 1003, models.SafetyOK)
	bad := c.env.POST(c.path("/identify/"+id+"/pick"), c.acc.Token, map[string]interface{}{"species_id": other.ID})
	assert.Equal(t, http.StatusUnprocessableEntity, bad.Code)

	none := c.env.POST(c.path("/identify/"+id+"/pick"), c.acc.Token, map[string]interface{}{"none": true})
	assert.Equal(t, http.StatusOK, none.Code)
	var row models.NatureIdentification
	require.NoError(t, c.env.DB.First(&row, "id = ?", id).Error)
	assert.True(t, row.ChildPickedNone)
	assert.Nil(t, row.ChildPickID)

	assert.Equal(t, http.StatusNoContent, c.env.POST(c.path("/identify/"+id+"/wrong"), c.acc.Token, nil).Code)
	require.NoError(t, c.env.DB.First(&row, "id = ?", id).Error)
	assert.True(t, row.WrongFlag)
	_ = b

	// Another account cannot touch this identification.
	o := c.env.Register(t)
	assert.Equal(t, http.StatusNotFound, c.env.POST(c.path("/identify/"+id+"/wrong"), o.Token, nil).Code)
}

func TestNatureRefusedCaptureNeedsNoPurchase(t *testing.T) {
	c := newNatureCase(t, false, false)
	res := c.env.POST(c.path("/refused"), c.acc.Token, map[string]string{"reason": "face"})
	assert.Equal(t, http.StatusNoContent, res.Code)
	c.env.POST(c.path("/refused"), c.acc.Token, map[string]string{"reason": "anything goes here"})
	var reasons []string
	require.NoError(t, c.env.DB.Raw(`SELECT reason FROM nature_capture_refusals WHERE child_id = ? ORDER BY created_at`, c.child).Scan(&reasons).Error)
	assert.Equal(t, []string{"face", "other"}, reasons, "unknown reasons are stored as 'other', never as free text")
}

func (c *natureCase) save(t *testing.T, ident string, species uuid.UUID, client uuid.UUID) *Response {
	t.Helper()
	return c.env.POST(c.path("/journal"), c.acc.Token, map[string]interface{}{
		"client_id": client, "identification_id": ident, "species_id": species, "place_label": "Halaman",
	})
}

// identifyTo makes an identification that answers with sp.
func (c *natureCase) identifyTo(t *testing.T, sp *models.NatureSpecies, gbif int64, group string) string {
	t.Helper()
	p := c.bio
	prov := nature.ProviderBioCLIP
	if group == "flower" {
		p, prov = c.plant, nature.ProviderPlantNet
	}
	p.set([]nature.Candidate{cand(prov, gbif, "X y", 0.95, nature.Lineage{})}, nil)
	res := c.identify(t, group)
	require.Equal(t, http.StatusOK, res.Code, string(res.Body))
	return res.Data()["identification_id"].(string)
}

func TestNatureJournalSaveIsIdempotentAndCounts(t *testing.T) {
	c := newNatureCase(t, true, true)
	sp := liveGBIF(t, c.env, "flower", "Mawar", 2001, models.SafetyOK)
	ident := c.identifyTo(t, sp, 2001, "flower")

	client := uuid.New()
	first := c.save(t, ident, sp.ID, client)
	require.Equal(t, http.StatusOK, first.Code, string(first.Body))
	assert.EqualValues(t, 1, first.Data()["entry"].(map[string]interface{})["times_found"])
	assert.EqualValues(t, "Mawar", first.Data()["entry"].(map[string]interface{})["name"])

	// A retry with the same client id returns the same response and changes nothing.
	again := c.save(t, ident, sp.ID, client)
	require.Equal(t, http.StatusOK, again.Code)
	assert.JSONEq(t, string(first.Body), string(again.Body))

	// Another day's save of the same species bumps the count, not the number of entries.
	ident2 := c.identifyTo(t, sp, 2001, "flower")
	second := c.save(t, ident2, sp.ID, uuid.New())
	assert.EqualValues(t, 2, second.Data()["entry"].(map[string]interface{})["times_found"])
	j := c.env.GET(c.path("/journal"), c.acc.Token).Data()
	assert.Len(t, j["entries"], 1)
	assert.EqualValues(t, 1, j["species_count"])
	assert.EqualValues(t, 1, j["level"])

	var n int
	require.NoError(t, c.env.DB.Raw(`SELECT COUNT(*) FROM nature_journal_saves`).Scan(&n).Error)
	assert.Equal(t, 2, n)
}

func TestNatureJournalOnlySavesWhatWasOffered(t *testing.T) {
	c := newNatureCase(t, true, true)
	sp := liveGBIF(t, c.env, "flower", "Mawar", 2001, models.SafetyOK)
	other := liveGBIF(t, c.env, "flower", "Melati", 2002, models.SafetyOK)
	ident := c.identifyTo(t, sp, 2001, "flower")
	res := c.save(t, ident, other.ID, uuid.New())
	assert.Equal(t, http.StatusUnprocessableEntity, res.Code)
	assert.Equal(t, http.StatusNotFound, c.save(t, uuid.NewString(), sp.ID, uuid.New()).Code)
}

func TestNatureJournalLevelBadgeMissionAndCard(t *testing.T) {
	c := newNatureCase(t, true, true)
	require.NoError(t, c.env.DB.Exec(`UPDATE nature_settings SET value = '[1,2,3]' WHERE key = 'level_thresholds'`).Error)
	require.NoError(t, c.env.DB.Exec(`UPDATE nature_missions SET active = (code = 'find_2_flowers' OR code = 'find_3_plants' OR code = 'find_5_any')`).Error)
	require.NoError(t, c.env.DB.Exec(`UPDATE badges SET active = FALSE WHERE feature = 'nature'`).Error)
	require.NoError(t, c.env.DB.Exec(`INSERT INTO badges (code, feature, title, rule) VALUES
		('t_flower_2', 'nature', 'Dua bunga', '{"type":"nature_group_count","group":"flower","count":2}'),
		('t_card_1',   'nature', 'Penemu',    '{"type":"nature_card_finds","count":1}')`).Error)

	var cardID uuid.UUID
	require.NoError(t, c.env.DB.Raw(`INSERT INTO ar_cards (id, title, type, file_url) VALUES (gen_random_uuid(), 'Kartu Mawar', 'animal', 'x') RETURNING id`).Row().Scan(&cardID))

	s1 := liveGBIF(t, c.env, "flower", "Mawar", 3001, models.SafetyOK)
	s2 := liveGBIF(t, c.env, "flower", "Melati", 3002, models.SafetyOK)
	require.NoError(t, c.env.DB.Exec(`UPDATE nature_species SET ar_card_id = ? WHERE id = ?`, cardID, s1.ID).Error)

	r1 := c.save(t, c.identifyTo(t, s1, 3001, "flower"), s1.ID, uuid.New())
	require.Equal(t, http.StatusOK, r1.Code, string(r1.Body))
	d1 := r1.Data()
	assert.EqualValues(t, 1, d1["level_up"].(map[string]interface{})["level"], "the first species is level 1")
	card := d1["card_match"].(map[string]interface{})
	assert.Equal(t, "Kartu Mawar", card["title"])
	assert.Equal(t, true, card["owned"])
	assert.Equal(t, true, card["new_find"])
	assert.NotContains(t, string(r1.Body), "price", "a card match never carries a price")
	badges1 := d1["new_badges"].([]interface{})
	require.Len(t, badges1, 1, "the card find earned Penemu in the same save")
	assert.Equal(t, "t_card_1", badges1[0].(map[string]interface{})["code"])
	var finds int
	require.NoError(t, c.env.DB.Raw(`SELECT COUNT(*) FROM child_card_finds WHERE child_id = ?`, c.child).Scan(&finds).Error)
	assert.Equal(t, 1, finds)

	// Saving the same card species again is not a new find.
	r1b := c.save(t, c.identifyTo(t, s1, 3001, "flower"), s1.ID, uuid.New())
	assert.Equal(t, false, r1b.Data()["card_match"].(map[string]interface{})["new_find"])
	assert.Nil(t, r1b.Data()["level_up"])

	r2 := c.save(t, c.identifyTo(t, s2, 3002, "flower"), s2.ID, uuid.New())
	d2 := r2.Data()
	assert.EqualValues(t, 2, d2["level_up"].(map[string]interface{})["level"])
	assert.Equal(t, "t_flower_2", d2["new_badges"].([]interface{})[0].(map[string]interface{})["code"])
	assert.Nil(t, d2["card_match"])

	// Three missions are picked for the week; flowers advance the matching ones once per species.
	j := c.env.GET(c.path("/journal"), c.acc.Token).Data()
	missions := j["missions"].([]interface{})
	require.Len(t, missions, 3)
	byCode := map[string]map[string]interface{}{}
	for _, m := range missions {
		mm := m.(map[string]interface{})
		byCode[mm["code"].(string)] = mm
	}
	assert.EqualValues(t, 2, byCode["find_2_flowers"]["progress"])
	assert.Equal(t, true, byCode["find_2_flowers"]["completed"])
	assert.EqualValues(t, 2, byCode["find_3_plants"]["progress"], "flowers count as plants")
	assert.EqualValues(t, 2, byCode["find_5_any"]["progress"])

	// Claim: finished works (twice, same result); unfinished is 409.
	id := byCode["find_2_flowers"]["mission_id"].(string)
	claim := c.env.POST(c.path("/missions/"+id+"/claim"), c.acc.Token, nil)
	require.Equal(t, http.StatusOK, claim.Code, string(claim.Body))
	assert.Equal(t, "sticker_flower", claim.Data()["sticker_code"])
	assert.Equal(t, http.StatusOK, c.env.POST(c.path("/missions/"+id+"/claim"), c.acc.Token, nil).Code)
	notDone := c.env.POST(c.path("/missions/"+byCode["find_5_any"]["mission_id"].(string)+"/claim"), c.acc.Token, nil)
	assert.Equal(t, http.StatusConflict, notDone.Code)
	assert.Equal(t, "MISSION_NOT_DONE", notDone.JSON()["code"])
	assert.Equal(t, http.StatusNotFound, c.env.POST(c.path("/missions/"+uuid.NewString()+"/claim"), c.acc.Token, nil).Code)
}

func TestNatureWeeklyMissionsAreStableAndWeekly(t *testing.T) {
	active := []models.NatureMission{{Code: "a"}, {Code: "b"}, {Code: "c"}, {Code: "d"}, {Code: "e"}}
	child := uuid.New()
	mon := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
	one := services.WeeklyMissionCodesForTest(active, child, mon)
	assert.Len(t, one, 3)
	assert.Equal(t, one, services.WeeklyMissionCodesForTest(active, child, mon), "stable within a week")
	assert.Equal(t, mon, services.WeekStartForTest(time.Date(2026, 12, 6, 23, 59, 0, 0, time.FixedZone("WIB", 7*3600))), "Sunday belongs to the Monday before")
	assert.Equal(t, time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC), services.WeekStartForTest(time.Date(2026, 12, 7, 0, 0, 1, 0, time.FixedZone("WIB", 7*3600))))
}

var _ = registry.ServiceRegistry{}
