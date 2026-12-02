package api_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"arunika_backend/models"
	"arunika_backend/tests/fixtures"
)

type fakeAudio struct{ bad map[string]bool }

func (f fakeAudio) Check(_ context.Context, u string) error {
	if f.bad[u] {
		return errors.New("unreachable")
	}
	return nil
}

func roleSession(t *testing.T, env *Env, role string) string {
	t.Helper()
	id, tok := adminSession(t, env)
	require.NoError(t, env.DB.Model(&models.AdminUser{}).Where("id = ?", id).Update("role", role).Error)
	return tok
}

func facts(prefix string, withURL bool) []map[string]string {
	out := []map[string]string{}
	for i := 0; i < 3; i++ {
		f := map[string]string{"text": fmt.Sprintf("%s fakta %d", prefix, i), "url": ""}
		if withURL {
			f["url"] = fmt.Sprintf("https://cdn.example.test/%s-%d.mp3", prefix, i)
		}
		out = append(out, f)
	}
	return out
}

func speciesBody(name string, base int, withURL bool) map[string]interface{} {
	clip := func(text string) map[string]string {
		if !withURL {
			return map[string]string{"text": text, "url": ""}
		}
		return map[string]string{"text": text, "url": "https://cdn.example.test/" + strings.ReplaceAll(text, " ", "-") + ".mp3"}
	}
	return map[string]interface{}{
		"scientific_name": name, "rank": "species", "group_code": "flower", "safety_level": "ok", "never_safe": false,
		"base_version": base,
		"content": map[string]interface{}{
			"child_name": "Bunga " + name, "other_names": []string{}, "name_clip": clip("Bunga " + name),
			"safety_message": "Boleh dilihat", "safety_clip": clip("Boleh dilihat"),
			"facts_young": facts("y"+name, withURL), "facts_older": facts("o"+name, withURL),
		},
	}
}

func createSpecies(t *testing.T, env *Env, tok, name string) (string, map[string]interface{}) {
	t.Helper()
	res := env.POST("/admin/nature/species", tok, map[string]interface{}{
		"scientific_name": name, "rank": "species", "group_code": "flower", "safety_level": "ok"})
	require.Equal(t, http.StatusCreated, res.Code, string(res.Body))
	d := res.JSON()["data"].(map[string]interface{})
	return d["id"].(string), d
}

func uniqueName(prefix string) string { return fmt.Sprintf("%s %d", prefix, fixtures.NextSeq()) }

func TestNatureAdmin_ReviewWorkflow(t *testing.T) {
	env := NewAPIEnv(t)
	env.NatureAdmin().SetAudioChecker(fakeAudio{})
	reviewer := roleSession(t, env, models.AdminRoleReviewer)
	approver := roleSession(t, env, models.AdminRoleApprover)

	id, _ := createSpecies(t, env, reviewer, uniqueName("Rosa"))

	// Incomplete content cannot be submitted.
	res := env.POST("/admin/nature/species/"+id+"/submit", reviewer, nil)
	assert.Equal(t, http.StatusUnprocessableEntity, res.Code)
	assert.Equal(t, "INCOMPLETE", res.JSON()["code"])

	// Save a complete version with recordings; submit; a reviewer cannot approve.
	name := uniqueName("Rosa")
	res = env.PUT("/admin/nature/species/"+id, reviewer, speciesBody(name, 1, true))
	require.Equal(t, http.StatusOK, res.Code, string(res.Body))
	assert.Equal(t, http.StatusOK, env.POST("/admin/nature/species/"+id+"/submit", reviewer, nil).Code)
	assert.Equal(t, http.StatusForbidden, env.POST("/admin/nature/species/"+id+"/approve", reviewer, nil).Code)

	// Before approval the child-facing library does not serve it.
	var live int64
	env.DB.Model(&models.NatureSpecies{}).Where("id = ? AND status = 'live'", id).Count(&live)
	assert.Zero(t, live)

	res = env.POST("/admin/nature/species/"+id+"/approve", approver, nil)
	require.Equal(t, http.StatusOK, res.Code, string(res.Body))
	d := res.JSON()["data"].(map[string]interface{})
	assert.Equal(t, "live", d["status"])
	assert.NotNil(t, d["current_version_id"])
	assert.Equal(t, false, d["pending_review"])

	// Approving again has nothing to approve.
	assert.Equal(t, http.StatusConflict, env.POST("/admin/nature/species/"+id+"/approve", approver, nil).Code)
}

