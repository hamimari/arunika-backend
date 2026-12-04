package api_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"arunika_backend/angkagen"
	"arunika_backend/models"
	"arunika_backend/tests/fixtures"
)

// ─── helpers ──────────────────────────────────────────────────────────────────

func uploaded(t *testing.T, res *Response) string {
	t.Helper()
	require.Contains(t, []int{http.StatusCreated, http.StatusOK}, res.Code, string(res.Body))
	return res.Data()["id"].(string)
}

// angkaObject creates, fills and publishes an object; returns its id.
func angkaObject(t *testing.T, env *Env, admin, name string) string {
	t.Helper()
	id := newAngkaObject(t, env, admin, name)
	img := uploaded(t, env.upload(admin, "image", name+".png", assetFixture(t, "transparent.png")))
	audio := uploaded(t, env.upload(admin, "audio", name+".mp3", mp3(60)))
	res := saveObject(env, admin, id, map[string]interface{}{
		"name": name, "question_text": "Ada berapa " + name + "?",
		"image_asset_id": img, "question_audio_id": audio,
	})
	require.Equal(t, http.StatusOK, res.Code, string(res.Body))
	pub := env.POST("/admin/angka/objects/"+id+"/publish", admin, nil)
	require.Equal(t, http.StatusNoContent, pub.Code, string(pub.Body))
	return id
}

func newAngkaObject(t *testing.T, env *Env, admin, name string) string {
	t.Helper()
	res := env.POST("/admin/angka/objects", admin, map[string]interface{}{"name": name})
	require.Equal(t, http.StatusCreated, res.Code, string(res.Body))
	return res.Data()["id"].(string)
}

func objectRev(t *testing.T, env *Env, admin, id string) int {
	t.Helper()
	res := env.GET("/admin/angka/objects/"+id+"/draft", admin)
	require.Equal(t, http.StatusOK, res.Code, string(res.Body))
	return int(res.Data()["draft_rev"].(float64))
}

func saveObject(env *Env, admin, id string, draft map[string]interface{}) *Response {
	return env.PUT("/admin/angka/objects/"+id+"/draft", admin,
		map[string]interface{}{"draft": draft, "draft_rev": objectRev(env.T, env, admin, id)})
}

func numberRow(t *testing.T, env *Env, admin string, value int) map[string]interface{} {
	t.Helper()
	res := env.GET("/admin/angka/numbers", admin)
	require.Equal(t, http.StatusOK, res.Code, string(res.Body))
	for _, r := range res.JSON()["data"].([]interface{}) {
		row := r.(map[string]interface{})
		if int(row["value"].(float64)) == value {
			return row
		}
	}
	t.Fatalf("number %d not found", value)
	return nil
}

// publishNumbers gives numbers 1..max an audio and object and publishes them.
func publishNumbers(t *testing.T, env *Env, admin string, max int, object string) {
	t.Helper()
	audio := uploaded(t, env.upload(admin, "audio", "angka.mp3", mp3(30)))
	for v := 1; v <= max; v++ {
		row := numberRow(t, env, admin, v)
		draft := row["draft"].(map[string]interface{})
		draft["audio_asset_id"] = audio
		draft["object_id"] = object
		res := env.PUT(fmt.Sprintf("/admin/angka/numbers/%d/draft", v), admin,
			map[string]interface{}{"draft": draft, "draft_rev": row["draft_rev"]})
		require.Equal(t, http.StatusOK, res.Code, string(res.Body))
		pub := env.POST(fmt.Sprintf("/admin/angka/numbers/%d/publish", v), admin, nil)
		require.Equal(t, http.StatusNoContent, pub.Code, string(pub.Body))
	}
}

func levelDraft(t *testing.T, env *Env, admin, id string) (map[string]interface{}, int) {
	t.Helper()
	res := env.GET("/admin/angka/levels/"+id+"/draft", admin)
	require.Equal(t, http.StatusOK, res.Code, string(res.Body))
	d := res.Data()
	return d["draft"].(map[string]interface{}), int(d["draft_rev"].(float64))
}

// editLevel loads a level's draft, applies edit and saves it.
func editLevel(t *testing.T, env *Env, admin, id string, edit func(d map[string]interface{})) map[string]interface{} {
	t.Helper()
	d, rev := levelDraft(t, env, admin, id)
	edit(d)
	res := env.PUT("/admin/angka/levels/"+id+"/draft", admin, map[string]interface{}{"draft": d, "draft_rev": rev})
	require.Equal(t, http.StatusOK, res.Code, string(res.Body))
	return res.Data()["draft"].(map[string]interface{})
}

func levelRows(t *testing.T, env *Env, admin string) []map[string]interface{} {
	t.Helper()
	res := env.GET("/admin/angka/levels", admin)
	require.Equal(t, http.StatusOK, res.Code, string(res.Body))
	var out []map[string]interface{}
	for _, r := range res.JSON()["data"].([]interface{}) {
		out = append(out, r.(map[string]interface{}))
	}
	return out
}

// seededLevels are the 16 levels V71 seeds, by their ladder number.
func seededLevels(t *testing.T, env *Env, admin string) []string {
	t.Helper()
	rows := levelRows(t, env, admin)
	require.Len(t, rows, 16)
	ids := make([]string, len(rows))
	for i, r := range rows {
		ids[i] = r["id"].(string)
	}
	return ids
}

// fillLevel sets a level's objects (and extra edits) and publishes it.
func fillLevel(t *testing.T, env *Env, admin, id string, objects []string, edit func(d map[string]interface{})) {
	t.Helper()
	editLevel(t, env, admin, id, func(d map[string]interface{}) {
		d["object_ids"] = objects
		if edit != nil {
			edit(d)
		}
	})
	pub := env.POST("/admin/angka/levels/"+id+"/publish", admin, nil)
	require.Equal(t, http.StatusOK, pub.Code, string(pub.Body))
}

// angkaWorld publishes four objects, numbers 1–10, and the seeded Levels 1
// and 2 (age 3) and 3 and 4 (age 4). L[n] is Level n+1. Only Level 1 is
// free.
type angkaWorld struct {
	admin                    string
	apel, bola, ikan, pisang string
	L                        []string
}

func newAngkaWorld(t *testing.T, env *Env) angkaWorld {
	t.Helper()
	_, admin := adminSession(t, env)
	w := angkaWorld{admin: admin}
	w.apel = angkaObject(t, env, admin, "apel")
	w.bola = angkaObject(t, env, admin, "bola")
	w.ikan = angkaObject(t, env, admin, "ikan")
	w.pisang = angkaObject(t, env, admin, "pisang")
	publishNumbers(t, env, admin, 10, w.apel)
	w.L = seededLevels(t, env, admin)
	fillLevel(t, env, admin, w.L[0], []string{w.apel, w.bola}, nil)
	fillLevel(t, env, admin, w.L[1], []string{w.apel, w.bola, w.ikan}, nil)
	fillLevel(t, env, admin, w.L[2], []string{w.apel}, nil)
	fillLevel(t, env, admin, w.L[3], []string{w.apel}, nil)
	setLevelFree(t, env, admin, w.L[0], true)
	return w
}

func fieldCodes(res *Response) map[string]string {
	out := map[string]string{}
	fields, _ := res.JSON()["fields"].([]interface{})
	for _, f := range fields {
		m := f.(map[string]interface{})
		out[m["path"].(string)] = m["code"].(string)
	}
	return out
}

// setLevelFree marks a level free (or paid) as the publisher.
func setLevelFree(t *testing.T, env *Env, admin, level string, free bool) {
	t.Helper()
	path := "/admin/angka/levels/" + level + "/set-free"
	if !free {
		path = "/admin/angka/levels/" + level + "/unset-free"
	}
	res := env.POST(path, admin, nil)
	require.Equal(t, http.StatusNoContent, res.Code, string(res.Body))
}

// setAge makes a child the given age (in whole years) today, which sets
// their starting age group.
func setAge(t *testing.T, env *Env, child string, years int) {
	t.Helper()
	require.NoError(t, env.DB.Table("children").Where("id = ?", child).
		Update("date_of_birth", time.Now().AddDate(-years, 0, -1)).Error)
}

// session is a started session as the app sees it.
type session struct {
	ID        string
	Questions []angkagen.Question
	Answers   []interface{}
	Data      map[string]interface{}
}

func ids(v interface{}) []string {
	out := []string{}
	for _, o := range v.([]interface{}) {
		out = append(out, o.(string))
	}
	return out
}

func num(v interface{}) int { return int(v.(float64)) }

