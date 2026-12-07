package api_test

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"arunika_backend/tests/ppkit"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// mediaPath turns a signed media URL into a request path.
func mediaPath(url interface{}) string {
	return strings.TrimPrefix(url.(string), "http://api.test")
}

func TestPpVoiceUploadOk(t *testing.T) {
	k := ppkit.New(t)
	f := k.Family()
	hunt := k.ReadyHunt(f)
	clue := hunt.Clues[0]
	url := "/pp/clues/" + clue.String() + "/voice"

	assert.Equal(t, "MEDIA_NOT_FOUND", k.Do(f, "GET", url, nil).Want(http.StatusNotFound).ErrCode())
	k.G(f, "DELETE", url, nil).Want(http.StatusNoContent)

	audio := ppkit.ADTS(47)
	saved := k.Voice(f, clue, audio).Want(http.StatusOK).Data()
	assert.Equal(t, clue.String(), saved["clue_id"])
	assert.EqualValues(t, 3008, saved["voice_ms"])
	assert.EqualValues(t, 1, saved["voice_version"])
	assert.Equal(t, "draft", k.HuntData(f, hunt.ID)["status"], "a new recording needs the ready check again")

	link := k.Do(f, "GET", url, nil).Want(http.StatusOK).Data()
	assert.NotEmpty(t, link["expires_at"])
	got := k.Req("GET", mediaPath(link["url"]), "", nil).Want(http.StatusOK)
	assert.Equal(t, audio, got.Body)
	assert.Equal(t, "audio/aac", got.Header.Get("Content-Type"))
	assert.Equal(t, "nosniff", got.Header.Get("X-Content-Type-Options"))
	assert.Contains(t, got.Header.Get("Cache-Control"), "no-store")

	first := k.Str("SELECT voice_key FROM pp_clues WHERE id = ?", clue)
	again := k.Voice(f, clue, ppkit.ADTS(20)).Want(http.StatusOK).Data()
	assert.EqualValues(t, 2, again["voice_version"])
	assert.Equal(t, 1, k.Count("SELECT count(*) FROM pp_blob_deletions WHERE key = ?", first))
	k.Req("GET", mediaPath(link["url"]), "", nil).Want(http.StatusNotFound)

	// Saving the hunt again keeps the recording with its clue.
	h := k.HuntData(f, hunt.ID)
	var clues []map[string]interface{}
	for _, c := range h["clues"].([]interface{}) {
		clues = append(clues, c.(map[string]interface{}))
	}
	assert.Equal(t, true, clues[0]["has_voice"])
	k.SaveHunt(f, hunt.ID, ppkit.HuntBody("A", 1, ppkit.Ticked, clues)).Want(http.StatusOK)
	assert.EqualValues(t, 2, k.HuntData(f, hunt.ID)["clues"].([]interface{})[0].(map[string]interface{})["voice_version"])

	k.G(f, "DELETE", url, nil).Want(http.StatusNoContent)
	k.Do(f, "GET", url, nil).Want(http.StatusNotFound)
	assert.Equal(t, 2, k.Count("SELECT count(*) FROM pp_blob_deletions"))

	k.Voice(f, uuid.New(), audio).Want(http.StatusNotFound)
}

func TestPpVoiceRejectsMp4(t *testing.T) {
	k := ppkit.New(t)
	f := k.Family()
	hunt := k.ReadyHunt(f)
	mp4 := append([]byte{0, 0, 0, 0x20, 'f', 't', 'y', 'p', 'M', '4', 'A', ' '}, make([]byte, 400)...)
	for name, data := range map[string][]byte{
		"mp4": mp4, "mp3": append([]byte{0xFF, 0xFB, 0x90, 0x00}, make([]byte, 413)...), "text": []byte("hello"), "empty": {}, "truncated": ppkit.ADTS(10)[:195],
		"trailing": append(ppkit.ADTS(10), "<script>"...),
	} {
		res := k.Voice(f, hunt.Clues[0], data).Want(http.StatusUnprocessableEntity)
		assert.Equal(t, "VOICE_INVALID", res.ErrCode(), name)
		assert.Equal(t, "not_aac", res.JSON()["reason"], name)
	}
	assert.Equal(t, "too_short", k.Voice(f, hunt.Clues[0], ppkit.ADTS(4)).Want(http.StatusUnprocessableEntity).JSON()["reason"])
	assert.Equal(t, "ready", k.HuntData(f, hunt.ID)["status"])
}

