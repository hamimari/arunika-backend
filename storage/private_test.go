package storage

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLocalPrivate_PutGetDelete(t *testing.T) {
	ctx := context.Background()
	store := &LocalPrivate{Dir: t.TempDir()}
	require.NoError(t, store.Put(ctx, "pp/voice/a/b.aac", "audio/aac", []byte("x")))
	data, err := store.Get(ctx, "pp/voice/a/b.aac")
	require.NoError(t, err)
	assert.Equal(t, []byte("x"), data)
	require.NoError(t, store.Delete(ctx, "pp/voice/a/b.aac"))
	require.NoError(t, store.Delete(ctx, "pp/voice/a/b.aac"), "deleting twice is fine")
	_, err = store.Get(ctx, "pp/voice/a/b.aac")
	assert.ErrorIs(t, err, ErrObjectNotFound)
}

func TestLocalPrivate_RejectsTraversal(t *testing.T) {
	ctx := context.Background()
	store := &LocalPrivate{Dir: t.TempDir()}
	for _, key := range []string{"", "../x", "a/../../x", "/etc/passwd", `\x`, `a\b`, "a\x00b"} {
		assert.ErrorIs(t, store.Put(ctx, key, "", nil), ErrBadKey, key)
		_, err := store.Get(ctx, key)
		assert.ErrorIs(t, err, ErrBadKey, key)
		assert.ErrorIs(t, store.Delete(ctx, key), ErrBadKey, key)
	}
}

func TestLocal_Get(t *testing.T) {
	store := &Local{Dir: t.TempDir()}
	require.NoError(t, store.Put(context.Background(), "pp/svg/a.svg", "image/svg+xml", []byte("<svg/>")))
	data, err := store.Get(context.Background(), "pp/svg/a.svg")
	require.NoError(t, err)
	assert.Equal(t, "<svg/>", string(data))
}

func TestPrivateConfig_Matrix(t *testing.T) {
	r2 := PrivateConfig{Driver: DriverR2, S3Endpoint: "https://e", S3Bucket: "private", S3AccessKey: "k",
		S3SecretKey: "s", PublicBucket: "public", Production: true}
	require.NoError(t, r2.Validate())
	same := r2
	same.S3Bucket = "public"
	assert.ErrorContains(t, same.Validate(), "differ")
	missing := r2
	missing.S3Bucket = ""
	assert.ErrorContains(t, missing.Validate(), "MEDIA_PRIVATE_S3_BUCKET")
	assert.ErrorContains(t, PrivateConfig{Driver: DriverLocal, LocalDir: "/x", Production: true}.Validate(), "production")
	assert.ErrorContains(t, PrivateConfig{Driver: DriverLocal}.Validate(), "MEDIA_PRIVATE_LOCAL_DIR")
	assert.ErrorContains(t, PrivateConfig{Driver: "ftp"}.Validate(), "unknown")
	dir := t.TempDir()
	assert.ErrorContains(t, PrivateConfig{Driver: DriverLocal, LocalDir: filepath.Join(dir, "p"), PublicDir: dir}.Validate(), "outside")
	assert.ErrorContains(t, PrivateConfig{Driver: DriverLocal, LocalDir: dir, PublicDir: dir}.Validate(), "outside")
	assert.NoError(t, PrivateConfig{Driver: DriverLocal, LocalDir: dir + "-private", PublicDir: dir}.Validate())

	_, err := NewPrivate(same)
	assert.Error(t, err)
	assert.Panics(t, func() { MustNewPrivate(same) })
	assert.IsType(t, &LocalPrivate{}, MustNewPrivate(PrivateConfig{Driver: DriverLocal, LocalDir: dir}))
}

func TestPrivateConfigFromEnv(t *testing.T) {
	for _, k := range []string{"MEDIA_DRIVER", "MEDIA_LOCAL_DIR", "MEDIA_PRIVATE_DRIVER", "MEDIA_PRIVATE_LOCAL_DIR",
		"MEDIA_PRIVATE_S3_ENDPOINT", "MEDIA_PRIVATE_S3_BUCKET", "MEDIA_PRIVATE_S3_ACCESS_KEY_ID",
		"MEDIA_PRIVATE_S3_SECRET_ACCESS_KEY", "APP_ENV"} {
		t.Setenv(k, "")
	}
	c := PrivateConfigFromEnv()
	assert.Equal(t, DriverLocal, c.Driver)
	assert.Equal(t, "private", filepath.Base(c.LocalDir))
	require.NoError(t, c.Validate())

	t.Setenv("MEDIA_PRIVATE_DRIVER", "r2")
	t.Setenv("MEDIA_PRIVATE_S3_BUCKET", "voices")
	t.Setenv("MEDIA_S3_ENDPOINT", "https://shared")
	t.Setenv("MEDIA_S3_ACCESS_KEY_ID", "id")
	t.Setenv("MEDIA_S3_SECRET_ACCESS_KEY", "secret")
	c = PrivateConfigFromEnv()
	assert.Equal(t, "https://shared", c.S3Endpoint)
	assert.Equal(t, "id", c.S3AccessKey)
	require.NoError(t, c.Validate())
}

func TestR2Private_SendsPrivateCacheControl(t *testing.T) {
	var cache string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPut:
			cache = r.Header.Get("Cache-Control")
			_, _ = io.Copy(io.Discard, r.Body)
		case http.MethodGet:
			if filepath.Base(r.URL.Path) == "gone" {
				w.Header().Set("Content-Type", "application/xml")
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`<Error><Code>NoSuchKey</Code></Error>`))
				return
			}
			_, _ = w.Write([]byte("voice"))
		case http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer srv.Close()
	store, err := NewPrivate(PrivateConfig{Driver: DriverR2, S3Endpoint: srv.URL, S3Bucket: "b", S3AccessKey: "k", S3SecretKey: "s"})
	require.NoError(t, err)
	ctx := context.Background()
	require.NoError(t, store.Put(ctx, "pp/voice/x", "audio/aac", []byte("voice")))
	assert.Equal(t, "private, no-store", cache)
	data, err := store.Get(ctx, "pp/voice/x")
	require.NoError(t, err)
	assert.Equal(t, "voice", string(data))
	_, err = store.Get(ctx, "pp/voice/gone")
	assert.ErrorIs(t, err, ErrObjectNotFound)
	require.NoError(t, store.Delete(ctx, "pp/voice/x"))
	for _, err := range []error{store.Put(ctx, "../x", "", nil), store.Delete(ctx, "../x")} {
		assert.ErrorIs(t, err, ErrBadKey)
	}
	_, err = store.Get(ctx, "../x")
	assert.ErrorIs(t, err, ErrBadKey)

	public, err := New(Config{Driver: DriverR2, S3Endpoint: srv.URL, S3Bucket: "p", S3AccessKey: "k", S3SecretKey: "s",
		PublicBaseURL: "https://media.example.com/"})
	require.NoError(t, err)
	data, err = public.(Reader).Get(ctx, "pp/svg/a.svg")
	require.NoError(t, err)
	assert.Equal(t, "voice", string(data))
}
