package api_test

import (
	"net/http"
	"strconv"
	"testing"

	"arunika_backend/tests/ppkit"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func problemCodes(raw interface{}) []string {
	out := []string{}
	for _, p := range raw.([]interface{}) {
		out = append(out, p.(map[string]interface{})["code"].(string))
	}
	return out
}

func TestPpHuntSaveAndReady(t *testing.T) {
	k := ppkit.New(t)
	f := k.Family()
	mapID := k.NewMap(f, "dalam_rumah")
	huntID := uuid.New()
	path := "/pp/maps/" + mapID.String() + "/hunts"
	body := map[string]interface{}{"id": huntID, "title": "Harta Karun", "created_by": "child"}
	h := k.G(f, "POST", path, body).Want(http.StatusCreated).Data()
	assert.Equal(t, "draft", h["status"])
	assert.Equal(t, []interface{}{}, h["clues"])
	assert.EqualValues(t, 1, h["map_rev"])
	assert.EqualValues(t, 1, h["rev"])
	assert.Nil(t, h["ready_at"])
	k.G(f, "POST", path, body).Want(http.StatusOK)
	other := k.NewMap(f, "halaman")
	k.G(f, "POST", "/pp/maps/"+other.String()+"/hunts", body).Want(http.StatusConflict)
	bad := map[string]interface{}{"id": uuid.New(), "title": "", "created_by": "child"}
	k.G(f, "POST", path, bad).Want(http.StatusUnprocessableEntity)
	bad["title"], bad["created_by"] = "A", "robot"
	k.G(f, "POST", path, bad).Want(http.StatusUnprocessableEntity)

	url := "/pp/hunts/" + huntID.String()
	clues := ppkit.SafeClues()
	k.G(f, "PUT", url, ppkit.HuntBody("A", 1, ppkit.Ticked, clues)).Want(http.StatusPreconditionRequired)
	res := k.G(f, "PUT", url, ppkit.HuntBody("A", 1, ppkit.Ticked, clues), "If-Match", "9").Want(http.StatusConflict)
	assert.Equal(t, "REV_CONFLICT", res.ErrCode())
	assert.Equal(t, huntID.String(), res.JSON()["server"].(map[string]interface{})["id"])
	res = k.G(f, "PUT", url, ppkit.HuntBody("A", 9, ppkit.Ticked, clues), "If-Match", "1").Want(http.StatusConflict)
	assert.Equal(t, "MAP_REV_STALE", res.ErrCode())
	assert.EqualValues(t, 1, res.JSON()["map_rev"])

	saved := k.SaveHunt(f, huntID, ppkit.HuntBody("Harta baru", 1, ppkit.Ticked, clues)).Want(http.StatusOK).Data()
	assert.Equal(t, []interface{}{}, saved["problems"])
	hunt := saved["hunt"].(map[string]interface{})
	assert.EqualValues(t, 2, hunt["rev"])
	first := hunt["clues"].([]interface{})[0].(map[string]interface{})
	assert.Equal(t, "i1", first["anchor_item"])
	assert.Equal(t, "r1", first["room_id"])
	assert.Equal(t, false, first["has_voice"])

	// A problem does not block saving, only readiness.
	broken := ppkit.SafeClues()
	broken[0] = ppkit.Clue(1, "dalam", 12, 9, false, "dekat kompor")
	saved = k.SaveHunt(f, huntID, ppkit.HuntBody("Harta", 1, ppkit.Ticked, broken)).Want(http.StatusOK).Data()
	assert.Equal(t, []string{"UNSAFE_NEAR", "UNSAFE_ROOM"}, problemCodes(saved["problems"]))
	assert.Equal(t, "TEXT_FLAGGED", saved["warnings"].([]interface{})[0].(map[string]interface{})["code"])
	res = k.Ready(f, huntID).Want(http.StatusUnprocessableEntity)
	assert.Equal(t, "HUNT_INVALID", res.ErrCode())
	assert.Contains(t, problemCodes(res.JSON()["problems"]), "UNSAFE_NEAR")

	k.SaveHunt(f, huntID, ppkit.HuntBody("Harta", 1, ppkit.Ticked, clues)).Want(http.StatusOK)
	ready := k.Ready(f, huntID).Want(http.StatusOK).Data()
	assert.Equal(t, "ready", ready["status"])
	assert.NotNil(t, ready["ready_at"])
	k.G(f, "POST", url+"/ready", map[string]int{"rev": 1, "map_rev": 1}).Want(http.StatusConflict)
	k.G(f, "POST", url+"/ready", map[string]interface{}{"rev": ready["rev"], "map_rev": 7}).Want(http.StatusConflict)

	// A title change keeps it ready; unticking or moving does not.
	keep := k.SaveHunt(f, huntID, ppkit.HuntBody("Judul lain", 1, ppkit.Ticked, clues)).Data()
	assert.Equal(t, "ready", keep["hunt"].(map[string]interface{})["status"])
	untick := map[string]bool{"reachable": true}
	draft := k.SaveHunt(f, huntID, ppkit.HuntBody("Judul lain", 1, untick, clues)).Data()
	assert.Equal(t, "draft", draft["hunt"].(map[string]interface{})["status"])
	k.SaveHunt(f, huntID, ppkit.HuntBody("Judul lain", 1, ppkit.Ticked, clues)).Want(http.StatusOK)
	k.Ready(f, huntID).Want(http.StatusOK)
	clues[0]["x"] = 3
	draft = k.SaveHunt(f, huntID, ppkit.HuntBody("Judul lain", 1, ppkit.Ticked, clues)).Data()
	assert.Equal(t, "draft", draft["hunt"].(map[string]interface{})["status"])

	list := k.Do(f, "GET", path, nil).Want(http.StatusOK).List()
	require.Len(t, list, 1)
	summary := list[0].(map[string]interface{})
	assert.EqualValues(t, 3, summary["clue_count"])
	assert.Equal(t, []interface{}{"dalam"}, summary["layers_used"])
	assert.NotContains(t, summary, "clues")
	assert.EqualValues(t, 1, k.Do(f, "GET", "/pp/maps/"+mapID.String(), nil).Data()["hunts"].(map[string]interface{})["draft"])

	k.G(f, "DELETE", url, nil).Want(http.StatusNoContent)
	k.Do(f, "GET", url, nil).Want(http.StatusNotFound)
	assert.Zero(t, k.Count("SELECT count(*) FROM pp_clues"))
}

func TestPpHuntRejectsStructure(t *testing.T) {
	k := ppkit.New(t)
	f := k.Family()
	mapID := k.NewMap(f, "dalam_rumah")
	huntID := k.NewHunt(f, mapID)
	save := func(clues []map[string]interface{}) *ppkit.Resp {
		return k.SaveHunt(f, huntID, ppkit.HuntBody("A", 1, ppkit.Ticked, clues))
	}
	var many []map[string]interface{}
	for i := 1; i <= 12; i++ {
		many = append(many, ppkit.Clue(i, "dalam", i, 2, false, "x"))
	}
	save(many).Want(http.StatusBadRequest)
	mutate := func(field string, value interface{}) []map[string]interface{} {
		clues := ppkit.SafeClues()
		clues[1][field] = value
		return clues
	}
	for field, value := range map[string]interface{}{
		"id": "not-a-uuid", "position": 1, "x": 32, "y": -1, "layer": "loteng",
	} {
		save(mutate(field, value)).Want(http.StatusBadRequest)
	}
	res := save(mutate("kind", "kartu")).Want(http.StatusUnprocessableEntity)
	assert.Equal(t, "VALIDATION_FAILED", res.ErrCode())
	assert.Equal(t, "clues[1].kind", res.JSON()["field"])
	assert.Equal(t, []string{"KIND_NOT_AVAILABLE"}, problemCodes(res.JSON()["problems"]))
	long := make([]byte, 201)
	for i := range long {
		long[i] = 'a'
	}
	assert.Equal(t, "too_long", save(mutate("text", string(long))).Want(http.StatusUnprocessableEntity).JSON()["reason"])
	save(mutate("text", "a\nb")).Want(http.StatusUnprocessableEntity)
	assert.Equal(t, "RIDDLE_NOT_FOUND", save(mutate("riddle_id", uuid.NewString())).Want(http.StatusNotFound).ErrCode())

	// A clue id belongs to one hunt.
	clues := ppkit.SafeClues()
	save(clues).Want(http.StatusOK)
	second := k.NewHunt(f, mapID)
	res = k.SaveHunt(f, second, ppkit.HuntBody("B", 1, ppkit.Ticked, clues)).Want(http.StatusConflict)
	assert.Equal(t, "ID_CONFLICT", res.ErrCode())
	// Blank text is stored as none.
	blank := mutate("text", "   ")
	data := k.SaveHunt(f, second, ppkit.HuntBody("B", 1, ppkit.Ticked, blank)).Want(http.StatusOK).Data()
	assert.Nil(t, data["hunt"].(map[string]interface{})["clues"].([]interface{})[1].(map[string]interface{})["text"])
	assert.Contains(t, problemCodes(data["problems"]), "EMPTY_CLUE")
}

func TestPpReadyChecklistIncomplete(t *testing.T) {
	k := ppkit.New(t)
	f := k.Family()
	mapID := k.NewMap(f, "dalam_rumah")
	huntID := k.NewHunt(f, mapID)
	list := map[string]bool{"reachable": true, "no_unsafe_places": true, "door_adult": true, "treat_hidden": false}
	saved := k.SaveHunt(f, huntID, ppkit.HuntBody("A", 1, list, ppkit.SafeClues())).Want(http.StatusOK).Data()
	assert.Empty(t, saved["problems"], "the checklist only matters for ready")
	res := k.Ready(f, huntID).Want(http.StatusUnprocessableEntity)
	assert.Equal(t, []string{"CHECKLIST_INCOMPLETE"}, problemCodes(res.JSON()["problems"]))
}

func TestPpFreeClueLimit(t *testing.T) {
	k := ppkit.New(t)
	f := k.Family()
	mapID := k.NewMap(f, "dalam_rumah")
	huntID := k.NewHunt(f, mapID)
	var clues []map[string]interface{}
	for i := 1; i <= 5; i++ {
		clues = append(clues, ppkit.Clue(i, "dalam", i, 14, i == 5, "Cari"))
	}
	saved := k.SaveHunt(f, huntID, ppkit.HuntBody("A", 1, ppkit.Ticked, clues)).Want(http.StatusOK).Data()
	assert.Equal(t, []string{"PREMIUM_REQUIRED"}, problemCodes(saved["problems"]))
	res := k.Ready(f, huntID).Want(http.StatusUnprocessableEntity)
	assert.Equal(t, []string{"PREMIUM_REQUIRED"}, problemCodes(res.JSON()["problems"]))
	k.Premium(f)
	k.Ready(f, huntID).Want(http.StatusOK)
}

func TestPpMapSaveRechecksHunts(t *testing.T) {
	k := ppkit.New(t)
	f := k.Family()
	hunt := k.ReadyHunt(f)

	// A harmless change keeps the hunt ready at the new revision.
	doc, rev := k.Doc(f, hunt.MapID)
	doc["name"] = "Nama lain"
	saved := k.SaveDoc(f, hunt.MapID, rev, doc).Want(http.StatusOK).Data()
	assert.Empty(t, saved["needs_review_hunts"])
	assert.EqualValues(t, 2, k.HuntData(f, hunt.ID)["map_rev"])

	ppkit.AddItem(doc, "dalam", "stove2", "kompor", 3, 2)
	saved = k.SaveDoc(f, hunt.MapID, 2, doc).Want(http.StatusOK).Data()
	assert.Equal(t, []interface{}{hunt.ID.String()}, saved["needs_review_hunts"])
	h := k.HuntData(f, hunt.ID)
	assert.Equal(t, "needs_review", h["status"])
	first := h["clues"].([]interface{})[0].(map[string]interface{})
	assert.Equal(t, true, first["needs_move"])
	assert.Equal(t, 1, k.Count("SELECT count(*) FROM notifications WHERE user_id = ? AND type = 'pp_hunt_needs_review'", f.ID))

	// Saving again does not push twice.
	doc["name"] = "Lagi"
	saved = k.SaveDoc(f, hunt.MapID, 3, doc).Want(http.StatusOK).Data()
	assert.Empty(t, saved["needs_review_hunts"])
	assert.Equal(t, 1, k.Count("SELECT count(*) FROM notifications WHERE user_id = ? AND type = 'pp_hunt_needs_review'", f.ID))

	// The pin keeps its warning until it is moved.
	clues := []map[string]interface{}{}
	for _, c := range h["clues"].([]interface{}) {
		clues = append(clues, c.(map[string]interface{}))
	}
	kept := k.SaveHunt(f, hunt.ID, ppkit.HuntBody("A", 4, ppkit.Ticked, clues)).Want(http.StatusOK).Data()
	warnings := kept["warnings"].([]interface{})
	require.Len(t, warnings, 1)
	assert.Equal(t, "PIN_NEEDS_MOVE", warnings[0].(map[string]interface{})["code"])
	clues[0]["x"], clues[0]["y"] = 5, 5
	moved := k.SaveHunt(f, hunt.ID, ppkit.HuntBody("A", 4, ppkit.Ticked, clues)).Want(http.StatusOK).Data()
	assert.Empty(t, moved["warnings"])
	assert.Equal(t, false, moved["hunt"].(map[string]interface{})["clues"].([]interface{})[0].(map[string]interface{})["needs_move"])
	k.Ready(f, hunt.ID).Want(http.StatusOK)
}

func TestPpRiddlesByComponentAndAge(t *testing.T) {
	k := ppkit.New(t)
	f := k.Family()
	assert.Empty(t, k.Do(f, "GET", "/pp/riddles?component_id=kasur", nil).Want(http.StatusOK).List(), "drafts are hidden")
	admin := k.Admin("publisher", "pp_content")
	audio := uuid.New()
	k.Exec(`INSERT INTO content_assets (id, kind, storage_key, sha256, bytes, mime, created_by)
		VALUES (?, 'audio', 'huruf/a.mp3', ?, 10, 'audio/mpeg', ?)`, audio, "ab"+audio.String(), admin.ID)
	k.Exec("UPDATE pp_riddles SET status = 'live', voice_asset_id = ? WHERE component_id IN ('kasur','tv')", audio)
	k.Exec("INSERT INTO pp_riddles (component_id, text, age_min, age_max, status, voice_asset_id) VALUES ('kasur','Teka teki keempat',3,6,'live',?)", audio)

	list := k.Do(f, "GET", "/pp/riddles?component_id=kasur", nil).Want(http.StatusOK).List()
	require.Len(t, list, 3, "at most three")
	first := list[0].(map[string]interface{})
	assert.Equal(t, "kasur", first["component_id"])
	assert.NotEmpty(t, first["audio_url"])
	again := k.Do(f, "GET", "/pp/riddles?component_id=kasur", nil).List()
	assert.Equal(t, list, again, "stable order")
	assert.Empty(t, k.Do(f, "GET", "/pp/riddles?component_id=kasur&age=9", nil).List())
	assert.Len(t, k.Do(f, "GET", "/pp/riddles?component_id=tv&age=8", nil).List(), 1)
	for _, bad := range []string{"", "?component_id=Bad%20Id", "?component_id=kasur&age=1", "?component_id=kasur&age=x"} {
		k.Do(f, "GET", "/pp/riddles"+bad, nil).Want(http.StatusUnprocessableEntity)
	}

	// A clue can use a live riddle, and keeps it after it is hidden.
	mapID := k.NewMap(f, "dalam_rumah")
	huntID := k.NewHunt(f, mapID)
	clues := ppkit.SafeClues()
	clues[0]["riddle_id"], clues[0]["text"] = first["id"], nil
	data := k.SaveHunt(f, huntID, ppkit.HuntBody("A", 1, ppkit.Ticked, clues)).Want(http.StatusOK).Data()
	out := data["hunt"].(map[string]interface{})["clues"].([]interface{})[0].(map[string]interface{})
	assert.Equal(t, first["text"], out["riddle_text"])
	assert.NotEmpty(t, out["riddle_audio_url"])
	assert.Empty(t, data["problems"])
	k.Exec("UPDATE pp_riddles SET status = 'hidden' WHERE id = ?", first["id"])
	rev := int(k.HuntData(f, huntID)["rev"].(float64))
	k.G(f, "PUT", "/pp/hunts/"+huntID.String(), ppkit.HuntBody("B", 1, ppkit.Ticked, clues), "If-Match", strconv.Itoa(rev)).
		Want(http.StatusOK)
}

func TestPpReadyRefusesEachProblem(t *testing.T) {
	k := ppkit.New(t)
	f := k.Family()
	k.Premium(f)
	mapID := k.NewMap(f, "dalam_rumah")
	huntID := k.NewHunt(f, mapID)
	cases := map[string]func([]map[string]interface{}) []map[string]interface{}{
		"TOO_FEW_CLUES": func(c []map[string]interface{}) []map[string]interface{} {
			c[2]["position"] = 2
			return []map[string]interface{}{c[0], c[2]}
		},
		"TREASURE_COUNT": func(c []map[string]interface{}) []map[string]interface{} {
			c[2]["is_treasure"] = false
			return c
		},
		"TREASURE_NOT_LAST": func(c []map[string]interface{}) []map[string]interface{} {
			c[0]["is_treasure"], c[2]["is_treasure"] = true, false
			return c
		},
		"BAD_POSITIONS": func(c []map[string]interface{}) []map[string]interface{} {
			c[2]["position"] = 7
			return c
		},
		"UNKNOWN_LAYER": func(c []map[string]interface{}) []map[string]interface{} {
			c[0]["layer"] = "luar"
			return c
		},
		"OUT_OF_BOUNDS": func(c []map[string]interface{}) []map[string]interface{} {
			c[0]["x"] = 30
			return c
		},
		"DUPLICATE_CELL": func(c []map[string]interface{}) []map[string]interface{} {
			c[1]["x"], c[1]["y"] = c[0]["x"], c[0]["y"]
			return c
		},
		"EMPTY_CLUE": func(c []map[string]interface{}) []map[string]interface{} {
			c[0]["text"] = nil
			return c
		},
		"UNSAFE_ROOM": func(c []map[string]interface{}) []map[string]interface{} {
			c[0]["x"], c[0]["y"] = 3, 10
			return c
		},
		"UNSAFE_NEAR": func(c []map[string]interface{}) []map[string]interface{} {
			c[0]["x"], c[0]["y"] = 12, 9
			return c
		},
	}
	for code, change := range cases {
		t.Run(code, func(t *testing.T) {
			clues := change(ppkit.SafeClues())
			rev := int(k.HuntData(f, huntID)["rev"].(float64))
			res := k.G(f, "PUT", "/pp/hunts/"+huntID.String(), ppkit.HuntBody("A", 1, ppkit.Ticked, clues),
				"If-Match", strconv.Itoa(rev))
			// A list the table cannot store is refused outright.
			if res.Code != http.StatusOK {
				assert.Contains(t, []int{http.StatusBadRequest, http.StatusUnprocessableEntity}, res.Code)
				return
			}
			ready := k.Ready(f, huntID).Want(http.StatusUnprocessableEntity)
			assert.Contains(t, problemCodes(ready.JSON()["problems"]), code)
		})
	}

	// crosses_door is the server's answer, never the client's.
	clues := ppkit.SafeClues()
	for _, c := range clues {
		c["crosses_door"] = "door_palsu"
	}
	data := k.SaveHunt(f, huntID, ppkit.HuntBody("A", 1, ppkit.Ticked, clues)).Want(http.StatusOK).Data()
	for _, c := range data["hunt"].(map[string]interface{})["clues"].([]interface{}) {
		assert.Nil(t, c.(map[string]interface{})["crosses_door"])
	}
}