func TestNatureAdmin_StaleClipBlocksApprovalAndLiveKeepsServing(t *testing.T) {
	env := NewAPIEnv(t)
	env.NatureAdmin().SetAudioChecker(fakeAudio{})
	reviewer := roleSession(t, env, models.AdminRoleReviewer)
	approver := roleSession(t, env, models.AdminRoleApprover)
	name := uniqueName("Melati")
	id, _ := createSpecies(t, env, reviewer, name)

	require.Equal(t, http.StatusOK, env.PUT("/admin/nature/species/"+id, reviewer, speciesBody(name, 1, true)).Code)
	require.Equal(t, http.StatusOK, env.POST("/admin/nature/species/"+id+"/submit", reviewer, nil).Code)
	require.Equal(t, http.StatusOK, env.POST("/admin/nature/species/"+id+"/approve", approver, nil).Code)
	var servedBefore string
	env.DB.Raw("SELECT current_version_id::text FROM nature_species WHERE id = ?", id).Scan(&servedBefore)

	// Edit the safety text but keep the old recording: it turns stale.
	body := speciesBody(name, 2, true)
	content := body["content"].(map[string]interface{})
	content["safety_message"] = "Jangan dipegang ya"
	content["safety_clip"] = map[string]string{"text": "Jangan dipegang ya", "url": "https://cdn.example.test/Boleh-dilihat.mp3"}
	res := env.PUT("/admin/nature/species/"+id, reviewer, body)
	require.Equal(t, http.StatusOK, res.Code, string(res.Body))
	clip := res.JSON()["data"].(map[string]interface{})["content"].(map[string]interface{})["safety_clip"].(map[string]interface{})
	assert.Equal(t, true, clip["stale"])

	// Live species keep serving the old version while the new one is pending.
	var servedAfter string
	env.DB.Raw("SELECT current_version_id::text FROM nature_species WHERE id = ?", id).Scan(&servedAfter)
	assert.Equal(t, servedBefore, servedAfter)

	require.Equal(t, http.StatusOK, env.POST("/admin/nature/species/"+id+"/submit", reviewer, nil).Code)
	res = env.POST("/admin/nature/species/"+id+"/approve", approver, nil)
	assert.Equal(t, http.StatusUnprocessableEntity, res.Code)
	assert.Equal(t, "CLIPS_INVALID", res.JSON()["code"])

	// A new recording for the new text clears it.
	content["safety_clip"] = map[string]string{"text": "Jangan dipegang ya", "url": "https://cdn.example.test/jangan.mp3"}
	body["base_version"] = 3
	require.Equal(t, http.StatusOK, env.PUT("/admin/nature/species/"+id, reviewer, body).Code)
	require.Equal(t, http.StatusOK, env.POST("/admin/nature/species/"+id+"/submit", reviewer, nil).Code)
	assert.Equal(t, http.StatusOK, env.POST("/admin/nature/species/"+id+"/approve", approver, nil).Code)
}

