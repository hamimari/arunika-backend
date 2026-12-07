package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"arunika_backend/tests/ppkit"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// sharedHunt is a family with a ready hunt and an active share of it.
func sharedHunt(k *ppkit.Kit, children ...string) (*ppkit.Family, ppkit.Hunt, map[string]interface{}) {
	k.T.Helper()
	owner := k.Family(children...)
	hunt := k.ReadyHunt(owner)
	return owner, hunt, k.Share(owner, hunt.ID)
}

func shareRowStatus(k *ppkit.Kit, share map[string]interface{}) string {
	return k.Str("SELECT status FROM pp_shares WHERE id = ?", share["id"])
}

func TestPpSharingNeedsGate(t *testing.T) {
	k := ppkit.New(t)
	owner := k.Family()
	hunt := k.ReadyHunt(owner)
	res := k.Do(owner, "POST", "/pp/hunts/"+hunt.ID.String()+"/shares", map[string]bool{"show_nickname": false}).
		Want(http.StatusForbidden)
	assert.Equal(t, "PARENT_GATE_REQUIRED", res.ErrCode())
	assert.Zero(t, k.Count("SELECT count(*) FROM pp_shares"))
}

func TestPpSharingFlagOff(t *testing.T) {
	k := ppkit.New(t, "peta_petualangan")
	f := k.Family()
	hunt := k.ReadyHunt(f)
	id := uuid.NewString()
	for _, r := range []ppRouteRef{
		{"POST", "/pp/hunts/" + hunt.ID.String() + "/shares"}, {"GET", "/pp/shares"}, {"GET", "/pp/shares/received"},
		{"GET", "/pp/shares/" + id}, {"POST", "/pp/shares/" + id + "/code"}, {"POST", "/pp/shares/" + id + "/invites"},
		{"POST", "/pp/shares/" + id + "/members/" + id + "/approve"}, {"POST", "/pp/shares/" + id + "/members/" + id + "/decline"},
		{"DELETE", "/pp/shares/" + id}, {"POST", "/pp/shares/lookup"}, {"POST", "/pp/shares/join"},
		{"POST", "/pp/shares/" + id + "/accept"}, {"POST", "/pp/shares/" + id + "/leave"},
		{"GET", "/pp/shares/" + id + "/snapshot"}, {"GET", "/pp/family-links"}, {"DELETE", "/pp/family-links/" + id},
	} {
		res := k.G(f, r.method, r.path, nil)
		assert.Equal(t, http.StatusForbidden, res.Code, "%s %s", r.method, r.path)
		assert.Equal(t, "pp_sharing", res.JSON()["flag"], "%s %s", r.method, r.path)
	}
	// The rest of the feature still works.
	k.Do(f, "GET", "/pp/maps", nil).Want(http.StatusOK)
}

func TestPpCodeFormatAndExpiry(t *testing.T) {
	k := ppkit.New(t)
	owner, hunt, share := sharedHunt(k)
	assert.Equal(t, "active", share["status"])
	assert.Regexp(t, `^[0-9]{6}$`, share["code"])
	assert.EqualValues(t, 0, share["open_holds"])
	assert.Equal(t, []interface{}{}, share["members"])
	assert.Equal(t, hunt.ID.String(), share["hunt_id"])
	expires, err := time.Parse(time.RFC3339, share["code_expires_at"].(string))
	require.NoError(t, err)
	assert.WithinDuration(t, time.Now().Add(24*time.Hour), expires, time.Minute)
	until, err := time.Parse(time.RFC3339, share["access_until"].(string))
	require.NoError(t, err)
	assert.WithinDuration(t, time.Now().Add(7*24*time.Hour), until, time.Minute)

	// Only a hash is stored, and the code is never shown again.
	assert.NotContains(t, k.Str("SELECT code_hash FROM pp_shares"), share["code"])
	later := k.Do(owner, "GET", "/pp/shares/"+share["id"].(string), nil).Want(http.StatusOK).Data()
	assert.Nil(t, later["code"])
	assert.NotNil(t, later["code_expires_at"])

	guest := k.Family()
	k.Lookup(guest, share["code"].(string)).Want(http.StatusOK)
	k.Exec("UPDATE pp_shares SET code_expires_at = now() - interval '1 second'")
	k.Lookup(guest, share["code"].(string)).Want(http.StatusNotFound)
	k.Reg.PpJobs.RunOnce(context.Background(), time.Now())
	assert.Equal(t, 1, k.Count("SELECT count(*) FROM pp_shares WHERE code_hash IS NULL AND status = 'active'"))
}

