package api_test

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"arunika_backend/models"
	"arunika_backend/tests/fixtures"
)

func cardBody(extra map[string]interface{}) map[string]interface{} {
	body := map[string]interface{}{
		"type": "animal", "title": "Alpaka", "file_url": "https://cdn/x.glb",
		"short_code": fmt.Sprintf("AC%d", fixtures.NextSeq()),
	}
	for k, v := range extra {
		body[k] = v
	}
	return body
}

func alpacaContent() map[string]interface{} {
	return map[string]interface{}{
		"english_name": "Alpaca", "english_audio_url": "https://media.haloarunika.com/en/alpaca.mp3",
		"habitat": "Gunung", "food": "Rumput", "height": "± 90 cm",
		"facts": []map[string]interface{}{
			{"text": "Bulunya lembut.", "icon": "fur", "audio_url": "https://media.haloarunika.com/f/1.mp3"},
			{"text": "Suka berteman.", "icon": "friends", "audio_url": ""},
		},
	}
}

func createCard(t *testing.T, env *Env, admin string, extra map[string]interface{}) string {
	t.Helper()
	res := env.do(http.MethodPost, "/admin/content/ar-cards", admin, cardBody(extra))
	require.Equal(t, http.StatusCreated, res.Code, string(res.Body))
	return res.Data()["id"].(string)
}

func factTexts(t *testing.T, card map[string]interface{}) []string {
	t.Helper()
	facts, ok := card["facts"].([]interface{})
	require.True(t, ok, "facts must be an array, got %#v", card["facts"])
	texts := []string{}
	for _, f := range facts {
		texts = append(texts, f.(map[string]interface{})["text"].(string))
	}
	return texts
}

func TestArCardContent_SavedByAdmin_ReturnedToTheApp(t *testing.T) {
	t.Parallel()
	env := NewAPIEnv(t)
	_, admin := adminSession(t, env)
	parent := env.Register(t)

	id := createCard(t, env, admin, alpacaContent())

	card := publicCard(t, env, parent.Token, id)
	assert.Equal(t, "Alpaca", card["english_name"])
	assert.Equal(t, "https://media.haloarunika.com/en/alpaca.mp3", card["english_audio_url"])
	assert.Equal(t, "Gunung", card["habitat"])
	assert.Equal(t, "Rumput", card["food"])
	assert.Equal(t, "± 90 cm", card["height"])
	assert.Equal(t, []string{"Bulunya lembut.", "Suka berteman."}, factTexts(t, card))
}

func TestArCardContent_UpdateReplacesFacts_AndEmptyListClears(t *testing.T) {
	t.Parallel()
	env := NewAPIEnv(t)
	_, admin := adminSession(t, env)
	id := createCard(t, env, admin, alpacaContent())

	body := cardBody(map[string]interface{}{"habitat": "Bukit", "facts": []map[string]interface{}{{"text": "Baru."}}})
	res := env.do(http.MethodPut, "/admin/content/ar-cards/"+id, admin, body)
	require.Equal(t, http.StatusOK, res.Code, string(res.Body))
	card := publicCard(t, env, "", id)
	assert.Equal(t, "Bukit", card["habitat"])
	assert.Equal(t, []string{"Baru."}, factTexts(t, card))

	res = env.do(http.MethodPut, "/admin/content/ar-cards/"+id, admin, cardBody(map[string]interface{}{"facts": []string{}}))
	require.Equal(t, http.StatusOK, res.Code, string(res.Body))
	card = publicCard(t, env, "", id)
	assert.Equal(t, "", card["habitat"])
	assert.Empty(t, factTexts(t, card))
}

func TestArCardContent_CardWithoutContentHasEmptyValues(t *testing.T) {
	t.Parallel()
	env := NewAPIEnv(t)
	// Inserted the way a row from before the migration looks: columns defaulted.
	id := uuid.NewString()
	require.NoError(t, env.DB.Exec(
		"INSERT INTO ar_cards (id, type, title, file_url, short_code) VALUES (?, 'animal', 'Lama', 'https://cdn/x.glb', ?)",
		id, fmt.Sprintf("OL%d", fixtures.NextSeq())).Error)

	card := publicCard(t, env, "", id)

	for _, field := range []string{"english_name", "english_audio_url", "habitat", "food", "height"} {
		assert.Equal(t, "", card[field], field)
	}
	assert.Empty(t, factTexts(t, card))
}

