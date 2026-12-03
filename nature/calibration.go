package nature

import (
	"encoding/json"
	"sort"
)

// Point is one knot of a calibration curve: a raw score and the probability
// that an answer with that score is right.
type Point struct {
	Raw        float64 `json:"raw"`
	Calibrated float64 `json:"calibrated"`
}

// Curve maps a provider's raw score to a calibrated probability by linear
// interpolation between fitted knots (an isotonic fit). A nil or empty curve
// is the identity, which is used until one has been fitted on the evaluation
// set.
type Curve []Point

// ParseCurve reads a curve from the JSON stored in provider_calibrations.
func ParseCurve(raw []byte) (Curve, error) {
	var c Curve
	if len(raw) == 0 {
		return nil, nil
	}
	if err := json.Unmarshal(raw, &c); err != nil {
		return nil, err
	}
	sort.Slice(c, func(i, j int) bool { return c[i].Raw < c[j].Raw })
	return c, nil
}

// Apply returns the calibrated score, clamped to [0,1].
func (c Curve) Apply(raw float64) float64 {
	raw = clamp01(raw)
	switch len(c) {
	case 0:
		return raw
	case 1:
		return clamp01(c[0].Calibrated)
	}
	if raw <= c[0].Raw {
		return clamp01(c[0].Calibrated)
	}
	last := c[len(c)-1]
	if raw >= last.Raw {
		return clamp01(last.Calibrated)
	}
	for i := 1; i < len(c); i++ {
		if raw <= c[i].Raw {
			lo, hi := c[i-1], c[i]
			if hi.Raw == lo.Raw {
				return clamp01(hi.Calibrated)
			}
			t := (raw - lo.Raw) / (hi.Raw - lo.Raw)
			return clamp01(lo.Calibrated + t*(hi.Calibrated-lo.Calibrated))
		}
	}
	return clamp01(last.Calibrated)
}

func clamp01(x float64) float64 {
	if x < 0 {
		return 0
	}
	if x > 1 {
		return 1
	}
	return x
}
