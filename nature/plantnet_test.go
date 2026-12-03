package nature

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Shape follows https://my.plantnet.org/doc/api/identify (results[].score,
// species.*NameWithoutAuthor, gbif.id as a string).
const plantNetBody = `{
  "query": {"project": "all"},
  "results": [
    {"score": 0.91806,
     "species": {"scientificNameWithoutAuthor": "Hibiscus rosa-sinensis",
                 "genus": {"scientificNameWithoutAuthor": "Hibiscus"},
                 "family": {"scientificNameWithoutAuthor": "Malvaceae"},
                 "commonNames": ["Chinese hibiscus", "Hawaiian hibiscus"]},
     "gbif": {"id": "3152559"}},
    {"score": 0.0037,
     "species": {"scientificNameWithoutAuthor": "Abelmoschus moschatus",
                 "genus": {"scientificNameWithoutAuthor": "Abelmoschus"},
                 "family": {"scientificNameWithoutAuthor": "Malvaceae"}},
     "gbif": {"id": "not-a-number"}},
    {"score": 0.5, "species": {"scientificNameWithoutAuthor": ""}}
  ],
  "remainingIdentificationRequests": 498
}`

type memCounter struct{ n atomic.Int64 }

func (m *memCounter) Incr(context.Context, string) (int64, error) { return m.n.Add(1), nil }

func plantNetServer(t *testing.T, status int, body string, calls *atomic.Int64) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		assert.Equal(t, "/v2/identify/all", r.URL.Path)
		assert.Equal(t, "KEY", r.URL.Query().Get("api-key"))
		assert.Equal(t, http.MethodPost, r.Method)
		require.NoError(t, r.ParseMultipartForm(1<<20))
		f, _, err := r.FormFile("images")
		require.NoError(t, err)
		b, _ := io.ReadAll(f)
		assert.Equal(t, "jpegbytes", string(b))
		assert.Equal(t, "auto", r.FormValue("organs"))
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
}

func TestPlantNetMapsResults(t *testing.T) {
	var calls atomic.Int64
	srv := plantNetServer(t, 200, plantNetBody, &calls)
	defer srv.Close()
	p := &PlantNet{APIKey: "KEY", BaseURL: srv.URL, Plan: func() string { return "free" }, Counter: &memCounter{}}

	got, err := p.Identify(context.Background(), Image{Bytes: []byte("jpegbytes")}, RoutePlant)
	require.NoError(t, err)
	require.Len(t, got, 2, "the nameless result is dropped")

	assert.Equal(t, "Hibiscus rosa-sinensis", got[0].ScientificName)
	assert.Equal(t, int64(3152559), got[0].GbifKey)
	assert.InDelta(t, 0.91806, got[0].Score, 1e-9)
	assert.Equal(t, "Chinese hibiscus", got[0].CommonName)
	assert.Equal(t, Lineage{Kingdom: "Plantae", Family: "Malvaceae", Genus: "Hibiscus"}, got[0].Lineage)
	assert.Equal(t, ProviderPlantNet, got[0].Provider)
	assert.Zero(t, got[1].GbifKey, "a bad gbif id is ignored, not fatal")
}

func TestPlantNetStatusHandling(t *testing.T) {
	cases := []struct {
		status    int
		body      string
		empty     bool
		unavail   bool
		wantCalls int64
	}{
		{404, `{"statusCode":404,"error":"Not Found","message":"Species not found"}`, true, false, 1},
		{429, `{"message":"Too Many Requests"}`, false, true, 1},
		{401, `{}`, false, true, 1},
		{500, `oops`, false, true, 1},
		{200, `not json`, false, true, 1},
	}
	for _, c := range cases {
		var calls atomic.Int64
		srv := plantNetServer(t, c.status, c.body, &calls)
		p := &PlantNet{APIKey: "KEY", BaseURL: srv.URL}
		got, err := p.Identify(context.Background(), Image{Bytes: []byte("jpegbytes")}, RoutePlant)
		srv.Close()
		if c.unavail {
			assert.ErrorIs(t, err, ErrProviderUnavailable, "status %d", c.status)
		} else {
			assert.NoError(t, err, "status %d", c.status)
		}
		if c.empty {
			assert.Empty(t, got)
		}
		assert.Equal(t, c.wantCalls, calls.Load())
	}
}

func TestPlantNetFreeTierGuard(t *testing.T) {
	var calls atomic.Int64
	srv := plantNetServer(t, 200, plantNetBody, &calls)
	defer srv.Close()
	counter := &memCounter{}
	plan := "free"
	p := &PlantNet{APIKey: "KEY", BaseURL: srv.URL, Counter: counter, Guard: 3, Plan: func() string { return plan }}

	for i := 0; i < 3; i++ {
		_, err := p.Identify(context.Background(), Image{Bytes: []byte("jpegbytes")}, RoutePlant)
		require.NoError(t, err)
	}
	_, err := p.Identify(context.Background(), Image{Bytes: []byte("jpegbytes")}, RoutePlant)
	assert.ErrorIs(t, err, ErrProviderUnavailable, "the 4th call of the day is held back")
	assert.EqualValues(t, 3, calls.Load(), "no request leaves once the guard trips")

	plan = "pro"
	_, err = p.Identify(context.Background(), Image{Bytes: []byte("jpegbytes")}, RoutePlant)
	assert.NoError(t, err, "no guard on the pro plan")
}

func TestPlantNetNeedsKeyAndHonoursTimeout(t *testing.T) {
	_, err := (&PlantNet{}).Identify(context.Background(), Image{}, RoutePlant)
	assert.ErrorIs(t, err, ErrProviderUnavailable)

	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(300 * time.Millisecond):
		}
	}))
	defer slow.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err = (&PlantNet{APIKey: "KEY", BaseURL: slow.URL}).Identify(ctx, Image{Bytes: []byte("x")}, RoutePlant)
	assert.True(t, errors.Is(err, ErrProviderUnavailable))
	assert.Less(t, time.Since(start), time.Second)
	assert.True(t, strings.Contains(err.Error(), "deadline") || strings.Contains(err.Error(), "context"))
}
