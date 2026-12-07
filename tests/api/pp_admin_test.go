package api_test

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"arunika_backend/petualangan"
	"arunika_backend/tests/ppkit"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func componentFields(c map[string]interface{}) map[string]interface{} {
	out := map[string]interface{}{}
	for _, k := range []string{"name", "grp", "app_tab", "layer", "w", "h", "is_path", "unsafe", "blocking",
		"rotatable", "connects", "links_layer", "visible", "sort"} {
		out[k] = c[k]
	}
	return out
}

func TestAdminPpComponentUpdate(t *testing.T) {
	k := ppkit.New(t)
	admin := k.Admin("editor", "pp_content")
	list := k.Req("GET", "/admin/pp/components?page_size=200", admin.Token, nil).Want(http.StatusOK)
	assert.Len(t, list.List(), 32)
	assert.EqualValues(t, 32, list.JSON()["total"])
	assert.Len(t, k.Req("GET", "/admin/pp/components?grp=jalur", admin.Token, nil).List(), 2)
	paged := k.Req("GET", "/admin/pp/components?page=2&page_size=30", admin.Token, nil)
	assert.Len(t, paged.List(), 2)

	one := k.Req("GET", "/admin/pp/components/pohon", admin.Token, nil).Want(http.StatusOK).Data()
	for _, key := range []string{"id", "svg_url", "svg_bytes", "used_in_maps", "in_pack", "changed_since_pack", "blocking"} {
		assert.Contains(t, one, key)
	}
	body := componentFields(one)
	body["blocking"], body["name"] = true, "Pohon besar"
	delete(body, "visible")
	saved := k.Req("PUT", "/admin/pp/components/pohon", admin.Token, body).Want(http.StatusOK).Data()
	assert.Equal(t, true, saved["blocking"])
	assert.Equal(t, true, saved["visible"], "an omitted visible is kept")
	assert.Equal(t, 1, k.Count("SELECT count(*) FROM admin_audit_log WHERE action = 'pp.update' AND entity_id = 'pohon'"))

	for field, value := range map[string]interface{}{
		"name": "", "grp": "x", "app_tab": "x", "layer": "x", "w": 5, "h": 0, "sort": -1, "id": "lain",
	} {
		bad := componentFields(one)
		bad[field] = value
		res := k.Req("PUT", "/admin/pp/components/pohon", admin.Token, bad).Want(http.StatusUnprocessableEntity)
		assert.Equal(t, field, res.JSON()["field"])
	}
	path := componentFields(one)
	path["is_path"], path["w"] = true, 2
	k.Req("PUT", "/admin/pp/components/pohon", admin.Token, path).Want(http.StatusUnprocessableEntity)
	k.Req("PUT", "/admin/pp/components/nope", admin.Token, componentFields(one)).Want(http.StatusNotFound)

	created := componentFields(one)
	created["id"] = "pohon_kelapa"
	delete(created, "app_tab")
	got := k.Req("POST", "/admin/pp/components", admin.Token, created).Want(http.StatusCreated).Data()
	assert.Equal(t, "gambar", got["app_tab"])
	assert.Equal(t, "COMPONENT_EXISTS", k.Req("POST", "/admin/pp/components", admin.Token, created).Want(http.StatusConflict).ErrCode())
	created["id"] = "Bad Id"
	k.Req("POST", "/admin/pp/components", admin.Token, created).Want(http.StatusUnprocessableEntity)

	base := map[string]string{"id": "pasir", "name": "Pasir", "kind": "outside"}
	k.Req("POST", "/admin/pp/bases", admin.Token, base).Want(http.StatusCreated)
	k.Req("POST", "/admin/pp/bases", admin.Token, base).Want(http.StatusConflict)
	k.Req("POST", "/admin/pp/bases", admin.Token, map[string]string{"id": "pohon", "name": "P", "kind": "outside"}).Want(http.StatusConflict)
	for field, value := range map[string]string{"id": "A B", "name": "", "kind": "sky"} {
		bad := map[string]string{"id": "lantai_baru", "name": "Lantai", "kind": "inside"}
		bad[field] = value
		res := k.Req("POST", "/admin/pp/bases", admin.Token, bad).Want(http.StatusUnprocessableEntity)
		assert.Equal(t, field, res.JSON()["field"])
	}
	bases := k.Req("GET", "/admin/pp/bases", admin.Token, nil).Want(http.StatusOK).List()
	require.Len(t, bases, 4)
	for _, key := range []string{"id", "name", "kind", "svg_url", "svg_bytes"} {
		assert.Contains(t, bases[0], key)
	}
}