// generateFor regenerates a session's questions the way the app does.
func generateFor(d map[string]interface{}) []angkagen.Question {
	c := d["content"].(map[string]interface{})
	rng := c["range"].(map[string]interface{})
	rv := c["review"].(map[string]interface{})
	dist := c["distractors"].(map[string]interface{})
	p := angkagen.Params{
		Min: num(rng["min"]), Max: num(rng["max"]), Count: num(c["question_count"]),
		ObjectIDs: ids(d["object_ids"]), Layout: c["layout"].(string), Seed: uint32(d["seed"].(float64)),
		ReviewCount: num(rv["count"]), ReviewMin: num(rv["min"]), ReviewMax: num(rv["max"]),
		EasyFirst: c["easy_first"].(bool),
	}
	if p.Layout == angkagen.LayoutMixed && dist["enabled"].(bool) {
		p.DistractorIDs = ids(d["distractor_ids"])
		p.DistractorMin, p.DistractorMax = num(dist["min"]), num(dist["max"])
	}
	if c["weak_weighting"].(bool) {
		for _, w := range d["weak_counts"].([]interface{}) {
			p.Weak = append(p.Weak, num(w))
		}
	}
	return angkagen.Generate(p)
}

func startSession(t *testing.T, env *Env, token, child, level string, restart bool) (*Response, *session) {
	t.Helper()
	res := env.POST("/children/"+child+"/angka/sessions", token, map[string]interface{}{"level_id": level, "restart": restart})
	if res.Code != http.StatusOK {
		return res, nil
	}
	d := res.Data()
	return res, &session{ID: d["session_id"].(string), Questions: generateFor(d), Answers: d["answers"].([]interface{}), Data: d}
}

func try(env *Env, token, child, sess string, q, n, answer int) *Response {
	return env.PATCH("/children/"+child+"/angka/sessions/"+sess, token,
		map[string]interface{}{"q": q, "try": n, "answer": answer})
}

func complete(env *Env, token, child, sess string) *Response {
	return env.POST("/children/"+child+"/angka/sessions/"+sess+"/complete", token, nil)
}

// wrongFor is an answer that isn't count.
func wrongFor(count int) int { return count + 1 }

// playAll answers every question: right on the first try for the first
// firstRight questions, otherwise wrong then right.
func playAll(t *testing.T, env *Env, token, child string, s *session, firstRight int) {
	t.Helper()
	for i, q := range s.Questions {
		if i >= firstRight {
			require.Equal(t, http.StatusOK, try(env, token, child, s.ID, i+1, 1, wrongFor(q.Count)).Code)
			res := try(env, token, child, s.ID, i+1, 2, q.Count)
			require.Equal(t, http.StatusOK, res.Code, string(res.Body))
			continue
		}
		res := try(env, token, child, s.ID, i+1, 1, q.Count)
		require.Equal(t, http.StatusOK, res.Code, string(res.Body))
		assert.Equal(t, true, res.Data()["correct"])
	}
}

// ─── content admin ───────────────────────────────────────────────────────────

func TestAngka_SeededNumbersAndLadder(t *testing.T) {
	env := NewAPIEnv(t)
	_, admin := adminSession(t, env)
	res := env.GET("/admin/angka/numbers", admin)
	require.Equal(t, http.StatusOK, res.Code, string(res.Body))
	rows := res.JSON()["data"].([]interface{})
	require.Len(t, rows, 21, "0–20")
	for _, r := range rows {
		row := r.(map[string]interface{})
		v := num(row["value"])
		assert.Equal(t, v >= 1 && v <= 5, row["is_free"], "number %d", v)
		assert.Equal(t, "draft", row["status"])
	}
	assert.Equal(t, "nol", numberRow(t, env, admin, 0)["name"])
	assert.Equal(t, "tujuh", numberRow(t, env, admin, 7)["name"])
	// Digits come with default tracing settings to edit; 11–20 don't.
	seven := numberRow(t, env, admin, 7)["draft"].(map[string]interface{})["tebalkan"].(map[string]interface{})
	assert.Equal(t, "loose", seven["tolerance"])
	assert.Equal(t, true, seven["mirror_ok"])
	assert.EqualValues(t, 4, seven["min_age"])
	assert.Nil(t, numberRow(t, env, admin, 12)["draft"].(map[string]interface{})["tebalkan"])

	assert.Equal(t, http.StatusNotFound, env.GET("/admin/angka/stages", admin).Code, "stages are gone")

	levels := levelRows(t, env, admin)
	require.Len(t, levels, 16)
	wantAges := []int{3, 3, 4, 4, 4, 4, 5, 5, 5, 5, 5, 6, 6, 6, 6, 6}
	for i, l := range levels {
		assert.EqualValues(t, i+1, l["number"])
		assert.EqualValues(t, wantAges[i], l["age"], "level %d", i+1)
		assert.Equal(t, false, l["is_free"], "level %d starts paid", i+1)
		assert.Nil(t, l["stage"])
		assert.Equal(t, "draft", l["status"])
		assert.Nil(t, l["accuracy"])
	}
	assert.Equal(t, "Pola dadu", levels[3]["name"])
	assert.Equal(t, "dice", levels[3]["layout"])
	assert.Equal(t, "pick3", levels[3]["answer_mode"])
	assert.Equal(t, "pad", levels[4]["answer_mode"])
	assert.EqualValues(t, 2, levels[6]["review_count"])
	assert.Equal(t, "mixed", levels[15]["layout"])
	assert.Equal(t, "Tersebar sampai 15", levels[12]["name"], "moved before the levels up to 20")
	assert.Equal(t, "Kotak sepuluh sampai 20", levels[13]["name"])
	assert.Empty(t, levels[0]["changes"])
	assert.Equal(t, []interface{}{map[string]interface{}{"field": "layout", "from": "row", "to": "dice"}}, levels[3]["changes"])
	assert.EqualValues(t, 3, levels[3]["after_number"])
	d, _ := levelDraft(t, env, admin, levels[6]["id"].(string))
	assert.Equal(t, map[string]interface{}{"count": 2.0, "min": 1.0, "max": 5.0}, d["review"])
	assert.Equal(t, map[string]interface{}{"three": 10.0, "two": 8.0}, levels[0]["stars"])

	flags := env.GET("/app/feature-flags", "")
	raw, _ := json.Marshal(flags.JSON())
	assert.Contains(t, string(raw), `"belajar_angka":false`)
}

func TestAngka_LevelFreeToggle(t *testing.T) {
	env := NewAPIEnv(t)
	w := newAngkaWorld(t, env)
	_, editor := editorSession(t, env)
	assert.Equal(t, http.StatusForbidden, env.POST("/admin/angka/levels/"+w.L[2]+"/set-free", editor, nil).Code)
	assert.Equal(t, http.StatusNotFound, env.POST("/admin/angka/levels/"+uuid.NewString()+"/set-free", w.admin, nil).Code)

	setLevelFree(t, env, w.admin, w.L[0], true)
	setLevelFree(t, env, w.admin, w.L[2], true)
	rows := levelRows(t, env, w.admin)
	assert.Equal(t, []interface{}{true, false, true, false}, []interface{}{rows[0]["is_free"], rows[1]["is_free"], rows[2]["is_free"], rows[3]["is_free"]})
	assert.Equal(t, false, rows[2]["has_unpublished_changes"], "no republish needed")

	user := env.Register(t)
	m := env.GET("/learn/angka/manifest", user.Token).Data()
	lv := m["levels"].([]interface{})
	assert.Equal(t, true, lv[2].(map[string]interface{})["is_free"])
	assert.Equal(t, false, lv[2].(map[string]interface{})["locked"])
	assert.Equal(t, true, lv[1].(map[string]interface{})["locked"])

	setLevelFree(t, env, w.admin, w.L[2], false)
	assert.Equal(t, http.StatusPaymentRequired, env.GET("/learn/angka/levels/"+w.L[2], user.Token).Code)

	var audits int64
	env.DB.Table("admin_audit_log").Where("entity_id = ? AND action IN ?", w.L[2], []string{"set_free", "unset_free"}).Count(&audits)
	assert.EqualValues(t, 2, audits)
}

