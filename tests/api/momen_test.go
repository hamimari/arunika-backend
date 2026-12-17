package api_test

import (
	"crypto/rand"
	"encoding/base64"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"arunika_backend/models"
	"arunika_backend/registry"
	"arunika_backend/routes"
	"arunika_backend/services"
	"arunika_backend/tests/fixtures"

	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// momenEnv is the API env with a clock the test controls.
type momenEnv struct {
	*Env
	Reg *registry.ServiceRegistry
	now time.Time
}

var momenWIB = time.FixedZone("WIB", 7*3600)

// newMomenEnv starts at 19 Nov 2026 10.00 WIB.
func newMomenEnv(t *testing.T) *momenEnv {
	t.Helper()
	db := fixtures.FreshDB(t)
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	reg := registry.NewServiceRegistry(db, rdb)
	e := &momenEnv{Env: &Env{T: t, Router: routes.SetupRouter(reg, rdb, db), DB: db, Redis: mr}, Reg: reg,
		now: time.Date(2026, 11, 19, 10, 0, 0, 0, momenWIB)}
	clock := func() time.Time { return e.now }
	reg.MomenDeviceService.SetClock(clock)
	reg.MomenRecordService.SetClock(clock)
	reg.MomenLetterService.SetClock(clock)
	reg.MomenEventService.SetClock(clock)
	reg.MomenAdminService.SetClock(clock)
	reg.MomenReminderJob.SetClock(clock)
	return e
}

func b64(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return base64.StdEncoding.EncodeToString(b)
}

// momenDevice is one registered install.
type momenDevice struct {
	ID    string
	Label string
}

func (e *momenEnv) req(method, path string, acct *Account, dev *momenDevice, body interface{}) *Response {
	h := map[string]string{}
	if dev != nil {
		h["X-Momen-Device"] = dev.ID
	}
	token := ""
	if acct != nil {
		token = acct.Token
	}
	return e.doWithHeaders(method, path, token, body, h)
}

func (e *momenEnv) register(t *testing.T, acct *Account, label string) (*momenDevice, *Response) {
	t.Helper()
	d := &momenDevice{ID: uuid.NewString(), Label: label}
	res := e.req(http.MethodPost, "/momen/devices", acct, nil, map[string]interface{}{
		"id": d.ID, "author_label": label, "device_kind": "phone", "public_key": b64(32),
	})
	return d, res
}

// setupFamily registers a trusted Bunda device with the family key (version 1)
// and returns it.
func (e *momenEnv) setupFamily(t *testing.T, acct *Account) *momenDevice {
	t.Helper()
	d, res := e.register(t, acct, "bunda")
	require.Equal(t, http.StatusCreated, res.Code, string(res.Body))
	res = e.req(http.MethodPut, "/momen/keys", acct, d, map[string]interface{}{
		"key_version": 1, "keys": []map[string]interface{}{{"device_id": d.ID, "wrapped_key": b64(105)}},
	})
	require.Equal(t, http.StatusOK, res.Code, string(res.Body))
	return d
}

func (e *momenEnv) trustSecond(t *testing.T, acct *Account, first *momenDevice, label string) *momenDevice {
	t.Helper()
	d, res := e.register(t, acct, label)
	require.Equal(t, http.StatusCreated, res.Code, string(res.Body))
	require.Equal(t, "pending", res.Data()["device"].(map[string]interface{})["status"])
	res = e.req(http.MethodPost, "/momen/devices/"+d.ID+"/approve", acct, first, map[string]interface{}{"key_version": 1, "wrapped_key": b64(105)})
	require.Equal(t, http.StatusOK, res.Code, string(res.Body))
	return d
}

func (e *momenEnv) child(t *testing.T, acct *Account, name, dob string) string {
	t.Helper()
	id := firstChild(t, e.Env, acct)
	require.NoError(t, e.DB.Exec("UPDATE children SET name = ?, date_of_birth = ? WHERE id = ?", name, dob, id).Error)
	return id
}

func recordBody(child, kind string, base int) map[string]interface{} {
	body := map[string]interface{}{
		"child_id": child, "kind": kind, "source": "manual", "moment_date": "2026-11-18",
		"ciphertext": b64(120), "nonce": b64(24), "key_version": 1, "base_version": base,
	}
	if kind == "moment" {
		body["tag"] = "bebas"
	}
	return body
}

func TestMomen_DeviceRegistryAndApproval(t *testing.T) {
	env := newMomenEnv(t)
	acct, other := env.Register(t), env.Register(t)

	first, res := env.register(t, acct, "bunda")
	require.Equal(t, http.StatusCreated, res.Code, string(res.Body))
	assert.Equal(t, "trusted", res.Data()["device"].(map[string]interface{})["status"])
	assert.Equal(t, true, res.Data()["needs_family_key"])

	// The same install registering again is idempotent; another key is not.
	pub := b64(32)
	again := env.req(http.MethodPost, "/momen/devices", acct, nil, map[string]interface{}{
		"id": first.ID, "author_label": "bunda", "device_kind": "phone", "public_key": pub})
	assert.Equal(t, http.StatusConflict, again.Code, "different key for the same id")
	assert.Contains(t, string(again.Body), "DEVICE_EXISTS")
	var firstKey string
	require.NoError(t, env.DB.Raw("SELECT encode(public_key, 'base64') FROM momen_devices WHERE id = ?", first.ID).Scan(&firstKey).Error)
	again = env.req(http.MethodPost, "/momen/devices", acct, nil, map[string]interface{}{
		"id": first.ID, "author_label": "bunda", "device_kind": "phone", "public_key": strings.TrimSpace(firstKey)})
	assert.Equal(t, http.StatusOK, again.Code, string(again.Body))
	// Another account cannot take the id.
	taken := env.req(http.MethodPost, "/momen/devices", other, nil, map[string]interface{}{
		"id": first.ID, "author_label": "ayah", "device_kind": "phone", "public_key": b64(32)})
	assert.Equal(t, http.StatusConflict, taken.Code)

	bad := env.req(http.MethodPost, "/momen/devices", acct, nil, map[string]interface{}{
		"id": uuid.NewString(), "author_label": "kakek", "device_kind": "phone", "public_key": b64(32)})
	assert.Equal(t, http.StatusUnprocessableEntity, bad.Code)
	assert.Contains(t, string(bad.Body), `"field":"author_label"`)
	bad = env.req(http.MethodPost, "/momen/devices", acct, nil, map[string]interface{}{
		"id": uuid.NewString(), "author_label": "ayah", "device_kind": "phone", "public_key": b64(31)})
	assert.Contains(t, string(bad.Body), `"field":"public_key"`)

	// First device uploads the family key for itself.
	res = env.req(http.MethodPut, "/momen/keys", acct, first, map[string]interface{}{
		"key_version": 1, "keys": []map[string]interface{}{{"device_id": first.ID, "wrapped_key": b64(105)}}})
	require.Equal(t, http.StatusOK, res.Code, string(res.Body))

	// Second phone waits for approval and sees only itself as pending.
	second, res := env.register(t, acct, "ayah")
	require.Equal(t, http.StatusCreated, res.Code)
	assert.Equal(t, "pending", res.Data()["device"].(map[string]interface{})["status"])
	assert.Equal(t, false, res.Data()["needs_family_key"])
	assert.Equal(t, http.StatusForbidden, env.req(http.MethodGet, "/momen/records", acct, second, nil).Code)
	assert.Contains(t, string(env.req(http.MethodGet, "/momen/records", acct, second, nil).Body), "DEVICE_PENDING")

	list := env.req(http.MethodGet, "/momen/devices", acct, first, nil)
	require.Equal(t, http.StatusOK, list.Code, string(list.Body))
	assert.Len(t, list.JSON()["data"], 2)

	// A pending device cannot approve; a wrong-length key is refused.
	assert.Equal(t, http.StatusForbidden, env.req(http.MethodPost, "/momen/devices/"+first.ID+"/approve", acct, second,
		map[string]interface{}{"key_version": 1, "wrapped_key": b64(105)}).Code)
	assert.Equal(t, http.StatusUnprocessableEntity, env.req(http.MethodPost, "/momen/devices/"+second.ID+"/approve", acct, first,
		map[string]interface{}{"key_version": 1, "wrapped_key": b64(10)}).Code)
	// Another account cannot approve it.
	otherDev := env.setupFamily(t, other)
	assert.Equal(t, http.StatusNotFound, env.req(http.MethodPost, "/momen/devices/"+second.ID+"/approve", other, otherDev,
		map[string]interface{}{"key_version": 1, "wrapped_key": b64(105)}).Code)

	res = env.req(http.MethodPost, "/momen/devices/"+second.ID+"/approve", acct, first,
		map[string]interface{}{"key_version": 1, "wrapped_key": b64(105)})
	require.Equal(t, http.StatusOK, res.Code, string(res.Body))
	keys := env.req(http.MethodGet, "/momen/keys", acct, second, nil)
	require.Equal(t, http.StatusOK, keys.Code, string(keys.Body))
	assert.Len(t, keys.JSON()["data"], 1, "only its own key")
	assert.Equal(t, http.StatusOK, env.req(http.MethodGet, "/momen/records", acct, second, nil).Code)

	// Header problems.
	missing := env.req(http.MethodGet, "/momen/records", acct, nil, nil)
	assert.Equal(t, http.StatusForbidden, missing.Code)
	assert.Contains(t, string(missing.Body), "DEVICE_NOT_REGISTERED")
	assert.Contains(t, string(env.req(http.MethodGet, "/momen/records", acct, &momenDevice{ID: uuid.NewString()}, nil).Body), "DEVICE_NOT_REGISTERED")
	foreign := env.req(http.MethodGet, "/momen/records", acct, otherDev, nil)
	assert.Equal(t, http.StatusForbidden, foreign.Code, "another user's device id")

	// Revoke: the device is locked out and its keys are gone.
	res = env.req(http.MethodDelete, "/momen/devices/"+second.ID, acct, first, nil)
	require.Equal(t, http.StatusOK, res.Code, string(res.Body))
	revoked := env.req(http.MethodGet, "/momen/records", acct, second, nil)
	assert.Equal(t, http.StatusForbidden, revoked.Code)
	assert.Contains(t, string(revoked.Body), "DEVICE_REVOKED")
	var n int64
	require.NoError(t, env.DB.Model(&models.MomenFamilyKey{}).Where("device_id = ?", second.ID).Count(&n).Error)
	assert.Zero(t, n)
}

func TestMomen_RecoveryAndPendingKeyUpload(t *testing.T) {
	env := newMomenEnv(t)
	acct := env.Register(t)
	first := env.setupFamily(t, acct)

	assert.Contains(t, string(env.req(http.MethodGet, "/momen/recovery", acct, first, nil).Body), "RECOVERY_NOT_SET")
	assert.Equal(t, http.StatusUnprocessableEntity, env.req(http.MethodPut, "/momen/recovery", acct, first,
		map[string]interface{}{"key_version": 1, "wrapped_key": b64(5)}).Code)
	require.Equal(t, http.StatusOK, env.req(http.MethodPut, "/momen/recovery", acct, first,
		map[string]interface{}{"key_version": 1, "wrapped_key": b64(72)}).Code)

	// A wiped phone registers pending, reads the recovery copy, unwraps it and
	// uploads its own copy: it becomes trusted.
	wiped, res := env.register(t, acct, "bunda")
	require.Equal(t, http.StatusCreated, res.Code)
	rec := env.req(http.MethodGet, "/momen/recovery", acct, wiped, nil)
	require.Equal(t, http.StatusOK, rec.Code, string(rec.Body))
	assert.EqualValues(t, 1, rec.Data()["key_version"])
	// It may not write keys for others.
	assert.Equal(t, http.StatusForbidden, env.req(http.MethodPut, "/momen/keys", acct, wiped, map[string]interface{}{
		"key_version": 1, "keys": []map[string]interface{}{{"device_id": first.ID, "wrapped_key": b64(105)}}}).Code)
	res = env.req(http.MethodPut, "/momen/keys", acct, wiped, map[string]interface{}{
		"key_version": 1, "keys": []map[string]interface{}{{"device_id": wiped.ID, "wrapped_key": b64(105)}}})
	require.Equal(t, http.StatusOK, res.Code, string(res.Body))
	assert.Equal(t, http.StatusOK, env.req(http.MethodGet, "/momen/records", acct, wiped, nil).Code)
}

func TestMomen_RecordSyncConflictsAndTombstones(t *testing.T) {
	env := newMomenEnv(t)
	acct, other := env.Register(t), env.Register(t)
	child := env.child(t, acct, "Nara", "2026-06-19")
	otherChild := firstChild(t, env.Env, other)
	bunda := env.setupFamily(t, acct)
	ayah := env.trustSecond(t, acct, bunda, "ayah")
	otherDev := env.setupFamily(t, other)

	id := uuid.NewString()
	path := "/momen/records/" + id
	res := env.req(http.MethodPut, path, acct, bunda, recordBody(child, "moment", 0))
	require.Equal(t, http.StatusOK, res.Code, string(res.Body))
	assert.EqualValues(t, 1, res.Data()["version"])
	seq1 := res.Data()["change_seq"].(float64)
	assert.Greater(t, seq1, 0.0)

	// Ayah edits version 1; Bunda's stale base then conflicts with version 2.
	res = env.req(http.MethodPut, path, acct, ayah, recordBody(child, "moment", 1))
	require.Equal(t, http.StatusOK, res.Code, string(res.Body))
	assert.EqualValues(t, 2, res.Data()["version"])
	assert.Greater(t, res.Data()["change_seq"].(float64), seq1)

	stale := env.req(http.MethodPut, path, acct, bunda, recordBody(child, "moment", 1))
	assert.Equal(t, http.StatusConflict, stale.Code)
	body := stale.JSON()
	assert.Equal(t, "VERSION_CONFLICT", body["code"])
	server := body["server"].(map[string]interface{})
	assert.EqualValues(t, 2, server["version"])
	assert.NotEmpty(t, server["ciphertext"])

	// Not found cases.
	assert.Equal(t, http.StatusNotFound, env.req(http.MethodPut, "/momen/records/"+uuid.NewString(), acct, bunda, recordBody(child, "moment", 3)).Code)
	assert.Equal(t, http.StatusNotFound, env.req(http.MethodPut, "/momen/records/"+uuid.NewString(), acct, bunda, recordBody(otherChild, "moment", 0)).Code,
		"a child of another parent")
	assert.Contains(t, string(env.req(http.MethodPut, "/momen/records/"+uuid.NewString(), acct, bunda, recordBody(otherChild, "moment", 0)).Body), "CHILD_NOT_FOUND")
	assert.Equal(t, http.StatusNotFound, env.req(http.MethodPut, path, other, otherDev, recordBody(otherChild, "moment", 2)).Code,
		"another user's record id")
	// Validation.
	big := recordBody(child, "moment", 0)
	big["ciphertext"] = base64.StdEncoding.EncodeToString(make([]byte, 65537))
	r := env.req(http.MethodPut, "/momen/records/"+uuid.NewString(), acct, bunda, big)
	assert.Equal(t, http.StatusRequestEntityTooLarge, r.Code)
	assert.Contains(t, string(r.Body), "RECORD_TOO_LARGE")
	early := recordBody(child, "moment", 0)
	early["moment_date"] = "2026-06-18"
	assert.Equal(t, http.StatusUnprocessableEntity, env.req(http.MethodPut, "/momen/records/"+uuid.NewString(), acct, bunda, early).Code, "before birth")
	future := recordBody(child, "moment", 0)
	future["moment_date"] = "2026-11-22"
	assert.Equal(t, http.StatusUnprocessableEntity, env.req(http.MethodPut, "/momen/records/"+uuid.NewString(), acct, bunda, future).Code, "after today")
	wrongKey := recordBody(child, "moment", 0)
	wrongKey["key_version"] = 9
	assert.Equal(t, http.StatusUnprocessableEntity, env.req(http.MethodPut, "/momen/records/"+uuid.NewString(), acct, bunda, wrongKey).Code)
	bad := recordBody(child, "moment", 0)
	bad["nonce"] = b64(5)
	assert.Equal(t, http.StatusUnprocessableEntity, env.req(http.MethodPut, "/momen/records/"+uuid.NewString(), acct, bunda, bad).Code)

	// A second record, then pull both in order.
	id2 := uuid.NewString()
	require.Equal(t, http.StatusOK, env.req(http.MethodPut, "/momen/records/"+id2, acct, ayah, recordBody(child, "moment", 0)).Code)
	pull := env.req(http.MethodGet, "/momen/records?since=0", acct, bunda, nil)
	require.Equal(t, http.StatusOK, pull.Code, string(pull.Body))
	recs := pull.Data()["records"].([]interface{})
	require.Len(t, recs, 2)
	assert.Equal(t, id, recs[0].(map[string]interface{})["id"])
	assert.Equal(t, false, pull.Data()["has_more"])
	cursor := int64(pull.Data()["next_cursor"].(float64))
	assert.Empty(t, env.req(http.MethodGet, "/momen/records?since="+itoa(cursor), acct, bunda, nil).Data()["records"])
	// The other account sees nothing of it.
	assert.Empty(t, env.req(http.MethodGet, "/momen/records?since=0", other, otherDev, nil).Data()["records"])
	// Paging.
	page := env.req(http.MethodGet, "/momen/records?since=0&limit=1", acct, bunda, nil)
	assert.Equal(t, true, page.Data()["has_more"])
	assert.Len(t, page.Data()["records"], 1)

	// Delete: stale base conflicts, then a tombstone shows up in the pull.
	assert.Equal(t, http.StatusConflict, env.req(http.MethodDelete, path+"?base_version=1", acct, bunda, nil).Code)
	assert.Equal(t, http.StatusBadRequest, env.req(http.MethodDelete, path, acct, bunda, nil).Code)
	res = env.req(http.MethodDelete, path+"?base_version=2", acct, bunda, nil)
	require.Equal(t, http.StatusOK, res.Code, string(res.Body))
	assert.Equal(t, true, res.Data()["deleted"])
	assert.Equal(t, http.StatusOK, env.req(http.MethodDelete, path+"?base_version=2", acct, bunda, nil).Code, "idempotent")
	tomb := env.req(http.MethodGet, "/momen/records?since="+itoa(cursor), acct, ayah, nil)
	trecs := tomb.Data()["records"].([]interface{})
	require.Len(t, trecs, 1)
	assert.Equal(t, true, trecs[0].(map[string]interface{})["deleted"])
	assert.NotContains(t, trecs[0], "ciphertext")
	gone := env.req(http.MethodPut, path, acct, bunda, recordBody(child, "moment", 3))
	assert.Equal(t, http.StatusGone, gone.Code)
	assert.Contains(t, string(gone.Body), "RECORD_DELETED")

	// Purge after 30 days raises the watermark; an old cursor asks for a full resync.
	env.now = env.now.Add(31 * 24 * time.Hour)
	n, err := env.Reg.MomenRecordService.PurgeTombstones(env.now)
	require.NoError(t, err)
	assert.EqualValues(t, 1, n)
	full := env.req(http.MethodGet, "/momen/records?since="+itoa(cursor-1), acct, bunda, nil)
	require.Equal(t, http.StatusOK, full.Code, string(full.Body))
	assert.Equal(t, true, full.Data()["full_resync"])
	assert.Len(t, full.Data()["records"], 1, "live records only, from cursor 0")
	fresh := env.req(http.MethodGet, "/momen/records?since=0", acct, bunda, nil)
	assert.Equal(t, false, fresh.Data()["full_resync"])
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

func TestMomen_LetterLockHonoursLabelAndDate(t *testing.T) {
	env := newMomenEnv(t)
	acct := env.Register(t)
	child := env.child(t, acct, "Nara", "2026-06-19")
	bunda := env.setupFamily(t, acct)
	ayah := env.trustSecond(t, acct, bunda, "ayah")

	id := uuid.NewString()
	require.Equal(t, http.StatusOK, env.req(http.MethodPut, "/momen/records/"+id, acct, bunda, recordBody(child, "letter", 0)).Code)
	lock := map[string]interface{}{"open_on": "2026-11-20", "wrapped_key": b64(80), "key_version": 1}
	assert.Equal(t, http.StatusUnprocessableEntity, env.req(http.MethodPut, "/momen/letters/"+id+"/lock", acct, bunda,
		map[string]interface{}{"open_on": "2026-11-19", "wrapped_key": b64(80), "key_version": 1}).Code, "open date must be after today")
	require.Equal(t, http.StatusOK, env.req(http.MethodPut, "/momen/letters/"+id+"/lock", acct, bunda, lock).Code)
	assert.Equal(t, http.StatusForbidden, env.req(http.MethodPut, "/momen/letters/"+id+"/lock", acct, ayah, lock).Code, "only the writer changes it")
	// A moment record cannot be locked.
	mid := uuid.NewString()
	require.Equal(t, http.StatusOK, env.req(http.MethodPut, "/momen/records/"+mid, acct, bunda, recordBody(child, "moment", 0)).Code)
	assert.Equal(t, http.StatusNotFound, env.req(http.MethodPut, "/momen/letters/"+mid+"/lock", acct, bunda, lock).Code)

	// The envelope carries the date and writer even before decryption.
	pull := env.req(http.MethodGet, "/momen/records?since=0", acct, ayah, nil)
	var letter map[string]interface{}
	for _, r := range pull.Data()["records"].([]interface{}) {
		if r.(map[string]interface{})["id"] == id {
			letter = r.(map[string]interface{})
		}
	}
	require.NotNil(t, letter)
	assert.Equal(t, "2026-11-20", letter["open_on"])
	assert.Equal(t, "bunda", letter["writer_label"])

	writer := env.req(http.MethodGet, "/momen/letters/"+id+"/key", acct, bunda, nil)
	require.Equal(t, http.StatusOK, writer.Code, string(writer.Body))
	assert.Equal(t, false, writer.Data()["released"])

	sealed := env.req(http.MethodGet, "/momen/letters/"+id+"/key", acct, ayah, nil)
	assert.Equal(t, http.StatusLocked, sealed.Code)
	assert.Equal(t, "LETTER_SEALED", sealed.JSON()["code"])
	assert.Equal(t, "2026-11-20", sealed.JSON()["open_on"])

	env.now = time.Date(2026, 11, 20, 0, 5, 0, 0, momenWIB)
	opened := env.req(http.MethodGet, "/momen/letters/"+id+"/key", acct, ayah, nil)
	require.Equal(t, http.StatusOK, opened.Code, string(opened.Body))
	assert.NotEmpty(t, opened.Data()["wrapped_key"])
	assert.Equal(t, http.StatusNotFound, env.req(http.MethodGet, "/momen/letters/"+uuid.NewString()+"/key", acct, ayah, nil).Code)
}

func TestMomen_SettingsDriveLinkHeartbeatContentAndEvents(t *testing.T) {
	env := newMomenEnv(t)
	acct, other := env.Register(t), env.Register(t)
	child := firstChild(t, env.Env, acct)
	bunda := env.setupFamily(t, acct)
	otherDev := env.setupFamily(t, other)

	s := env.req(http.MethodGet, "/children/"+child+"/momen/settings", acct, bunda, nil)
	require.Equal(t, http.StatusOK, s.Code, string(s.Body))
	assert.Equal(t, true, s.Data()["reminders_on"])
	assert.Equal(t, true, s.Data()["public_check_on"])
	assert.Empty(t, s.Data()["hidden_events"])
	s = env.req(http.MethodPut, "/children/"+child+"/momen/settings", acct, bunda, map[string]interface{}{"reminders_on": false, "hidden_events": []string{"aqiqah"}})
	require.Equal(t, http.StatusOK, s.Code, string(s.Body))
	s = env.req(http.MethodGet, "/children/"+child+"/momen/settings", acct, bunda, nil)
	assert.Equal(t, false, s.Data()["reminders_on"])
	assert.Equal(t, true, s.Data()["public_check_on"], "missing fields keep their value")
	assert.Equal(t, []interface{}{"aqiqah"}, s.Data()["hidden_events"])
	assert.Equal(t, http.StatusUnprocessableEntity, env.req(http.MethodPut, "/children/"+child+"/momen/settings", acct, bunda,
		map[string]interface{}{"hidden_events": []string{"Bad Key"}}).Code)
	assert.Equal(t, http.StatusNotFound, env.req(http.MethodGet, "/children/"+child+"/momen/settings", other, otherDev, nil).Code)

	// Drive link.
	link := env.req(http.MethodGet, "/momen/drive-link", acct, bunda, nil)
	require.Equal(t, http.StatusOK, link.Code)
	assert.Nil(t, link.JSON()["data"])
	put := env.req(http.MethodPut, "/momen/drive-link", acct, bunda, map[string]interface{}{"folder_id": "1AbCdEfGhIjKlMn", "status": "connected"})
	require.Equal(t, http.StatusOK, put.Code, string(put.Body))
	assert.Equal(t, bunda.ID, put.Data()["owner_device_id"])
	assert.Equal(t, http.StatusUnprocessableEntity, env.req(http.MethodPut, "/momen/drive-link", acct, bunda, map[string]interface{}{"folder_id": "x"}).Code)
	assert.NotNil(t, env.req(http.MethodGet, "/momen/drive-link", acct, bunda, nil).JSON()["data"])

	// Heartbeat returns and clears a resync request.
	require.NoError(t, env.DB.Exec("UPDATE momen_devices SET resync_requested_at = now() WHERE id = ?", bunda.ID).Error)
	hb := env.req(http.MethodPost, "/momen/heartbeat", acct, bunda, map[string]interface{}{"result": "ok", "pending_uploads": 2, "drive_state": "connected"})
	require.Equal(t, http.StatusOK, hb.Code, string(hb.Body))
	assert.Equal(t, true, hb.Data()["resync_requested"])
	hb = env.req(http.MethodPost, "/momen/heartbeat", acct, bunda, map[string]interface{}{"result": "drive_quota", "pending_uploads": 3})
	assert.Equal(t, false, hb.Data()["resync_requested"])
	var dev models.MomenDevice
	require.NoError(t, env.DB.First(&dev, "id = ?", bunda.ID).Error)
	assert.Equal(t, 1, dev.SyncFailures)
	require.NotNil(t, dev.LastError)
	assert.Equal(t, "drive_quota", *dev.LastError)
	assert.Equal(t, http.StatusUnprocessableEntity, env.req(http.MethodPost, "/momen/heartbeat", acct, bunda, map[string]interface{}{"result": "boom"}).Code)

	// Content: live items only, ETag, 304.
	c := env.req(http.MethodGet, "/momen/content", acct, nil, nil)
	require.Equal(t, http.StatusOK, c.Code, string(c.Body))
	assert.Len(t, c.Data()["ideas"], 8)
	assert.Len(t, c.Data()["events"], 7, "the draft Baptis is not served")
	assert.Len(t, c.Data()["reminders"], 4)
	assert.Len(t, c.Data()["themes"], 6)
	maps, ok := c.Data()["map_themes"].([]interface{})
	require.True(t, ok, "map_themes")
	require.Len(t, maps, 8, "one landscape for every year of age")
	first := maps[0].(map[string]interface{})
	assert.EqualValues(t, 1, first["year"])
	assert.Equal(t, "#3F7A1F", first["ink"])
	assert.EqualValues(t, 262, first["label_y"])
	assert.Equal(t, "Langit malam", maps[7].(map[string]interface{})["name"])
	assert.Equal(t, "https://media.haloarunika.com/momen/map/year-1/scenery.svg", first["scenery_url"])
	months := map[string]interface{}{}
	for _, e := range c.Data()["events"].([]interface{}) {
		m := e.(map[string]interface{})
		months[m["key"].(string)] = m["month"]
	}
	assert.EqualValues(t, 7, months["tedhak_siten"])
	assert.EqualValues(t, 0, months["aqiqah"])
	assert.Nil(t, months["lain"])
	etag := c.Data()["etag"].(string)
	req := env.doWithHeaders(http.MethodGet, "/momen/content", acct.Token, nil, map[string]string{"If-None-Match": `"` + etag + `"`})
	assert.Equal(t, http.StatusNotModified, req.Code)
	assert.Empty(t, req.Body)
	assert.Equal(t, http.StatusOK, env.doWithHeaders(http.MethodGet, "/momen/content", acct.Token, nil, map[string]string{"If-None-Match": `"other"`}).Code)

	// Events: unknown prop rejected, the rest stored; nothing free-text.
	at := env.now.Add(-time.Hour).Format(time.RFC3339)
	ev := env.req(http.MethodPost, "/momen/events", acct, bunda, map[string]interface{}{"events": []map[string]interface{}{
		{"event": "card_shared", "props": map[string]interface{}{"dest": "instagram", "caption": "hi"}, "at": at},
		{"event": "moment_created", "props": map[string]interface{}{"src": "gallery"}, "at": at},
		{"event": "kabari_saya", "at": at},
		{"event": "login", "at": at},
		{"event": "kabari_saya", "at": env.now.Add(-45 * 24 * time.Hour).Format(time.RFC3339)},
	}})
	require.Equal(t, http.StatusOK, ev.Code, string(ev.Body))
	assert.EqualValues(t, 2, ev.Data()["accepted"])
	rej := ev.Data()["rejected"].([]interface{})
	require.Len(t, rej, 3)
	assert.Equal(t, "invalid_props", rej[0].(map[string]interface{})["reason"])
	assert.Equal(t, "invalid_event", rej[1].(map[string]interface{})["reason"])
	assert.Equal(t, "invalid_time", rej[2].(map[string]interface{})["reason"])
	assert.Equal(t, http.StatusBadRequest, env.req(http.MethodPost, "/momen/events", acct, bunda, map[string]interface{}{"events": []interface{}{}}).Code)
}

func setFlag(t *testing.T, env *momenEnv, on bool) {
	t.Helper()
	require.NoError(t, env.DB.Exec("UPDATE app_feature_flags SET is_enabled = ? WHERE key = 'momen_enabled'", on).Error)
}

func notificationCount(t *testing.T, env *momenEnv, user, typ string) int64 {
	t.Helper()
	var n int64
	require.NoError(t, env.DB.Model(&models.Notification{}).Where("user_id = ? AND type = ?", user, typ).Count(&n).Error)
	return n
}

func TestMomen_RemindersAreIdempotentAndGated(t *testing.T) {
	env := newMomenEnv(t)
	acct, quiet := env.Register(t), env.Register(t)
	child := env.child(t, acct, "Nara", "2026-06-19")
	env.child(t, quiet, "Dimas", "2026-06-19")
	bunda := env.setupFamily(t, acct) // quiet never uses Momen: no trusted device
	env.now = time.Date(2026, 11, 19, 9, 15, 0, 0, momenWIB)

	// Flag off: nothing is sent.
	sent, _, _, err := env.Reg.MomenReminderJob.RunOnce(env.now)
	require.NoError(t, err)
	assert.Zero(t, sent)
	assert.Zero(t, notificationCount(t, env, acct.ID, "momen_monthly"))

	setFlag(t, env, true)
	// Before 09.00 WIB nothing is sent either.
	early, _, _, err := env.Reg.MomenReminderJob.RunOnce(time.Date(2026, 11, 19, 8, 59, 0, 0, momenWIB))
	require.NoError(t, err)
	assert.Zero(t, early)

	sent, _, _, err = env.Reg.MomenReminderJob.RunOnce(env.now)
	require.NoError(t, err)
	assert.Equal(t, 1, sent)
	var n models.Notification
	require.NoError(t, env.DB.Where("user_id = ? AND type = ?", acct.ID, "momen_monthly").First(&n).Error)
	assert.Equal(t, "Nara genap 5 bulan hari ini!", n.Body)
	assert.Zero(t, notificationCount(t, env, quiet.ID, "momen_monthly"), "no trusted device, no reminder")
	var log models.MomenReminderLog
	require.NoError(t, env.DB.First(&log, "child_id = ?", child).Error)
	assert.Equal(t, "m5", log.PeriodKey)
	assert.Equal(t, "sent", log.Status)
	assert.NotNil(t, log.NotificationID)

	again, skipped, _, err := env.Reg.MomenReminderJob.RunOnce(env.now.Add(2 * time.Hour))
	require.NoError(t, err)
	assert.Zero(t, again)
	assert.Equal(t, 1, skipped)
	assert.EqualValues(t, 1, notificationCount(t, env, acct.ID, "momen_monthly"), "run twice, one notification")

	// Reminders off for the child: next month-day sends nothing.
	require.Equal(t, http.StatusOK, env.req(http.MethodPut, "/children/"+child+"/momen/settings", acct, bunda,
		map[string]interface{}{"reminders_on": false}).Code)
	next := time.Date(2026, 12, 19, 10, 0, 0, 0, momenWIB)
	off, _, _, err := env.Reg.MomenReminderJob.RunOnce(next)
	require.NoError(t, err)
	assert.Zero(t, off)

	// Live reminder copy wins over the built-in text.
	require.NoError(t, env.DB.Exec(`UPDATE momen_content SET payload = jsonb_set(payload, '{text}', '"Hore, {nama} sudah {n} bulan!"')
		WHERE type = 'reminder' AND payload->>'trigger' = 'monthly'`).Error)
	require.NoError(t, env.DB.Exec("UPDATE momen_child_settings SET reminders_on = true WHERE child_id = ?", child).Error)
	sent, _, _, err = env.Reg.MomenReminderJob.RunOnce(next)
	require.NoError(t, err)
	assert.Equal(t, 1, sent)
	var latest models.Notification
	require.NoError(t, env.DB.Where("user_id = ? AND type = ?", acct.ID, "momen_monthly").Order("created_at DESC").First(&latest).Error)
	assert.Equal(t, "Hore, Nara sudah 6 bulan!", latest.Body)
}

func TestMomen_LetterReleaseAndInactivityNudge(t *testing.T) {
	env := newMomenEnv(t)
	acct := env.Register(t)
	child := env.child(t, acct, "Nara", "2026-06-19")
	bunda := env.setupFamily(t, acct)
	setFlag(t, env, true)

	letter := uuid.NewString()
	require.Equal(t, http.StatusOK, env.req(http.MethodPut, "/momen/records/"+letter, acct, bunda, recordBody(child, "letter", 0)).Code)
	require.Equal(t, http.StatusOK, env.req(http.MethodPut, "/momen/letters/"+letter+"/lock", acct, bunda,
		map[string]interface{}{"open_on": "2026-11-25", "wrapped_key": b64(80), "key_version": 1}).Code)
	require.Equal(t, http.StatusOK, env.req(http.MethodPut, "/momen/records/"+uuid.NewString(), acct, bunda, recordBody(child, "moment", 0)).Code)

	// Day of release: one push, never twice.
	day := time.Date(2026, 11, 25, 9, 30, 0, 0, momenWIB)
	sent, _, _, err := env.Reg.MomenReminderJob.RunOnce(day)
	require.NoError(t, err)
	assert.Equal(t, 1, sent)
	var body string
	require.NoError(t, env.DB.Raw("SELECT body FROM notifications WHERE user_id = ? AND type = 'momen_letter_open'", acct.ID).Scan(&body).Error)
	assert.Equal(t, "Surat untuk Nara siap dibuka", body)
	var lock models.MomenLetterLock
	require.NoError(t, env.DB.First(&lock, "record_id = ?", letter).Error)
	assert.NotNil(t, lock.ReleasedAt)
	sent, _, _, err = env.Reg.MomenReminderJob.RunOnce(day.Add(time.Hour))
	require.NoError(t, err)
	assert.Zero(t, sent)
	assert.EqualValues(t, 1, notificationCount(t, env, acct.ID, "momen_letter_open"))

	// Inactivity: records written 19 Nov are 22 days old on 11 Dec. Sent once,
	// then capped for 21 days.
	later := time.Date(2026, 12, 11, 9, 30, 0, 0, momenWIB)
	sent, _, _, err = env.Reg.MomenReminderJob.RunOnce(later)
	require.NoError(t, err)
	assert.Equal(t, 1, sent)
	assert.EqualValues(t, 1, notificationCount(t, env, acct.ID, "momen_inactive"))
	// The record updated_at is real time, so make it old for the job.
	_, _, _, err = env.Reg.MomenReminderJob.RunOnce(later.Add(24 * time.Hour))
	require.NoError(t, err)
	assert.EqualValues(t, 1, notificationCount(t, env, acct.ID, "momen_inactive"), "cap_days applies")
}

func TestMomen_AdminContentUsageAndSupport(t *testing.T) {
	env := newMomenEnv(t)
	adminID, admin := adminSession(t, env.Env)
	acct := env.Register(t)
	child := env.child(t, acct, "Nara", "2026-06-19")
	bunda := env.setupFamily(t, acct)
	ayah := env.trustSecond(t, acct, bunda, "ayah")

	list := env.GET("/admin/momen/content?type=idea", admin)
	require.Equal(t, http.StatusOK, list.Code, string(list.Body))
	assert.Len(t, list.Data()["items"], 8)
	assert.EqualValues(t, 8, list.Data()["counts"].(map[string]interface{})["idea"])
	assert.EqualValues(t, 4, list.Data()["counts"].(map[string]interface{})["reminder"])
	assert.Len(t, env.GET("/admin/momen/content?q=tengkurap", admin).Data()["items"], 1)
	assert.Equal(t, http.StatusBadRequest, env.GET("/admin/momen/content?type=poster", admin).Code)

	idea := map[string]interface{}{"type": "idea", "sort": 90, "payload": map[string]interface{}{
		"min_months": 3, "max_months": 4, "text": "Pegang mainan pertama", "milestone_label": nil, "tag": "bebas"}}
	res := env.POST("/admin/momen/content", admin, idea)
	require.Equal(t, http.StatusCreated, res.Code, string(res.Body))
	assert.Equal(t, "draft", res.Data()["status"])
	itemID := int(res.Data()["id"].(float64))
	live := env.req(http.MethodGet, "/momen/content", acct, nil, nil)
	assert.Len(t, live.Data()["ideas"], 8, "a draft is not served")

	// Validation: unknown placeholder, fixed send hour, duplicate key.
	rem := map[string]interface{}{"type": "reminder", "payload": map[string]interface{}{
		"trigger": "monthly", "text": "Halo {alamat}", "min_months": 1, "max_months": 24, "cap_days": 28, "send_hour": 9}}
	res = env.POST("/admin/momen/content", admin, rem)
	assert.Equal(t, http.StatusUnprocessableEntity, res.Code)
	assert.Contains(t, string(res.Body), `"code":"VALIDATION_FAILED"`)
	assert.Contains(t, string(res.Body), `"field":"payload.text"`)
	dup := map[string]interface{}{"type": "theme", "payload": map[string]interface{}{
		"key": "krem", "name": "Krem 2", "bg": "#FFF8F1", "ink": "#231F1C", "accent": "#C8581A", "sticker_set": "angka", "tier": "free"}}
	res = env.POST("/admin/momen/content", admin, dup)
	assert.Equal(t, http.StatusUnprocessableEntity, res.Code)
	assert.Contains(t, string(res.Body), `payload.key`)

	// Publish needs the publisher role.
	require.NoError(t, env.DB.Model(&models.AdminUser{}).Where("id = ?", adminID).Update("role", models.AdminRoleEditor).Error)
	res = env.POST("/admin/momen/content/"+itoa(int64(itemID))+"/publish", admin, nil)
	assert.Equal(t, http.StatusForbidden, res.Code)
	assert.Contains(t, string(res.Body), "PUBLISHER_REQUIRED")
	assert.Equal(t, http.StatusForbidden, env.POST("/admin/momen/content/"+itoa(int64(itemID))+"/deactivate", admin, nil).Code)
	require.NoError(t, env.DB.Model(&models.AdminUser{}).Where("id = ?", adminID).Update("role", models.AdminRolePublisher).Error)
	res = env.POST("/admin/momen/content/"+itoa(int64(itemID))+"/publish", admin, nil)
	require.Equal(t, http.StatusOK, res.Code, string(res.Body))
	assert.Equal(t, "live", res.Data()["status"])
	assert.Len(t, env.req(http.MethodGet, "/momen/content", acct, nil, nil).Data()["ideas"], 9, "cache is invalidated on publish")

	// An editor editing a live item sends it back to draft.
	require.NoError(t, env.DB.Model(&models.AdminUser{}).Where("id = ?", adminID).Update("role", models.AdminRoleEditor).Error)
	idea["payload"].(map[string]interface{})["text"] = "Pegang mainan pertama kali"
	res = env.PUT("/admin/momen/content/"+itoa(int64(itemID)), admin, idea)
	require.Equal(t, http.StatusOK, res.Code, string(res.Body))
	assert.Equal(t, "draft", res.Data()["status"])
	require.NoError(t, env.DB.Model(&models.AdminUser{}).Where("id = ?", adminID).Update("role", models.AdminRolePublisher).Error)
	assert.Equal(t, http.StatusOK, env.POST("/admin/momen/content/"+itoa(int64(itemID))+"/deactivate", admin, nil).Code)
	assert.Equal(t, http.StatusNotFound, env.POST("/admin/momen/content/99999/publish", admin, nil).Code)

	// Only one live landscape per year of age.
	clash := map[string]interface{}{"type": "map_theme", "payload": map[string]interface{}{"year": 1, "name": "Pantai", "landmark_label": "Ulang tahun ke-1",
		"sky": "#CFEAF7", "path": "#F6E6C8", "path_edge": "#E9D3AE", "path_done": "#F3C99A", "ink": "#3F7A1F", "chip": "#FFFFFF", "label_y": 262,
		"scenery_url": "https://media.example.com/s.svg", "cloud_url": "https://media.example.com/c.svg", "butterfly_url": "https://media.example.com/b.svg",
		"balloons_url": "https://media.example.com/n.svg", "landmark_url": "https://media.example.com/l.svg"}}
	draft := env.POST("/admin/momen/content", admin, clash)
	require.Equal(t, http.StatusCreated, draft.Code, string(draft.Body))
	clashID := int64(draft.Data()["id"].(float64))
	assert.Equal(t, http.StatusUnprocessableEntity, env.POST("/admin/momen/content/"+itoa(clashID)+"/publish", admin, nil).Code)
	var audits int64
	require.NoError(t, env.DB.Model(&models.AdminAuditLog{}).Where("action LIKE 'momen_content.%'").Count(&audits).Error)
	assert.GreaterOrEqual(t, audits, int64(4))

	// Usage counts.
	require.Equal(t, http.StatusOK, env.req(http.MethodPut, "/momen/records/"+uuid.NewString(), acct, bunda, recordBody(child, "moment", 0)).Code)
	gallery := recordBody(child, "moment", 0)
	gallery["source"] = "gallery"
	require.Equal(t, http.StatusOK, env.req(http.MethodPut, "/momen/records/"+uuid.NewString(), acct, ayah, gallery).Code)
	require.Equal(t, http.StatusOK, env.req(http.MethodPut, "/momen/drive-link", acct, bunda, map[string]interface{}{"folder_id": "1AbCdEfGhIjKlMn"}).Code)
	at := time.Now().Add(-time.Minute).Format(time.RFC3339)
	env.now = time.Now()
	require.Equal(t, http.StatusOK, env.req(http.MethodPost, "/momen/events", acct, bunda, map[string]interface{}{"events": []map[string]interface{}{
		{"event": "monthly_photo", "props": map[string]interface{}{"on_time": true}, "at": at},
		{"event": "monthly_photo", "props": map[string]interface{}{"on_time": false}, "at": at},
		{"event": "card_shared", "props": map[string]interface{}{"dest": "whatsapp", "shape": "sq", "theme": "krem"}, "at": at},
		{"event": "card_shared", "props": map[string]interface{}{"dest": "gallery", "shape": "sq", "theme": "krem"}, "at": at},
		{"event": "kabari_saya", "at": at},
	}}).Code)
	usage := env.GET("/admin/momen/usage?days=30", admin)
	require.Equal(t, http.StatusOK, usage.Code, string(usage.Body))
	d := usage.Data()
	assert.EqualValues(t, 30, d["days"])
	assert.EqualValues(t, 1, d["active_accounts"])
	assert.EqualValues(t, 2, d["moments_per_account_month"])
	assert.EqualValues(t, 50, d["monthly_on_time_pct"])
	assert.EqualValues(t, 1, d["drive_connected"])
	assert.EqualValues(t, 1, d["cards_shared"])
	assert.EqualValues(t, 1, d["kabari_saya"])
	sources := d["sources"].([]interface{})
	require.Len(t, sources, 7)
	assert.EqualValues(t, 50, sources[0].(map[string]interface{})["pct"])
	assert.NotContains(t, string(usage.Body), child)
	assert.Equal(t, http.StatusBadRequest, env.GET("/admin/momen/usage?days=14", admin).Code)
	assert.Equal(t, http.StatusOK, env.GET("/admin/momen/usage?days=7", admin).Code)

	// Support view: counts and statuses, no names or ids of children.
	state := env.GET("/admin/users/"+acct.ID+"/momen-state", admin)
	require.Equal(t, http.StatusOK, state.Code, string(state.Body))
	assert.Equal(t, true, state.Data()["uses_momen"])
	assert.Len(t, state.Data()["devices"], 2)
	assert.Equal(t, "connected", state.Data()["drive"].(map[string]interface{})["status"])
	assert.Equal(t, "bunda", state.Data()["drive"].(map[string]interface{})["owner_label"])
	kids := state.Data()["children"].([]interface{})
	require.Len(t, kids, 1)
	assert.EqualValues(t, 2, kids[0].(map[string]interface{})["moments"])
	assert.NotContains(t, string(state.Body), "Nara")
	assert.NotContains(t, string(state.Body), child)
	assert.Equal(t, http.StatusNotFound, env.GET("/admin/users/"+uuid.NewString()+"/momen-state", admin).Code)
	fresh := env.Register(t)
	assert.Equal(t, false, env.GET("/admin/users/"+fresh.ID+"/momen-state", admin).Data()["uses_momen"])

	// Resync reaches the device's next heartbeat and is audited.
	res = env.POST("/admin/users/"+acct.ID+"/momen/resync", admin, map[string]interface{}{"device_id": ayah.ID})
	require.Equal(t, http.StatusOK, res.Code, string(res.Body))
	assert.Equal(t, http.StatusNotFound, env.POST("/admin/users/"+fresh.ID+"/momen/resync", admin, map[string]interface{}{"device_id": ayah.ID}).Code)
	hb := env.req(http.MethodPost, "/momen/heartbeat", acct, ayah, map[string]interface{}{"result": "ok"})
	assert.Equal(t, true, hb.Data()["resync_requested"])
	var resyncAudits int64
	require.NoError(t, env.DB.Model(&models.AdminAuditLog{}).Where("action = 'momen.resync'").Count(&resyncAudits).Error)
	assert.EqualValues(t, 1, resyncAudits)

	// Drive guide: once per 24 hours.
	res = env.POST("/admin/users/"+acct.ID+"/momen/drive-guide", admin, nil)
	require.Equal(t, http.StatusOK, res.Code, string(res.Body))
	res = env.POST("/admin/users/"+acct.ID+"/momen/drive-guide", admin, nil)
	assert.Equal(t, http.StatusConflict, res.Code)
	assert.Contains(t, string(res.Body), "ALREADY_SENT")
	assert.EqualValues(t, 1, notificationCount(t, env, acct.ID, "momen_drive_guide"))
}

func TestMomen_AccountDeletionRemovesEverything(t *testing.T) {
	env := newMomenEnv(t)
	acct := env.Register(t)
	child := env.child(t, acct, "Nara", "2026-06-19")
	bunda := env.setupFamily(t, acct)
	letter := uuid.NewString()
	require.Equal(t, http.StatusOK, env.req(http.MethodPut, "/momen/records/"+letter, acct, bunda, recordBody(child, "letter", 0)).Code)
	require.Equal(t, http.StatusOK, env.req(http.MethodPut, "/momen/letters/"+letter+"/lock", acct, bunda,
		map[string]interface{}{"open_on": "2026-12-25", "wrapped_key": b64(80), "key_version": 1}).Code)
	require.Equal(t, http.StatusOK, env.req(http.MethodPut, "/momen/recovery", acct, bunda, map[string]interface{}{"key_version": 1, "wrapped_key": b64(72)}).Code)
	require.Equal(t, http.StatusOK, env.req(http.MethodPut, "/momen/drive-link", acct, bunda, map[string]interface{}{"folder_id": "1AbCdEfGhIjKlMn"}).Code)
	require.Equal(t, http.StatusOK, env.req(http.MethodPut, "/children/"+child+"/momen/settings", acct, bunda, map[string]interface{}{"reminders_on": false}).Code)
	require.Equal(t, http.StatusOK, env.req(http.MethodPost, "/momen/events", acct, bunda, map[string]interface{}{"events": []map[string]interface{}{
		{"event": "kabari_saya", "at": env.now.Add(-time.Minute).Format(time.RFC3339)}}}).Code)
	require.NoError(t, env.DB.Exec(`INSERT INTO momen_reminder_log (child_id, user_id, trigger, period_key, status) VALUES (?, ?, 'monthly', 'm5', 'sent')`, child, acct.ID).Error)

	require.NoError(t, services.NewAccountDeletionService(env.DB).DeleteAccount(uuid.MustParse(acct.ID)))
	for _, table := range []string{"momen_devices", "momen_family_keys", "momen_recovery_keys", "momen_records", "momen_letter_locks",
		"momen_drive_links", "momen_child_settings", "momen_events", "momen_reminder_log"} {
		var n int64
		require.NoError(t, env.DB.Table(table).Count(&n).Error)
		assert.Zero(t, n, table)
	}
	var content int64
	require.NoError(t, env.DB.Table("momen_content").Count(&content).Error)
	assert.EqualValues(t, 34, content, "bundled content stays")
}