func TestAdminPpSvgUploadReasons(t *testing.T) {
	k := ppkit.New(t)
	admin := k.Admin("editor", "pp_content")
	url_ := "/admin/pp/components/pohon/svg"
	svg := func(inner string) []byte {
		return []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24">` + inner + `</svg>`)
	}
	for reason, data := range map[string][]byte{
		"element:script": svg(`<script>alert(1)</script>`),
		"attr:onload":    svg(`<rect onload="x()"/>`),
		"no_viewbox":     []byte(`<svg xmlns="http://www.w3.org/2000/svg"></svg>`),
		"doctype":        append([]byte(`<!DOCTYPE svg>`), svg("")...),
		"too_large":      svg("<title>" + strings.Repeat("a", 41<<10) + "</title>"),
		"not_svg":        []byte(`<html></html>`),
	} {
		res := k.Upload(url_, admin.Token, data).Want(http.StatusUnprocessableEntity)
		assert.Equal(t, "SVG_INVALID", res.ErrCode(), reason)
		assert.Equal(t, reason, res.JSON()["reason"])
	}
	assert.Equal(t, "BODY_TOO_LARGE", k.Upload(url_, admin.Token, make([]byte, 70<<10)).Want(http.StatusRequestEntityTooLarge).ErrCode())
	assert.Zero(t, k.Count("SELECT count(*) FROM pp_components WHERE svg_key IS NOT NULL"))

	data := ppkit.SVG("pohon")
	sum := sha256.Sum256(data)
	saved := k.Upload(url_, admin.Token, data).Want(http.StatusOK).Data()
	assert.Equal(t, hex.EncodeToString(sum[:]), saved["svg_sha256"])
	assert.EqualValues(t, len(data), saved["svg_bytes"])
	parsed, err := url.Parse(saved["svg_url"].(string))
	require.NoError(t, err)
	served := k.Req("GET", parsed.Path, "", nil).Want(http.StatusOK)
	assert.Equal(t, data, served.Body)
	assert.Contains(t, served.Header.Get("Content-Security-Policy"), "sandbox")

	k.Upload("/admin/pp/components/nope/svg", admin.Token, data).Want(http.StatusNotFound)
	k.Upload("/admin/pp/bases/nope/svg", admin.Token, data).Want(http.StatusNotFound)
	big := svg("<title>" + strings.Repeat("a", 60<<10) + "</title>")
	k.Upload("/admin/pp/bases/halaman_v2/svg", admin.Token, big).Want(http.StatusOK)
	k.Req("POST", url_, admin.Token, "{}").Want(http.StatusBadRequest)
}

func zipFiles(t *testing.T, data []byte) map[string][]byte {
	t.Helper()
	r, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	require.NoError(t, err)
	out := map[string][]byte{}
	for _, f := range r.File {
		rc, err := f.Open()
		require.NoError(t, err)
		body, err := io.ReadAll(rc)
		require.NoError(t, err)
		require.NoError(t, rc.Close())
		out[f.Name] = body
	}
	return out
}

type packManifest struct {
	Pack       string `json:"pack"`
	Version    int    `json:"version"`
	Components []struct {
		ID      string `json:"id"`
		Svg     string `json:"svg"`
		Sha256  string `json:"sha256"`
		Visible bool   `json:"visible"`
		Unsafe  bool   `json:"unsafe"`
	} `json:"components"`
	Bases []struct {
		ID     string `json:"id"`
		Svg    string `json:"svg"`
		Sha256 string `json:"sha256"`
	} `json:"bases"`
	Templates []struct {
		ID string `json:"id"`
	} `json:"templates"`
}

// download fetches a published pack and checks every hash in it.
func download(t *testing.T, k *ppkit.Kit, published map[string]interface{}) packManifest {
	t.Helper()
	parsed, err := url.Parse(published["url"].(string))
	require.NoError(t, err)
	data := k.Req("GET", parsed.Path, "", nil).Want(http.StatusOK).Body
	sum := sha256.Sum256(data)
	require.Equal(t, published["sha256"], hex.EncodeToString(sum[:]))
	require.EqualValues(t, published["size_bytes"], len(data))
	files := zipFiles(t, data)
	var m packManifest
	require.NoError(t, json.Unmarshal(files["manifest.json"], &m))
	hashes := map[string]string{}
	for _, c := range m.Components {
		hashes[c.Svg] = c.Sha256
	}
	for _, b := range m.Bases {
		hashes[b.Svg] = b.Sha256
	}
	require.Len(t, files, len(hashes)+1)
	for name, want := range hashes {
		assert.Regexp(t, `^svg/[a-z][a-z0-9_]{1,31}\.svg$`, name)
		got := sha256.Sum256(files[name])
		assert.Equal(t, want, hex.EncodeToString(got[:]), name)
	}
	return m
}

