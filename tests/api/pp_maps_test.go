package api_test

import (
	"net/http"
	"strings"
	"testing"

	"arunika_backend/models"
	"arunika_backend/tests/ppkit"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPpMapCreateFromTemplate(t *testing.T) {
	k := ppkit.New(t)
	f := k.Family()
	id := uuid.New()
	body := ppkit.MapBody(id, "rumah_halaman", "Rumah hamiz")
	body["child_id"] = f.ChildID
	m := k.Do(f, "POST", "/pp/maps", body).Want(http.StatusCreated).Data()

	assert.Equal(t, id.String(), m["id"])
	assert.Equal(t, "Rumah hamiz", m["name"])
	assert.Equal(t, []interface{}{"dalam", "luar"}, m["layers"])
	assert.EqualValues(t, 1, m["rev"])
	assert.EqualValues(t, 0, m["pack_version"])
	assert.Equal(t, f.ChildID.String(), m["child_id"])
	assert.Equal(t, map[string]interface{}{"dalam": 4.0, "luar": 4.0}, m["counts"])
	assert.Equal(t, map[string]interface{}{"child": 0.0, "parent": 10.0}, m["drawn_by"])
	assert.Equal(t, map[string]interface{}{"draft": 0.0, "ready": 0.0, "needs_review": 0.0}, m["hunts"])
	doc := m["doc"].(map[string]interface{})
	assert.Equal(t, id.String(), doc["map_id"])
	assert.Equal(t, "Rumah hamiz", doc["name"])
	assert.EqualValues(t, 1, doc["rev"])

	get := k.Do(f, "GET", "/pp/maps/"+id.String(), nil).Want(http.StatusOK)
	assert.Equal(t, `"1"`, get.Header.Get("ETag"))
	list := k.Do(f, "GET", "/pp/maps", nil).Want(http.StatusOK)
	assert.Len(t, list.List(), 1)
	assert.Equal(t, []interface{}{}, list.JSON()["deleted"])

	k.Do(f, "POST", "/pp/maps", ppkit.MapBody(uuid.New(), "nope", "A")).Want(http.StatusNotFound)
	body = ppkit.MapBody(uuid.New(), "halaman", "A")
	body["child_id"] = uuid.New()
	assert.Equal(t, "CHILD_NOT_FOUND", k.Do(f, "POST", "/pp/maps", body).Want(http.StatusNotFound).ErrCode())
	res := k.Do(f, "POST", "/pp/maps", ppkit.MapBody(uuid.New(), "halaman", strings.Repeat("a", 41)))
	assert.Equal(t, "name", res.Want(http.StatusUnprocessableEntity).JSON()["field"])
	k.Do(f, "POST", "/pp/maps", ppkit.MapBody(uuid.NewSHA1(uuid.Nil, []byte("x")), "halaman", "A")).
		Want(http.StatusBadRequest)
}

func TestPpMapCreateIdempotent(t *testing.T) {
	k := ppkit.New(t)
	f, other := k.Family(), k.Family()
	id := uuid.New()
	body := ppkit.MapBody(id, "halaman", "Taman")
	k.Do(f, "POST", "/pp/maps", body).Want(http.StatusCreated)
	again := k.Do(f, "POST", "/pp/maps", body).Want(http.StatusOK).Data()
	assert.Equal(t, id.String(), again["id"])
	assert.Equal(t, 1, k.Count("SELECT count(*) FROM pp_maps"))

	assert.Equal(t, "ID_CONFLICT", k.Do(other, "POST", "/pp/maps", body).Want(http.StatusConflict).ErrCode())

	k.G(f, "DELETE", "/pp/maps/"+id.String(), nil).Want(http.StatusNoContent)
	assert.Equal(t, "ID_CONFLICT", k.Do(f, "POST", "/pp/maps", body).Want(http.StatusConflict).ErrCode(),
		"a deleted id is not revived")
	list := k.Do(f, "GET", "/pp/maps", nil).Want(http.StatusOK)
	assert.Empty(t, list.List())
	assert.Equal(t, []interface{}{id.String()}, list.JSON()["deleted"])
	k.Do(f, "GET", "/pp/maps/"+id.String(), nil).Want(http.StatusNotFound)
}

func TestPpMapCreateWithDocOffline(t *testing.T) {
	k := ppkit.New(t)
	f := k.Family()
	source := k.NewMap(f, "halaman")
	doc, _ := k.Doc(f, source)

	id := uuid.New()
	doc["map_id"] = id.String()
	ppkit.AddItem(doc, "luar", "new1", "pohon", 0, 0)
	body := ppkit.MapBody(id, "halaman", "Dibuat tanpa internet")
	body["doc"] = doc
	m := k.Do(f, "POST", "/pp/maps", body).Want(http.StatusCreated).Data()
	assert.EqualValues(t, 1, m["rev"])
	assert.Equal(t, map[string]interface{}{"child": 1.0, "parent": 5.0}, m["drawn_by"])
	assert.Equal(t, "Dibuat tanpa internet", m["doc"].(map[string]interface{})["name"])

	// The document must belong to the id and template of the request.
	k.EndPremium(f)
	other := ppkit.MapBody(uuid.New(), "halaman", "B")
	other["doc"] = doc
	res := k.Do(f, "POST", "/pp/maps", other).Want(http.StatusUnprocessableEntity)
	assert.Equal(t, "DOC_INVALID", res.ErrCode())

	k.Exec("UPDATE pp_maps SET deleted_at = now()")
	mismatch := uuid.New()
	doc["map_id"] = mismatch.String()
	wrong := ppkit.MapBody(mismatch, "dalam_rumah", "B")
	wrong["doc"] = doc
	res = k.Do(f, "POST", "/pp/maps", wrong).Want(http.StatusUnprocessableEntity)
	assert.Equal(t, "template", res.JSON()["problems"].([]interface{})[0].(map[string]interface{})["path"])
}

func TestPpMapSaveIfMatch(t *testing.T) {
	k := ppkit.New(t)
	f := k.Family()
	id := k.NewMap(f, "halaman")
	doc, rev := k.Doc(f, id)
	ppkit.AddItem(doc, "luar", "k1", "pohon", 0, 0)
	doc["name"] = "Taman baru"

	res := k.Do(f, "PUT", "/pp/maps/"+id.String(), map[string]interface{}{"doc": doc})
	assert.Equal(t, "IF_MATCH_REQUIRED", res.Want(http.StatusPreconditionRequired).ErrCode())
	k.Do(f, "PUT", "/pp/maps/"+id.String(), map[string]interface{}{"doc": doc}, "If-Match", "abc").Want(http.StatusBadRequest)

	saved := k.SaveDoc(f, id, rev, doc).Want(http.StatusOK).Data()
	assert.EqualValues(t, 2, saved["rev"])
	assert.Equal(t, []interface{}{}, saved["needs_review_hunts"])
	assert.NotEmpty(t, saved["updated_at"])
	after, newRev := k.Doc(f, id)
	assert.Equal(t, 2, newRev)
	assert.EqualValues(t, 2, after["rev"], "the server owns rev")
	assert.Equal(t, "Taman baru", k.Str("SELECT name FROM pp_maps WHERE id = ?", id))

	assert.Equal(t, "VALIDATION_FAILED", k.Do(f, "PUT", "/pp/maps/"+id.String(), "{}", "If-Match", "2").
		Want(http.StatusUnprocessableEntity).ErrCode())
	ppkit.AddItem(doc, "luar", "k2", "roket", 0, 1)
	res = k.SaveDoc(f, id, 2, doc).Want(http.StatusUnprocessableEntity)
	assert.Equal(t, "DOC_INVALID", res.ErrCode())
	problem := res.JSON()["problems"].([]interface{})[0].(map[string]interface{})
	assert.Equal(t, "DOC_UNKNOWN_COMPONENT", problem["code"])
}

func TestPpMapRevConflictReturnsServer(t *testing.T) {
	k := ppkit.New(t)
	f := k.Family()
	id := k.NewMap(f, "halaman")
	doc, rev := k.Doc(f, id)
	doc["name"] = "Dari HP satu"
	k.SaveDoc(f, id, rev, doc).Want(http.StatusOK)

	doc["name"] = "Dari HP dua"
	res := k.SaveDoc(f, id, rev, doc).Want(http.StatusConflict)
	assert.Equal(t, "REV_CONFLICT", res.ErrCode())
	server := res.JSON()["server"].(map[string]interface{})
	assert.EqualValues(t, 2, server["rev"])
	assert.Equal(t, "Dari HP satu", server["doc"].(map[string]interface{})["name"])
}

func TestPpFreeMapLimit(t *testing.T) {
	k := ppkit.New(t)
	f := k.Family()
	first := k.NewMap(f, "halaman")
	k.NewMap(f, "dalam_rumah")
	res := k.Do(f, "POST", "/pp/maps", ppkit.MapBody(uuid.New(), "halaman", "Ketiga")).Want(http.StatusForbidden)
	assert.Equal(t, "PREMIUM_REQUIRED", res.ErrCode())
	assert.Equal(t, "maps", res.JSON()["limit"])

	k.G(f, "DELETE", "/pp/maps/"+first.String(), nil).Want(http.StatusNoContent)
	k.NewMap(f, "halaman")
	k.Premium(f)
	k.NewMap(f, "halaman")
}

func TestPpPremiumTemplateLocked(t *testing.T) {
	k := ppkit.New(t)
	f := k.Family()
	templates := k.Do(f, "GET", "/pp/templates", nil).Want(http.StatusOK).List()
	require.Len(t, templates, 4)
	school := templates[3].(map[string]interface{})
	assert.Equal(t, "sekolah", school["id"])
	assert.Equal(t, true, school["locked"])
	res := k.Do(f, "POST", "/pp/maps", ppkit.MapBody(uuid.New(), "sekolah", "Sekolah")).Want(http.StatusForbidden)
	assert.Equal(t, "template", res.JSON()["limit"])

	k.Premium(f)
	templates = k.Do(f, "GET", "/pp/templates", nil).List()
	assert.Equal(t, false, templates[3].(map[string]interface{})["locked"])
	k.NewMap(f, "sekolah")
}

func TestPpIdeasLocked(t *testing.T) {
	k := ppkit.New(t)
	f := k.Family()
	locked := func() map[string]bool {
		out := map[string]bool{}
		for _, i := range k.Do(f, "GET", "/pp/ideas", nil).Want(http.StatusOK).List() {
			idea := i.(map[string]interface{})
			require.NotEmpty(t, idea["steps"])
			out[idea["name"].(string)] = idea["locked"].(bool)
		}
		return out
	}
	assert.Equal(t, map[string]bool{"Dari kamar ke halaman": false, "Petualangan kamar": false, "Ulang tahun": true}, locked())
	k.Premium(f)
	assert.False(t, locked()["Ulang tahun"])
}

func TestPpDowngradeKeepsContent(t *testing.T) {
	k := ppkit.New(t)
	f := k.Family()
	k.Premium(f)
	ids := []uuid.UUID{k.NewMap(f, "sekolah"), k.NewMap(f, "halaman"), k.NewMap(f, "dalam_rumah")}
	hunt := k.NewHunt(f, ids[2])
	clues := ppkit.SafeClues()
	clues[2]["is_treasure"] = false
	clues = append(clues, ppkit.Clue(4, "dalam", 5, 14, false, "Empat"), ppkit.Clue(5, "dalam", 7, 14, true, "Harta"))
	k.SaveHunt(f, hunt, ppkit.HuntBody("Panjang", 1, ppkit.Ticked, clues)).Want(http.StatusOK)
	k.Ready(f, hunt).Want(http.StatusOK)

	k.EndPremium(f)
	for _, id := range ids {
		doc, rev := k.Doc(f, id)
		doc["name"] = "Masih bisa diubah"
		k.SaveDoc(f, id, rev, doc).Want(http.StatusOK)
	}
	assert.Equal(t, "ready", k.HuntData(f, hunt)["status"], "a ready hunt stays playable")
	k.Do(f, "POST", "/pp/hunts/"+hunt.String()+"/plays",
		map[string]interface{}{"id": uuid.New(), "started_at": "2026-12-08T01:00:00Z"}).Want(http.StatusCreated)
	// Saving needs the free limit again.
	res := k.SaveHunt(f, hunt, ppkit.HuntBody("Panjang", 2, ppkit.Ticked, clues)).Want(http.StatusOK)
	problems := res.Data()["problems"].([]interface{})
	require.Len(t, problems, 1)
	assert.Equal(t, "PREMIUM_REQUIRED", problems[0].(map[string]interface{})["code"])
	assert.Equal(t, "PREMIUM_REQUIRED", k.Ready(f, hunt).Want(http.StatusUnprocessableEntity).
		JSON()["problems"].([]interface{})[0].(map[string]interface{})["code"])
}

func TestPpFlagOffAllRoutes(t *testing.T) {
	k := ppkit.New(t, "")
	f := k.Family()
	id := uuid.NewString()
	routes := ppRouteList(k)
	require.Greater(t, len(routes), 35)
	for _, r := range routes {
		path := strings.NewReplacer(":id", id, ":member_id", id).Replace(r.path)
		res := k.G(f, r.method, path, nil)
		assert.Equal(t, http.StatusForbidden, res.Code, "%s %s", r.method, r.path)
		assert.Equal(t, "FEATURE_DISABLED", res.ErrCode(), "%s %s", r.method, r.path)
		assert.Equal(t, models.FeatureFlagPetaPetualangan, res.JSON()["flag"])
	}
	// The gate and the signed media route are not behind the flag.
	k.Req("GET", "/pp/media/nonsense", "", nil).Want(http.StatusNotFound)
	k.Do(f, "POST", "/parent-gate/challenge", "{}").Want(http.StatusCreated)
}

type ppRouteRef struct{ method, path string }

// ppRouteList reads the signed-in /pp routes from the router itself.
func ppRouteList(k *ppkit.Kit) []ppRouteRef {
	var out []ppRouteRef
	for _, r := range k.Router.Routes() {
		if strings.HasPrefix(r.Path, "/pp/") && r.Path != "/pp/media/:token" {
			out = append(out, ppRouteRef{r.Method, r.Path})
		}
	}
	return out
}
