package security_test

// Findings of the adversarial review of Peta Petualangan. Each test fails
// without its fix.

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"arunika_backend/services"
	"arunika_backend/storage"
	"arunika_backend/tests/ppkit"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// whileLocked runs act while another transaction holds the rows lockSQL takes;
// during then does that transaction's work and commits. It reports whether act
// finished before the commit, that is, without waiting for the lock.
func whileLocked(k *ppkit.Kit, lockSQL string, id interface{}, during func(tx *gorm.DB), act func()) (didNotWait bool) {
	tx := k.DB.Begin()
	require.NoError(k.T, tx.Error)
	var locked []string
	require.NoError(k.T, tx.Raw(lockSQL, id).Scan(&locked).Error)
	done := make(chan struct{})
	go func() { defer close(done); act() }()
	select {
	case <-done:
		didNotWait = true
	case <-time.After(500 * time.Millisecond):
	}
	during(tx)
	require.NoError(k.T, tx.Commit().Error)
	<-done
	return didNotWait
}

const lockHunt = "SELECT id FROM pp_hunts WHERE id = ? FOR UPDATE"

// lateShare is what a CreateShare that holds the hunt lock writes.
func lateShare(k *ppkit.Kit, owner *ppkit.Family, huntID uuid.UUID, key string) func(*gorm.DB) {
	return func(tx *gorm.DB) {
		share := uuid.New()
		require.NoError(k.T, tx.Exec(`INSERT INTO pp_shares (id, hunt_id, owner_account, status, snapshot)
			VALUES (?, ?, ?, 'pending_review', '{}')`, share, huntID, owner.ID).Error)
		require.NoError(k.T, tx.Exec("INSERT INTO pp_share_voices (share_id, clue_id, voice_key, voice_ms) VALUES (?, ?, ?, 1000)",
			share, uuid.New(), key).Error)
	}
}

func queued(k *ppkit.Kit, key string) int {
	return k.Count("SELECT count(*) FROM pp_blob_deletions WHERE key = ?", key)
}

// A recording or share copy written while its map is being deleted must still
// be queued for deletion.
func TestPpMapDeleteRaceLeavesNoRecording(t *testing.T) {
	k := ppkit.New(t)
	owner := k.Family()
	hunt := k.ReadyHunt(owner)
	whileLocked(k, lockHunt, hunt.ID, lateShare(k, owner, hunt.ID, "pp/share/late/a.aac"), func() {
		k.G(owner, "DELETE", "/pp/maps/"+hunt.MapID.String(), nil)
	})
	assert.Equal(t, 1, queued(k, "pp/share/late/a.aac"), "share copy")

	second := k.ReadyHunt(owner)
	whileLocked(k, lockHunt, second.ID, func(tx *gorm.DB) {
		require.NoError(t, tx.Exec("UPDATE pp_clues SET voice_key = 'pp/voice/late/b.aac', voice_ms = 1000 WHERE id = ?",
			second.Clues[0]).Error)
	}, func() { k.G(owner, "DELETE", "/pp/maps/"+second.MapID.String(), nil) })
	assert.Equal(t, 1, queued(k, "pp/voice/late/b.aac"), "owner recording")
}

func TestPpAccountDeletionRaceLeavesNoRecording(t *testing.T) {
	k := ppkit.New(t)
	owner := k.Family()
	hunt := k.ReadyHunt(owner)
	var err error
	whileLocked(k, lockHunt, hunt.ID, lateShare(k, owner, hunt.ID, "pp/share/late/c.aac"), func() {
		err = services.NewAccountDeletionService(k.DB).DeleteAccount(owner.ID)
	})
	require.NoError(t, err)
	assert.Equal(t, 1, queued(k, "pp/share/late/c.aac"))
}

// A guest leaving must not interleave with the owner approving them.
func TestPpLeaveWaitsForShareDecision(t *testing.T) {
	k := ppkit.New(t)
	_, _, shareID, code := activeShare(k)
	guest := k.Family()
	k.Join(guest, code, "Keluarga Sari")
	early := whileLocked(k, "SELECT id FROM pp_shares WHERE id = ? FOR UPDATE", shareID, func(*gorm.DB) {}, func() {
		k.Do(guest, "POST", "/pp/shares/"+shareID+"/leave", nil)
	})
	assert.False(t, early, "leave ran while a decision held the share")
}