func TestPpPublishPackZip(t *testing.T) {
	k := ppkit.New(t)
	admin := k.Admin("editor", "pp_content")
	family := k.Family()
	assert.Nil(t, k.Do(family, "GET", "/pp/packs/latest", nil).Want(http.StatusOK).JSON()["data"])

	check := k.Req("POST", "/admin/pp/packs/validate", admin.Token, map[string]string{}).Want(http.StatusOK).Data()
	assert.Equal(t, false, check["ok"])
	first := check["errors"].([]interface{})[0].(map[string]interface{})
	assert.Equal(t, "missing_svg", first["reason"])
	assert.NotEmpty(t, first["component_id"])
	res := k.Publish(admin, false).Want(http.StatusUnprocessableEntity)
	assert.Equal(t, "PACK_INVALID", res.ErrCode())
	assert.NotEmpty(t, res.JSON()["errors"])

	k.UploadAllArt(admin)
	check = k.Req("POST", "/admin/pp/packs/validate", admin.Token, map[string]string{}).Want(http.StatusOK).Data()
	require.Equal(t, true, check["ok"], "%v", check["errors"])
	assert.Equal(t, []interface{}{}, check["errors"])
	assert.Equal(t, []interface{}{}, check["unsafe_turned_on"])

	published := k.Publish(admin, false).Want(http.StatusCreated).Data()
	assert.EqualValues(t, 1, published["version"])
	assert.EqualValues(t, 0, published["hunts_marked_needs_review"])
	assert.Less(t, published["size_bytes"].(float64), float64(3<<20))
	m := download(t, k, published)
	assert.Equal(t, "komponen", m.Pack)
	assert.Len(t, m.Components, 32)
	assert.Len(t, m.Bases, 3)
	assert.Len(t, m.Templates, 4)

	latest := k.Do(family, "GET", "/pp/packs/latest", nil).Want(http.StatusOK).Data()
	assert.EqualValues(t, 1, latest["version"])
	assert.Equal(t, published["sha256"], latest["sha256"])
	assert.NotEmpty(t, latest["published_at"])
	assert.Equal(t, "PACK_UNCHANGED", k.Publish(admin, false).Want(http.StatusConflict).ErrCode())

	packs := k.Req("GET", "/admin/pp/packs", admin.Token, nil).Want(http.StatusOK)
	require.Len(t, packs.List(), 1)
	assert.Contains(t, packs.List()[0].(map[string]interface{})["published_by_email"], "@example.test")
	one := k.Req("GET", "/admin/pp/components/pohon", admin.Token, nil).Data()
	assert.EqualValues(t, 1, one["in_pack"])
	assert.Equal(t, false, one["changed_since_pack"])
	k.Upload("/admin/pp/components/pohon/svg", admin.Token, ppkit.SVG("baru")).Want(http.StatusOK)
	one = k.Req("GET", "/admin/pp/components/pohon", admin.Token, nil).Data()
	assert.Equal(t, true, one["changed_since_pack"])
	assert.Equal(t, 1, k.Count("SELECT count(*) FROM admin_audit_log WHERE entity_type = 'pp_pack' AND entity_id = '1'"))
}

func TestPpPackRoundTrip(t *testing.T) {
	k := ppkit.New(t)
	admin := k.Admin("editor", "pp_content")
	family := k.Family()
	k.UploadAllArt(admin)
	v1 := download(t, k, k.Publish(admin, false).Want(http.StatusCreated).Data())

	mapID := k.NewMap(family, "halaman")
	doc, rev := k.Doc(family, mapID)
	ppkit.AddItem(doc, "luar", "k1", "kotak_surat", 0, 0)
	doc["pack"] = map[string]interface{}{"id": "komponen", "version": 1}
	k.SaveDoc(family, mapID, rev, doc).Want(http.StatusOK)

	one := k.Req("GET", "/admin/pp/components/kotak_surat", admin.Token, nil).Data()
	body := componentFields(one)
	body["visible"] = false
	k.Req("PUT", "/admin/pp/components/kotak_surat", admin.Token, body).Want(http.StatusOK)
	v2 := download(t, k, k.Publish(admin, false).Want(http.StatusCreated).Data())
	assert.Equal(t, v1.Version+1, v2.Version)

	// The v1 document still validates against the v2 library.
	meta := petualangan.PackMeta{}
	require.Len(t, v2.Components, len(v1.Components))
	rows := k.Req("GET", "/admin/pp/components?page_size=200", admin.Token, nil).List()
	for _, c := range v2.Components {
		for _, row := range rows {
			r := row.(map[string]interface{})
			if r["id"] == c.ID {
				meta[c.ID] = petualangan.ComponentMeta{
					Layer: r["layer"].(string), W: int(r["w"].(float64)), H: int(r["h"].(float64)),
					IsPath: r["is_path"].(bool), Unsafe: r["unsafe"].(bool), Blocking: r["blocking"].(bool),
					Rotatable: r["rotatable"].(bool), LinksLayer: r["links_layer"].(bool),
				}
			}
		}
		if c.ID == "kotak_surat" {
			assert.False(t, c.Visible)
		}
	}
	saved, rev := k.Doc(family, mapID)
	raw, err := json.Marshal(saved)
	require.NoError(t, err)
	_, problems := petualangan.CheckDoc(raw, mapID.String(), meta)
	assert.Empty(t, problems)
	k.SaveDoc(family, mapID, rev, saved).Want(http.StatusOK)
}