func TestPpNewCodeInvalidatesOld(t *testing.T) {
	k := ppkit.New(t)
	owner, _, share := sharedHunt(k)
	guest := k.Family()
	old := share["code"].(string)
	token := k.Lookup(guest, old).Want(http.StatusOK).Data()["lookup_token"]

	fresh := k.G(owner, "POST", "/pp/shares/"+share["id"].(string)+"/code", nil).Want(http.StatusCreated).Data()
	require.NotEqual(t, old, fresh["code"])
	assert.NotEmpty(t, fresh["code_expires_at"])
	k.Lookup(guest, old).Want(http.StatusNotFound)
	res := k.G(guest, "POST", "/pp/shares/join", map[string]interface{}{"lookup_token": token, "family_label": "Keluarga Sari"})
	assert.Equal(t, "CODE_INVALID", res.Want(http.StatusNotFound).ErrCode())
	k.Lookup(guest, fresh["code"].(string)).Want(http.StatusOK)
}

func TestPpShareLimitAndReadiness(t *testing.T) {
	k := ppkit.New(t)
	owner := k.Family()
	hunt := k.ReadyHunt(owner)
	for i := 0; i < 3; i++ {
		k.Share(owner, hunt.ID)
	}
	url := "/pp/hunts/" + hunt.ID.String() + "/shares"
	body := map[string]bool{"show_nickname": false}
	assert.Equal(t, "SHARE_LIMIT", k.G(owner, "POST", url, body).Want(http.StatusConflict).ErrCode())
	list := k.Do(owner, "GET", "/pp/shares", nil).Want(http.StatusOK).List()
	require.Len(t, list, 3)
	k.G(owner, "DELETE", "/pp/shares/"+list[0].(map[string]interface{})["id"].(string), nil).Want(http.StatusNoContent)
	k.G(owner, "POST", url, body).Want(http.StatusCreated)
	list = k.Do(owner, "GET", "/pp/shares", nil).List()
	assert.Equal(t, "revoked", list[3].(map[string]interface{})["status"], "closed shares come last")

	draft := k.NewHunt(owner, hunt.MapID)
	res := k.G(owner, "POST", "/pp/hunts/"+draft.String()+"/shares", body).Want(http.StatusConflict)
	assert.Equal(t, "HUNT_NOT_READY", res.ErrCode())

	long := map[string]interface{}{"show_nickname": true, "nickname": "namayangpanjangsekaliiii"}
	k.G(owner, "POST", url, long).Want(http.StatusUnprocessableEntity)
	flagged := map[string]interface{}{"show_nickname": true, "nickname": "08123456789"}
	assert.Equal(t, "LABEL_FLAGGED", k.G(owner, "POST", url, flagged).Want(http.StatusUnprocessableEntity).ErrCode())
}

