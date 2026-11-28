package api_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"arunika_backend/models"
)

// The generic categories table is the Belajar menu: four fixed rows, one per
// Belajar hub card, holding the card's name and icon image. On/off lives in
// feature flags.

type menuRow struct {
	ID          string  `json:"id"`
	Key         *string `json:"key"`
	Name        string  `json:"name"`
	Description string  `json:"description"`
	ImageURL    string  `json:"image_url"`
}

func belajarMenu(t *testing.T, env *Env, token string) map[string]menuRow {
	t.Helper()
	res := env.GET("/categories", token)
	require.Equal(t, http.StatusOK, res.Code, string(res.Body))
	var body struct {
		Data []menuRow `json:"data"`
	}
	require.NoError(t, json.Unmarshal(res.Body, &body))
	out := map[string]menuRow{}
	for _, r := range body.Data {
		require.NotNil(t, r.Key, "unkeyed row served: %+v", r)
		out[*r.Key] = r
	}
	return out
}

func TestBelajarMenu_GuestReadsTheFourSeededCards(t *testing.T) {
	t.Parallel()
	env := NewAPIEnv(t)
	// A legacy unkeyed row must never be served.
	require.NoError(t, env.DB.Create(&models.Categories{Name: "Legacy", ImageUrl: ""}).Error)

	menu := belajarMenu(t, env, "")

	assert.Len(t, menu, 4)
	assert.Equal(t, "Kartu AR", menu["kartu_ar"].Name)
	assert.Equal(t, "Dongeng", menu["dongeng"].Name)
	assert.Equal(t, "Angka", menu["angka"].Name)
	assert.Equal(t, "Huruf", menu["huruf"].Name)
	assert.Equal(t, "Kenal huruf A sampai Z", menu["huruf"].Description)
	assert.Equal(t, "Lihat hewan jadi nyata lewat kamera", menu["kartu_ar"].Description)
	for _, r := range menu {
		assert.Empty(t, r.ImageURL)
	}

	flags := env.GET("/app/feature-flags", "")
	require.Equal(t, http.StatusOK, flags.Code, string(flags.Body))
	assert.Contains(t, string(flags.Body), `"belajar_kartu_ar"`)
	assert.Contains(t, string(flags.Body), `"belajar_dongeng"`)
}

func TestBelajarMenu_AdminChangesNameSubtitleAndImageOnly(t *testing.T) {
	t.Parallel()
	env := NewAPIEnv(t)
	_, admin := adminSession(t, env)
	huruf := belajarMenu(t, env, "")["huruf"]

	res := env.PUT("/admin/content/categories/"+huruf.ID, admin, map[string]interface{}{
		"key": "dongeng", "name": "Huruf Seru", "description": "Ayo baca!", "image_url": "https://media.haloarunika.com/img/huruf.png",
	})
	require.Equal(t, http.StatusOK, res.Code, string(res.Body))

	got := belajarMenu(t, env, "")
	assert.Equal(t, "Huruf Seru", got["huruf"].Name)
	assert.Equal(t, "Ayo baca!", got["huruf"].Description)
	assert.Equal(t, "https://media.haloarunika.com/img/huruf.png", got["huruf"].ImageURL)
	assert.Equal(t, "Dongeng", got["dongeng"].Name, "key must not move")
}

func TestBelajarMenu_BadImageIsRejected(t *testing.T) {
	t.Parallel()
	env := NewAPIEnv(t)
	_, admin := adminSession(t, env)
	angka := belajarMenu(t, env, "")["angka"]

	for url, code := range map[string]string{
		"http://media.haloarunika.com/a.png":     "INVALID_URL",
		"https://github.com/o/r/blob/main/a.png": "NOT_A_FILE",
		"https://media.haloarunika.com/a.mp3":    "WRONG_KIND",
	} {
		res := env.PUT("/admin/content/categories/"+angka.ID, admin, map[string]interface{}{"name": "Angka", "image_url": url})
		assert.Equal(t, http.StatusBadRequest, res.Code, url)
		assert.Equal(t, code, res.JSON()["code"], url)
	}
	assert.Empty(t, belajarMenu(t, env, "")["angka"].ImageURL)
}

func TestBelajarMenu_CreateDeleteAndHideAreRefused(t *testing.T) {
	t.Parallel()
	env := NewAPIEnv(t)
	_, admin := adminSession(t, env)
	dongeng := belajarMenu(t, env, "")["dongeng"]

	for name, res := range map[string]*Response{
		"create":     env.POST("/admin/content/categories", admin, map[string]interface{}{"name": "Baru", "image_url": ""}),
		"delete":     env.DELETE("/admin/content/categories/"+dongeng.ID, admin),
		"visibility": env.do(http.MethodPatch, "/admin/content/categories/"+dongeng.ID+"/visibility", admin, map[string]interface{}{"hidden": true}),
	} {
		assert.Equal(t, http.StatusConflict, res.Code, name)
		assert.Equal(t, "MENU_FIXED", res.JSON()["code"], name)
	}
	assert.Len(t, belajarMenu(t, env, ""), 4)
}
