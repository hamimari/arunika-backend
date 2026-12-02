package nature

import (
	"testing"

	"arunika_backend/models"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCurveIdentityAndInterpolation(t *testing.T) {
	var identity Curve
	assert.InDelta(t, 0.42, identity.Apply(0.42), 1e-9)
	assert.Equal(t, 1.0, identity.Apply(7), "clamped")
	assert.Equal(t, 0.0, identity.Apply(-1))

	c, err := ParseCurve([]byte(`[{"raw":0.9,"calibrated":0.95},{"raw":0.1,"calibrated":0.02},{"raw":0.5,"calibrated":0.4}]`))
	require.NoError(t, err)
	assert.InDelta(t, 0.02, c.Apply(0.0), 1e-9, "below the first knot")
	assert.InDelta(t, 0.21, c.Apply(0.3), 1e-9, "halfway between 0.1 and 0.5")
	assert.InDelta(t, 0.4, c.Apply(0.5), 1e-9)
	assert.InDelta(t, 0.95, c.Apply(1.0), 1e-9, "above the last knot")

	_, err = ParseCurve([]byte(`nope`))
	assert.Error(t, err)
	empty, err := ParseCurve(nil)
	require.NoError(t, err)
	assert.Equal(t, 0.3, empty.Apply(0.3))
}

func cands(scores ...float64) []Candidate {
	var out []Candidate
	for i, s := range scores {
		out = append(out, Candidate{ScientificName: string(rune('A' + i)), Calibrated: s})
	}
	return out
}

func TestBands(t *testing.T) {
	th := DefaultThresholds
	assert.Equal(t, models.BandHigh, BandOf(cands(0.85, 0.3), th))
	assert.Equal(t, models.BandHigh, BandOf(cands(0.9), th), "alone and confident")
	// Close second: not high, but still medium.
	assert.Equal(t, models.BandMedium, BandOf(cands(0.72, 0.61), th))
	assert.Equal(t, models.BandMedium, BandOf(cands(0.45), th))
	assert.Equal(t, models.BandLow, BandOf(cands(0.3, 0.1), th))
	assert.Equal(t, models.BandLow, BandOf(nil, th))
	// Exactly on the boundaries.
	assert.Equal(t, models.BandHigh, BandOf(cands(0.7, 0.5), th))
	assert.Equal(t, models.BandMedium, BandOf(cands(0.4), th))
	// A half-edited setting never means zero.
	assert.Equal(t, models.BandLow, BandOf(cands(0.3), Thresholds{THigh: 0.9}))
}

func TestSortByCalibratedIsStable(t *testing.T) {
	cs := []Candidate{{ScientificName: "b", Calibrated: 0.5}, {ScientificName: "a", Calibrated: 0.5}, {ScientificName: "c", Calibrated: 0.9}}
	SortByCalibrated(cs)
	assert.Equal(t, []string{"c", "a", "b"}, []string{cs[0].ScientificName, cs[1].ScientificName, cs[2].ScientificName})
}