func TestPpLookupPreviewThenJoin(t *testing.T) {
	k := ppkit.New(t)
	owner, _, share := sharedHunt(k, "Hamiz Pratama")
	guest := k.Family()
	code := share["code"].(string)
	look := k.Lookup(guest, code).Want(http.StatusOK).Data()
	preview := look["preview"].(map[string]interface{})
	assert.Equal(t, "Harta Karun", preview["title"])
	assert.Equal(t, "Hamiz", preview["from"])
	assert.EqualValues(t, 3, preview["clue_count"])
	assert.Equal(t, []interface{}{"dalam"}, preview["layers"])
	assert.Zero(t, k.Count("SELECT count(*) FROM pp_share_members"), "a preview joins nothing")

	join := map[string]interface{}{"lookup_token": look["lookup_token"], "family_label": "Keluarga Sari"}
	bad := map[string]interface{}{"lookup_token": look["lookup_token"], "family_label": "wa 08123456789"}
	assert.Equal(t, "LABEL_FLAGGED", k.G(guest, "POST", "/pp/shares/join", bad).Want(http.StatusUnprocessableEntity).ErrCode())
	member := k.G(guest, "POST", "/pp/shares/join", join).Want(http.StatusAccepted).Data()
	assert.Equal(t, "requested", member["status"])
	assert.Equal(t, share["id"], member["share_id"])
	k.G(guest, "POST", "/pp/shares/join", join).Want(http.StatusAccepted)
	assert.Equal(t, 1, k.Count("SELECT count(*) FROM pp_share_members"))
	assert.Equal(t, 1, k.Count("SELECT count(*) FROM notifications WHERE user_id = ? AND type = 'pp_join_request'", owner.ID))

	other := k.Family()
	res := k.G(other, "POST", "/pp/shares/join", join).Want(http.StatusNotFound)
	assert.Equal(t, "CODE_INVALID", res.ErrCode(), "a lookup token belongs to one account")
	k.G(guest, "POST", "/pp/shares/join", map[string]interface{}{"lookup_token": "x", "family_label": "A"}).Want(http.StatusNotFound)
	k.Lookup(guest, "12ab56").Want(http.StatusUnprocessableEntity)

	received := k.Do(guest, "GET", "/pp/shares/received", nil).Want(http.StatusOK).List()
	require.Len(t, received, 1)
	assert.Equal(t, "requested", received[0].(map[string]interface{})["status"])
	k.Do(guest, "GET", "/pp/shares/"+share["id"].(string)+"/snapshot", nil).Want(http.StatusNotFound)
}

func TestPpApproveDecline(t *testing.T) {
	k := ppkit.New(t)
	owner, _, share := sharedHunt(k)
	code, shareID := share["code"].(string), share["id"].(string)
	yes, no := k.Family(), k.Family()
	yesID := k.Join(yes, code, "Keluarga Ya")
	noID := k.Join(no, code, "Keluarga Tidak")

	view := k.Do(owner, "GET", "/pp/shares/"+shareID, nil).Data()
	require.Len(t, view["members"], 2)
	assert.Equal(t, "approved", k.Decide(owner, shareID, yesID, "approve").Want(http.StatusOK).Data()["status"])
	assert.Equal(t, "declined", k.Decide(owner, shareID, noID, "decline").Want(http.StatusOK).Data()["status"])
	assert.Equal(t, "MEMBER_NOT_PENDING", k.Decide(owner, shareID, yesID, "approve").Want(http.StatusConflict).ErrCode())
	k.Decide(owner, shareID, uuid.NewString(), "approve").Want(http.StatusNotFound)

	k.Do(yes, "GET", "/pp/shares/"+shareID+"/snapshot", nil).Want(http.StatusOK)
	k.Do(no, "GET", "/pp/shares/"+shareID+"/snapshot", nil).Want(http.StatusNotFound)
	k.Lookup(no, code).Want(http.StatusNotFound)
	assert.Equal(t, 1, k.Count("SELECT count(*) FROM notifications WHERE user_id = ? AND type = 'pp_join_decided'", yes.ID))

	// A declined family cannot leave and come back.
	k.Do(no, "POST", "/pp/shares/"+shareID+"/leave", nil).Want(http.StatusNoContent)
	assert.Equal(t, "declined", k.Str("SELECT status FROM pp_share_members WHERE id = ?", noID))

	// Plays of a guest are counted for the owner.
	play := map[string]interface{}{"id": uuid.New(), "started_at": time.Now().UTC()}
	started := k.Do(yes, "POST", "/pp/shares/"+shareID+"/plays", play).Want(http.StatusCreated).Data()
	assert.EqualValues(t, 3, started["clue_count"])
	k.Do(yes, "POST", "/pp/shares/"+shareID+"/plays", play).Want(http.StatusOK)
	k.Do(no, "POST", "/pp/shares/"+shareID+"/plays", play).Want(http.StatusNotFound)
	view = k.Do(owner, "GET", "/pp/shares/"+shareID, nil).Data()
	assert.EqualValues(t, 1, view["members"].([]interface{})[0].(map[string]interface{})["plays"])

	k.Do(yes, "POST", "/pp/shares/"+shareID+"/leave", nil).Want(http.StatusNoContent)
	k.Do(yes, "GET", "/pp/shares/"+shareID+"/snapshot", nil).Want(http.StatusNotFound)
	assert.Empty(t, k.Do(yes, "GET", "/pp/shares/received", nil).List())
	k.Do(k.Family(), "POST", "/pp/shares/"+shareID+"/leave", nil).Want(http.StatusNotFound)
	again := k.Join(yes, code, "Keluarga Ya")
	assert.Equal(t, yesID, again)
}