// Leaving and asking again must not push the owner every time.
func TestPpRejoinDoesNotSpamOwner(t *testing.T) {
	k := ppkit.New(t)
	owner, _, shareID, code := activeShare(k)
	guest := k.Family()
	count := func() int {
		return k.Count("SELECT count(*) FROM notifications WHERE user_id = ? AND type = 'pp_join_request'", owner.ID)
	}
	for i := 0; i < 4; i++ {
		k.Join(guest, code, "Keluarga Sari")
		k.Do(guest, "POST", "/pp/shares/"+shareID+"/leave", nil).Want(http.StatusNoContent)
	}
	assert.Equal(t, 1, count())

	later := time.Now().Add(2 * time.Hour)
	k.Reg.PpService.SetClock(func() time.Time { return later })
	k.Join(guest, code, "Keluarga Sari")
	assert.Equal(t, 2, count(), "a request much later is announced again")
}

// Removing a family cancels invitations that are still waiting, so accepting
// one cannot bring the link back.
func TestPpDeleteLinkCancelsPendingInvites(t *testing.T) {
	k := ppkit.New(t)
	owner := k.Family()
	hunt := k.ReadyHunt(owner)
	guest, _ := k.ApprovedGuest(owner, k.Share(owner, hunt.ID), "Keluarga Sari")
	link := k.Str("SELECT id FROM pp_family_links WHERE account_id = ?", owner.ID)
	next := k.Share(owner, hunt.ID)["id"].(string)
	k.G(owner, "POST", "/pp/shares/"+next+"/invites", map[string]string{"link_id": link}).Want(http.StatusCreated)

	k.G(owner, "DELETE", "/pp/family-links/"+link, nil).Want(http.StatusNoContent)

	k.G(guest, "POST", "/pp/shares/"+next+"/accept", map[string]string{"family_label": "Keluarga Sari"}).
		Want(http.StatusConflict)
	assert.Zero(t, k.Count("SELECT count(*) FROM pp_family_links"))
}

// A share waiting for a moderator ends after seven days and its recordings go.
func TestPpPendingShareExpires(t *testing.T) {
	k := ppkit.New(t)
	owner := k.Family()
	hunt := k.ReadyHunt(owner)
	k.Voice(owner, hunt.Clues[0], ppkit.ADTS(20)).Want(http.StatusOK)
	k.Ready(owner, hunt.ID).Want(http.StatusOK)
	share := k.Share(owner, hunt.ID)
	require.Equal(t, "pending_review", share["status"])
	id := share["id"].(string)
	holdID := k.Str("SELECT id FROM pp_clue_holds WHERE share_id = ?", id)
	copyKey := k.Str("SELECT voice_key FROM pp_share_voices WHERE share_id = ?", id)
	moderator := k.Admin("editor", "pp_moderator")

	soon := time.Now().Add(6 * 24 * time.Hour)
	k.Reg.PpJobs.RunOnce(context.Background(), soon)
	assert.Equal(t, "pending_review", k.Str("SELECT status FROM pp_shares WHERE id = ?", id))

	later := time.Now().Add(7*24*time.Hour + time.Minute)
	k.Reg.PpService.SetClock(func() time.Time { return later })
	k.Reg.PpAdminService.SetClock(func() time.Time { return later })
	// Closed to everyone even before the job has run.
	assert.Equal(t, "ended", k.Do(owner, "GET", "/pp/shares/"+id, nil).Want(http.StatusOK).Data()["status"])
	assert.Empty(t, k.Req("GET", "/admin/pp/holds", moderator.Token, nil).Want(http.StatusOK).List())
	k.Req("GET", "/admin/pp/holds/"+holdID, moderator.Token, nil).Want(http.StatusNotFound)
	k.Req("POST", "/admin/pp/holds/"+holdID+"/decide", moderator.Token, map[string]string{"decision": "allow"}).
		Want(http.StatusNotFound)

	k.Reg.PpJobs.RunOnce(context.Background(), later)
	assert.Equal(t, "ended", k.Str("SELECT status FROM pp_shares WHERE id = ?", id))
	assert.Zero(t, k.Count("SELECT count(*) FROM pp_share_voices WHERE share_id = ?", id))
	_, err := k.Reg.PpService.Private.Get(context.Background(), copyKey)
	assert.Error(t, err, "the copy is deleted")
}