func TestPpPackNeverRemovesComponent(t *testing.T) {
	k := ppkit.New(t)
	admin := k.Admin("editor", "pp_content")
	k.UploadAllArt(admin)
	k.Publish(admin, false).Want(http.StatusCreated)

	// There is no route to delete one, and a hidden one still ships.
	k.Req("DELETE", "/admin/pp/components/pohon", admin.Token, nil).Want(http.StatusNotFound)
	k.Exec("UPDATE pp_components SET visible = FALSE, svg_key = NULL, svg_sha256 = NULL WHERE id = 'pohon'")
	res := k.Publish(admin, false).Want(http.StatusUnprocessableEntity)
	assert.Equal(t, "pohon", res.JSON()["errors"].([]interface{})[0].(map[string]interface{})["component_id"])

	// A new, hidden, unused component may wait for its artwork.
	k.Upload("/admin/pp/components/pohon/svg", admin.Token, ppkit.SVG("pohon lagi")).Want(http.StatusOK)
	k.Exec(`INSERT INTO pp_components (id, name, grp, app_tab, layer, w, h, visible, sort)
		VALUES ('nanti', 'Nanti', 'alam', 'gambar', 'luar', 1, 1, FALSE, 999)`)
	m := download(t, k, k.Publish(admin, false).Want(http.StatusCreated).Data())
	assert.Len(t, m.Components, 32)

	// Artwork changed behind the back office is caught.
	k.Exec("UPDATE pp_components SET svg_sha256 = repeat('0', 64) WHERE id = 'bunga'")
	res = k.Publish(admin, false).Want(http.StatusUnprocessableEntity)
	assert.Equal(t, "hash_mismatch", res.JSON()["errors"].([]interface{})[0].(map[string]interface{})["reason"])
	k.Exec("UPDATE pp_components SET svg_key = 'pp/svg/gone.svg' WHERE id = 'bunga'")
	res = k.Publish(admin, false).Want(http.StatusUnprocessableEntity)
	assert.Equal(t, "unreadable", res.JSON()["errors"].([]interface{})[0].(map[string]interface{})["reason"])
}

// hunt next to a tree, then the tree turns unsafe.
func unsafeSetup(k *ppkit.Kit) (ppkit.Admin, *ppkit.Family, ppkit.Hunt, map[string]interface{}) {
	admin := k.Admin("editor", "pp_content")
	family := k.Family()
	k.UploadAllArt(admin)
	k.Publish(admin, false).Want(http.StatusCreated)
	hunt := k.ReadyHunt(family)
	one := k.Req("GET", "/admin/pp/components/kasur", admin.Token, nil).Data()
	return admin, family, hunt, componentFields(one)
}

func TestAdminPpUnsafeImpact(t *testing.T) {
	k := ppkit.New(t)
	admin, _, _, _ := unsafeSetup(k)
	got := k.Req("GET", "/admin/pp/components/kasur/unsafe-impact", admin.Token, nil).Want(http.StatusOK).Data()
	assert.Equal(t, map[string]interface{}{"hunts": 1.0, "maps": 1.0}, got)
	got = k.Req("GET", "/admin/pp/components/pohon/unsafe-impact", admin.Token, nil).Data()
	assert.Equal(t, map[string]interface{}{"hunts": 0.0, "maps": 0.0}, got)
	k.Req("GET", "/admin/pp/components/nope/unsafe-impact", admin.Token, nil).Want(http.StatusNotFound)
}

func TestPpPublishUnsafeMarksNeedsReview(t *testing.T) {
	k := ppkit.New(t)
	admin, family, hunt, kasur := unsafeSetup(k)
	kasur["unsafe"] = true
	k.Req("PUT", "/admin/pp/components/kasur", admin.Token, kasur).Want(http.StatusOK)
	assert.Equal(t, "ready", k.HuntData(family, hunt.ID)["status"], "nothing changes before the publish")

	res := k.Publish(admin, false).Want(http.StatusUnprocessableEntity)
	assert.Equal(t, "CONFIRM_REQUIRED", res.ErrCode())
	assert.Equal(t, []interface{}{map[string]interface{}{"component_id": "kasur", "hunts": 1.0}}, res.JSON()["unsafe_turned_on"])
	published := k.Publish(admin, true).Want(http.StatusCreated).Data()
	assert.EqualValues(t, 1, published["hunts_marked_needs_review"])
	h := k.HuntData(family, hunt.ID)
	assert.Equal(t, "needs_review", h["status"])
	assert.Equal(t, true, h["clues"].([]interface{})[0].(map[string]interface{})["needs_move"])
	assert.Equal(t, 1, k.Count("SELECT count(*) FROM notifications WHERE user_id = ? AND type = 'pp_hunt_needs_review'", family.ID))
}

func TestAdminPpTemplatesValidateDoc(t *testing.T) {
	k := ppkit.New(t)
	admin := k.Admin("editor", "pp_content")
	list := k.Req("GET", "/admin/pp/templates", admin.Token, nil).Want(http.StatusOK).List()
	require.Len(t, list, 4)
	row := list[0].(map[string]interface{})
	for _, key := range []string{"id", "name", "description", "layers", "doc", "premium", "age_min", "age_max", "status", "sort"} {
		assert.Contains(t, row, key)
	}
	// Every seeded template passes its own validation.
	for _, item := range list {
		r := item.(map[string]interface{})
		delete(r, "updated_at")
		id := r["id"].(string)
		delete(r, "id")
		k.Req("PUT", "/admin/pp/templates/"+id, admin.Token, r).Want(http.StatusOK)
		r["id"] = id
	}

	body := map[string]interface{}{}
	for key, v := range row {
		body[key] = v
	}
	doc := row["doc"].(map[string]interface{})
	doc["template"] = "kebun"
	body["id"], body["status"] = "kebun", "draft"
	k.Req("POST", "/admin/pp/templates", admin.Token, body).Want(http.StatusCreated)
	assert.Equal(t, "ID_CONFLICT", k.Req("POST", "/admin/pp/templates", admin.Token, body).Want(http.StatusConflict).ErrCode())
	k.Req("PUT", "/admin/pp/templates/none", admin.Token, body).Want(http.StatusUnprocessableEntity)

	ppkit.AddItem(doc, doc["layers"].([]interface{})[0].(map[string]interface{})["id"].(string), "zz", "roket", 0, 0)
	res := k.Req("PUT", "/admin/pp/templates/kebun", admin.Token, body).Want(http.StatusUnprocessableEntity)
	assert.Equal(t, "DOC_INVALID", res.ErrCode())
	assert.NotEmpty(t, res.JSON()["problems"])

	for field, value := range map[string]interface{}{
		"name": "", "description": strings.Repeat("x", 201), "status": "gone", "sort": -1, "age_min": 1,
		"layers": []string{"dalam", "luar", "atap"},
	} {
		bad := map[string]interface{}{}
		for key, v := range body {
			bad[key] = v
		}
		good := list[1].(map[string]interface{})
		bad["doc"], bad["layers"], bad["id"] = good["doc"], good["layers"], good["id"]
		bad[field] = value
		res := k.Req("PUT", "/admin/pp/templates/"+good["id"].(string), admin.Token, bad).Want(http.StatusUnprocessableEntity)
		assert.Equal(t, field, res.JSON()["field"])
	}
	missing := map[string]interface{}{}
	for key, v := range list[1].(map[string]interface{}) {
		missing[key] = v
	}
	missing["id"] = "hilang"
	d := missing["doc"].(map[string]interface{})
	d["template"] = "hilang"
	k.Req("PUT", "/admin/pp/templates/hilang", admin.Token, missing).Want(http.StatusNotFound)
}