func TestPpMaxFiveFamilies(t *testing.T) {
	k := ppkit.New(t)
	owner, _, share := sharedHunt(k)
	code, shareID := share["code"].(string), share["id"].(string)
	var members []string
	var guests []*ppkit.Family
	for i := 0; i < 6; i++ {
		g := k.Family()
		guests = append(guests, g)
		members = append(members, k.Join(g, code, "Keluarga "+strconv.Itoa(i)))
	}
	for _, m := range members[:5] {
		k.Decide(owner, shareID, m, "approve").Want(http.StatusOK)
	}
	assert.Equal(t, "SHARE_FULL", k.Decide(owner, shareID, members[5], "approve").Want(http.StatusConflict).ErrCode())
	k.Lookup(k.Family(), code).Want(http.StatusNotFound)
	k.Lookup(guests[0], code).Want(http.StatusOK)
}

func TestPpLinkCreatedOnApprove(t *testing.T) {
	k := ppkit.New(t)
	owner, _, share := sharedHunt(k, "Hamiz")
	guest, _ := k.ApprovedGuest(owner, share, "Keluarga Sari")
	mine := k.Do(owner, "GET", "/pp/family-links", nil).Want(http.StatusOK).List()
	require.Len(t, mine, 1)
	assert.Equal(t, "Keluarga Sari", mine[0].(map[string]interface{})["label"])
	theirs := k.Do(guest, "GET", "/pp/family-links", nil).List()
	require.Len(t, theirs, 1)
	assert.Equal(t, "Keluarga Hamiz", theirs[0].(map[string]interface{})["label"])
}