// The moderation queue shows the title as it would be shared, without names.
func TestPpHoldListHidesChildNames(t *testing.T) {
	k := ppkit.New(t)
	owner := k.Family("Budi Santoso")
	hunt := k.ReadyHunt(owner)
	clues := ppkit.SafeClues()
	clues[0]["text"] = "Telepon 081234567890"
	_, rev := k.Doc(owner, hunt.MapID)
	k.SaveHunt(owner, hunt.ID, ppkit.HuntBody("Harta Santoso", rev, ppkit.Ticked, clues)).Want(http.StatusOK)
	k.Ready(owner, hunt.ID).Want(http.StatusOK)
	k.Share(owner, hunt.ID)
	moderator := k.Admin("editor", "pp_moderator")
	res := k.Req("GET", "/admin/pp/holds", moderator.Token, nil).Want(http.StatusOK)
	require.NotEmpty(t, res.List())
	assert.NotContains(t, string(res.Body), "Santoso")
}

// Direction overrides can make a family name read as something else.
func TestPpLabelsRejectBidiControls(t *testing.T) {
	k := ppkit.New(t)
	owner := k.Family()
	hunt := k.ReadyHunt(owner)
	res := k.G(owner, "POST", "/pp/hunts/"+hunt.ID.String()+"/shares",
		map[string]interface{}{"show_nickname": true, "nickname": "Bu\u202edi"})
	assert.Equal(t, http.StatusUnprocessableEntity, res.Code, "%s", res.Body)

	code := k.Share(owner, hunt.ID)["code"].(string)
	guest := k.Family()
	token := k.Lookup(guest, code).Want(http.StatusOK).Data()["lookup_token"]
	res = k.G(guest, "POST", "/pp/shares/join",
		map[string]interface{}{"lookup_token": token, "family_label": "Keluarga \u2067Sari"})
	assert.Equal(t, http.StatusUnprocessableEntity, res.Code, "%s", res.Body)
}

type storageLike = storage.PrivateStore

// cancelStore behaves like a network store: nothing works once the request is
// cancelled. The upload cancels the request after the first copy.
type cancelStore struct {
	storageLike
	cancel func()
	live   map[string]bool
}

func (c *cancelStore) Put(ctx context.Context, key, ct string, data []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	c.live[key] = true
	c.cancel()
	return nil
}

func (c *cancelStore) Delete(ctx context.Context, key string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	delete(c.live, key)
	return nil
}

// A client that hangs up halfway must not leave recording copies behind.
func TestPpCancelledShareLeavesNoCopy(t *testing.T) {
	k := ppkit.New(t)
	owner := k.Family()
	hunt := k.ReadyHunt(owner)
	k.Voice(owner, hunt.Clues[0], ppkit.ADTS(20)).Want(http.StatusOK)
	k.Voice(owner, hunt.Clues[1], ppkit.ADTS(20)).Want(http.StatusOK)
	k.Ready(owner, hunt.ID).Want(http.StatusOK)
	ctx, cancel := context.WithCancel(context.Background())
	store := &cancelStore{storageLike: k.Reg.PpService.Private, cancel: cancel, live: map[string]bool{}}
	k.Reg.PpService.Private = store
	_, err := k.Reg.PpService.CreateShare(ctx, owner.ID, hunt.ID, services.PpShareCreate{})
	require.Error(t, err)
	assert.Empty(t, store.live)
}

// sharedWithGuest is an active share with a recording and an approved guest.
func sharedWithGuest(k *ppkit.Kit) (owner, guest *ppkit.Family, hunt ppkit.Hunt, share map[string]interface{}) {
	k.Reg.PpService.SetTranscriber(silent{})
	owner = k.Family()
	hunt = k.ReadyHunt(owner)
	k.Voice(owner, hunt.Clues[0], ppkit.ADTS(20)).Want(http.StatusOK)
	k.Ready(owner, hunt.ID).Want(http.StatusOK)
	share = k.Share(owner, hunt.ID)
	require.Equal(k.T, "active", share["status"])
	guest, _ = k.ApprovedGuest(owner, share, "Keluarga Sari")
	return owner, guest, hunt, share
}

func voicePath(k *ppkit.Kit, guest *ppkit.Family, shareID string) string {
	data := k.Do(guest, "GET", "/pp/shares/"+shareID+"/snapshot", nil).Want(http.StatusOK).Data()
	clue := data["snapshot"].(map[string]interface{})["clues"].([]interface{})[0].(map[string]interface{})
	return strings.TrimPrefix(clue["voice_url"].(string), "http://api.test")
}

func startOf() map[string]interface{} {
	return map[string]interface{}{"id": uuid.New(), "started_at": time.Now().UTC()}
}