func TestAdminPpIdeas(t *testing.T) {
	k := ppkit.New(t)
	admin := k.Admin("editor", "pp_content")
	require.Len(t, k.Req("GET", "/admin/pp/ideas", admin.Token, nil).Want(http.StatusOK).List(), 3)
	step := func(c, l string) map[string]string { return map[string]string{"component_id": c, "layer": l} }
	body := map[string]interface{}{
		"name": "Pagi di rumah", "age_min": 3, "age_max": 7, "premium": false, "status": "live",
		"steps": []interface{}{step("kasur", "dalam"), step("sofa", "dalam"), step("peti", "luar")},
	}
	created := k.Req("POST", "/admin/pp/ideas", admin.Token, body).Want(http.StatusCreated).Data()
	id := created["id"].(string)
	body["name"] = "Sore"
	assert.Equal(t, "Sore", k.Req("PUT", "/admin/pp/ideas/"+id, admin.Token, body).Want(http.StatusOK).Data()["name"])
	k.Req("PUT", "/admin/pp/ideas/"+uuid.NewString(), admin.Token, body).Want(http.StatusNotFound)

	family := k.Family()
	assert.Len(t, k.Do(family, "GET", "/pp/ideas", nil).List(), 4)
	for field, value := range map[string]interface{}{
		"name": "", "status": "x", "age_min": 1, "age_max": 2,
		"steps": []interface{}{step("kasur", "dalam")},
	} {
		bad := map[string]interface{}{}
		for key, v := range body {
			bad[key] = v
		}
		bad[field] = value
		res := k.Req("POST", "/admin/pp/ideas", admin.Token, bad).Want(http.StatusUnprocessableEntity)
		assert.Equal(t, field, res.JSON()["field"])
	}
	for reason, steps := range map[string][]interface{}{
		"unknown_component": {step("roket", "dalam"), step("sofa", "dalam"), step("peti", "luar")},
		"layer_mismatch":    {step("kasur", "luar"), step("sofa", "dalam"), step("peti", "luar")},
	} {
		body["steps"] = steps
		assert.Equal(t, reason, k.Req("POST", "/admin/pp/ideas", admin.Token, body).Want(http.StatusUnprocessableEntity).JSON()["reason"])
	}
}

func audioAsset(k *ppkit.Kit, admin ppkit.Admin, kind string) uuid.UUID {
	id := uuid.New()
	sum := sha256.Sum256([]byte(id.String()))
	k.Exec(`INSERT INTO content_assets (id, kind, storage_key, sha256, bytes, mime, created_by)
		VALUES (?, ?, ?, ?, 10, 'audio/mpeg', ?)`, id, kind, "huruf/"+id.String(), hex.EncodeToString(sum[:]), admin.ID)
	return id
}

