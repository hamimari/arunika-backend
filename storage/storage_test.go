package storage

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func r2Config() Config {
	return Config{
		Driver: DriverR2, PublicBaseURL: "https://media.haloarunika.com/",
		S3Endpoint: "https://acc.r2.cloudflarestorage.com", S3Bucket: "media",
		S3AccessKey: "k", S3SecretKey: "s", Production: true,
	}
}

func TestValidate(t *testing.T) {
	assert.NoError(t, r2Config().Validate())

	local := Config{Driver: DriverLocal, PublicBaseURL: "http://localhost:8080/media/"}
	assert.NoError(t, local.Validate())
	local.Production = true
	assert.Error(t, local.Validate(), "local driver is refused in production")

	blocked := r2Config()
	blocked.PublicBaseURL = "https://pub-123.r2.dev/"
	assert.Error(t, blocked.Validate(), "r2.dev is blocked in Indonesia")

	missing := r2Config()
	missing.S3Bucket = ""
	assert.Error(t, missing.Validate())

	assert.NoError(t, Config{Driver: DriverLocal, PublicBaseURL: "/media/"}.Validate())

	relative := r2Config()
	relative.PublicBaseURL = "/media/"
	assert.Error(t, relative.Validate())

	assert.Error(t, Config{Driver: "ftp", PublicBaseURL: "http://x/"}.Validate())
}

func TestConfigFromEnvDefaultsToLocal(t *testing.T) {
	for _, k := range []string{"MEDIA_DRIVER", "MEDIA_PUBLIC_BASE_URL", "MEDIA_LOCAL_DIR", "APP_ENV"} {
		t.Setenv(k, "")
	}
	c := ConfigFromEnv()
	assert.Equal(t, DriverLocal, c.Driver)
	assert.Equal(t, "/media/", c.PublicBaseURL, "relative, resolved by each client against its API host")
	assert.NoError(t, c.Validate())

	t.Setenv("MEDIA_PUBLIC_BASE_URL", "https://media.example.com")
	assert.Equal(t, "https://media.example.com/", ConfigFromEnv().PublicBaseURL, "a trailing slash is added")
}

func TestLocalPutAndURL(t *testing.T) {
	dir := t.TempDir()
	s, err := New(Config{Driver: DriverLocal, LocalDir: dir, PublicBaseURL: "http://localhost/media/"})
	require.NoError(t, err)
	require.NoError(t, s.Put(context.Background(), "huruf/abc.png", "image/png", []byte("x")))
	got, err := os.ReadFile(filepath.Join(dir, "huruf", "abc.png"))
	require.NoError(t, err)
	assert.Equal(t, "x", string(got))
	assert.Equal(t, "http://localhost/media/huruf/abc.png", s.URL("huruf/abc.png"))
}

func TestMustNewPanicsOnBadConfig(t *testing.T) {
	assert.Panics(t, func() { MustNew(Config{Driver: "ftp"}) })
	r2 := MustNew(r2Config())
	assert.Equal(t, "https://media.haloarunika.com/huruf/x.png", r2.URL("huruf/x.png"))
}

func TestDefaultLocalDirWithoutHome(t *testing.T) {
	t.Setenv("HOME", "")
	assert.Equal(t, filepath.Join(os.TempDir(), "arunika-media"), defaultLocalDir())
}

func TestLocalPutFailsWhenDirectoryCannotBeCreated(t *testing.T) {
	file := filepath.Join(t.TempDir(), "not-a-dir")
	require.NoError(t, os.WriteFile(file, []byte("x"), 0o600))

	l := &Local{Dir: file}
	assert.Error(t, l.Put(context.Background(), "huruf/abc.png", "image/png", []byte("x")))
}

func TestR2PutUploadsImmutableObject(t *testing.T) {
	var method, path, contentType, cacheControl string
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		method, path = r.Method, r.URL.Path
		contentType, cacheControl = r.Header.Get("Content-Type"), r.Header.Get("Cache-Control")
	}))
	defer srv.Close()

	c := r2Config()
	c.S3Endpoint = srv.URL
	s, err := New(c)
	require.NoError(t, err)
	require.NoError(t, s.Put(context.Background(), "huruf/abc.png", "image/png", []byte("x")))

	assert.Equal(t, http.MethodPut, method)
	assert.Equal(t, "/media/huruf/abc.png", path)
	assert.Equal(t, "image/png", contentType)
	assert.Equal(t, "public, max-age=31536000, immutable", cacheControl)
}