func TestNatureAdmin_SafetyGuards(t *testing.T) {
	env := NewAPIEnv(t)
	env.NatureAdmin().SetAudioChecker(fakeAudio{})
	reviewer := roleSession(t, env, models.AdminRoleReviewer)
	approver := roleSession(t, env, models.AdminRoleApprover)
	name := uniqueName("Oleander")
	id, _ := createSpecies(t, env, approver, name)
	body := speciesBody(name, 1, true)
	body["safety_level"] = "poison_eat"
	require.Equal(t, http.StatusOK, env.PUT("/admin/nature/species/"+id, approver, body).Code)
	require.Equal(t, http.StatusOK, env.POST("/admin/nature/species/"+id+"/submit", approver, nil).Code)
	require.Equal(t, http.StatusOK, env.POST("/admin/nature/species/"+id+"/approve", approver, nil).Code)

	// A reviewer cannot lower the safety of a live species...
	low := speciesBody(name, 2, true)
	low["safety_level"] = "ok"
	res := env.PUT("/admin/nature/species/"+id, reviewer, low)
	assert.Equal(t, http.StatusForbidden, res.Code)
	assert.Equal(t, "APPROVER_REQUIRED", res.JSON()["code"])
	// ...but can raise it.
	hi := speciesBody(name, 2, true)
	hi["safety_level"] = "poison_eat"
	assert.Equal(t, http.StatusOK, env.PUT("/admin/nature/species/"+id, reviewer, hi).Code)

	// A never-safe group cannot go below its floor, and is always flagged.
	res = env.POST("/admin/nature/species", approver, map[string]interface{}{
		"scientific_name": uniqueName("Amanita"), "rank": "species", "group_code": "mushroom", "safety_level": "ok"})
	assert.Equal(t, http.StatusUnprocessableEntity, res.Code)
	assert.Equal(t, "SAFETY_TOO_LOW", res.JSON()["code"])
	res = env.POST("/admin/nature/species", approver, map[string]interface{}{
		"scientific_name": uniqueName("Amanita"), "rank": "species", "group_code": "mushroom", "safety_level": "poison_eat", "never_safe": false})
	require.Equal(t, http.StatusCreated, res.Code)
	assert.Equal(t, true, res.JSON()["data"].(map[string]interface{})["never_safe"])

	// Group templates keep their floors; only approvers edit them.
	tpl := map[string]interface{}{"child_name": "Jamur", "safety_level": "ok", "safety_message": "Jangan dimakan", "facts": []map[string]string{}}
	assert.Equal(t, http.StatusForbidden, env.PUT("/admin/nature/templates/mushroom", reviewer, tpl).Code)
	res = env.PUT("/admin/nature/templates/mushroom", approver, tpl)
	assert.Equal(t, http.StatusUnprocessableEntity, res.Code)
	tpl["safety_level"] = "poison_eat"
	assert.Equal(t, http.StatusOK, env.PUT("/admin/nature/templates/mushroom", approver, tpl).Code)
}