func TestAdminPpRiddleLiveNeedsVoice(t *testing.T) {
	k := ppkit.New(t)
	admin := k.Admin("editor", "pp_content")
	list := k.Req("GET", "/admin/pp/riddles?component_id=kasur", admin.Token, nil).Want(http.StatusOK)
	require.NotEmpty(t, list.List())
	assert.NotEmpty(t, list.List()[0].(map[string]interface{})["component_name"])
	assert.EqualValues(t, 14, k.Req("GET", "/admin/pp/riddles?status=draft&age=5", admin.Token, nil).JSON()["total"])
	k.Req("GET", "/admin/pp/riddles?age=x", admin.Token, nil).Want(http.StatusUnprocessableEntity)

	body := map[string]interface{}{
		"component_id": "kasur", "text": "Tempat kamu bermimpi", "age_min": 3, "age_max": 7,
		"voice_asset_id": nil, "status": "live",
	}
	res := k.Req("POST", "/admin/pp/riddles", admin.Token, body).Want(http.StatusUnprocessableEntity)
	assert.Equal(t, "VOICE_REQUIRED", res.ErrCode())
	body["status"] = "draft"
	created := k.Req("POST", "/admin/pp/riddles", admin.Token, body).Want(http.StatusCreated).Data()
	id := created["id"].(string)
	assert.Nil(t, created["voice_url"])
	assert.EqualValues(t, 0, created["used_in_hunts"])

	body["status"], body["voice_asset_id"] = "live", audioAsset(k, admin, "audio")
	saved := k.Req("PUT", "/admin/pp/riddles/"+id, admin.Token, body).Want(http.StatusOK).Data()
	assert.Equal(t, "live", saved["status"])
	assert.NotEmpty(t, saved["voice_url"])
	k.Req("PUT", "/admin/pp/riddles/"+uuid.NewString(), admin.Token, body).Want(http.StatusNotFound)

	for field, value := range map[string]interface{}{
		"component_id": "roket", "text": "ab", "age_min": 1, "age_max": 2, "status": "x",
		"voice_asset_id": audioAsset(k, admin, "image"),
	} {
		bad := map[string]interface{}{}
		for key, v := range body {
			bad[key] = v
		}
		bad[field] = value
		res := k.Req("POST", "/admin/pp/riddles", admin.Token, bad).Want(http.StatusUnprocessableEntity)
		assert.Equal(t, field, res.JSON()["field"])
	}
	body["text"] = "Cari di bawah tangga ya"
	res = k.Req("POST", "/admin/pp/riddles", admin.Token, body).Want(http.StatusUnprocessableEntity)
	assert.Equal(t, "RIDDLE_TEXT_FLAGGED", res.ErrCode())
	body["text"] = "Telepon 081234567890 ya"
	res = k.Req("POST", "/admin/pp/riddles", admin.Token, body).Want(http.StatusUnprocessableEntity)
	assert.Equal(t, "RIDDLE_TEXT_FLAGGED", res.ErrCode())
	assert.NotEmpty(t, res.JSON()["reasons"])
}

// heldShare has one held text and one held recording.
func heldShare(k *ppkit.Kit) (*ppkit.Family, map[string]interface{}) {
	owner := k.Family()
	hunt := k.ReadyHunt(owner)
	clues := ppkit.SafeClues()
	clues[1]["text"] = "Telepon 0812 3456 7890"
	k.SaveHunt(owner, hunt.ID, ppkit.HuntBody("Harta Karun", 1, ppkit.Ticked, clues)).Want(http.StatusOK)
	first := uuid.MustParse(clues[0]["id"].(string))
	k.Voice(owner, first, ppkit.ADTS(20)).Want(http.StatusOK)
	k.Ready(owner, hunt.ID).Want(http.StatusOK)
	return owner, k.Share(owner, hunt.ID)
}

func holdByField(t *testing.T, k *ppkit.Kit, moderator ppkit.Admin, field string) string {
	t.Helper()
	for _, h := range k.Req("GET", "/admin/pp/holds", moderator.Token, nil).Want(http.StatusOK).List() {
		if m := h.(map[string]interface{}); m["field"] == field {
			return m["id"].(string)
		}
	}
	t.Fatalf("no %s hold", field)
	return ""
}

func TestPpHeldShareHasNoCode(t *testing.T) {
	k := ppkit.New(t)
	owner, share := heldShare(k)
	assert.Equal(t, "pending_review", share["status"])
	assert.Nil(t, share["code"])
	assert.EqualValues(t, 2, share["open_holds"])
	assert.Equal(t, 1, k.Count("SELECT count(*) FROM pp_shares WHERE code_hash IS NULL"))
	view := k.Do(owner, "GET", "/pp/shares/"+share["id"].(string), nil).Data()
	assert.Nil(t, view["code"])
	assert.Nil(t, view["code_expires_at"])
}

func TestPpCodeRouteRefusesPendingReview(t *testing.T) {
	k := ppkit.New(t)
	owner, share := heldShare(k)
	res := k.G(owner, "POST", "/pp/shares/"+share["id"].(string)+"/code", nil).Want(http.StatusConflict)
	assert.Equal(t, "SHARE_NOT_ACTIVE", res.ErrCode())
}

