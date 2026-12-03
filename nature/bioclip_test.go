package nature

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func testLabelSet(version string) LabelSet {
	return LabelSet{Version: version, Labels: []Label{
		{Key: "gbif:5231190", ScientificName: "Passer montanus", GbifKey: 5231190, Group: "bird",
			Kingdom: "Animalia", Class: "Aves", Genus: "Passer", Prompt: GroupPrompt("bird", "Passer montanus")},
		{Key: "Amanita muscaria", ScientificName: "Amanita muscaria", Group: "mushroom",
			Kingdom: "Fungi", Genus: "Amanita", Prompt: GroupPrompt("mushroom", "Amanita muscaria")},
		{Key: "group:insect", Group: "insect", Kingdom: "Animalia", Class: "Insecta", Prompt: GroupPrompt("insect", "")},
	}}
}

// The adapter sends the photo and the label-set version, and maps the keys it
// gets back onto the lineage it sent: a score alone never decides safety.
func TestBioCLIP_IdentifyMapsKeysToLineage(t *testing.T) {
	var gotVersion, gotGroup string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/classify", r.URL.Path)
		require.NoError(t, r.ParseMultipartForm(1<<20))
		gotVersion, gotGroup = r.FormValue("labels_version"), r.FormValue("group")
		f, _, err := r.FormFile("image")
		require.NoError(t, err)
		b, _ := io.ReadAll(f)
		assert.Equal(t, "jpeg-bytes", string(b))
		_ = json.NewEncoder(w).Encode(map[string]any{
			"labels_version": "v1-7", "model": "bioclip-2-int8",
			"results": []map[string]any{
				{"key": "Amanita muscaria", "score": 0.71},
				{"key": "gbif:5231190", "score": 0.12},
				{"key": "not-ours", "score": 0.9},
			}})
	}))
	defer srv.Close()

	b := &BioCLIP{BaseURL: srv.URL, Client: srv.Client(),
		Labels: func(context.Context, string) (LabelSet, error) { return testLabelSet("v1-7"), nil }}
	cands, err := b.Identify(context.Background(), Image{Bytes: []byte("jpeg-bytes"), ContentType: "image/jpeg"}, RouteAnimal)
	require.NoError(t, err)
	assert.Equal(t, "v1-7", gotVersion)
	assert.Equal(t, RouteAnimal, gotGroup)
	// The unknown key is dropped rather than answered about.
	require.Len(t, cands, 2)
	assert.Equal(t, "Amanita muscaria", cands[0].ScientificName)
	assert.Equal(t, "Fungi", cands[0].Lineage.Kingdom, "a mushroom must arrive as Fungi for the never-safe rule")
	assert.Equal(t, ProviderBioCLIP, cands[0].Provider)
	assert.Equal(t, int64(5231190), cands[1].GbifKey)
	assert.Greater(t, cands[0].Score, cands[1].Score)
}

// A service on an older label set asks for the new one, is given it, and the
// photo is sent again.
func TestBioCLIP_PushesLabelsWhenVersionIsStale(t *testing.T) {
	var classifies, pushes int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/labels":
			pushes++
			var set LabelSet
			require.NoError(t, json.NewDecoder(r.Body).Decode(&set))
			assert.Equal(t, "v1-9", set.Version)
			assert.Len(t, set.Labels, 3)
			w.WriteHeader(http.StatusOK)
		case "/classify":
			classifies++
			if pushes == 0 {
				w.WriteHeader(http.StatusConflict)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"labels_version": "v1-9",
				"results": []map[string]any{{"key": "gbif:5231190", "score": 0.81}}})
		}
	}))
	defer srv.Close()

	b := &BioCLIP{BaseURL: srv.URL, Client: srv.Client(),
		Labels: func(context.Context, string) (LabelSet, error) { return testLabelSet("v1-9"), nil }}
	cands, err := b.Identify(context.Background(), Image{Bytes: []byte("x")}, RouteUnknown)
	require.NoError(t, err)
	require.Len(t, cands, 1)
	assert.Equal(t, 1, pushes)
	assert.Equal(t, 2, classifies)
}

// Anything the service cannot answer is reported as unavailable, so the router
// falls back and the child still gets a reviewed template answer.
func TestBioCLIP_FailuresAreUnavailable(t *testing.T) {
	cases := map[string]http.HandlerFunc{
		"error status": func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusInternalServerError) },
		"garbage body": func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("<html>")) },
		"no results":   func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(`{"results":[]}`)) },
		"slow": func(w http.ResponseWriter, r *http.Request) {
			time.Sleep(300 * time.Millisecond)
			_, _ = w.Write([]byte(`{"results":[]}`))
		},
	}
	for name, h := range cases {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(h)
			defer srv.Close()
			b := &BioCLIP{BaseURL: srv.URL, Client: &http.Client{Timeout: 100 * time.Millisecond},
				Labels: func(context.Context, string) (LabelSet, error) { return testLabelSet("v1"), nil }}
			_, err := b.Identify(context.Background(), Image{Bytes: []byte("x")}, RoutePlant)
			assert.ErrorIs(t, err, ErrProviderUnavailable)
		})
	}

	// No label set at all: nothing is sent and nothing is guessed.
	b := &BioCLIP{BaseURL: "http://127.0.0.1:1"}
	_, err := b.Identify(context.Background(), Image{Bytes: []byte("x")}, RoutePlant)
	assert.ErrorIs(t, err, ErrProviderUnavailable)
	b.Labels = func(context.Context, string) (LabelSet, error) { return LabelSet{Version: "v1"}, nil }
	_, err = b.Identify(context.Background(), Image{Bytes: []byte("x")}, RoutePlant)
	assert.ErrorIs(t, err, ErrProviderUnavailable)
}

func TestGroupPrompt(t *testing.T) {
	assert.Equal(t, "a photo of Rosa canina, a flower", GroupPrompt("flower", "Rosa canina"))
	assert.Equal(t, "a photo of a mushroom", GroupPrompt("mushroom", ""))
	assert.Equal(t, "a photo of a living thing", GroupPrompt("other", ""))
}
