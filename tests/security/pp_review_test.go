package security_test

// Findings of the adversarial review of Peta Petualangan. Each test fails
// without its fix.

import (
	"context"
	"net/http"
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