func TestAngka_ObjectPublishValidation(t *testing.T) {
	env := NewAPIEnv(t)
	_, admin := adminSession(t, env)
	id := newAngkaObject(t, env, admin, "")

	res := env.POST("/admin/angka/objects/"+id+"/publish", admin, nil)
	require.Equal(t, http.StatusUnprocessableEntity, res.Code, string(res.Body))
	codes := fieldCodes(res)
	assert.Equal(t, "REQUIRED", codes["name"])
	assert.Equal(t, "REQUIRED", codes["image_asset_id"])
	assert.Equal(t, "REQUIRED", codes["question_audio_id"])

	opaque := uploaded(t, env.upload(admin, "image", "apel.png", assetFixture(t, "square.png")))
	long := uploaded(t, env.upload(admin, "audio", "long.mp3", mp3(250))) // ≈ 6.5 s
	require.Equal(t, http.StatusOK, saveObject(env, admin, id, map[string]interface{}{
		"name": "apel", "question_text": "Ada berapa apel?", "image_asset_id": opaque, "question_audio_id": long,
	}).Code)
	res = env.POST("/admin/angka/objects/"+id+"/publish", admin, nil)
	require.Equal(t, http.StatusUnprocessableEntity, res.Code)
	codes = fieldCodes(res)
	assert.Equal(t, "NOT_TRANSPARENT", codes["image_asset_id"])
	assert.Equal(t, "TOO_LONG", codes["question_audio_id"])

	// External URLs can't be measured and pass, but must be https.
	require.Equal(t, http.StatusOK, saveObject(env, admin, id, map[string]interface{}{
		"name": "apel", "question_text": "Ada berapa apel?",
		"image_url": "http://media.haloarunika.com/apel.png", "question_audio_url": "https://media.haloarunika.com/apel.mp3",
	}).Code)
	res = env.POST("/admin/angka/objects/"+id+"/publish", admin, nil)
	assert.Equal(t, "INVALID_URL", fieldCodes(res)["image_url"])
	require.Equal(t, http.StatusOK, saveObject(env, admin, id, map[string]interface{}{
		"name": "apel", "question_text": "Ada berapa apel?",
		"image_url": "https://media.haloarunika.com/apel.png", "question_audio_url": "https://media.haloarunika.com/apel.mp3",
	}).Code)
	assert.Equal(t, http.StatusNoContent, env.POST("/admin/angka/objects/"+id+"/publish", admin, nil).Code)

	list := env.GET("/admin/angka/objects", admin)
	row := list.JSON()["data"].([]interface{})[0].(map[string]interface{})
	assert.Equal(t, "published", row["status"])
	assert.Equal(t, false, row["has_unpublished_changes"])
	assert.Equal(t, "https://media.haloarunika.com/apel.png", row["image_url"])
}

func TestAngka_EditorRolesAndConflict(t *testing.T) {
	env := NewAPIEnv(t)
	_, admin := adminSession(t, env)
	obj := angkaObject(t, env, admin, "apel")
	_, editor := editorSession(t, env)

	// Editors draft and create; publishing actions need the publisher role.
	created := env.POST("/admin/angka/levels", editor, map[string]interface{}{"age": 4})
	require.Equal(t, http.StatusCreated, created.Code, string(created.Body))
	level := created.Data()["id"].(string)
	assert.EqualValues(t, 4, created.Data()["age"])
	assert.EqualValues(t, 7, created.Data()["number"], "joins the end of age 4")
	assert.Equal(t, http.StatusUnprocessableEntity, env.POST("/admin/angka/levels", editor, map[string]interface{}{"age": 9}).Code)
	for _, path := range []string{
		"/admin/angka/objects/" + obj + "/publish", "/admin/angka/objects/" + obj + "/hide",
		"/admin/angka/numbers/1/publish", "/admin/angka/numbers/1/set-free",
		"/admin/angka/levels/" + level + "/publish", "/admin/angka/levels/" + level + "/hide",
		"/admin/angka/levels/" + level + "/set-free",
	} {
		assert.Equal(t, http.StatusForbidden, env.POST(path, editor, nil).Code, path)
	}
	assert.Equal(t, http.StatusForbidden, env.DELETE("/admin/angka/levels/"+level, editor).Code)
	assert.Equal(t, http.StatusForbidden, env.PUT("/admin/angka/levels/order", editor, map[string]interface{}{"ids": []string{level}}).Code)

	d, rev := levelDraft(t, env, editor, level)
	first := env.PUT("/admin/angka/levels/"+level+"/draft", editor, map[string]interface{}{"draft": d, "draft_rev": rev})
	require.Equal(t, http.StatusOK, first.Code)
	second := env.PUT("/admin/angka/levels/"+level+"/draft", admin, map[string]interface{}{"draft": d, "draft_rev": rev})
	assert.Equal(t, http.StatusConflict, second.Code)
	assert.Equal(t, "DRAFT_CONFLICT", second.JSON()["code"])

	var n int64
	env.DB.Model(&models.AdminAuditLog{}).Where("entity_type = ? AND entity_id = ?", "angka_level", level).Count(&n)
	assert.NotZero(t, n, "level writes are audited")
}

func TestAngka_LevelValidation(t *testing.T) {
	env := NewAPIEnv(t)
	_, admin := adminSession(t, env)
	apel := angkaObject(t, env, admin, "apel")
	pisang := angkaObject(t, env, admin, "pisang")
	publishNumbers(t, env, admin, 10, apel)
	L := seededLevels(t, env, admin)

	publish := func(id string) map[string]string {
		res := env.POST("/admin/angka/levels/"+id+"/publish", admin, nil)
		require.Equal(t, http.StatusUnprocessableEntity, res.Code, string(res.Body))
		return fieldCodes(res)
	}

	// Seeded drafts have no objects yet.
	assert.Equal(t, "REQUIRED", publish(L[0])["object_ids"])

	editLevel(t, env, admin, L[3], func(d map[string]interface{}) {
		d["range"] = map[string]interface{}{"min": 5, "max": 25}
		d["question_count"] = 4
		d["stars"] = map[string]interface{}{"three": 7, "two": 9}
		d["feedback"] = map[string]interface{}{"success": "", "retry": "Hampir benar!", "hint": "x"}
		d["answer_mode"] = "swipe"
		d["max_wrong_tries"] = 9
	})
	codes := publish(L[3])
	assert.Equal(t, "OUT_OF_RANGE", codes["range.max"])
	assert.Equal(t, "OUT_OF_RANGE", codes["question_count"])
	assert.Equal(t, "GREATER_THAN_THREE", codes["stars.two"])
	assert.Equal(t, "REQUIRED", codes["object_ids"])
	assert.Equal(t, "REQUIRED", codes["feedback.success"])
	assert.Equal(t, "INVALID", codes["answer_mode"])
	assert.Equal(t, "OUT_OF_RANGE", codes["max_wrong_tries"])

	// Dadu shows at most 6.
	editLevel(t, env, admin, L[3], func(d map[string]interface{}) {
		d["range"] = map[string]interface{}{"min": 1, "max": 8}
		d["question_count"] = 10
		d["stars"] = map[string]interface{}{"three": 10, "two": 8}
		d["feedback"] = map[string]interface{}{"success": "Hebat!", "retry": "Hampir!", "hint": "Hitung {benda}"}
		d["answer_mode"] = "pick3"
		d["max_wrong_tries"] = 2
		d["object_ids"] = []string{apel}
	})
	assert.Equal(t, "LAYOUT_RANGE", publish(L[3])["layout"])

	// Distractors: only on mixed, never the counted object.
	editLevel(t, env, admin, L[4], func(d map[string]interface{}) {
		d["object_ids"] = []string{apel}
		d["distractors"] = map[string]interface{}{"enabled": true, "min": 2, "max": 3, "object_ids": []string{pisang}}
	})
	assert.Equal(t, "LAYOUT_ONLY_MIXED", publish(L[4])["distractors.enabled"])
	editLevel(t, env, admin, L[5], func(d map[string]interface{}) {
		d["object_ids"] = []string{apel}
		dist := d["distractors"].(map[string]interface{})
		dist["object_ids"] = []string{apel}
	})
	assert.Equal(t, "SAME_AS_OBJECT", publish(L[5])["distractors.object_ids"])
	editLevel(t, env, admin, L[5], func(d map[string]interface{}) {
		d["distractors"].(map[string]interface{})["object_ids"] = []string{pisang}
	})
	require.Equal(t, http.StatusOK, env.POST("/admin/angka/levels/"+L[5]+"/publish", admin, nil).Code)

	// Review needs an earlier range: none below Tahap 2's 1–5.
	saved := editLevel(t, env, admin, L[4], func(d map[string]interface{}) {
		d["distractors"].(map[string]interface{})["enabled"] = false
		d["review"] = map[string]interface{}{"count": 1}
	})
	assert.Equal(t, map[string]interface{}{"count": 1.0, "min": 0.0, "max": 0.0}, saved["review"])
	assert.Equal(t, "NO_EARLIER_RANGE", publish(L[4])["review.count"])

	// Tahap 4 counts to 20 and reviews 1–10: numbers 11–20 have no audio.
	editLevel(t, env, admin, L[11], func(d map[string]interface{}) { d["object_ids"] = []string{apel} })
	missing := publish(L[11])
	assert.Equal(t, "NUMBER_AUDIO_MISSING", missing["range.max"])
	assert.Equal(t, "NUMBER_AUDIO_MISSING", missing["numbers.11"])
	assert.Equal(t, "NUMBER_AUDIO_MISSING", missing["numbers.15"])
	assert.NotContains(t, missing, "numbers.10")
}

