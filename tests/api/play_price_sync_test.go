package api_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"arunika_backend/models"
	"arunika_backend/tests/fixtures"
)

func enablePlayPriceSync(t *testing.T, env *Env) {
	t.Helper()
	require.NoError(t, env.DB.Exec(`UPDATE app_feature_flags SET is_enabled = TRUE WHERE key = 'play_price_sync'`).Error)
}

func productState(t *testing.T, env *Env, id string) models.Product {
	t.Helper()
	var p models.Product
	require.NoError(t, env.DB.First(&p, "id = ?", id).Error)
	return p
}

func waitForStatus(t *testing.T, env *Env, id, status string) models.Product {
	t.Helper()
	require.Eventually(t, func() bool { return productState(t, env, id).PlaySyncStatus == status },
		5*time.Second, 20*time.Millisecond, "never became %s", status)
	return productState(t, env, id)
}

func TestPlayPriceSync_SavingAPricePushesIt(t *testing.T) {
	t.Parallel()
	env := NewAPIEnv(t)
	enablePlayPriceSync(t, env)
	_, admin := adminSession(t, env)
	id := fixtures.NewProduct(t, env.DB).ID.String()

	res := env.PUT("/admin/products/"+id, admin, map[string]interface{}{"price_idr": 15000, "play_product_id": "sync_ok"})
	require.Equal(t, http.StatusOK, res.Code, string(res.Body))

	// At 11% no pre-tax price gives exactly Rp 15.000: Google charges 14999
	// for 13513 and 15001 for 13514. The lower one is pushed.
	p := waitForStatus(t, env, id, models.PlaySyncSynced)
	require.NotNil(t, p.PlayPriceGrossIdr)
	assert.Equal(t, int64(14999), *p.PlayPriceGrossIdr)
	assert.Equal(t, int64(13513), *p.PlayPriceNetIdr)
	net, writes := fakePlay.PlayPrice("sync_ok")
	assert.Equal(t, int64(13513), net)
	assert.Equal(t, 1, writes)
}

func TestPlayPriceSync_PlayErrorKeepsThePrice_ThenRetrySucceeds(t *testing.T) {
	t.Parallel()
	env := NewAPIEnv(t)
	enablePlayPriceSync(t, env)
	_, admin := adminSession(t, env)
	id := fixtures.NewProduct(t, env.DB).ID.String()
	fakePlay.RefusePriceWrite("sync_denied", http.StatusForbidden)

	res := env.PUT("/admin/products/"+id, admin, map[string]interface{}{"price_idr": 15000, "play_product_id": "sync_denied"})
	require.Equal(t, http.StatusOK, res.Code, string(res.Body))
	p := waitForStatus(t, env, id, models.PlaySyncFailed)
	assert.Equal(t, int64(15000), p.PriceIdr)
	require.NotNil(t, p.PlaySyncError)
	assert.Contains(t, *p.PlaySyncError, "permission")

	fakePlay.RefusePriceWrite("sync_denied", 0)
	retry := env.POST("/admin/products/"+id+"/play-sync", admin, nil)
	require.Equal(t, http.StatusOK, retry.Code, string(retry.Body))
	assert.Equal(t, models.PlaySyncSynced, retry.Data()["play_sync_status"])
}

func TestPlayPriceSync_FlagOffWritesNothing(t *testing.T) {
	t.Parallel()
	env := NewAPIEnv(t)
	_, admin := adminSession(t, env)
	id := fixtures.NewProduct(t, env.DB).ID.String()

	res := env.PUT("/admin/products/"+id, admin, map[string]interface{}{"price_idr": 15000, "play_product_id": "sync_off"})
	require.Equal(t, http.StatusOK, res.Code, string(res.Body))
	assert.Equal(t, models.PlaySyncPending, productState(t, env, id).PlaySyncStatus)

	retry := env.POST("/admin/products/"+id+"/play-sync", admin, nil)
	assert.Equal(t, http.StatusConflict, retry.Code, string(retry.Body))
	_, writes := fakePlay.PlayPrice("sync_off")
	assert.Zero(t, writes)
}

