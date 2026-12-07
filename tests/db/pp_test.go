package db_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"arunika_backend/models"
	"arunika_backend/petualangan"
	"arunika_backend/services"
	"arunika_backend/storage"
	"arunika_backend/tests/fixtures"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func ppExec(t *testing.T, db *gorm.DB, query string, args ...interface{}) {
	t.Helper()
	require.NoError(t, db.Exec(query, args...).Error)
}

func ppCount(t *testing.T, db *gorm.DB, query string, args ...interface{}) int {
	t.Helper()
	var n int
	require.NoError(t, db.Raw(query, args...).Scan(&n).Error)
	return n
}

func ppStrings(t *testing.T, db *gorm.DB, query string) []string {
	t.Helper()
	var out []string
	require.NoError(t, db.Raw(query).Scan(&out).Error)
	return out
}

func TestPpMigrationSeeds(t *testing.T) {
	db := fixtures.FreshDB(t)
	for table, want := range map[string]int{
		"pp_components": 32, "pp_bases": 3, "pp_templates": 4, "pp_riddles": 14, "pp_hunt_ideas": 3,
		"pp_packs": 0, "pp_maps": 0, "admin_feature_roles": 0,
	} {
		assert.Equal(t, want, ppCount(t, db, "SELECT count(*) FROM "+table), table)
	}
	assert.ElementsMatch(t, []string{"bak_mandi", "jalan_raya", "kolam", "kompor", "tangga"},
		ppStrings(t, db, "SELECT id FROM pp_components WHERE unsafe"))
	assert.ElementsMatch(t, []string{"kulkas", "lemari"}, ppStrings(t, db, "SELECT id FROM pp_components WHERE blocking"))
	assert.Zero(t, ppCount(t, db, "SELECT count(*) FROM pp_riddles WHERE status <> 'draft' OR voice_asset_id IS NOT NULL"))
	assert.Zero(t, ppCount(t, db,
		"SELECT count(*) FROM app_feature_flags WHERE key IN ('peta_petualangan','pp_sharing') AND is_enabled"))
	assert.Equal(t, 2, ppCount(t, db, "SELECT count(*) FROM app_feature_flags WHERE key IN ('peta_petualangan','pp_sharing')"))

	// Every seeded riddle passes the clue filter, every template its checks.
	for _, text := range ppStrings(t, db, "SELECT text FROM pp_riddles") {
		assert.Empty(t, petualangan.Filter(text), text)
	}
	var components []models.PpComponent
	require.NoError(t, db.Find(&components).Error)
	meta := petualangan.PackMeta{}
	for _, c := range components {
		meta[c.ID] = petualangan.ComponentMeta{Layer: c.Layer, W: c.W, H: c.H, IsPath: c.IsPath, Unsafe: c.Unsafe,
			Blocking: c.Blocking, Rotatable: c.Rotatable, LinksLayer: c.LinksLayer}
	}
	var templates []models.PpTemplate
	require.NoError(t, db.Find(&templates).Error)
	for _, tpl := range templates {
		doc, problems := petualangan.CheckTemplateDoc(tpl.Doc, meta)
		assert.Empty(t, problems, tpl.ID)
		require.NotNil(t, doc, tpl.ID)
		assert.Equal(t, tpl.ID, doc.Template)
		assert.Equal(t, []string(tpl.Layers), doc.LayerIDs(), tpl.ID)
	}
}

func TestPpMigrationRiddleCheck(t *testing.T) {
	db := fixtures.FreshDB(t)
	assert.Error(t, db.Exec("UPDATE pp_riddles SET status = 'live'").Error, "a live riddle needs a recording")
	assert.Error(t, db.Exec("INSERT INTO pp_riddles (component_id, text, status) VALUES ('kasur', 'Teka-teki baru', 'live')").Error)
	assert.Error(t, db.Exec("INSERT INTO pp_riddles (component_id, text, age_min, age_max) VALUES ('kasur', 'Teka-teki baru', 8, 3)").Error)
}