func TestAngka_LevelVersionsOrderDelete(t *testing.T) {
	env := NewAPIEnv(t)
	w := newAngkaWorld(t, env)
	admin := w.admin

	// Versions and rollback.
	editLevel(t, env, admin, w.L[1], func(d map[string]interface{}) { d["name"] = "Tersebar!" })
	require.Equal(t, http.StatusOK, env.POST("/admin/angka/levels/"+w.L[1]+"/publish", admin, nil).Code)
	rb := env.POST("/admin/angka/levels/"+w.L[1]+"/rollback/1", admin, nil)
	require.Equal(t, http.StatusOK, rb.Code, string(rb.Body))
	assert.EqualValues(t, 3, rb.Data()["version"])
	d, _ := levelDraft(t, env, admin, w.L[1])
	assert.Equal(t, "Tersebar sampai 3", d["name"])
	vs := env.GET("/admin/angka/levels/"+w.L[1]+"/versions", admin)
	require.Len(t, vs.JSON()["data"], 3)

	rows := levelRows(t, env, admin)
	assert.Equal(t, []interface{}{"apel", "bola", "ikan"}, rows[1]["object_names"])
	assert.Equal(t, "Berjajar sampai 3", rows[1]["after_name"])

	// Reorder needs every level once; it orders within stages.
	assert.Equal(t, http.StatusUnprocessableEntity, env.PUT("/admin/angka/levels/order", admin,
		map[string]interface{}{"ids": []string{w.L[1]}}).Code)
	order := append([]string{w.L[1], w.L[0]}, w.L[2:]...)
	require.Equal(t, http.StatusNoContent, env.PUT("/admin/angka/levels/order", admin,
		map[string]interface{}{"ids": order}).Code)
	assert.Equal(t, w.L[1], levelRows(t, env, admin)[0]["id"])

	// A published level can't be deleted; a fresh draft can.
	del := env.DELETE("/admin/angka/levels/"+w.L[0], admin)
	assert.Equal(t, http.StatusConflict, del.Code)
	assert.Equal(t, "LEVEL_IN_USE", del.JSON()["code"])
	draft := env.POST("/admin/angka/levels", admin, nil).Data()["id"].(string)
	assert.Equal(t, http.StatusNoContent, env.DELETE("/admin/angka/levels/"+draft, admin).Code)
}

func TestAngka_ObjectHideAndDelete(t *testing.T) {
	env := NewAPIEnv(t)
	_, admin := adminSession(t, env)
	apel := angkaObject(t, env, admin, "apel")
	bola := angkaObject(t, env, admin, "bola")
	spare := angkaObject(t, env, admin, "spare")
	publishNumbers(t, env, admin, 5, apel)
	L := seededLevels(t, env, admin)
	fillLevel(t, env, admin, L[2], []string{apel, bola}, nil)

	require.Equal(t, http.StatusNoContent, env.POST("/admin/angka/objects/"+bola+"/hide", admin, nil).Code)
	last := env.POST("/admin/angka/objects/"+apel+"/hide", admin, nil)
	assert.Equal(t, http.StatusConflict, last.Code)
	assert.Equal(t, "OBJECT_LAST_IN_LEVEL", last.JSON()["code"])

	inUse := env.DELETE("/admin/angka/objects/"+bola, admin)
	assert.Equal(t, http.StatusConflict, inUse.Code)
	assert.Equal(t, "OBJECT_IN_USE", inUse.JSON()["code"])
	assert.Equal(t, http.StatusNoContent, env.DELETE("/admin/angka/objects/"+spare, admin).Code)

	rows := env.GET("/admin/angka/objects", admin).JSON()["data"].([]interface{})
	require.Len(t, rows, 2)
	for _, r := range rows {
		row := r.(map[string]interface{})
		assert.EqualValues(t, 1, row["used_in"], row["name"])
	}
}

func TestAngka_Preview(t *testing.T) {
	env := NewAPIEnv(t)
	w := newAngkaWorld(t, env)
	d, _ := levelDraft(t, env, w.admin, w.L[3])
	preview := func(id string, d map[string]interface{}, seed int) []interface{} {
		res := env.POST("/admin/angka/levels/"+id+"/preview", w.admin, map[string]interface{}{"draft": d, "seed": seed})
		require.Equal(t, http.StatusOK, res.Code, string(res.Body))
		assert.EqualValues(t, angkagen.AreaHeight, res.Data()["area_height"])
		return res.Data()["questions"].([]interface{})
	}
	a, b := preview(w.L[3], d, 7), preview(w.L[3], d, 7)
	assert.Equal(t, a, b, "same seed, same questions")
	assert.NotEqual(t, a, preview(w.L[3], d, 8))
	require.Len(t, a, 10)
	q := a[0].(map[string]interface{})
	assert.Contains(t, q["object"].(map[string]interface{})["image_url"], "/media/huruf/")
	assert.Equal(t, "dice", q["layout"])
	assert.Len(t, q["options"], 3, "Pilih dari 3")

	// A mixed draft previews its distractors.
	mixed, _ := levelDraft(t, env, w.admin, w.L[5])
	mixed["object_ids"] = []string{w.apel}
	mixed["distractors"].(map[string]interface{})["object_ids"] = []string{w.pisang}
	for _, raw := range preview(w.L[5], mixed, 3) {
		q := raw.(map[string]interface{})
		assert.Equal(t, "pisang", q["distractor"].(map[string]interface{})["name"])
		n := len(q["distractor_points"].([]interface{}))
		assert.True(t, n >= 2 && n <= 3, "2–3 distractors, got %d", n)
		assert.Nil(t, q["options"])
	}

	d["range"] = map[string]interface{}{"min": 1, "max": 30}
	bad := env.POST("/admin/angka/levels/"+w.L[3]+"/preview", w.admin, map[string]interface{}{"draft": d, "seed": 1})
	assert.Equal(t, http.StatusUnprocessableEntity, bad.Code)
}

// ─── app API ──────────────────────────────────────────────────────────────────