func TestArCardContent_InvalidContentIs400AndChangesNothing(t *testing.T) {
	t.Parallel()
	env := NewAPIEnv(t)
	_, admin := adminSession(t, env)
	id := createCard(t, env, admin, alpacaContent())
	bad := []map[string]interface{}{
		{"facts": []map[string]interface{}{{"text": "1"}, {"text": "2"}, {"text": "3"}, {"text": "4"}, {"text": "5"}, {"text": "6"}}},
		{"facts": []map[string]interface{}{{"text": "x", "audio_url": "javascript:alert(1)"}}},
		{"english_audio_url": "http://x.test/a.mp3"},
		{"facts": "not a list"},
	}

	for _, content := range bad {
		res := env.do(http.MethodPut, "/admin/content/ar-cards/"+id, admin, cardBody(content))
		assert.Equal(t, http.StatusBadRequest, res.Code, "%v %s", content, res.Body)
		res = env.do(http.MethodPost, "/admin/content/ar-cards", admin, cardBody(content))
		assert.Equal(t, http.StatusBadRequest, res.Code, "%v %s", content, res.Body)
	}

	card := publicCard(t, env, "", id)
	assert.Equal(t, []string{"Bulunya lembut.", "Suka berteman."}, factTexts(t, card))
	var count int64
	require.NoError(t, env.DB.Model(&models.ArCards{}).Count(&count).Error)
	assert.EqualValues(t, 1, count)
}

func TestArCardContent_OnlyAnAdminCanWrite(t *testing.T) {
	t.Parallel()
	env := NewAPIEnv(t)
	_, admin := adminSession(t, env)
	parent := env.Register(t)
	id := createCard(t, env, admin, nil)

	for _, token := range []string{"", parent.Token} {
		res := env.do(http.MethodPut, "/admin/content/ar-cards/"+id, token, cardBody(alpacaContent()))
		assert.Contains(t, []int{http.StatusUnauthorized, http.StatusForbidden}, res.Code, string(res.Body))
	}
	assert.Empty(t, factTexts(t, publicCard(t, env, "", id)))
}

func TestArCardContent_UnknownCardUpdateStays404(t *testing.T) {
	t.Parallel()
	env := NewAPIEnv(t)
	_, admin := adminSession(t, env)

	res := env.do(http.MethodPut, "/admin/content/ar-cards/"+uuid.NewString(), admin, cardBody(nil))

	assert.Equal(t, http.StatusNotFound, res.Code, string(res.Body))
}

func TestArCardList_IsOrderedByCreationThenID(t *testing.T) {
	t.Parallel()
	env := NewAPIEnv(t)
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	const idA = "00000000-0000-0000-0000-00000000000a"
	const idB = "00000000-0000-0000-0000-00000000000b"
	const idC = "00000000-0000-0000-0000-00000000000c"
	// Inserted newest first, so insertion order and wanted order differ.
	for i, row := range []struct {
		id  string
		age time.Duration
	}{{idC, 2 * time.Hour}, {idB, time.Hour}, {idA, time.Hour}} {
		require.NoError(t, env.DB.Create(&models.ArCards{
			ID: row.id, Type: "animal", Title: "Card", FileURL: "https://cdn/x.glb",
			ShortCode: fmt.Sprintf("OR%d", i), CreatedAt: base.Add(row.age),
		}).Error)
	}

	res := env.GET("/ar/cards", "")
	require.Equal(t, http.StatusOK, res.Code, string(res.Body))

	ids := []string{}
	for _, c := range res.JSON()["data"].([]interface{}) {
		ids = append(ids, c.(map[string]interface{})["id"].(string))
	}
	assert.Equal(t, []string{idA, idB, idC}, ids)
}