func assertPaused(k *ppkit.Kit, owner, guest *ppkit.Family, id, media string, why string) {
	res := k.Do(guest, "GET", "/pp/shares/"+id+"/snapshot", nil)
	assert.Equal(k.T, http.StatusGone, res.Code, why)
	assert.Equal(k.T, "SHARE_PAUSED", res.ErrCode(), why)
	assert.Equal(k.T, http.StatusNotFound, k.Req("GET", media, "", nil).Code, why)
	assert.Equal(k.T, http.StatusGone, k.Do(guest, "POST", "/pp/shares/"+id+"/plays", startOf()).Code, why)
	received := k.Do(guest, "GET", "/pp/shares/received", nil).Want(http.StatusOK).List()
	assert.Equal(k.T, true, received[0].(map[string]interface{})["paused"], why)
	assert.Equal(k.T, true, k.Do(owner, "GET", "/pp/shares/"+id, nil).Data()["paused"], why)
}

// stove puts an unsafe component next to the first clue.
func stove(k *ppkit.Kit, owner *ppkit.Family, mapID uuid.UUID) {
	doc, rev := k.Doc(owner, mapID)
	ppkit.AddItem(doc, "dalam", "stove", "kompor", 3, 2)
	k.SaveDoc(owner, mapID, rev, doc).Want(http.StatusOK)
}

func removeStove(k *ppkit.Kit, owner *ppkit.Family, mapID uuid.UUID) {
	doc, rev := k.Doc(owner, mapID)
	layer := ppkit.Layer(doc, "dalam")
	var kept []interface{}
	for _, it := range layer["items"].([]interface{}) {
		if it.(map[string]interface{})["id"] != "stove" {
			kept = append(kept, it)
		}
	}
	layer["items"] = kept
	k.SaveDoc(owner, mapID, rev, doc).Want(http.StatusOK)
}

// Guests must not keep playing a hunt the owner may no longer play.
func TestPpShareIsPausedWhileHuntIsInvalid(t *testing.T) {
	k := ppkit.New(t)
	owner, guest, hunt, share := sharedWithGuest(k)
	id := share["id"].(string)
	media := voicePath(k, guest, id)

	stove(k, owner, hunt.MapID)
	require.Equal(t, "needs_review", k.HuntData(owner, hunt.ID)["status"])
	assertPaused(k, owner, guest, id, media, "needs_review")

	removeStove(k, owner, hunt.MapID)
	assertPaused(k, owner, guest, id, media, "not ready again yet")
	k.Ready(owner, hunt.ID).Want(http.StatusOK)
	k.Do(guest, "GET", "/pp/shares/"+id+"/snapshot", nil).Want(http.StatusOK)
	k.Req("GET", media, "", nil).Want(http.StatusOK)
	assert.Equal(t, false, k.Do(owner, "GET", "/pp/shares/"+id, nil).Data()["paused"])
}

// Readying the hunt again does not revive a copy whose pins are still unsafe.
func TestPpShareStaysPausedWhenItsOwnPinsAreUnsafe(t *testing.T) {
	k := ppkit.New(t)
	owner, guest, hunt, share := sharedWithGuest(k)
	id := share["id"].(string)
	media := voicePath(k, guest, id)

	stove(k, owner, hunt.MapID)
	clues := k.HuntData(owner, hunt.ID)["clues"].([]interface{})
	var moved []map[string]interface{}
	for i, c := range clues {
		old := c.(map[string]interface{})
		next := map[string]interface{}{}
		for _, key := range []string{"id", "position", "is_treasure", "kind", "layer", "x", "y", "riddle_id", "text"} {
			next[key] = old[key]
		}
		if i == 0 {
			next["x"], next["y"] = 2, 6
		}
		moved = append(moved, next)
	}
	_, rev := k.Doc(owner, hunt.MapID)
	k.SaveHunt(owner, hunt.ID, ppkit.HuntBody("Harta Karun", rev, ppkit.Ticked, moved)).Want(http.StatusOK)
	k.Ready(owner, hunt.ID).Want(http.StatusOK)

	assertPaused(k, owner, guest, id, media, "the shared pin is still beside the stove")

	next := k.Share(owner, hunt.ID)
	assert.Equal(t, false, next["paused"])
}

const lockMap = "SELECT id FROM pp_maps WHERE id = ? FOR UPDATE"

// A map saved while the hunt is being readied must be the one it is judged by.
func TestPpReadyHuntWaitsForMapSave(t *testing.T) {
	k := ppkit.New(t)
	owner := k.Family()
	hunt := k.ReadyHunt(owner)
	k.Exec("UPDATE pp_hunts SET status = 'draft' WHERE id = ?", hunt.ID)
	var res *ppkit.Resp
	early := whileLocked(k, lockMap, hunt.MapID, func(tx *gorm.DB) {
		require.NoError(t, tx.Exec("UPDATE pp_maps SET rev = rev + 1 WHERE id = ?", hunt.MapID).Error)
	}, func() { res = k.Ready(owner, hunt.ID) })
	assert.False(t, early)
	assert.Equal(t, http.StatusConflict, res.Code, "%s", res.Body)
	assert.Equal(t, "draft", k.Str("SELECT status FROM pp_hunts WHERE id = ?", hunt.ID))
}