func TestAngka_ManifestAndAccess(t *testing.T) {
	env := NewAPIEnv(t)
	w := newAngkaWorld(t, env)
	require.Equal(t, http.StatusNoContent, env.POST("/admin/angka/numbers/9/hide", w.admin, nil).Code)
	user := env.Register(t)
	child := firstChild(t, env, user)

	// Level 1 and Level 3 are free; Levels 2 and 4 are paid.
	setLevelFree(t, env, w.admin, w.L[0], true)
	setLevelFree(t, env, w.admin, w.L[2], true)

	// Without a child: age 3, starting at Level 1.
	res := env.GET("/learn/angka/manifest", user.Token)
	require.Equal(t, http.StatusOK, res.Code, string(res.Body))
	m := res.Data()
	assert.Equal(t, false, m["premium"])
	assert.EqualValues(t, 3, m["start_age"])
	assert.Equal(t, w.L[0], m["start_level_id"])
	for _, gone := range []string{"start_stage", "recommended_stage", "stages", "tracing_enabled"} {
		assert.NotContains(t, m, gone)
	}
	nums := m["numbers"].([]interface{})
	require.Len(t, nums, 9, "1–10 without the hidden 9")
	for _, n := range nums {
		row := n.(map[string]interface{})
		v := num(row["value"])
		assert.NotEqual(t, 9, v)
		assert.Equal(t, v > 5, row["locked"], "number %d", v)
	}
	groups := m["age_groups"].([]interface{})
	require.Len(t, groups, 2, "only ages with visible levels")
	assert.Equal(t, map[string]interface{}{"age": 3.0, "level_count": 2.0, "range_max": 3.0}, groups[0])
	assert.Equal(t, map[string]interface{}{"age": 4.0, "level_count": 2.0, "range_max": 5.0}, groups[1])
	levels := m["levels"].([]interface{})
	require.Len(t, levels, 4, "drafts are excluded")
	lv := func(i int) map[string]interface{} { return levels[i].(map[string]interface{}) }
	assert.Equal(t, []interface{}{true, false, true, false}, []interface{}{lv(0)["is_free"], lv(1)["is_free"], lv(2)["is_free"], lv(3)["is_free"]})
	assert.Equal(t, false, lv(0)["locked"])
	assert.Equal(t, true, lv(1)["locked"])
	assert.Equal(t, w.L[0], lv(1)["prerequisite_id"])
	assert.Equal(t, w.L[0], lv(2)["prerequisite_id"], "the paid Level 2 is skipped for a non-subscriber")
	assert.EqualValues(t, 4, lv(2)["age"])
	assert.Nil(t, lv(2)["stage"])
	assert.Equal(t, "pick3", lv(0)["answer_mode"])
	assert.EqualValues(t, 3, lv(2)["number"])

	// Budi is 6: with no age-6 or age-5 levels, the nearest younger group
	// (age 4) is used, so Level 3 starts and the age-3 levels are open.
	cm := env.GET("/learn/angka/manifest?child_id="+child, user.Token).Data()
	assert.EqualValues(t, 4, cm["start_age"])
	assert.Equal(t, w.L[2], cm["start_level_id"])
	cl := cm["levels"].([]interface{})
	assert.Nil(t, cl[0].(map[string]interface{})["prerequisite_id"], "younger levels stay open")
	assert.Nil(t, cl[2].(map[string]interface{})["prerequisite_id"])
	assert.Equal(t, w.L[2], cl[3].(map[string]interface{})["prerequisite_id"])

	other := env.Register(t)
	assert.Equal(t, http.StatusNotFound, env.GET("/learn/angka/manifest?child_id="+child, other.Token).Code)

	tag := headerOf(env, "/learn/angka/manifest", user.Token)
	assert.Equal(t, http.StatusNotModified, env.getWithHeader("/learn/angka/manifest", user.Token, "If-None-Match", tag).Code)

	three := env.GET("/learn/angka/numbers/3", user.Token)
	require.Equal(t, http.StatusOK, three.Code, string(three.Body))
	assert.Equal(t, "tiga", three.Data()["name"])
	assert.Len(t, three.Data()["count_audio"], 3)
	assert.Equal(t, http.StatusPaymentRequired, env.GET("/learn/angka/numbers/7", user.Token).Code)
	assert.Equal(t, http.StatusNotFound, env.GET("/learn/angka/numbers/9", user.Token).Code)

	// The level endpoint follows the free toggle.
	l1 := env.GET("/learn/angka/levels/"+w.L[0], user.Token)
	require.Equal(t, http.StatusOK, l1.Code, string(l1.Body))
	assert.Len(t, l1.Data()["objects"], 2)
	assert.Len(t, l1.Data()["count_audio"], 3)
	assert.Equal(t, http.StatusOK, env.GET("/learn/angka/levels/"+w.L[2], user.Token).Code)
	locked := env.GET("/learn/angka/levels/"+w.L[1], user.Token)
	assert.Equal(t, http.StatusPaymentRequired, locked.Code)
	assert.Equal(t, "PREMIUM_REQUIRED", locked.JSON()["code"])

	expired := env.Register(t)
	fixtures.NewSubscription(t, env.DB, parentOf(t, env, expired), fixtures.ExpiringAt(time.Now().Add(-24*time.Hour)))
	assert.Equal(t, http.StatusPaymentRequired, env.GET("/learn/angka/levels/"+w.L[1], expired.Token).Code)

	fixtures.NewSubscription(t, env.DB, parentOf(t, env, user))
	sub := env.getWithHeader("/learn/angka/manifest", user.Token, "If-None-Match", tag)
	require.Equal(t, http.StatusOK, sub.Code, "subscribing changes the ETag")
	assert.Equal(t, true, sub.Data()["premium"])
	assert.Equal(t, http.StatusOK, env.GET("/learn/angka/numbers/7", user.Token).Code)
	assert.Equal(t, http.StatusOK, env.GET("/learn/angka/levels/"+w.L[1], user.Token).Code)
}

// Every premium-guarded route answers 402 for a locked item and lets the
// free one through.
func TestAngka_PremiumGuardOnEveryRoute(t *testing.T) {
	env := NewAPIEnv(t)
	w := newAngkaWorld(t, env)
	user := env.Register(t)
	child := firstChild(t, env, user)
	// Age 4: Level 3 starts and is free; Level 2 (younger, so open) is paid.
	setAge(t, env, child, 4)
	setLevelFree(t, env, w.admin, w.L[2], true)

	routes := []struct {
		name         string
		free, locked func() *Response
	}{
		{"GET number",
			func() *Response { return env.GET("/learn/angka/numbers/2", user.Token) },
			func() *Response { return env.GET("/learn/angka/numbers/8", user.Token) }},
		{"GET level",
			func() *Response { return env.GET("/learn/angka/levels/"+w.L[2], user.Token) },
			func() *Response { return env.GET("/learn/angka/levels/"+w.L[1], user.Token) }},
		{"POST session",
			func() *Response {
				return env.POST("/children/"+child+"/angka/sessions", user.Token, map[string]interface{}{"level_id": w.L[2]})
			},
			func() *Response {
				return env.POST("/children/"+child+"/angka/sessions", user.Token, map[string]interface{}{"level_id": w.L[1]})
			}},
	}
	for _, r := range routes {
		assert.Equal(t, http.StatusPaymentRequired, r.locked().Code, r.name+" locked")
		assert.Equal(t, http.StatusOK, r.free().Code, r.name+" free")
	}
}

func TestAngka_SessionPlayAndScoring(t *testing.T) {
	env := NewAPIEnv(t)
	w := newAngkaWorld(t, env)
	user := env.Register(t)
	fixtures.NewSubscription(t, env.DB, parentOf(t, env, user))
	child := firstChild(t, env, user)
	setAge(t, env, child, 3)

	// Level 2 needs Level 1 first.
	res, _ := startSession(t, env, user.Token, child, w.L[1], false)
	assert.Equal(t, http.StatusConflict, res.Code)
	assert.Equal(t, "LEVEL_LOCKED", res.JSON()["code"])

	res, s := startSession(t, env, user.Token, child, w.L[0], false)
	require.Equal(t, http.StatusOK, res.Code, string(res.Body))
	require.Len(t, s.Questions, 10)
	assert.Len(t, res.Data()["objects"], 2)
	assert.Len(t, res.Data()["count_audio"], 3)
	assert.Equal(t, []interface{}{}, res.Data()["weak_counts"])
	// Easy first: the three smallest counts lead.
	assert.Equal(t, []int{1, 2, 1}, []int{s.Questions[0].Count, s.Questions[1].Count, s.Questions[2].Count})

	q1 := s.Questions[0].Count
	wrong := try(env, user.Token, child, s.ID, 1, 1, wrongFor(q1))
	require.Equal(t, http.StatusOK, wrong.Code, string(wrong.Body))
	assert.Equal(t, false, wrong.Data()["correct"])
	assert.Equal(t, false, wrong.Data()["finished"])
	// Retries of a recorded try are no-ops; anything that doesn't fit is refused.
	assert.Equal(t, http.StatusOK, try(env, user.Token, child, s.ID, 1, 1, wrongFor(q1)).Code)
	for _, bad := range []struct{ q, n, a int }{
		{1, 1, q1},  // a different answer for a recorded try
		{1, 3, q1},  // a skipped try
		{11, 1, 1},  // no such question
		{2, 1, 100}, // three digits
	} {
		r := try(env, user.Token, child, s.ID, bad.q, bad.n, bad.a)
		assert.Equal(t, http.StatusUnprocessableEntity, r.Code, "%+v", bad)
		assert.Equal(t, "INVALID_TRY", r.JSON()["code"])
	}
	// The second wrong answer reveals it: the question is done.
	reveal := try(env, user.Token, child, s.ID, 1, 2, wrongFor(q1)+1)
	require.Equal(t, http.StatusOK, reveal.Code, string(reveal.Body))
	assert.Equal(t, true, reveal.Data()["finished"])
	assert.Equal(t, true, reveal.Data()["revealed"])
	assert.Equal(t, http.StatusUnprocessableEntity, try(env, user.Token, child, s.ID, 1, 3, q1).Code, "after the reveal")

	early := complete(env, user.Token, child, s.ID)
	assert.Equal(t, http.StatusUnprocessableEntity, early.Code)
	assert.Equal(t, "SESSION_INCOMPLETE", early.JSON()["code"])

	// Questions 2–10 right first time: 9 first-try correct, below pick3's
	// 10 for 3 stars, so 2 stars.
	for i, q := range s.Questions[1:] {
		require.Equal(t, http.StatusOK, try(env, user.Token, child, s.ID, i+2, 1, q.Count).Code)
	}
	var results []models.AngkaQuestionResult
	require.NoError(t, env.DB.Where("session_id = ?", s.ID).Order("q").Find(&results).Error)
	require.Len(t, results, 10, "one result per question, from its first try")
	assert.False(t, results[0].FirstCorrect)
	assert.True(t, results[1].FirstCorrect)
	assert.Equal(t, "pick3", results[0].AnswerMode)

	done := complete(env, user.Token, child, s.ID)
	require.Equal(t, http.StatusOK, done.Code, string(done.Body))
	assert.EqualValues(t, 2, done.Data()["stars"])
	assert.EqualValues(t, 9, done.Data()["first_correct"])
	assert.Equal(t, []interface{}{w.L[1]}, done.Data()["unlocked_level_ids"])
	assert.Nil(t, done.Data()["age_group_completed"])
	again := complete(env, user.Token, child, s.ID)
	assert.Equal(t, done.Data(), again.Data(), "complete is idempotent")

	// A replay keeps the best, and unlocks nothing new.
	_, replay := startSession(t, env, user.Token, child, w.L[0], false)
	require.NotEqual(t, s.ID, replay.ID)
	playAll(t, env, user.Token, child, replay, 0)
	worse := complete(env, user.Token, child, replay.ID)
	assert.EqualValues(t, 1, worse.Data()["stars"])
	assert.EqualValues(t, 2, worse.Data()["best_stars"])
	assert.Empty(t, worse.Data()["unlocked_level_ids"])

	// Level 2 is the last age-3 level: finishing it opens the age-4 levels.
	res, s2 := startSession(t, env, user.Token, child, w.L[1], false)
	require.Equal(t, http.StatusOK, res.Code, string(res.Body))
	playAll(t, env, user.Token, child, s2, 10)
	l2 := complete(env, user.Token, child, s2.ID)
	assert.EqualValues(t, 3, l2.Data()["stars"])
	assert.EqualValues(t, 3, l2.Data()["age_group_completed"])
	assert.Equal(t, []interface{}{w.L[2]}, l2.Data()["unlocked_level_ids"])
	res, _ = startSession(t, env, user.Token, child, w.L[2], false)
	assert.Equal(t, http.StatusOK, res.Code, string(res.Body))

	prog := env.GET("/children/"+child+"/angka/progress", user.Token)
	require.Equal(t, http.StatusOK, prog.Code)
	best := map[string]float64{}
	for _, r := range prog.JSON()["data"].([]interface{}) {
		row := r.(map[string]interface{})
		best[row["level_id"].(string)] = row["best_stars"].(float64)
	}
	assert.Equal(t, 2.0, best[w.L[0]])
	assert.Equal(t, 3.0, best[w.L[1]])
}

