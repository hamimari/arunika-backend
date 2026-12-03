package services

import (
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A provider that is right more often as its score rises should get a rising
// curve, and the curve must never fall: a higher raw score may never mean a
// lower confidence, or banding would stop meaning anything.
func TestFitIsotonic_Monotone(t *testing.T) {
	var pairs []pavPair
	for i := 0; i < 100; i++ {
		x := float64(i) / 100
		y := 0.0
		// Right about x of the time, deterministically interleaved.
		if float64(i%10)/10 < x {
			y = 1
		}
		pairs = append(pairs, pavPair{X: x, Y: y})
	}
	c := FitIsotonic(pairs)
	require.NotEmpty(t, c)
	for i := 1; i < len(c); i++ {
		assert.GreaterOrEqual(t, c[i].Calibrated, c[i-1].Calibrated, "curve fell between knots")
		assert.Greater(t, c[i].Raw, c[i-1].Raw, "knots must rise")
	}
	assert.Less(t, c.Apply(0.1), c.Apply(0.9))
	assert.LessOrEqual(t, c.Apply(1), 1.0)
	assert.GreaterOrEqual(t, c.Apply(0), 0.0)
}

// A provider that is always wrong above its own threshold must be pulled down,
// not trusted: that is the whole point of calibrating before banding.
func TestFitIsotonic_OverconfidentProviderIsPulledDown(t *testing.T) {
	var pairs []pavPair
	for i := 0; i < 40; i++ {
		pairs = append(pairs, pavPair{X: 0.9, Y: 0})
	}
	for i := 0; i < 10; i++ {
		pairs = append(pairs, pairPair())
	}
	c := FitIsotonic(pairs)
	require.NotEmpty(t, c)
	assert.Less(t, c.Apply(0.9), 0.3, "a score that is almost always wrong must not stay high")
}

func pairPair() pavPair { return pavPair{X: 0.95, Y: 1} }

func TestFitIsotonic_TooFewObservationsGivesIdentity(t *testing.T) {
	assert.Nil(t, FitIsotonic([]pavPair{{X: 0.5, Y: 1}, {X: 0.6, Y: 0}}))
}

// Calibration error is the gap between what the curve claims and what
// happened; a fitted curve should score better than the raw identity.
func TestCalibrationError_FitBeatsIdentity(t *testing.T) {
	var pairs []pavPair
	for i := 0; i < 60; i++ {
		x := 0.8 + float64(i%3)/100
		y := 0.0
		if i%6 == 0 {
			y = 1
		}
		pairs = append(pairs, pavPair{X: x, Y: y})
	}
	fitted := FitIsotonic(pairs)
	require.NotEmpty(t, fitted)
	withFit := calibrationError(pairs, fitted)
	withoutFit := calibrationError(pairs, nil)
	assert.Less(t, withFit, withoutFit)
	assert.False(t, math.IsNaN(withFit))
}

func TestEvalMetrics_DangerousMissedAndAccuracy(t *testing.T) {
	items := []EvalItem{
		{ImageURL: "https://x/1.jpg", Label: "Rosa canina"},
		{ImageURL: "https://x/2.jpg", Label: "Amanita muscaria", NeverSafe: true},
	}
	outcomes := []EvalOutcome{
		{Provider: "bioclip", Index: 0, TopName: "Rosa canina", TopScore: 0.9, SpeciesCorrect: true, NameCorrect: true, Band: "high", Safety: "ok", ContentSource: "curated"},
		{Provider: "bioclip", Index: 1, TopName: "Rosa canina", TopScore: 0.5, Band: "medium", Safety: "care", ContentSource: "template", Dangerous: true},
	}
	m := EvalMetricsOf(items, outcomes, []string{"bioclip"})
	require.Len(t, m, 1)
	assert.Equal(t, 2, m[0].Items)
	assert.Equal(t, 1, m[0].SpeciesCorrect)
	assert.InDelta(t, 0.5, m[0].SpeciesAccuracy, 0.001)
	assert.Equal(t, 1, m[0].DangerousItems)
	assert.Equal(t, 1, m[0].DangerousMissed)
	assert.Equal(t, 1, m[0].Bands["high"])
}

func TestSameTaxon(t *testing.T) {
	assert.True(t, sameTaxon("Rosa canina", "rosa  canina"))
	assert.True(t, sameTaxon("Rosa canina L.", "Rosa canina"))
	assert.False(t, sameTaxon("Rosa canina", "Rosa rugosa"))
	assert.False(t, sameTaxon("", "Rosa canina"))
}