func TestPpMigrationConstraints(t *testing.T) {
	db := fixtures.FreshDB(t)
	user := fixtures.NewUser(t, db)
	mapID, huntID := uuid.New(), uuid.New()
	ppExec(t, db, `INSERT INTO pp_maps (id, account_id, name, template, layers, doc, rev, pack_version)
		VALUES (?, ?, 'a', 'halaman', ARRAY['luar'], '{}', 1, 0)`, mapID, user.ID)
	ppExec(t, db, "INSERT INTO pp_hunts (id, map_id, account_id, title, created_by, map_rev) VALUES (?, ?, ?, 'a', 'parent', 1)",
		huntID, mapID, user.ID)
	clue := "INSERT INTO pp_clues (id, hunt_id, position, kind, layer, x, y) VALUES (?, ?, 1, 'riddle', 'luar', 1, 1)"
	ppExec(t, db, clue, uuid.New(), huntID)
	assert.Error(t, db.Transaction(func(tx *gorm.DB) error { return tx.Exec(clue, uuid.New(), huntID).Error }),
		"one clue per position")
	share := "INSERT INTO pp_shares (id, hunt_id, owner_account, status, snapshot, code_hash, access_until) VALUES (?, ?, ?, 'active', '{}', ?, now() + interval '7 days')"
	ppExec(t, db, share, uuid.New(), huntID, user.ID, "h1")
	assert.Error(t, db.Exec(share, uuid.New(), huntID, user.ID, "h1").Error, "a code hash is unique")
	ppExec(t, db, share, uuid.New(), huntID, user.ID, nil)
	ppExec(t, db, share, uuid.New(), huntID, user.ID, nil)
}

type failingStore struct {
	storage.PrivateStore
	failures int
}

func (f *failingStore) Delete(ctx context.Context, key string) error {
	if key == "pp/voice/stuck" {
		f.failures++
		return errors.New("store unreachable")
	}
	return f.PrivateStore.Delete(ctx, key)
}

func TestPpBlobJobDeletes(t *testing.T) {
	db := fixtures.FreshDB(t)
	ctx := context.Background()
	local, err := storage.NewPrivate(storage.PrivateConfig{Driver: "local", LocalDir: t.TempDir()})
	require.NoError(t, err)
	require.NoError(t, local.Put(ctx, "pp/voice/a.aac", "audio/aac", []byte("x")))
	ppExec(t, db, `INSERT INTO pp_blob_deletions (store, key) VALUES
		('private', 'pp/voice/a.aac'), ('private', 'pp/voice/missing.aac'), ('private', 'pp/voice/stuck')`)
	store := &failingStore{PrivateStore: local}
	jobs := services.NewPpJobs(db, store)
	now := time.Now().Add(time.Minute)
	jobs.RunOnce(ctx, now)

	_, err = local.Get(ctx, "pp/voice/a.aac")
	assert.ErrorIs(t, err, storage.ErrObjectNotFound)
	assert.Equal(t, []string{"pp/voice/stuck"}, ppStrings(t, db, "SELECT key FROM pp_blob_deletions"))
	assert.Equal(t, 1, ppCount(t, db, "SELECT attempts FROM pp_blob_deletions"))

	// Backed off, then retried for as long as it fails, at most a day apart.
	jobs.RunOnce(ctx, now)
	assert.Equal(t, 1, store.failures)
	for i := 0; i < 15; i++ {
		now = now.Add(48 * time.Hour)
		jobs.RunOnce(ctx, now)
	}
	assert.Equal(t, 16, store.failures)
	assert.Equal(t, 16, ppCount(t, db, "SELECT attempts FROM pp_blob_deletions"))
	jobs.RunOnce(ctx, now.Add(23*time.Hour))
	assert.Equal(t, 16, store.failures)
	jobs.RunOnce(ctx, now.Add(25*time.Hour))
	assert.Equal(t, 17, store.failures)

	// A very old row does not overflow the delay.
	ppExec(t, db, "UPDATE pp_blob_deletions SET attempts = 100000, not_before = now()")
	now = now.Add(100 * time.Hour)
	jobs.RunOnce(ctx, now)
	jobs.RunOnce(ctx, now.Add(25*time.Hour))
	assert.Equal(t, 19, store.failures)
}

func TestPpPurgeDeletedMaps(t *testing.T) {
	db := fixtures.FreshDB(t)
	user := fixtures.NewUser(t, db)
	for _, age := range []string{"31 days", "29 days"} {
		ppExec(t, db, `INSERT INTO pp_maps (id, account_id, name, template, layers, doc, rev, pack_version, deleted_at)
			VALUES (?, ?, ?, 'halaman', ARRAY['luar'], '{}', 1, 0, now() - ?::interval)`, uuid.New(), user.ID, age, age)
	}
	private, err := storage.NewPrivate(storage.PrivateConfig{Driver: "local", LocalDir: t.TempDir()})
	require.NoError(t, err)
	services.NewPpJobs(db, private).RunOnce(context.Background(), time.Now())
	assert.Equal(t, []string{"29 days"}, ppStrings(t, db, "SELECT name FROM pp_maps"))
}