func TestAngka_WeakCountsSnapshot(t *testing.T) {
	env := NewAPIEnv(t)
	w := newAngkaWorld(t, env)
	user := env.Register(t)
	child := firstChild(t, env, user)
	setAge(t, env, child, 4)
	setLevelFree(t, env, w.admin, w.L[2], true)
	var session models.AngkaSession
	_, s := startSession(t, env, user.Token, child, w.L[2], false)
	require.NoError(t, env.DB.Where("id = ?", s.ID).First(&session).Error)
	level := uuid.MustParse(w.L[2])
	childID := uuid.MustParse(child)
	// Count 5: 1 of 4 right first; count 4: 2 of 3; count 2: 3 of 3.
	add := func(q, count int, ok bool) {
		require.NoError(t, env.DB.Create(&models.AngkaQuestionResult{
			SessionID: session.ID, Q: q, ChildID: childID, LevelID: level, Count: count,
			AnswerMode: "pick3", FirstCorrect: ok, AnsweredAt: time.Now().Add(-time.Hour),
		}).Error)
	}
	q := 100
	for _, r := range []struct {
		count int
		ok    bool
	}{{5, true}, {5, false}, {5, false}, {5, false}, {4, true}, {4, true}, {4, false}, {2, true}, {2, true}, {2, true}} {
		add(q, r.count, r.ok)
		q++
	}
	res, fresh := startSession(t, env, user.Token, child, w.L[2], true)
	require.Equal(t, http.StatusOK, res.Code, string(res.Body))
	assert.Equal(t, []interface{}{5.0, 4.0}, res.Data()["weak_counts"])
	fives := 0
	for _, q := range fresh.Questions {
		if q.Count == 5 {
			fives++
		}
	}
	assert.Greater(t, fives, 2, "weak counts come up more often than the bag's two")

	// The report shows the same picture, to a subscriber.
	fixtures.NewSubscription(t, env.DB, parentOf(t, env, user))
	rep := env.GET("/children/"+child+"/angka/report", user.Token)
	require.Equal(t, http.StatusOK, rep.Code, string(rep.Body))
	r := rep.Data()
	assert.EqualValues(t, 4, r["age"])
	assert.EqualValues(t, 3, r["level"])
	assert.Equal(t, map[string]interface{}{"min": 1.0, "max": 5.0}, r["range"])
	assert.EqualValues(t, 2, r["levels_total"])
	assert.EqualValues(t, 6, r["stars_max"])
	per := r["per_count"].([]interface{})
	require.Len(t, per, 5)
	assert.EqualValues(t, 25, per[4].(map[string]interface{})["first_correct_pct"])
	assert.EqualValues(t, 100, per[1].(map[string]interface{})["first_correct_pct"])
	assert.Nil(t, per[0].(map[string]interface{})["first_correct_pct"])
	modes := r["per_mode"].([]interface{})
	require.Len(t, modes, 1)
	assert.Equal(t, "pick3", modes[0].(map[string]interface{})["mode"])
	assert.Equal(t, []interface{}{3.0}, modes[0].(map[string]interface{})["levels"])
	assert.EqualValues(t, 1, r["days_played_week"])
	assert.Equal(t, []interface{}{}, r["tracing_done"])
}

func TestAngka_SettingsRemoved(t *testing.T) {
	env := NewAPIEnv(t)
	user := env.Register(t)
	child := firstChild(t, env, user)
	assert.Equal(t, http.StatusNotFound, env.GET("/children/"+child+"/angka/settings", user.Token).Code)
	assert.Equal(t, http.StatusNotFound, env.PUT("/children/"+child+"/angka/settings", user.Token, map[string]interface{}{"start_stage": 1}).Code)
	// A stored v1.1 choice is ignored: Budi is 6.
	require.NoError(t, env.DB.Create(&models.AngkaChildSettings{ChildID: uuid.MustParse(child), StartStage: ptrInt(1), UpdatedAt: time.Now()}).Error)
	assert.EqualValues(t, 6, env.GET("/learn/angka/manifest?child_id="+child, user.Token).Data()["start_age"])

	other := env.Register(t)
	assert.Equal(t, http.StatusNotFound, env.GET("/children/"+child+"/angka/report", other.Token).Code)
}

func ptrInt(v int) *int { return &v }

func TestAngka_SessionResumeRestartAndPinning(t *testing.T) {
	env := NewAPIEnv(t)
	w := newAngkaWorld(t, env)
	user := env.Register(t)
	child := firstChild(t, env, user)
	setAge(t, env, child, 3)

	_, s := startSession(t, env, user.Token, child, w.L[0], false)
	for i, q := range s.Questions[:3] {
		require.Equal(t, http.StatusOK, try(env, user.Token, child, s.ID, i+1, 1, q.Count).Code)
	}
	prog := env.GET("/children/"+child+"/angka/progress", user.Token).JSON()["data"].([]interface{})
	cur := prog[0].(map[string]interface{})["current_session"].(map[string]interface{})
	assert.EqualValues(t, 3, cur["answered"])
	assert.EqualValues(t, 10, cur["question_count"])

	// Lanjut resumes the same session.
	_, again := startSession(t, env, user.Token, child, w.L[0], false)
	assert.Equal(t, s.ID, again.ID)
	assert.Len(t, again.Answers, 3)
	assert.Equal(t, s.Questions, again.Questions)

	// Editing and republishing the level doesn't move a session in progress.
	editLevel(t, env, w.admin, w.L[0], func(d map[string]interface{}) {
		d["range"] = map[string]interface{}{"min": 2, "max": 3}
	})
	require.Equal(t, http.StatusOK, env.POST("/admin/angka/levels/"+w.L[0]+"/publish", w.admin, nil).Code)
	res, pinned := startSession(t, env, user.Token, child, w.L[0], false)
	assert.EqualValues(t, 1, res.Data()["level_version"])
	assert.Equal(t, s.Questions, pinned.Questions)

	// Hidden objects aren't used by new sessions.
	require.Equal(t, http.StatusNoContent, env.POST("/admin/angka/objects/"+w.bola+"/hide", w.admin, nil).Code)
	res, fresh := startSession(t, env, user.Token, child, w.L[0], true)
	require.NotEqual(t, s.ID, fresh.ID)
	assert.EqualValues(t, 2, res.Data()["level_version"])
	assert.Equal(t, []interface{}{w.apel}, res.Data()["object_ids"])
	for _, q := range fresh.Questions {
		assert.True(t, q.Count >= 2 && q.Count <= 3)
	}
	var old models.AngkaSession
	require.NoError(t, env.DB.Where("id = ?", s.ID).First(&old).Error)
	assert.Equal(t, "abandoned", old.Status)

	// A session untouched for 7 days is no longer resumed.
	require.NoError(t, env.DB.Model(&models.AngkaSession{}).Where("id = ?", fresh.ID).
		Update("updated_at", time.Now().Add(-8*24*time.Hour)).Error)
	_, later := startSession(t, env, user.Token, child, w.L[0], false)
	assert.NotEqual(t, fresh.ID, later.ID)
}

