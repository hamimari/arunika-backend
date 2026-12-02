package nature

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// Route names the providers for a route group: one primary and an optional
// fallback. A group with no primary goes straight to its template.
type Route struct {
	Primary  string `json:"primary,omitempty"`
	Fallback string `json:"fallback,omitempty"`
}

// Routes maps route groups (plant, insect, animal, unknown) to providers.
type Routes map[string]Route

// Router calls the provider chosen for a group, with one fallback, inside the
// plan's time budget.
type Router struct {
	Providers map[string]Provider
	// CallTimeout and Budget default to the plan's 3.5 s and 5 s.
	CallTimeout time.Duration
	Budget      time.Duration
}

// Outcome is what the router got back.
type Outcome struct {
	Candidates   []Candidate
	Provider     string // the provider that answered
	FallbackUsed bool
}

// Run identifies img for routeGroup under routes. It returns ErrNoProvider
// when the group has no usable provider, and an error wrapping
// ErrProviderUnavailable when every provider tried failed; the caller answers
// with the group template in both cases.
func (r *Router) Run(ctx context.Context, routes Routes, routeGroup string, img Image, group string) (*Outcome, error) {
	route, ok := routes[routeGroup]
	if !ok {
		route = routes[RouteUnknown]
	}
	primary := r.Providers[route.Primary]
	if route.Primary == "" || primary == nil {
		return nil, ErrNoProvider
	}

	budget := r.Budget
	if budget <= 0 {
		budget = TotalBudget
	}
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()

	cands, err := r.call(ctx, primary, img, group)
	if err == nil {
		return &Outcome{Candidates: cands, Provider: primary.Name()}, nil
	}
	firstErr := err

	fb := r.Providers[route.Fallback]
	if route.Fallback == "" || fb == nil || route.Fallback == route.Primary {
		return nil, fmt.Errorf("%w: %v", ErrProviderUnavailable, firstErr)
	}
	cands, err = r.call(ctx, fb, img, group)
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %v; %s: %v", ErrProviderUnavailable, primary.Name(), firstErr, fb.Name(), err)
	}
	return &Outcome{Candidates: cands, Provider: fb.Name(), FallbackUsed: true}, nil
}

func (r *Router) call(ctx context.Context, p Provider, img Image, group string) ([]Candidate, error) {
	timeout := r.CallTimeout
	if timeout <= 0 {
		timeout = CallTimeout
	}
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cands, err := p.Identify(callCtx, img, group)
	if err != nil {
		if errors.Is(callCtx.Err(), context.DeadlineExceeded) && !errors.Is(err, ErrProviderUnavailable) {
			return nil, fmt.Errorf("timeout after %s", timeout)
		}
		return nil, err
	}
	return cands, nil
}
