package api_test

import (
	"bytes"
	"fmt"
	"image"
	"image/jpeg"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"

	"arunika_backend/models"
	"arunika_backend/services"
	"arunika_backend/tests/fixtures"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// liveWord puts a seeded word live with audio, through the admin API.
func liveWord(t *testing.T, env *Env, admin, word string, syllables []string) int64 {
	t.Helper()
	var w models.BhWord
	require.NoError(t, env.DB.Where("word = ?", word).First(&w).Error)
	res := env.PUT(fmt.Sprintf("/admin/bh/words/%d", w.ID), admin, map[string]interface{}{
		"letter": w.Letter, "word": word, "syllables": syllables, "english": "en",
		"model_labels": []string{word}, "status": "live",
		"audio": map[string]interface{}{
			"word": map[string]string{"url": "https://cdn.test/w.mp3"},
			"en":   map[string]string{"url": "https://cdn.test/en.mp3"},
		},
	})
	require.Equal(t, http.StatusOK, res.Code, string(res.Body))
	return w.ID
}

func startHunt(env *Env, token, child string, body map[string]interface{}) *Response {
	return env.POST("/children/"+child+"/bh/hunts", token, body)
}

func TestBh_PackETagAndBilingualGate(t *testing.T) {
	env := NewAPIEnv(t)
	_, admin := adminSession(t, env)
	user := env.Register(t)
	liveWord(t, env, admin, "bola", []string{"bo", "la"})

	res := env.GET("/bh/pack", user.Token)
	require.Equal(t, http.StatusOK, res.Code, string(res.Body))
	assert.NotContains(t, string(res.Body), "en.mp3", "English audio is Premium")
	assert.NotContains(t, string(res.Body), `"buku"`, "only live words")
	tag := headerOf(env, "/bh/pack", user.Token)
	assert.Equal(t, http.StatusNotModified, env.getWithHeader("/bh/pack", user.Token, "If-None-Match", tag).Code)

	fixtures.NewSubscription(t, env.DB, parentOf(t, env, user))
	res = env.getWithHeader("/bh/pack", user.Token, "If-None-Match", tag)
	require.Equal(t, http.StatusOK, res.Code)
	assert.Contains(t, string(res.Body), "en.mp3")
}

func TestBh_QuotaCountsOnFirstCheckAndGates(t *testing.T) {
	env := NewAPIEnv(t)
	_, admin := adminSession(t, env)
	user := env.Register(t)
	child := firstChild(t, env, user)
	bola := liveWord(t, env, admin, "bola", []string{"bo", "la"})

	// A hunt with no photo does not use the quota.
	require.Equal(t, http.StatusCreated, startHunt(env, user.Token, child, map[string]interface{}{"letter": "B"}).Code)
	res := startHunt(env, user.Token, child, map[string]interface{}{"letter": "B"})
	require.Equal(t, http.StatusCreated, res.Code, string(res.Body))
	hunt := res.Data()["id"].(string)

	check := env.POST("/children/"+child+"/bh/checks", user.Token, map[string]interface{}{
		"hunt_id": hunt, "source": "device", "word_id": bola, "save_to_kamus": true,
		"unmatched_labels": []string{"Broom"},
	})
	require.Equal(t, http.StatusCreated, check.Code, string(check.Body))
	assert.Equal(t, "right", check.Data()["outcome"])
	assert.Equal(t, "belajar", check.Data()["mastery"])

	// Replaying the same check with built=true marks it built, once.
	replay := env.POST("/children/"+child+"/bh/checks", user.Token, map[string]interface{}{
		"id": check.Data()["id"], "hunt_id": hunt, "source": "device", "word_id": bola, "built": true,
	})
	require.Equal(t, http.StatusCreated, replay.Code, string(replay.Body))
	var built int64
	env.DB.Model(&models.BhCheck{}).Where("child_id = ? AND built", child).Count(&built)
	assert.EqualValues(t, 1, built)

	second := startHunt(env, user.Token, child, map[string]interface{}{"letter": "B"})
	assert.Equal(t, http.StatusPaymentRequired, second.Code)
	assert.Equal(t, "quota", second.JSON()["reason"])
	assert.NotEmpty(t, second.JSON()["resets_at"])

	level2 := startHunt(env, user.Token, child, map[string]interface{}{"level": 2})
	assert.Equal(t, "premium", level2.JSON()["reason"])
	assert.Equal(t, http.StatusPaymentRequired, env.POST("/children/"+child+"/bh/kamus/export", user.Token, nil).Code)

	report := env.GET("/children/"+child+"/bh/report", user.Token)
	require.Equal(t, http.StatusOK, report.Code, string(report.Body))
	assert.Equal(t, false, report.Data()["full"])
	assert.EqualValues(t, 1, report.Data()["found"])

	kamus := env.GET("/children/"+child+"/bh/kamus", user.Token)
	require.Equal(t, http.StatusOK, kamus.Code, string(kamus.Body))
	assert.Contains(t, string(kamus.Body), `"bola"`)
	assert.Contains(t, string(kamus.Body), `"syllables":["bo","la"]`)

	// "Bukan itu" feeds quality.
	checkID := check.Data()["id"].(string)
	require.Equal(t, http.StatusNoContent,
		env.POST("/children/"+child+"/bh/checks/"+checkID+"/report", user.Token, map[string]interface{}{}).Code)
	q := env.GET("/admin/bh/quality?days=7", admin)
	require.Equal(t, http.StatusOK, q.Code, string(q.Body))
	assert.EqualValues(t, 1, q.Data()["checks"])
	assert.EqualValues(t, 1, q.Data()["report_rate"])
	assert.Contains(t, string(q.Body), `"broom"`)

	// Premium unlocks everything.
	fixtures.NewSubscription(t, env.DB, parentOf(t, env, user))
	assert.Equal(t, http.StatusCreated, startHunt(env, user.Token, child, map[string]interface{}{"level": 2}).Code)
	assert.Equal(t, http.StatusNoContent, env.POST("/children/"+child+"/bh/kamus/export", user.Token, nil).Code)
	full := env.GET("/children/"+child+"/bh/report", user.Token)
	assert.Equal(t, true, full.Data()["full"])

	// Another parent cannot read this child.
	other := env.Register(t)
	assert.Equal(t, http.StatusNotFound, env.GET("/children/"+child+"/bh/kamus", other.Token).Code)
}

func TestBh_OfflineTokenSync(t *testing.T) {
	env := NewAPIEnv(t)
	user := env.Register(t)
	child := firstChild(t, env, user)
	q := env.GET("/children/"+child+"/bh/quota", user.Token)
	require.Equal(t, http.StatusOK, q.Code, string(q.Body))
	token := q.Data()["offline_token"].(string)
	id := uuid.NewString()
	body := map[string]interface{}{"id": id, "letter": "B", "offline_token": token}
	require.Equal(t, http.StatusCreated, startHunt(env, user.Token, child, body).Code)
	again := startHunt(env, user.Token, child, body)
	require.Equal(t, http.StatusCreated, again.Code, "replay is idempotent")
	assert.Equal(t, id, again.Data()["id"])
	bad := startHunt(env, user.Token, child, map[string]interface{}{"offline_token": "x.y"})
	assert.Equal(t, http.StatusBadRequest, bad.Code)
}

func TestBh_ServerCheckLimitsAndAccountDeletion(t *testing.T) {
	env := NewAPIEnv(t)
	user := env.Register(t)
	child := firstChild(t, env, user)
	res := startHunt(env, user.Token, child, map[string]interface{}{"letter": "B"})
	require.Equal(t, http.StatusCreated, res.Code, string(res.Body))
	hunt := res.Data()["id"].(string)

	var img bytes.Buffer
	require.NoError(t, jpeg.Encode(&img, image.NewRGBA(image.Rect(0, 0, 8, 8)), nil))
	send := func() int {
		var body bytes.Buffer
		w := multipart.NewWriter(&body)
		require.NoError(t, w.WriteField("hunt_id", hunt))
		require.NoError(t, w.WriteField("candidates", "[1,2]"))
		f, err := w.CreateFormFile("image", "p.jpg")
		require.NoError(t, err)
		_, _ = f.Write(img.Bytes())
		require.NoError(t, w.Close())
		req := httptest.NewRequest(http.MethodPost, "/children/"+child+"/bh/checks/server", &body)
		req.Header.Set("Authorization", "Bearer "+user.Token)
		req.Header.Set("Content-Type", w.FormDataContentType())
		rec := httptest.NewRecorder()
		env.Router.ServeHTTP(rec, req)
		return rec.Code
	}
	codes := []int{send(), send(), send(), send()}
	assert.Equal(t, http.StatusOK, codes[0])
	assert.Contains(t, codes, http.StatusTooManyRequests)

	require.Equal(t, http.StatusCreated, env.POST("/children/"+child+"/bh/checks", user.Token,
		map[string]interface{}{"hunt_id": hunt, "source": "picker"}).Code)
	require.NoError(t, services.NewAccountDeletionService(env.DB).DeleteAccount(parentOf(t, env, user).ID))
	for _, table := range []string{"bh_checks", "bh_hunts", "bh_hunt_quota", "bh_letter_stats"} {
		var n int64
		env.DB.Table(table).Where("child_id = ?", child).Count(&n)
		assert.Zero(t, n, table)
	}
}