func TestAngka_ExpiryMidLevel(t *testing.T) {
	env := NewAPIEnv(t)
	w := newAngkaWorld(t, env)
	user := env.Register(t)
	fixtures.NewSubscription(t, env.DB, parentOf(t, env, user))
	child := firstChild(t, env, user)
	setAge(t, env, child, 3)
	_, s1 := startSession(t, env, user.Token, child, w.L[0], false)
	playAll(t, env, user.Token, child, s1, 10)
	require.Equal(t, http.StatusOK, complete(env, user.Token, child, s1.ID).Code)

	_, s2 := startSession(t, env, user.Token, child, w.L[1], false)
	require.NoError(t, env.DB.Exec("UPDATE user_subscriptions SET expires_at = ? WHERE user_id = ?",
		time.Now().Add(-time.Hour), user.ID).Error)

	playAll(t, env, user.Token, child, s2, 10)
	done := complete(env, user.Token, child, s2.ID)
	require.Equal(t, http.StatusOK, done.Code, "the level started before expiry can be finished")
	res, _ := startSession(t, env, user.Token, child, w.L[1], true)
	assert.Equal(t, http.StatusPaymentRequired, res.Code)
}

func TestAngka_CrossParentAndDeletion(t *testing.T) {
	env := NewAPIEnv(t)
	w := newAngkaWorld(t, env)
	user := env.Register(t)
	child := firstChild(t, env, user)
	setAge(t, env, child, 3)
	_, s := startSession(t, env, user.Token, child, w.L[0], false)
	require.Equal(t, http.StatusOK, try(env, user.Token, child, s.ID, 1, 1, s.Questions[0].Count).Code)

	other := env.Register(t)
	otherChild := firstChild(t, env, other)
	assert.Equal(t, http.StatusNotFound, env.GET("/children/"+child+"/angka/progress", other.Token).Code)
	r, _ := startSession(t, env, other.Token, child, w.L[0], false)
	assert.Equal(t, http.StatusNotFound, r.Code)
	assert.Equal(t, http.StatusNotFound, try(env, other.Token, child, s.ID, 2, 1, 1).Code)
	// Their own child can't reach this session either.
	assert.Equal(t, http.StatusNotFound, try(env, other.Token, otherChild, s.ID, 2, 1, 1).Code)
	assert.Equal(t, http.StatusNotFound, complete(env, other.Token, otherChild, s.ID).Code)

	res := env.DELETE("/user/me", user.Token)
	require.Contains(t, []int{http.StatusOK, http.StatusNoContent}, res.Code, string(res.Body))
	var sessions, progress, results, settings int64
	env.DB.Model(&models.AngkaSession{}).Where("child_id = ?", child).Count(&sessions)
	env.DB.Model(&models.AngkaLevelProgress{}).Where("child_id = ?", child).Count(&progress)
	env.DB.Model(&models.AngkaQuestionResult{}).Where("child_id = ?", child).Count(&results)
	env.DB.Model(&models.AngkaChildSettings{}).Where("child_id = ?", child).Count(&settings)
	assert.Zero(t, sessions)
	assert.Zero(t, progress)
	assert.Zero(t, results)
	assert.Zero(t, settings)
}

// traceable publishes number v's tracing guide (one stroke) with tweak.
func traceable(t *testing.T, env *Env, admin string, v int, tweak func(tb map[string]interface{})) *Response {
	t.Helper()
	row := numberRow(t, env, admin, v)
	draft := row["draft"].(map[string]interface{})
	tb, _ := draft["tebalkan"].(map[string]interface{})
	if tb == nil {
		tb = map[string]interface{}{"tolerance": "loose", "mirror_ok": true, "min_age": 4,
			"feedback": map[string]interface{}{"title": "Rapi!", "wrong_direction": "Hampir!", "body": "Bagus"}}
	}
	tb["enabled"] = true
	tb["strokes"] = []map[string]interface{}{{"order": 1, "label": "Garis 1", "path": "M150 40 L150 260"}}
	if tweak != nil {
		tweak(tb)
	}
	draft["tebalkan"] = tb
	res := env.PUT(fmt.Sprintf("/admin/angka/numbers/%d/draft", v), admin,
		map[string]interface{}{"draft": draft, "draft_rev": row["draft_rev"]})
	require.Equal(t, http.StatusOK, res.Code, string(res.Body))
	return env.POST(fmt.Sprintf("/admin/angka/numbers/%d/publish", v), admin, nil)
}

func TestAngka_Tebalkan(t *testing.T) {
	env := NewAPIEnv(t)
	_, admin := adminSession(t, env)
	apel := angkaObject(t, env, admin, "apel")
	publishNumbers(t, env, admin, 12, apel)

	// Validation: digits only, and the guide must parse.
	bad := traceable(t, env, admin, 12, nil)
	require.Equal(t, http.StatusUnprocessableEntity, bad.Code)
	assert.Equal(t, "DIGITS_ONLY", fieldCodes(bad)["tebalkan.enabled"])
	broken := traceable(t, env, admin, 7, func(tb map[string]interface{}) {
		tb["strokes"] = []map[string]interface{}{{"order": 1, "path": "zz"}}
	})
	require.Equal(t, http.StatusUnprocessableEntity, broken.Code)
	assert.Equal(t, "INVALID_PATH", fieldCodes(broken)["tebalkan.strokes[0].path"])

	require.Equal(t, http.StatusNoContent, traceable(t, env, admin, 7, nil).Code)
	require.Equal(t, http.StatusNoContent, traceable(t, env, admin, 3, nil).Code)
	require.Equal(t, http.StatusNoContent, traceable(t, env, admin, 1, nil).Code)

	// 0 needs audio but no object; once traceable with 1, 10 traces as 1, 0.
	zero := numberRow(t, env, admin, 0)
	zd := zero["draft"].(map[string]interface{})
	zd["audio_asset_id"] = numberRow(t, env, admin, 1)["draft"].(map[string]interface{})["audio_asset_id"]
	require.Equal(t, http.StatusOK, env.PUT("/admin/angka/numbers/0/draft", admin,
		map[string]interface{}{"draft": zd, "draft_rev": zero["draft_rev"]}).Code)
	require.Equal(t, http.StatusNoContent, traceable(t, env, admin, 0, func(tb map[string]interface{}) {
		tb["strokes"] = []map[string]interface{}{{"order": 1, "label": "Lingkaran", "path": "M150 40 C60 40 60 260 150 260 C240 260 240 40 150 40"}}
	}).Code)

	user := env.Register(t)
	child := firstChild(t, env, user)
	m := env.GET("/learn/angka/manifest?child_id="+child, user.Token).Data()
	assert.Nil(t, m["tracing_enabled"])
	assert.EqualValues(t, 6, m["child_age"], "Budi")
	assert.Equal(t, []interface{}{}, m["tracing_done"])
	tracing := map[int]interface{}{}
	for _, raw := range m["numbers"].([]interface{}) {
		n := raw.(map[string]interface{})
		tracing[num(n["value"])] = n["tracing"]
	}
	assert.Equal(t, map[string]interface{}{"min_age": 4.0}, tracing[7])
	assert.Nil(t, tracing[2])
	assert.NotNil(t, tracing[10], "1 and 0 are traceable")
	assert.NotNil(t, tracing[0])

	three := env.GET("/learn/angka/numbers/3", user.Token).Data()["tebalkan"].(map[string]interface{})
	assert.Len(t, three["strokes"], 1)
	assert.Equal(t, true, three["mirror_ok"])
	assert.Equal(t, false, three["enforce_direction"])

	// A free user traces 1–5 only.
	done := env.POST("/children/"+child+"/angka/tracing/3/complete", user.Token, nil)
	require.Equal(t, http.StatusOK, done.Code, string(done.Body))
	assert.Equal(t, []interface{}{3.0}, done.Data()["tracing_done"])
	assert.Equal(t, http.StatusPaymentRequired, env.POST("/children/"+child+"/angka/tracing/7/complete", user.Token, nil).Code)
	notOn := env.POST("/children/"+child+"/angka/tracing/2/complete", user.Token, nil)
	assert.Equal(t, http.StatusNotFound, notOn.Code)
	assert.Equal(t, "NOT_TRACEABLE", notOn.JSON()["code"])
	assert.Equal(t, http.StatusPaymentRequired, env.POST("/children/"+child+"/angka/tracing/10/complete", user.Token, nil).Code, "10 is its own, paid, number")

	fixtures.NewSubscription(t, env.DB, parentOf(t, env, user))
	ten := env.GET("/learn/angka/numbers/10", user.Token).Data()["tebalkan"].(map[string]interface{})
	parts := ten["parts"].([]interface{})
	require.Len(t, parts, 2)
	assert.EqualValues(t, 1, parts[0].(map[string]interface{})["digit"])
	assert.EqualValues(t, 0, parts[1].(map[string]interface{})["digit"])
	require.Equal(t, http.StatusOK, env.POST("/children/"+child+"/angka/tracing/7/complete", user.Token, nil).Code)
	again := env.POST("/children/"+child+"/angka/tracing/7/complete", user.Token, nil)
	assert.Equal(t, []interface{}{3.0, 7.0}, again.Data()["tracing_done"], "idempotent")

	rep := env.GET("/children/"+child+"/angka/report", user.Token).Data()
	assert.Equal(t, []interface{}{3.0, 7.0}, rep["tracing_done"])
	other := env.Register(t)
	assert.Equal(t, http.StatusNotFound, env.POST("/children/"+child+"/angka/tracing/3/complete", other.Token, nil).Code)

	require.Contains(t, []int{http.StatusOK, http.StatusNoContent}, env.DELETE("/user/me", user.Token).Code)
	var left int64
	env.DB.Model(&models.AngkaTracingProgress{}).Where("child_id = ?", child).Count(&left)
	assert.Zero(t, left)
}