func TestAdminPpHoldDecide(t *testing.T) {
	k := ppkit.New(t)
	owner, share := heldShare(k)
	moderator := k.Admin("editor", "pp_moderator")
	list := k.Req("GET", "/admin/pp/holds?status=open", moderator.Token, nil).Want(http.StatusOK)
	require.Len(t, list.List(), 2)
	assert.EqualValues(t, 2, list.JSON()["total"])
	item := list.List()[0].(map[string]interface{})
	assert.Equal(t, "Harta Karun", item["hunt_title"])
	assert.Equal(t, share["id"], item["share_id"])
	k.Req("GET", "/admin/pp/holds?status=x", moderator.Token, nil).Want(http.StatusUnprocessableEntity)

	textID, voiceID := holdByField(t, k, moderator, "text"), holdByField(t, k, moderator, "voice")
	detail := k.Req("GET", "/admin/pp/holds/"+textID, moderator.Token, nil).Want(http.StatusOK)
	assert.Contains(t, detail.Header.Get("Cache-Control"), "no-store")
	assert.Equal(t, "Telepon 0812 3456 7890", detail.Data()["text"])
	assert.EqualValues(t, 2, detail.Data()["context"].(map[string]interface{})["position"])
	assert.Equal(t, 1, k.Count("SELECT count(*) FROM admin_audit_log WHERE action = 'pp.hold.view' AND entity_id = ?", textID))

	voice := k.Req("GET", "/admin/pp/holds/"+voiceID, moderator.Token, nil).Want(http.StatusOK).Data()
	require.NotEmpty(t, voice["voice_url"])
	path := mediaPath(voice["voice_url"])
	assert.Equal(t, ppkit.ADTS(20), k.Req("GET", path, moderator.Token, nil).Want(http.StatusOK).Body)
	// The token is for that moderator, behind the admin routes only.
	k.Req("GET", path, k.Admin("editor", "pp_moderator").Token, nil).Want(http.StatusNotFound)
	k.Req("GET", path, "", nil).Want(http.StatusUnauthorized)
	k.Req("GET", strings.Replace(path, "/admin", "", 1), "", nil).Want(http.StatusNotFound)

	decide := func(id, decision string) *ppkit.Resp {
		return k.Req("POST", "/admin/pp/holds/"+id+"/decide", moderator.Token, map[string]string{"decision": decision})
	}
	decide(textID, "maybe").Want(http.StatusUnprocessableEntity)
	decide(uuid.NewString(), "allow").Want(http.StatusNotFound)
	got := decide(textID, "hide").Want(http.StatusOK).Data()
	assert.Equal(t, "hidden", got["status"])
	assert.Equal(t, "pending_review", got["share_status"])
	assert.Equal(t, "HOLD_DECIDED", decide(textID, "allow").Want(http.StatusConflict).ErrCode())
	got = decide(voiceID, "hide").Want(http.StatusOK).Data()
	assert.Equal(t, "active", got["share_status"])
	assert.Zero(t, k.Count("SELECT count(*) FROM pp_share_voices"))
	assert.Equal(t, 1, k.Count("SELECT count(*) FROM pp_blob_deletions"))
	k.Req("GET", path, moderator.Token, nil).Want(http.StatusNotFound)
	for kind, n := range map[string]int{"pp_hold_hidden": 2, "pp_share_ready": 1} {
		assert.Equal(t, n, k.Count("SELECT count(*) FROM notifications WHERE user_id = ? AND type = ?", owner.ID, kind), kind)
	}
	assert.Equal(t, 2, k.Count("SELECT count(*) FROM admin_audit_log WHERE action = 'pp.hold.decide'"))
}

func TestPpActivateAfterLastHold(t *testing.T) {
	k := ppkit.New(t)
	owner, share := heldShare(k)
	moderator := k.Admin("editor", "pp_moderator")
	allow := func(field string) map[string]interface{} {
		return k.Req("POST", "/admin/pp/holds/"+holdByField(t, k, moderator, field)+"/decide", moderator.Token,
			map[string]string{"decision": "allow"}).Want(http.StatusOK).Data()
	}
	assert.Equal(t, "pending_review", allow("text")["share_status"])
	assert.Equal(t, "active", allow("voice")["share_status"])
	assert.Equal(t, 1, k.Count("SELECT count(*) FROM pp_shares WHERE access_until IS NOT NULL AND code_hash IS NULL"),
		"only the owner may ask for a code")
	code := k.G(owner, "POST", "/pp/shares/"+share["id"].(string)+"/code", nil).Want(http.StatusCreated).Data()
	guest := k.Family()
	member := k.Join(guest, code["code"].(string), "Keluarga Sari")
	k.Decide(owner, share["id"].(string), member, "approve").Want(http.StatusOK)
	snap := k.Do(guest, "GET", "/pp/shares/"+share["id"].(string)+"/snapshot", nil).Want(http.StatusOK).Data()
	clues := snap["snapshot"].(map[string]interface{})["clues"].([]interface{})
	assert.NotEmpty(t, clues[0].(map[string]interface{})["voice_url"])
}

func TestAdminPpStatsCountsOnly(t *testing.T) {
	k := ppkit.New(t)
	admin := k.Admin("editor", "pp_content")
	empty := k.Req("GET", "/admin/pp/stats", admin.Token, nil).Want(http.StatusOK).Data()
	assert.Len(t, empty, 13)
	for key, v := range empty {
		assert.EqualValues(t, 0, v, key)
	}

	owner := k.Family("Rahasia")
	hunt := k.ReadyHunt(owner)
	share := k.Share(owner, hunt.ID)
	guest, _ := k.ApprovedGuest(owner, share, "Keluarga Sari")
	declined := k.Join(k.Family(), share["code"].(string), "Keluarga Dua")
	k.Decide(owner, share["id"].(string), declined, "decline").Want(http.StatusOK)
	play := uuid.New()
	k.Do(guest, "POST", "/pp/shares/"+share["id"].(string)+"/plays",
		map[string]interface{}{"id": play, "started_at": time.Now().UTC()}).Want(http.StatusCreated)
	k.Do(guest, "POST", "/pp/plays/"+play.String()+"/finish",
		map[string]interface{}{"found": 3, "finished_at": time.Now().UTC(), "duration_s": 600}).Want(http.StatusOK)

	res := k.Req("GET", "/admin/pp/stats?days=30", k.Admin("editor", "pp_moderator").Token, nil).Want(http.StatusOK)
	got := res.Data()
	for key, want := range map[string]float64{
		"codes_created": 1, "families_joined": 1, "requests_declined_pct": 50, "holds_auto": 0, "holds_open": 0,
		"maps_started": 1, "maps_with_hunt": 1, "hunts_ready": 1, "hunts_both_layers_pct": 0,
		"plays_started": 1, "plays_finished": 1, "median_play_minutes": 10, "playdate_codes_played_pct": 100,
	} {
		assert.EqualValues(t, want, got[key], key)
	}
	for _, secret := range []string{"Rahasia", "Keluarga", "Harta", owner.ID.String(), owner.Email} {
		assert.NotContains(t, string(res.Body), secret)
	}
	for _, days := range []string{"0", "91", "x"} {
		k.Req("GET", "/admin/pp/stats?days="+days, admin.Token, nil).Want(http.StatusUnprocessableEntity)
	}
}