func TestPpVoiceTooLong(t *testing.T) {
	k := ppkit.New(t)
	f := k.Family()
	hunt := k.ReadyHunt(f)
	res := k.Voice(f, hunt.Clues[0], ppkit.ADTS(480)).Want(http.StatusUnprocessableEntity)
	assert.Equal(t, "too_long", res.JSON()["reason"])
	k.Voice(f, hunt.Clues[0], ppkit.ADTS(470)).Want(http.StatusOK)
}

func TestPpVoiceTooLarge413(t *testing.T) {
	k := ppkit.New(t)
	f := k.Family()
	hunt := k.ReadyHunt(f)
	res := k.Voice(f, hunt.Clues[0], make([]byte, 210<<10)).Want(http.StatusRequestEntityTooLarge)
	assert.Equal(t, "BODY_TOO_LARGE", res.ErrCode())
	k.G(f, "POST", "/pp/clues/"+hunt.Clues[0].String()+"/voice", "{}").Want(http.StatusBadRequest)
}

func TestPpVoiceKeyServerGenerated(t *testing.T) {
	k := ppkit.New(t)
	f := k.Family()
	hunt := k.ReadyHunt(f)
	// The upload's file name is "../../etc/clip.aac" and plays no part.
	k.Voice(f, hunt.Clues[0], ppkit.ADTS(20)).Want(http.StatusOK)
	key := k.Str("SELECT voice_key FROM pp_clues WHERE id = ?", hunt.Clues[0])
	assert.Regexp(t, `^pp/voice/`+f.ID.String()+`/`+hunt.ID.String()+`/`+hunt.Clues[0].String()+`/[0-9a-f]{16}\.aac$`, key)
	_, err := os.Stat(filepath.Join(k.PrivateDir, filepath.FromSlash(key)))
	require.NoError(t, err)
	_, err = os.Stat(filepath.Join(k.PublicDir, filepath.FromSlash(key)))
	assert.True(t, os.IsNotExist(err), "never in the public store")
	// There is no public address for it.
	k.Req("GET", "/media/"+key, "", nil).Want(http.StatusNotFound)
}

func TestPpHuntDeleteQueuesVoice(t *testing.T) {
	k := ppkit.New(t)
	f := k.Family()
	hunt := k.ReadyHunt(f)
	k.Voice(f, hunt.Clues[0], ppkit.ADTS(20)).Want(http.StatusOK)
	k.Voice(f, hunt.Clues[1], ppkit.ADTS(20)).Want(http.StatusOK)
	removed := k.Str("SELECT voice_key FROM pp_clues WHERE id = ?", hunt.Clues[0])
	kept := k.Str("SELECT voice_key FROM pp_clues WHERE id = ?", hunt.Clues[1])

	// Dropping a clue from the list queues its recording.
	h := k.HuntData(f, hunt.ID)
	var rest []map[string]interface{}
	for i, c := range h["clues"].([]interface{})[1:] {
		clue := c.(map[string]interface{})
		clue["position"] = i + 1
		rest = append(rest, clue)
	}
	k.SaveHunt(f, hunt.ID, ppkit.HuntBody("A", 1, ppkit.Ticked, rest)).Want(http.StatusOK)
	assert.Equal(t, 1, k.Count("SELECT count(*) FROM pp_blob_deletions WHERE key = ?", removed))
	assert.Equal(t, 0, k.Count("SELECT count(*) FROM pp_blob_deletions WHERE key = ?", kept))

	k.G(f, "DELETE", "/pp/hunts/"+hunt.ID.String(), nil).Want(http.StatusNoContent)
	assert.Equal(t, 1, k.Count("SELECT count(*) FROM pp_blob_deletions WHERE key = ?", kept))

	k.Reg.PpJobs.RunOnce(context.Background(), time.Now().Add(time.Minute))
	assert.Zero(t, k.Count("SELECT count(*) FROM pp_blob_deletions"))
	_, err := os.Stat(filepath.Join(k.PrivateDir, filepath.FromSlash(kept)))
	assert.True(t, os.IsNotExist(err))
}

