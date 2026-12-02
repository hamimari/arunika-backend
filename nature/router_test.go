package nature

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeProvider struct {
	name  string
	cands []Candidate
	err   error
	delay time.Duration
	calls int
}

func (f *fakeProvider) Name() string { return f.name }
func (f *fakeProvider) Identify(ctx context.Context, _ Image, _ string) ([]Candidate, error) {
	f.calls++
	if f.delay > 0 {
		select {
		case <-time.After(f.delay):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return f.cands, f.err
}

var testRoutes = Routes{
	RoutePlant:   {Primary: "plantnet", Fallback: "bioclip"},
	RouteInsect:  {Primary: "bioclip"},
	RouteUnknown: {Primary: "bioclip"},
	RouteAnimal:  {},
}

func newRouter(plant, clip *fakeProvider) *Router {
	return &Router{
		Providers:   map[string]Provider{"plantnet": plant, "bioclip": clip},
		CallTimeout: 80 * time.Millisecond,
		Budget:      200 * time.Millisecond,
	}
}

func TestRouterPrimaryAnswers(t *testing.T) {
	plant := &fakeProvider{name: "plantnet", cands: []Candidate{{ScientificName: "Rosa"}}}
	clip := &fakeProvider{name: "bioclip"}
	out, err := newRouter(plant, clip).Run(context.Background(), testRoutes, RoutePlant, Image{}, "flower")
	require.NoError(t, err)
	assert.Equal(t, "plantnet", out.Provider)
	assert.False(t, out.FallbackUsed)
	assert.Zero(t, clip.calls, "the fallback is not called when the primary answers")
}

func TestRouterFallsBackOnceOnErrorAndOnTimeout(t *testing.T) {
	clip := &fakeProvider{name: "bioclip", cands: []Candidate{{ScientificName: "Rosa"}}}

	plant := &fakeProvider{name: "plantnet", err: ErrProviderUnavailable}
	out, err := newRouter(plant, clip).Run(context.Background(), testRoutes, RoutePlant, Image{}, "flower")
	require.NoError(t, err)
	assert.Equal(t, "bioclip", out.Provider)
	assert.True(t, out.FallbackUsed)

	slow := &fakeProvider{name: "plantnet", delay: time.Second}
	start := time.Now()
	out, err = newRouter(slow, clip).Run(context.Background(), testRoutes, RoutePlant, Image{}, "flower")
	require.NoError(t, err)
	assert.True(t, out.FallbackUsed, "a provider that hangs is cut off at the call timeout")
	assert.Less(t, time.Since(start), 190*time.Millisecond)
}

func TestRouterBothFailAndNoFallbackAndNoProvider(t *testing.T) {
	down := &fakeProvider{name: "plantnet", err: errors.New("boom")}
	clipDown := &fakeProvider{name: "bioclip", err: errors.New("also boom")}
	_, err := newRouter(down, clipDown).Run(context.Background(), testRoutes, RoutePlant, Image{}, "flower")
	assert.ErrorIs(t, err, ErrProviderUnavailable)
	assert.Equal(t, 1, down.calls)
	assert.Equal(t, 1, clipDown.calls, "exactly one fallback call")

	// Insects have no fallback.
	clip := &fakeProvider{name: "bioclip", err: errors.New("down")}
	_, err = newRouter(down, clip).Run(context.Background(), testRoutes, RouteInsect, Image{}, "insect")
	assert.ErrorIs(t, err, ErrProviderUnavailable)
	assert.Equal(t, 1, clip.calls)

	// A group with no provider goes straight to its template.
	_, err = newRouter(down, clip).Run(context.Background(), testRoutes, RouteAnimal, Image{}, "mammal")
	assert.ErrorIs(t, err, ErrNoProvider)

	// An unknown route group uses the "unknown" route.
	okClip := &fakeProvider{name: "bioclip", cands: []Candidate{{ScientificName: "x"}}}
	out, err := newRouter(down, okClip).Run(context.Background(), testRoutes, "weird", Image{}, "")
	require.NoError(t, err)
	assert.Equal(t, "bioclip", out.Provider)

	// A route naming a provider that is not configured is "no provider", not a panic.
	_, err = newRouter(down, okClip).Run(context.Background(), Routes{RoutePlant: {Primary: "kindwise"}}, RoutePlant, Image{}, "")
	assert.ErrorIs(t, err, ErrNoProvider)
}

func TestRouterTotalBudget(t *testing.T) {
	slowA := &fakeProvider{name: "plantnet", delay: time.Second}
	slowB := &fakeProvider{name: "bioclip", delay: time.Second}
	r := newRouter(slowA, slowB)
	r.CallTimeout = 150 * time.Millisecond
	r.Budget = 200 * time.Millisecond
	start := time.Now()
	_, err := r.Run(context.Background(), testRoutes, RoutePlant, Image{}, "flower")
	assert.ErrorIs(t, err, ErrProviderUnavailable)
	assert.Less(t, time.Since(start), 260*time.Millisecond, "the whole identify stays inside its budget")
}