func TestPlayPriceSync_RateComesFromTheSetting(t *testing.T) {
	// Not parallel: it changes the environment the server reads.
	t.Setenv("PLAY_ID_PPN_PERCENT", "12")
	env := NewAPIEnv(t)
	enablePlayPriceSync(t, env)
	_, admin := adminSession(t, env)
	id := fixtures.NewProduct(t, env.DB).ID.String()

	res := env.PUT("/admin/products/"+id, admin, map[string]interface{}{"price_idr": 10000, "play_product_id": "sync_rate"})
	require.Equal(t, http.StatusOK, res.Code, string(res.Body))
	p := waitForStatus(t, env, id, models.PlaySyncSynced)
	assert.Equal(t, int64(8929), *p.PlayPriceNetIdr)
	assert.Equal(t, int64(10000), *p.PlayPriceGrossIdr)
}

func TestPlayPriceSync_RetryUnmappedIs400(t *testing.T) {
	t.Parallel()
	env := NewAPIEnv(t)
	enablePlayPriceSync(t, env)
	_, admin := adminSession(t, env)
	id := fixtures.NewProduct(t, env.DB).ID.String()

	res := env.POST("/admin/products/"+id+"/play-sync", admin, nil)
	assert.Equal(t, http.StatusBadRequest, res.Code, string(res.Body))
}

func TestPlayPriceSync_CheckMarksDriftWithoutWriting(t *testing.T) {
	t.Parallel()
	env := NewAPIEnv(t)
	_, admin := adminSession(t, env)
	product := fixtures.NewProduct(t, env.DB, fixtures.WithPlayProductID("sync_drift"))
	id := product.ID.String()
	require.NoError(t, env.DB.Exec(`UPDATE products SET price_idr = 15000 WHERE id = ?`, id).Error)
	fakePlay.SetPlayPrice("sync_drift", 15000) // Play adds tax on top

	res := env.GET("/admin/play-sync/check", admin)
	require.Equal(t, http.StatusOK, res.Code, string(res.Body))

	p := productState(t, env, id)
	assert.Equal(t, models.PlaySyncMismatch, p.PlaySyncStatus)
	require.NotNil(t, p.PlayPriceGrossIdr)
	assert.Equal(t, int64(16650), *p.PlayPriceGrossIdr)
	_, writes := fakePlay.PlayPrice("sync_drift")
	assert.Zero(t, writes)
}

func TestPlayPriceSync_ContentPackageIsPushed_PublicListHidesSyncDetails(t *testing.T) {
	t.Parallel()
	env := NewAPIEnv(t)
	enablePlayPriceSync(t, env)
	_, admin := adminSession(t, env)

	res := env.POST("/admin/premium/packs", admin, map[string]interface{}{
		"name": "Paket Sync", "subtitle": "s", "price_idr": 79000, "type": "content", "play_product_id": "sync_pack",
	})
	require.Less(t, res.Code, 300, string(res.Body))

	require.Eventually(t, func() bool {
		var status string
		env.DB.Raw(`SELECT play_sync_status FROM premium_packages WHERE play_product_id = 'sync_pack'`).Scan(&status)
		return status == models.PlaySyncSynced
	}, 5*time.Second, 20*time.Millisecond)

	// The new package is created hidden or shown depending on is_active.
	require.NoError(t, env.DB.Exec(`UPDATE premium_packages SET is_active = TRUE WHERE play_product_id = 'sync_pack'`).Error)
	public := env.GET("/premium/packs", "")
	require.Equal(t, http.StatusOK, public.Code)
	assert.Contains(t, string(public.Body), `"play_price_gross_idr":79000`)
	assert.NotContains(t, string(public.Body), "play_sync_status")
	assert.NotContains(t, string(public.Body), "play_price_net_idr")
}