func TestPpDirectSendAccept(t *testing.T) {
	k := ppkit.New(t)
	owner, hunt, share := sharedHunt(k)
	guest, _ := k.ApprovedGuest(owner, share, "Keluarga Sari")
	link := k.Do(owner, "GET", "/pp/family-links", nil).List()[0].(map[string]interface{})["id"].(string)

	second := k.Share(owner, hunt.ID)
	secondID := second["id"].(string)
	invite := "/pp/shares/" + secondID + "/invites"
	k.G(owner, "POST", invite, map[string]string{"link_id": uuid.NewString()}).Want(http.StatusNotFound)
	sent := k.G(owner, "POST", invite, map[string]string{"link_id": link}).Want(http.StatusCreated).Data()
	assert.Equal(t, "invited", sent["status"])
	res := k.G(owner, "POST", invite, map[string]string{"link_id": link}).Want(http.StatusConflict)
	assert.Equal(t, "ALREADY_MEMBER", res.ErrCode())
	assert.Equal(t, 1, k.Count("SELECT count(*) FROM notifications WHERE user_id = ? AND type = 'pp_invite'", guest.ID))
	k.Do(guest, "GET", "/pp/shares/"+secondID+"/snapshot", nil).Want(http.StatusNotFound)

	accept := "/pp/shares/" + secondID + "/accept"
	k.G(guest, "POST", accept, map[string]string{"family_label": ""}).Want(http.StatusUnprocessableEntity)
	k.G(k.Family(), "POST", accept, map[string]string{"family_label": "Orang lain"}).Want(http.StatusNotFound)
	got := k.G(guest, "POST", accept, map[string]string{"family_label": "Keluarga Sari"}).Want(http.StatusOK).Data()
	assert.Equal(t, "approved", got["status"])
	k.G(guest, "POST", accept, map[string]string{"family_label": "Keluarga Sari"}).Want(http.StatusConflict)
	k.Do(guest, "GET", "/pp/shares/"+secondID+"/snapshot", nil).Want(http.StatusOK)

	// An invitation to a closed share cannot be accepted.
	third := k.Share(owner, hunt.ID)["id"].(string)
	k.G(owner, "POST", "/pp/shares/"+third+"/invites", map[string]string{"link_id": link}).Want(http.StatusCreated)
	k.G(owner, "DELETE", "/pp/shares/"+third, nil).Want(http.StatusNoContent)
	k.G(guest, "POST", "/pp/shares/"+third+"/accept", map[string]string{"family_label": "Keluarga Sari"}).Want(http.StatusGone)
	res = k.G(owner, "POST", "/pp/shares/"+third+"/invites", map[string]string{"link_id": link}).Want(http.StatusConflict)
	assert.Equal(t, "SHARE_NOT_ACTIVE", res.ErrCode())
}

func TestPpLinkDeleteBothSides(t *testing.T) {
	k := ppkit.New(t)
	owner, _, share := sharedHunt(k)
	guest, _ := k.ApprovedGuest(owner, share, "Keluarga Sari")
	link := k.Do(guest, "GET", "/pp/family-links", nil).List()[0].(map[string]interface{})["id"].(string)
	k.G(owner, "DELETE", "/pp/family-links/"+link, nil).Want(http.StatusNotFound)
	k.G(guest, "DELETE", "/pp/family-links/"+link, nil).Want(http.StatusNoContent)
	assert.Zero(t, k.Count("SELECT count(*) FROM pp_family_links"))
}

func TestPpShareExpiryJob(t *testing.T) {
	k := ppkit.New(t)
	owner, hunt, _ := sharedHunt(k)
	k.Voice(owner, hunt.Clues[0], ppkit.ADTS(20)).Want(http.StatusOK)
	k.Ready(owner, hunt.ID).Want(http.StatusOK)
	k.Exec("DELETE FROM pp_shares")
	share := k.Share(owner, hunt.ID)
	require.Equal(t, "pending_review", share["status"], "a recording nobody has heard waits")
	// Expiry applies to active shares only.
	k.Exec("UPDATE pp_shares SET status = 'active', access_until = now() + interval '7 days'")
	guestShare := share["id"].(string)

	k.Reg.PpJobs.RunOnce(context.Background(), time.Now().Add(6*24*time.Hour))
	assert.Equal(t, "active", shareRowStatus(k, share))
	k.Reg.PpJobs.RunOnce(context.Background(), time.Now().Add(8*24*time.Hour))
	assert.Equal(t, "ended", shareRowStatus(k, share))
	assert.Zero(t, k.Count("SELECT count(*) FROM pp_share_voices"))
	var snapshot map[string]interface{}
	require.NoError(t, json.Unmarshal([]byte(k.Str("SELECT snapshot::text FROM pp_shares WHERE id = ?", guestShare)), &snapshot))
	assert.Equal(t, map[string]interface{}{"schema": 1.0, "title": "Harta Karun"}, snapshot)
}