func TestNatureAdmin_ConflictAudioAndLookalikes(t *testing.T) {
	env := NewAPIEnv(t)
	bad := "https://cdn.example.test/bad.mp3"
	env.NatureAdmin().SetAudioChecker(fakeAudio{bad: map[string]bool{bad: true}})
	reviewer := roleSession(t, env, models.AdminRoleReviewer)
	approver := roleSession(t, env, models.AdminRoleApprover)
	name := uniqueName("Anggrek")
	id, _ := createSpecies(t, env, reviewer, name)

	// Stale editor.
	assert.Equal(t, http.StatusConflict, env.PUT("/admin/nature/species/"+id, reviewer, speciesBody(name, 7, false)).Code)

	// Unreachable recording.
	body := speciesBody(name, 1, false)
	body["content"].(map[string]interface{})["name_clip"] = map[string]string{"text": "Bunga", "url": bad}
	res := env.PUT("/admin/nature/species/"+id, reviewer, body)
	assert.Equal(t, http.StatusUnprocessableEntity, res.Code)
	assert.Equal(t, "AUDIO_UNREACHABLE", res.JSON()["code"])

	// Over-long fact.
	body = speciesBody(name, 1, false)
	body["content"].(map[string]interface{})["facts_young"] = []map[string]string{{"text": strings.Repeat("a", 91), "url": ""}}
	res = env.PUT("/admin/nature/species/"+id, reviewer, body)
	assert.Equal(t, http.StatusUnprocessableEntity, res.Code)

	// Duplicate name.
	other, _ := createSpecies(t, env, reviewer, uniqueName("Dahlia"))
	body = speciesBody(name, 1, false)
	_ = other
	dup := env.POST("/admin/nature/species", reviewer, map[string]interface{}{"scientific_name": name, "rank": "species", "group_code": "flower", "safety_level": "ok"})
	assert.Equal(t, http.StatusConflict, dup.Code)

	// Look-alikes are symmetric; removing from a live species needs an approver.
	assert.Equal(t, http.StatusOK, env.PUT("/admin/nature/species/"+id+"/lookalikes", reviewer, map[string]interface{}{"ids": []string{other}}).Code)
	res = env.GET("/admin/nature/species/"+other, reviewer)
	assert.Len(t, res.JSON()["data"].(map[string]interface{})["lookalikes"], 1)
	require.NoError(t, env.DB.Exec("UPDATE nature_species SET status='live' WHERE id = ?", id).Error)
	res = env.PUT("/admin/nature/species/"+id+"/lookalikes", reviewer, map[string]interface{}{"ids": []string{}})
	assert.Equal(t, http.StatusForbidden, res.Code)
	assert.Equal(t, http.StatusOK, env.PUT("/admin/nature/species/"+id+"/lookalikes", approver, map[string]interface{}{"ids": []string{}}).Code)
	assert.Equal(t, http.StatusUnprocessableEntity, env.PUT("/admin/nature/species/"+id+"/lookalikes", approver, map[string]interface{}{"ids": []string{id}}).Code)
}

func TestNatureAdmin_QueueAndCurate(t *testing.T) {
	env := NewAPIEnv(t)
	reviewer := roleSession(t, env, models.AdminRoleReviewer)
	a, b := uniqueName("Plantus"), uniqueName("Reptilus")
	require.NoError(t, env.DB.Exec(`INSERT INTO nature_template_counts (provider, taxon_key, taxon_name, group_code, never_safe, count, last_seen_at)
		VALUES ('plantnet', ?, ?, 'flower', false, 50, now()), ('bioclip', ?, ?, 'reptile', true, 2, now())`,
		"name:"+a, a, "name:"+b, b).Error)

	res := env.GET("/admin/nature/queue", reviewer)
	require.Equal(t, http.StatusOK, res.Code, string(res.Body))
	rows := res.JSON()["data"].([]interface{})
	pos := map[string]int{}
	for i, r := range rows {
		pos[r.(map[string]interface{})["taxon_name"].(string)] = i
	}
	require.Contains(t, pos, a)
	require.Contains(t, pos, b)
	assert.Less(t, pos[b], pos[a], "never-safe groups come first even with fewer photos")

	res = env.POST("/admin/nature/queue/curate", reviewer, map[string]string{"provider": "bioclip", "taxon_key": "name:" + b})
	require.Equal(t, http.StatusOK, res.Code, string(res.Body))
	d := res.JSON()["data"].(map[string]interface{})
	assert.Equal(t, "draft", d["status"])
	assert.Equal(t, true, d["never_safe"])
	assert.NotEqual(t, "ok", d["safety_level"], "a draft never starts weaker than the group template")

	// Repeating returns the same draft; the taxon leaves the queue.
	res = env.POST("/admin/nature/queue/curate", reviewer, map[string]string{"provider": "bioclip", "taxon_key": "name:" + b})
	assert.Equal(t, d["id"], res.JSON()["data"].(map[string]interface{})["id"])
	res = env.GET("/admin/nature/queue", reviewer)
	for _, r := range res.JSON()["data"].([]interface{}) {
		assert.NotEqual(t, b, r.(map[string]interface{})["taxon_name"])
	}

	assert.Equal(t, http.StatusNotFound, env.POST("/admin/nature/queue/curate", reviewer, map[string]string{"provider": "x", "taxon_key": "name:none"}).Code)
	_ = uuid.Nil
}