func TestAdminPpFeatureRoles(t *testing.T) {
	k := ppkit.New(t)
	publisher, editor := k.Admin("publisher"), k.Admin("editor")
	mine := func(a ppkit.Admin) interface{} {
		return k.Req("GET", "/admin/me/feature-roles", a.Token, nil).Want(http.StatusOK).Data()["roles"]
	}
	assert.Equal(t, []interface{}{}, mine(editor))
	url_ := "/admin/admins/" + editor.ID.String() + "/feature-roles"
	res := k.Req("PUT", url_, publisher.Token, map[string]interface{}{"roles": []string{"pp_moderator", "pp_content", "pp_content"}}).
		Want(http.StatusOK).Data()
	assert.Equal(t, editor.ID.String(), res["id"])
	assert.Equal(t, []interface{}{"pp_content", "pp_moderator"}, res["roles"])
	assert.Equal(t, res["roles"], mine(editor))
	k.Req("GET", "/admin/pp/components", editor.Token, nil).Want(http.StatusOK)

	// Every admin row carries its feature roles.
	rows := k.Req("GET", "/admin/admins", editor.Token, nil).Want(http.StatusOK).List()
	require.Len(t, rows, 2)
	got := map[string]interface{}{}
	for _, r := range rows {
		m := r.(map[string]interface{})
		got[m["id"].(string)] = m["feature_roles"]
	}
	assert.Equal(t, []interface{}{"pp_content", "pp_moderator"}, got[editor.ID.String()])
	assert.Equal(t, []interface{}{}, got[publisher.ID.String()])
	k.Req("GET", "/admin/admins", "", nil).Want(http.StatusUnauthorized)
	k.Req("GET", "/admin/admins", k.Family().Token, nil).Want(http.StatusForbidden)
	changed := k.Req("PATCH", "/admin/admins/"+editor.ID.String()+"/role", publisher.Token, map[string]string{"role": "publisher"}).
		Want(http.StatusOK)
	assert.Contains(t, string(changed.Body), `"feature_roles":["pp_content","pp_moderator"]`)

	k.Req("PUT", url_, publisher.Token, map[string]interface{}{"roles": []string{"root"}}).Want(http.StatusUnprocessableEntity)
	k.Req("PUT", url_, publisher.Token, map[string]interface{}{}).Want(http.StatusUnprocessableEntity)
	k.Req("PUT", "/admin/admins/"+uuid.NewString()+"/feature-roles", publisher.Token, map[string]interface{}{"roles": []string{}}).
		Want(http.StatusNotFound)
	k.Req("PUT", "/admin/admins/x/feature-roles", publisher.Token, map[string]interface{}{"roles": []string{}}).Want(http.StatusNotFound)
	k.Req("PUT", url_, publisher.Token, map[string]interface{}{"roles": []string{}}).Want(http.StatusOK)
	assert.Equal(t, []interface{}{}, mine(editor))
	k.Req("GET", "/admin/pp/components", editor.Token, nil).Want(http.StatusForbidden)
	assert.Equal(t, 2, k.Count("SELECT count(*) FROM admin_audit_log WHERE entity_type = 'admin_feature_roles'"))
}

func TestPpPackLatest(t *testing.T) {
	k := ppkit.New(t)
	family := k.Family()
	res := k.Do(family, "GET", "/pp/packs/latest", nil).Want(http.StatusOK)
	assert.JSONEq(t, `{"data":null}`, string(res.Body), "no pack yet: the app keeps its bundled one")

	admin := k.Admin("editor", "pp_content")
	k.UploadAllArt(admin)
	k.Publish(admin, false).Want(http.StatusCreated)
	k.Upload("/admin/pp/components/pohon/svg", admin.Token, ppkit.SVG("pohon v2")).Want(http.StatusOK)
	second := k.Publish(admin, false).Want(http.StatusCreated).Data()
	latest := k.Do(family, "GET", "/pp/packs/latest", nil).Want(http.StatusOK).Data()
	assert.EqualValues(t, 2, latest["version"])
	for _, key := range []string{"url", "sha256", "size_bytes"} {
		assert.Equal(t, second[key], latest[key], key)
	}

	// New maps are stamped with the published version.
	m := k.Do(family, "POST", "/pp/maps", ppkit.MapBody(uuid.New(), "halaman", "Baru")).Want(http.StatusCreated).Data()
	assert.EqualValues(t, 2, m["pack_version"])
}