func TestPpSnapshotAfterRevoke410(t *testing.T) {
	k := ppkit.New(t)
	owner, _, share := sharedHunt(k)
	guest, _ := k.ApprovedGuest(owner, share, "Keluarga Sari")
	shareID := share["id"].(string)
	url := "/pp/shares/" + shareID + "/snapshot"
	k.Do(guest, "GET", url, nil).Want(http.StatusOK)

	// Past its access time a share is closed even before the job runs.
	k.Exec("UPDATE pp_shares SET access_until = now() - interval '1 minute'")
	assert.Equal(t, "SHARE_ENDED", k.Do(guest, "GET", url, nil).Want(http.StatusGone).ErrCode())
	assert.Equal(t, "ended", k.Do(owner, "GET", "/pp/shares/"+shareID, nil).Data()["status"])

	k.G(owner, "DELETE", "/pp/shares/"+shareID, nil).Want(http.StatusNoContent)
	k.G(owner, "DELETE", "/pp/shares/"+shareID, nil).Want(http.StatusNoContent)
	k.Do(guest, "GET", url, nil).Want(http.StatusGone)
	k.Do(guest, "POST", "/pp/shares/"+shareID+"/plays",
		map[string]interface{}{"id": uuid.New(), "started_at": time.Now()}).Want(http.StatusGone)
	res := k.G(owner, "POST", "/pp/shares/"+shareID+"/code", nil).Want(http.StatusConflict)
	assert.Equal(t, "SHARE_NOT_ACTIVE", res.ErrCode())

	received := k.Do(guest, "GET", "/pp/shares/received", nil).List()
	require.Len(t, received, 1)
	closed := received[0].(map[string]interface{})
	assert.Equal(t, "revoked", closed["status"])
	assert.Equal(t, "Harta Karun", closed["preview"].(map[string]interface{})["title"])
	assert.Empty(t, closed["preview"].(map[string]interface{})["layers"])
	k.Exec("UPDATE pp_shares SET revoked_at = now() - interval '25 hours'")
	assert.Empty(t, k.Do(guest, "GET", "/pp/shares/received", nil).List())
}

func TestPpShareEndDeletesVoices(t *testing.T) {
	k := ppkit.New(t)
	owner := k.Family()
	hunt := k.ReadyHunt(owner)
	k.Voice(owner, hunt.Clues[0], ppkit.ADTS(20)).Want(http.StatusOK)
	k.Ready(owner, hunt.ID).Want(http.StatusOK)
	share := k.Share(owner, hunt.ID)
	key := k.Str("SELECT voice_key FROM pp_share_voices")
	assert.Regexp(t, `^pp/share/`+share["id"].(string)+`/[0-9a-f-]{36}\.aac$`, key)
	file := filepath.Join(k.PrivateDir, filepath.FromSlash(key))
	_, err := os.Stat(file)
	require.NoError(t, err)

	k.G(owner, "DELETE", "/pp/shares/"+share["id"].(string), nil).Want(http.StatusNoContent)
	assert.Zero(t, k.Count("SELECT count(*) FROM pp_share_voices"))
	assert.Equal(t, 1, k.Count("SELECT count(*) FROM pp_blob_deletions WHERE key = ?", key))
	k.Reg.PpJobs.RunOnce(context.Background(), time.Now().Add(time.Minute))
	_, err = os.Stat(file)
	assert.True(t, os.IsNotExist(err))
	assert.Equal(t, 1, k.Count("SELECT count(*) FROM pp_clues WHERE voice_key IS NOT NULL"), "the family keeps its own")
}