// family inserts one of everything an account can own.
func ppFamily(t *testing.T, db *gorm.DB) (user *models.Parent, mapID, huntID, clueID, shareID uuid.UUID) {
	t.Helper()
	user = fixtures.NewUser(t, db)
	child := uuid.New()
	ppExec(t, db, `INSERT INTO children (id, parent_id, name, gender, date_of_birth, created_at, updated_at, is_deleted)
		VALUES (?, ?, 'Budi', 'M', '2020-01-02', now(), now(), false)`, child, user.ID)
	mapID, huntID, clueID, shareID = uuid.New(), uuid.New(), uuid.New(), uuid.New()
	ppExec(t, db, `INSERT INTO pp_maps (id, account_id, child_id, name, template, layers, doc, rev, pack_version)
		VALUES (?, ?, ?, 'a', 'halaman', ARRAY['luar'], '{}', 1, 0)`, mapID, user.ID, child)
	ppExec(t, db, "INSERT INTO pp_hunts (id, map_id, account_id, title, created_by, map_rev) VALUES (?, ?, ?, 'a', 'parent', 1)",
		huntID, mapID, user.ID)
	ppExec(t, db, `INSERT INTO pp_clues (id, hunt_id, position, kind, layer, x, y, voice_key, voice_ms)
		VALUES (?, ?, 1, 'riddle', 'luar', 1, 1, ?, 900)`, clueID, huntID, "pp/voice/"+clueID.String())
	ppExec(t, db, "INSERT INTO pp_shares (id, hunt_id, owner_account, status, snapshot, access_until) VALUES (?, ?, ?, 'active', '{}', now() + interval '7 days')",
		shareID, huntID, user.ID)
	ppExec(t, db, "INSERT INTO pp_share_voices (share_id, clue_id, voice_key, voice_ms) VALUES (?, ?, ?, 900)",
		shareID, uuid.New(), "pp/share/"+shareID.String())
	ppExec(t, db, "INSERT INTO pp_clue_holds (share_id, field, reasons) VALUES (?, 'title', ARRAY['PHONE'])", shareID)
	ppExec(t, db, "INSERT INTO pp_plays (id, hunt_id, player_account, child_id, title_snapshot, clue_count, started_at) VALUES (?, ?, ?, ?, 'a', 3, now())",
		uuid.New(), huntID, user.ID, child)
	return user, mapID, huntID, clueID, shareID
}

func TestAccountDeletionRemovesPp(t *testing.T) {
	db := fixtures.FreshDB(t)
	gone, _, _, goneClue, goneShare := ppFamily(t, db)
	stays, _, _, _, staysShare := ppFamily(t, db)
	// Each is the other's guest and linked family.
	for _, pair := range [][2]interface{}{{goneShare, stays.ID}, {staysShare, gone.ID}} {
		ppExec(t, db, "INSERT INTO pp_share_members (share_id, guest_account, guest_label, status) VALUES (?, ?, 'K', 'approved')",
			pair[0], pair[1])
	}
	for _, pair := range [][2]uuid.UUID{{gone.ID, stays.ID}, {stays.ID, gone.ID}} {
		ppExec(t, db, "INSERT INTO pp_family_links (account_id, peer_account_id, peer_label) VALUES (?, ?, 'K')", pair[0], pair[1])
	}
	// The other family played the share that is about to go.
	ppExec(t, db, "INSERT INTO pp_plays (id, share_id, player_account, title_snapshot, clue_count, started_at) VALUES (?, ?, ?, 'a', 3, now())",
		uuid.New(), goneShare, stays.ID)

	require.NoError(t, services.NewAccountDeletionService(db).DeleteAccount(gone.ID))

	for table, column := range map[string]string{
		"pp_maps": "account_id", "pp_hunts": "account_id", "pp_shares": "owner_account",
		"pp_share_members": "guest_account", "pp_plays": "player_account",
		"pp_family_links": "account_id",
	} {
		assert.Zero(t, ppCount(t, db, "SELECT count(*) FROM "+table+" WHERE "+column+" = ?", gone.ID), table)
	}
	assert.Zero(t, ppCount(t, db, "SELECT count(*) FROM pp_family_links WHERE peer_account_id = ?", gone.ID))
	for table, want := range map[string]int{
		"pp_maps": 1, "pp_hunts": 1, "pp_clues": 1, "pp_shares": 1, "pp_share_voices": 1, "pp_clue_holds": 1,
		"pp_share_members": 0, "pp_plays": 2,
	} {
		assert.Equal(t, want, ppCount(t, db, "SELECT count(*) FROM "+table), table)
	}
	assert.ElementsMatch(t, []string{"pp/voice/" + goneClue.String(), "pp/share/" + goneShare.String()},
		ppStrings(t, db, "SELECT key FROM pp_blob_deletions"))
}