// addNumber adds n, fills it in and publishes it.
func addNumber(t *testing.T, env *Env, admin string, n int, object string) {
	t.Helper()
	res := env.POST("/admin/angka/numbers", admin, map[string]interface{}{"value": n})
	require.Equal(t, http.StatusCreated, res.Code, string(res.Body))
	row := numberRow(t, env, admin, n)
	draft := row["draft"].(map[string]interface{})
	draft["name"] = fmt.Sprintf("angka %d", n)
	draft["audio_asset_id"] = numberRow(t, env, admin, 1)["draft"].(map[string]interface{})["audio_asset_id"]
	draft["object_id"] = object
	require.Equal(t, http.StatusOK, env.PUT(fmt.Sprintf("/admin/angka/numbers/%d/draft", n), admin,
		map[string]interface{}{"draft": draft, "draft_rev": row["draft_rev"]}).Code)
	pub := env.POST(fmt.Sprintf("/admin/angka/numbers/%d/publish", n), admin, nil)
	require.Equal(t, http.StatusNoContent, pub.Code, string(pub.Body))
}

func partDigits(t *testing.T, env *Env, token string, n int) []int {
	t.Helper()
	res := env.GET(fmt.Sprintf("/learn/angka/numbers/%d", n), token)
	require.Equal(t, http.StatusOK, res.Code, string(res.Body))
	tb, _ := res.Data()["tebalkan"].(map[string]interface{})
	if tb == nil {
		return nil
	}
	out := []int{}
	for _, p := range tb["parts"].([]interface{}) {
		out = append(out, num(p.(map[string]interface{})["digit"]))
	}
	return out
}

func TestAngka_MoreNumbers(t *testing.T) {
	env := NewAPIEnv(t)
	_, admin := adminSession(t, env)
	apel := angkaObject(t, env, admin, "apel")
	publishNumbers(t, env, admin, 12, apel)

	for _, bad := range []int{-1, 100} {
		res := env.POST("/admin/angka/numbers", admin, map[string]interface{}{"value": bad})
		assert.Equal(t, http.StatusUnprocessableEntity, res.Code, "%d", bad)
		assert.Equal(t, "NUMBER_OUT_OF_RANGE", res.JSON()["code"])
	}
	there := env.POST("/admin/angka/numbers", admin, map[string]interface{}{"value": 7})
	assert.Equal(t, http.StatusConflict, there.Code)
	assert.Equal(t, "NUMBER_EXISTS", there.JSON()["code"])
	assert.Equal(t, http.StatusBadRequest, env.POST("/admin/angka/numbers", admin, map[string]interface{}{}).Code)

	res := env.POST("/admin/angka/numbers", admin, map[string]interface{}{"value": 99})
	require.Equal(t, http.StatusCreated, res.Code, string(res.Body))
	assert.Equal(t, "draft", res.Data()["status"])
	assert.Equal(t, false, res.Data()["is_free"])

	addNumber(t, env, admin, 23, apel)
	require.Equal(t, http.StatusNoContent, traceable(t, env, admin, 1, nil).Code)
	require.Equal(t, http.StatusNoContent, traceable(t, env, admin, 2, nil).Code)

	user := env.Register(t)
	child := firstChild(t, env, user)
	complete := func(n int) *Response {
		return env.POST(fmt.Sprintf("/children/%s/angka/tracing/%d/complete", child, n), user.Token, nil)
	}
	fixtures.NewSubscription(t, env.DB, parentOf(t, env, user))

	// 3 has no guide yet, so 23 can't be traced.
	assert.Nil(t, partDigits(t, env, user.Token, 23))
	assert.Equal(t, http.StatusNotFound, complete(23).Code)
	require.Equal(t, http.StatusNoContent, traceable(t, env, admin, 3, nil).Code)
	assert.Equal(t, []int{2, 3}, partDigits(t, env, user.Token, 23))
	assert.Equal(t, []int{1, 1}, partDigits(t, env, user.Token, 11))
	assert.Equal(t, []int{1, 2}, partDigits(t, env, user.Token, 12))

	m := env.GET("/learn/angka/manifest?child_id="+child, user.Token).Data()
	tracing := map[int]interface{}{}
	for _, raw := range m["numbers"].([]interface{}) {
		n := raw.(map[string]interface{})
		tracing[num(n["value"])] = n["tracing"]
	}
	assert.Equal(t, map[string]interface{}{"min_age": 4.0}, tracing[23])
	assert.NotNil(t, tracing[12])
	assert.Nil(t, tracing[10], "0 has no guide")

	// 12 and 21-style twins are separate: only the number traced is kept.
	done := complete(12)
	require.Equal(t, http.StatusOK, done.Code, string(done.Body))
	assert.Equal(t, []interface{}{12.0}, done.Data()["tracing_done"])
	done = complete(23)
	require.Equal(t, http.StatusOK, done.Code, string(done.Body))
	assert.Equal(t, []interface{}{12.0, 23.0}, done.Data()["tracing_done"])
	assert.Equal(t, http.StatusNotFound, complete(100).Code)
}

// The ✓ on 10 used to come from the records of 1 and 0; V77 keeps it.
func TestAngka_MigrationKeepsTheDoneMarkOnTen(t *testing.T) {
	env := NewAPIEnv(t)
	both, one := env.Register(t), env.Register(t)
	record := func(u *Account, digit int) {
		require.NoError(t, env.DB.Exec(
			"INSERT INTO angka_tracing_progress (child_id, digit, completed_at) VALUES (?, ?, NOW())",
			firstChild(t, env, u), digit).Error)
	}
	record(both, 1)
	record(both, 0)
	record(one, 1)

	sql, err := os.ReadFile("../../db/migrations/V77__more_angka_numbers.sql")
	require.NoError(t, err)
	require.NoError(t, env.DB.Exec(string(sql)).Error, "safe to run again")

	digits := func(u *Account) []int {
		var out []int
		require.NoError(t, env.DB.Model(&models.AngkaTracingProgress{}).Where("child_id = ?", firstChild(t, env, u)).
			Order("digit").Pluck("digit", &out).Error)
		return out
	}
	assert.Equal(t, []int{0, 1, 10}, digits(both))
	assert.Equal(t, []int{1}, digits(one))
}