// Deleting a hunt or a map takes its shares with it.
func TestPpShareRemovedWithHuntAndMap(t *testing.T) {
	k := ppkit.New(t)
	owner, hunt, share := sharedHunt(k)
	guest, _ := k.ApprovedGuest(owner, share, "Keluarga Sari")
	url := "/pp/shares/" + share["id"].(string) + "/snapshot"
	k.G(owner, "DELETE", "/pp/hunts/"+hunt.ID.String(), nil).Want(http.StatusNoContent)
	res := k.Do(guest, "GET", url, nil)
	assert.Contains(t, []int{http.StatusNotFound, http.StatusGone}, res.Code)

	second := k.ReadyHunt(owner, hunt.MapID)
	other := k.Share(owner, second.ID)
	g2, _ := k.ApprovedGuest(owner, other, "Keluarga Dua")
	k.G(owner, "DELETE", "/pp/maps/"+hunt.MapID.String(), nil).Want(http.StatusNoContent)
	res = k.Do(g2, "GET", "/pp/shares/"+other["id"].(string)+"/snapshot", nil)
	assert.Contains(t, []int{http.StatusNotFound, http.StatusGone}, res.Code)
}

func TestPpShareHeldPhone(t *testing.T) {
	k := ppkit.New(t)
	owner := k.Family()
	hunt := k.ReadyHunt(owner)
	clues := ppkit.SafeClues()
	clues[1]["text"] = "Telepon 0812 3456 7890"
	k.SaveHunt(owner, hunt.ID, ppkit.HuntBody("Harta Karun", 1, ppkit.Ticked, clues)).Want(http.StatusOK)
	k.Ready(owner, hunt.ID).Want(http.StatusOK)

	share := k.Share(owner, hunt.ID)
	assert.Equal(t, "pending_review", share["status"])
	assert.Nil(t, share["code"])
	assert.Nil(t, share["access_until"])
	assert.EqualValues(t, 1, share["open_holds"])
	assert.Equal(t, "text", k.Str("SELECT field FROM pp_clue_holds"))
	assert.Contains(t, k.Str("SELECT array_to_string(reasons, ',') FROM pp_clue_holds"), "PHONE")
}

func TestPpShareVoiceUnreviewed(t *testing.T) {
	k := ppkit.New(t)
	owner := k.Family()
	hunt := k.ReadyHunt(owner)
	k.Voice(owner, hunt.Clues[0], ppkit.ADTS(20)).Want(http.StatusOK)
	k.Ready(owner, hunt.ID).Want(http.StatusOK)
	share := k.Share(owner, hunt.ID)
	assert.Equal(t, "pending_review", share["status"])
	assert.Equal(t, "voice", k.Str("SELECT field FROM pp_clue_holds"))
	assert.Equal(t, "VOICE_UNREVIEWED", k.Str("SELECT array_to_string(reasons, ',') FROM pp_clue_holds"))
}

type fixedTranscriber string

func (f fixedTranscriber) Transcribe(context.Context, []byte) (string, error) { return string(f), nil }

func TestPpShareTranscribedVoice(t *testing.T) {
	k := ppkit.New(t)
	owner := k.Family()
	hunt := k.ReadyHunt(owner)
	k.Voice(owner, hunt.Clues[0], ppkit.ADTS(20)).Want(http.StatusOK)
	k.Ready(owner, hunt.ID).Want(http.StatusOK)

	k.Reg.PpService.SetTranscriber(fixedTranscriber("cari di bawah bantal"))
	clean := k.Share(owner, hunt.ID)
	assert.Equal(t, "active", clean["status"])
	assert.Equal(t, "cari di bawah bantal", k.Str("SELECT voice_transcript FROM pp_clues WHERE id = ?", hunt.Clues[0]))

	k.Reg.PpService.SetTranscriber(fixedTranscriber("nomor saya 081234567890"))
	assert.Equal(t, "pending_review", k.Share(owner, hunt.ID)["status"])

	// A guest hears the copy through a signed link.
	guest, _ := k.ApprovedGuest(owner, clean, "Keluarga Sari")
	snap := k.Do(guest, "GET", "/pp/shares/"+clean["id"].(string)+"/snapshot", nil).Want(http.StatusOK).Data()
	first := snap["snapshot"].(map[string]interface{})["clues"].([]interface{})[0].(map[string]interface{})
	require.Equal(t, true, first["has_voice"])
	require.NotEmpty(t, first["voice_url"])
	assert.NotContains(t, first["voice_url"], "pp/share")
	assert.Equal(t, ppkit.ADTS(20), k.Req("GET", mediaPath(first["voice_url"]), "", nil).Want(http.StatusOK).Body)
}