func TestLocalObjectStore(t *testing.T) {
	ctx := context.Background()
	l := &Local{Dir: t.TempDir(), BaseURL: "/media/"}

	require.NoError(t, l.Put(ctx, "nature/tmp/a.jpg", "image/jpeg", []byte("abc")))
	got, err := l.Get(ctx, "nature/tmp/a.jpg")
	require.NoError(t, err)
	assert.Equal(t, "abc", string(got))

	require.NoError(t, l.Copy(ctx, "nature/tmp/a.jpg", "nature/keep/a.jpg"))
	got, err = l.Get(ctx, "nature/keep/a.jpg")
	require.NoError(t, err)
	assert.Equal(t, "abc", string(got))

	require.NoError(t, l.Delete(ctx, "nature/tmp/a.jpg"))
	_, err = l.Get(ctx, "nature/tmp/a.jpg")
	assert.ErrorIs(t, err, os.ErrNotExist)
	assert.NoError(t, l.Delete(ctx, "nature/tmp/a.jpg"), "deleting a missing object is fine")

	_, err = l.PresignPut(ctx, "nature/tmp/a.jpg", "image/jpeg", time.Minute)
	assert.ErrorIs(t, err, ErrPresignUnsupported)
}

func TestLocalRejectsKeysThatEscapeTheRoot(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	l := &Local{Dir: filepath.Join(dir, "media"), BaseURL: "/media/"}
	for _, key := range []string{"../x.jpg", "a/../../x.jpg", "/etc/passwd", "a//b", "", ".", `a\b`} {
		assert.ErrorIs(t, l.Put(ctx, key, "", []byte("x")), ErrInvalidKey, key)
		_, err := l.Get(ctx, key)
		assert.ErrorIs(t, err, ErrInvalidKey, key)
		assert.ErrorIs(t, l.Delete(ctx, key), ErrInvalidKey, key)
	}
	_, err := os.Stat(filepath.Join(dir, "x.jpg"))
	assert.True(t, os.IsNotExist(err))
}

func TestLocalGetRefusesHugeObjects(t *testing.T) {
	ctx := context.Background()
	l := &Local{Dir: t.TempDir(), BaseURL: "/media/"}
	require.NoError(t, l.Put(ctx, "big.bin", "", make([]byte, maxObjectBytes+1)))
	_, err := l.Get(ctx, "big.bin")
	assert.ErrorIs(t, err, ErrObjectTooLarge)
}

func TestR2ObjectStore(t *testing.T) {
	ctx := context.Background()
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Method+" "+r.URL.Path+" "+r.Header.Get("X-Amz-Copy-Source"))
		if r.Method == http.MethodGet {
			_, _ = w.Write([]byte("photo-bytes"))
			return
		}
		if r.Method == http.MethodPut && r.Header.Get("X-Amz-Copy-Source") != "" {
			w.Header().Set("Content-Type", "application/xml")
			_, _ = w.Write([]byte(`<CopyObjectResult><ETag>"x"</ETag></CopyObjectResult>`))
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	c := r2Config()
	c.S3Endpoint = srv.URL
	store, err := New(c)
	require.NoError(t, err)

	u, err := store.PresignPut(ctx, "nature/tmp/p.jpg", "image/jpeg", 10*time.Minute)
	require.NoError(t, err)
	assert.Contains(t, u, "/media/nature/tmp/p.jpg")
	assert.Contains(t, u, "X-Amz-Expires=600")
	assert.Contains(t, u, "X-Amz-Signature=")

	got, err := store.Get(ctx, "nature/tmp/p.jpg")
	require.NoError(t, err)
	assert.Equal(t, "photo-bytes", string(got))

	require.NoError(t, store.Copy(ctx, "nature/tmp/p.jpg", "nature/keep/p.jpg"))
	require.NoError(t, store.Delete(ctx, "nature/tmp/p.jpg"))
	assert.Contains(t, seen, "PUT /media/nature/keep/p.jpg media/nature/tmp/p.jpg")
	assert.Contains(t, seen, "DELETE /media/nature/tmp/p.jpg ")

	_, err = store.PresignPut(ctx, "../x", "image/jpeg", time.Minute)
	assert.ErrorIs(t, err, ErrInvalidKey)
	assert.ErrorIs(t, store.Delete(ctx, "/x"), ErrInvalidKey)
}
