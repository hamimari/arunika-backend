package middlewares

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func jwksServer(t *testing.T, status int) (*httptest.Server, *rsa.PrivateKey, *atomic.Int32) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	hits := &atomic.Int32{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		if status != http.StatusOK {
			w.WriteHeader(status)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]interface{}{"keys": []map[string]string{{
			"kid": "k1", "kty": "RSA",
			"n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()),
			"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes()),
		}}})
	}))
	t.Cleanup(srv.Close)
	return srv, key, hits
}

func TestGoogleKeySource_FetchesAndCaches(t *testing.T) {
	srv, key, hits := jwksServer(t, http.StatusOK)
	src := &GoogleKeySource{URL: srv.URL, Client: &http.Client{Timeout: 5 * time.Second}}

	got, err := src.Key(context.Background(), "k1")
	require.NoError(t, err)
	assert.Equal(t, key.N, got.N)

	_, err = src.Key(context.Background(), "k1")
	require.NoError(t, err)
	assert.EqualValues(t, 1, hits.Load(), "keys are cached")

	_, err = src.Key(context.Background(), "unknown")
	assert.Error(t, err)
}

func TestGoogleKeySource_FetchFailure(t *testing.T) {
	srv, _, _ := jwksServer(t, http.StatusInternalServerError)
	src := &GoogleKeySource{URL: srv.URL, Client: &http.Client{Timeout: 5 * time.Second}}

	_, err := src.Key(context.Background(), "k1")
	assert.Error(t, err)
}