func TestPpGuestCannotUseOwnerRoutes(t *testing.T) {
	k := ppkit.New(t)
	owner, hunt, share := sharedHunt(k)
	guest, member := k.ApprovedGuest(owner, share, "Keluarga Sari")
	shareID := share["id"].(string)
	for _, r := range []struct {
		method, path string
		body         interface{}
	}{
		{"GET", "/pp/shares/" + shareID, nil},
		{"DELETE", "/pp/shares/" + shareID, nil},
		{"POST", "/pp/shares/" + shareID + "/code", nil},
		{"POST", "/pp/shares/" + shareID + "/invites", map[string]string{"link_id": uuid.NewString()}},
		{"POST", "/pp/shares/" + shareID + "/members/" + member + "/approve", nil},
		{"POST", "/pp/shares/" + shareID + "/members/" + member + "/decline", nil},
		{"GET", "/pp/hunts/" + hunt.ID.String(), nil},
		{"GET", "/pp/maps/" + hunt.MapID.String(), nil},
		{"PUT", "/pp/hunts/" + hunt.ID.String(), ppkit.HuntBody("x", 1, ppkit.Ticked, ppkit.SafeClues())},
		{"GET", "/pp/clues/" + hunt.Clues[0].String() + "/voice", nil},
		{"POST", "/pp/hunts/" + hunt.ID.String() + "/shares", map[string]bool{"show_nickname": false}},
	} {
		res := k.G(guest, r.method, r.path, r.body, "If-Match", "1")
		assert.Equal(t, http.StatusNotFound, res.Code, "%s %s: %s", r.method, r.path, res.Body)
	}
	assert.Equal(t, "active", shareRowStatus(k, share))
}

func TestPpOpenRequestsAreCapped(t *testing.T) {
	k := ppkit.New(t)
	_, _, share := sharedHunt(k)
	code := share["code"].(string)
	for i := 0; i < 20; i++ {
		k.Join(k.Family(), code, "Keluarga "+strconv.Itoa(i))
	}
	k.Lookup(k.Family(), code).Want(http.StatusNotFound)
	assert.Equal(t, 20, k.Count("SELECT count(*) FROM pp_share_members WHERE status = 'requested'"))
}

func TestPpSnapshotDropsFullNameLabel(t *testing.T) {
	k := ppkit.New(t)
	owner := k.Family("Hamiz Pratama")
	mapID := k.NewMap(owner, "dalam_rumah")
	doc, rev := k.Doc(owner, mapID)
	layer := ppkit.Layer(doc, "dalam")
	layer["labels"] = []interface{}{
		map[string]interface{}{"id": "l1", "text": "Kamar Hamiz Pratama", "x": 1, "y": 1, "by": "parent"},
		map[string]interface{}{"id": "l2", "text": "Pojok baca", "x": 2, "y": 1, "by": "parent"},
	}
	k.SaveDoc(owner, mapID, rev, doc).Want(http.StatusOK)
	hunt := k.ReadyHunt(owner, mapID)
	share := k.Share(owner, hunt.ID)
	require.Equal(t, "active", share["status"])
	stored := k.Str("SELECT snapshot::text FROM pp_shares")
	assert.NotContains(t, stored, "Pratama")
	assert.Contains(t, stored, "Pojok baca")
}