func TestPpFinishIdempotentTrophy(t *testing.T) {
	k := ppkit.New(t)
	f, other := k.Family(), k.Family()
	hunt := k.ReadyHunt(f)
	start := "/pp/hunts/" + hunt.ID.String() + "/plays"
	id := uuid.New()
	body := map[string]interface{}{"id": id, "child_id": f.ChildID, "started_at": time.Now().UTC()}
	play := k.Do(f, "POST", start, body).Want(http.StatusCreated).Data()
	assert.EqualValues(t, 3, play["clue_count"])
	assert.EqualValues(t, 0, play["found"])
	k.Do(f, "POST", start, body).Want(http.StatusOK)

	progress := "/pp/plays/" + id.String() + "/progress"
	assert.EqualValues(t, 2, k.Do(f, "POST", progress, map[string]int{"found": 2}).Want(http.StatusOK).Data()["found"])
	assert.EqualValues(t, 2, k.Do(f, "POST", progress, map[string]int{"found": 1}).Want(http.StatusOK).Data()["found"])
	k.Do(f, "POST", progress, map[string]int{"found": 4}).Want(http.StatusUnprocessableEntity)
	k.Do(other, "POST", progress, map[string]int{"found": 1}).Want(http.StatusNotFound)

	finish := "/pp/plays/" + id.String() + "/finish"
	done := map[string]interface{}{"found": 3, "finished_at": time.Now().UTC().Add(time.Minute), "duration_s": 90, "crossed_layers": false}
	k.Do(f, "POST", finish, map[string]interface{}{"found": 2, "finished_at": time.Now(), "duration_s": 1}).
		Want(http.StatusUnprocessableEntity)
	k.Do(f, "POST", finish, map[string]interface{}{"found": 3, "finished_at": time.Now(), "duration_s": 90000}).
		Want(http.StatusUnprocessableEntity)
	k.Do(f, "POST", finish, map[string]interface{}{"found": 3, "duration_s": 1}).Want(http.StatusUnprocessableEntity)
	trophy := k.Do(f, "POST", finish, done).Want(http.StatusOK).Data()["trophy"].(map[string]interface{})
	assert.Equal(t, "Harta Karun", trophy["title"])
	assert.EqualValues(t, 1, trophy["number"])
	done["duration_s"] = 5000
	again := k.Do(f, "POST", finish, done).Want(http.StatusOK).Data()["trophy"].(map[string]interface{})
	assert.Equal(t, trophy, again)
	assert.Equal(t, 90, k.Count("SELECT duration_s FROM pp_plays WHERE id = ?", id))

	trophies := k.Do(f, "GET", "/pp/trophies", nil).Want(http.StatusOK).List()
	require.Len(t, trophies, 1)
	assert.Equal(t, f.ChildID.String(), trophies[0].(map[string]interface{})["child_id"])
	assert.Empty(t, k.Do(other, "GET", "/pp/trophies", nil).List())

	// The trophy keeps its title after the hunt is gone.
	k.G(f, "DELETE", "/pp/hunts/"+hunt.ID.String(), nil).Want(http.StatusNoContent)
	assert.Len(t, k.Do(f, "GET", "/pp/trophies", nil).List(), 1)
}

func TestPpPlayStartRules(t *testing.T) {
	k := ppkit.New(t)
	f, other := k.Family(), k.Family()
	mapID := k.NewMap(f, "dalam_rumah")
	draft := k.NewHunt(f, mapID)
	body := func(id uuid.UUID) map[string]interface{} {
		return map[string]interface{}{"id": id, "started_at": "2001-01-01T00:00:00Z"}
	}
	res := k.Do(f, "POST", "/pp/hunts/"+draft.String()+"/plays", body(uuid.New())).Want(http.StatusConflict)
	assert.Equal(t, "HUNT_NOT_READY", res.ErrCode())

	hunt := k.ReadyHunt(f, mapID)
	url := "/pp/hunts/" + hunt.ID.String() + "/plays"
	k.Do(f, "POST", url, map[string]interface{}{"id": uuid.New()}).Want(http.StatusUnprocessableEntity)
	wrongChild := body(uuid.New())
	wrongChild["child_id"] = other.ChildID
	k.Do(f, "POST", url, wrongChild).Want(http.StatusNotFound)
	id := uuid.New()
	k.Do(f, "POST", url, body(id)).Want(http.StatusCreated)
	assert.Equal(t, 1, k.Count("SELECT count(*) FROM pp_plays WHERE started_at > now() - interval '37 hours'"),
		"an impossible phone clock is pulled in")
	theirs := k.ReadyHunt(other)
	res = k.Do(other, "POST", "/pp/hunts/"+theirs.ID.String()+"/plays", body(id)).Want(http.StatusConflict)
	assert.Equal(t, "ID_CONFLICT", res.ErrCode())
}