// The same for a pack publish, which may turn a component unsafe.
func TestPpReadyHuntWaitsForPackPublish(t *testing.T) {
	k := ppkit.New(t)
	owner := k.Family()
	hunt := k.ReadyHunt(owner)
	early := whileLocked(k, "SELECT 'x' FROM pg_advisory_xact_lock(?)", 7_925_079, func(*gorm.DB) {},
		func() { k.Ready(owner, hunt.ID) })
	assert.False(t, early)
}

func TestPpRemovingFamilyCutsAccess(t *testing.T) {
	k := ppkit.New(t)
	owner, guest, _, share := sharedWithGuest(k)
	id := share["id"].(string)
	media := voicePath(k, guest, id)
	link := k.Str("SELECT id FROM pp_family_links WHERE account_id = ?", owner.ID)

	k.G(owner, "DELETE", "/pp/family-links/"+link, nil).Want(http.StatusNoContent)

	k.Do(guest, "GET", "/pp/shares/"+id+"/snapshot", nil).Want(http.StatusNotFound)
	k.Req("GET", media, "", nil).Want(http.StatusNotFound)
	assert.Empty(t, k.Do(guest, "GET", "/pp/shares/received", nil).List())
	// The code they still know does not let them ask again.
	k.Lookup(guest, share["code"].(string)).Want(http.StatusNotFound)
}

// A guest who removes the family gives up their own access too.
func TestPpGuestRemovingFamilyLeavesShares(t *testing.T) {
	k := ppkit.New(t)
	_, guest, _, share := sharedWithGuest(k)
	id := share["id"].(string)
	link := k.Str("SELECT id FROM pp_family_links WHERE account_id = ?", guest.ID)
	k.G(guest, "DELETE", "/pp/family-links/"+link, nil).Want(http.StatusNoContent)
	k.Do(guest, "GET", "/pp/shares/"+id+"/snapshot", nil).Want(http.StatusNotFound)
	assert.Equal(t, "left", k.Str("SELECT status FROM pp_share_members WHERE share_id = ? AND guest_account = ?", id, guest.ID))
}

func TestPpGlobalLookupCap(t *testing.T) {
	k := ppkit.New(t)
	_, _, _, code := activeShare(k)
	const key = "pp:lookupfail:global"
	require.NoError(t, k.Redis.Set(key, "2999"))
	k.Redis.SetTTL(key, 30*time.Minute)
	value := func(key string) string { v, _ := k.Redis.Get(key); return v }

	k.Lookup(k.Family(), code).Want(http.StatusOK)
	assert.Equal(t, "2999", value(key), "a good code costs nothing")
	k.Lookup(k.Family(), otherCode(code)).Want(http.StatusNotFound)

	late := k.Family()
	for i := 0; i < 2; i++ {
		res := k.Lookup(late, code)
		assert.Equal(t, http.StatusTooManyRequests, res.Code, "%s", res.Body)
		assert.Equal(t, "CODE_LOCKED", res.ErrCode())
		assert.NotEmpty(t, res.Header.Get("Retry-After"))
	}
	assert.Equal(t, "3000", value(key))
	assert.Equal(t, "0", value("pp:lookupfail:"+late.ID.String()), "refused tries are not held against the account")
	assert.False(t, k.Redis.Exists("pp:lookuplock:"+late.ID.String()))

	k.Redis.FastForward(31 * time.Minute)
	k.Lookup(late, code).Want(http.StatusOK)
}

// The stored notification never names the other family, so nothing of a
// deleted account stays in someone else's inbox.
func TestPpStoredNotificationOmitsFamilyLabel(t *testing.T) {
	k := ppkit.New(t)
	owner, _, _, code := activeShare(k)
	guest := k.Family()
	k.Join(guest, code, "Keluarga Rahasia")
	require.NoError(t, services.NewAccountDeletionService(k.DB).DeleteAccount(guest.ID))
	body := k.Str("SELECT title || ' ' || body FROM notifications WHERE user_id = ? AND type = 'pp_join_request'", owner.ID)
	assert.Contains(t, body, "ingin memainkan Harta Karun")
	assert.NotContains(t, body, "Rahasia")
}
