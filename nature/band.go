package nature

import (
	"sort"

	"arunika_backend/models"
)

// Thresholds decide the confidence band. They are per provider and editable
// in the backoffice (nature_settings.thresholds).
type Thresholds struct {
	THigh           float64 `json:"t_high"`
	TLow            float64 `json:"t_low"`
	Lead            float64 `json:"lead"`
	SafetyCandidate float64 `json:"safety_candidate"`
}

// DefaultThresholds are the plan's starting values.
var DefaultThresholds = Thresholds{THigh: 0.7, TLow: 0.4, Lead: 0.2, SafetyCandidate: 0.15}

// withDefaults fills zero fields, so a partly edited setting never means 0.
func (t Thresholds) withDefaults() Thresholds {
	d := DefaultThresholds
	if t.THigh > 0 {
		d.THigh = t.THigh
	}
	if t.TLow > 0 {
		d.TLow = t.TLow
	}
	if t.Lead > 0 {
		d.Lead = t.Lead
	}
	if t.SafetyCandidate > 0 {
		d.SafetyCandidate = t.SafetyCandidate
	}
	return d
}

// SortByCalibrated orders candidates best first, ties broken by name so the
// result is stable.
func SortByCalibrated(cs []Candidate) {
	sort.SliceStable(cs, func(i, j int) bool {
		if cs[i].Calibrated != cs[j].Calibrated {
			return cs[i].Calibrated > cs[j].Calibrated
		}
		return cs[i].ScientificName < cs[j].ScientificName
	})
}

// eps absorbs float rounding at a boundary: 0.7 - 0.5 is 0.19999999999999996,
// and a lead of exactly 0.2 must count.
const eps = 1e-9

// BandOf returns high, medium or low for candidates already sorted by
// calibrated score. High needs a confident top that also leads the second.
func BandOf(cs []Candidate, t Thresholds) string {
	t = t.withDefaults()
	if len(cs) == 0 {
		return models.BandLow
	}
	top := cs[0].Calibrated
	second := 0.0
	if len(cs) > 1 {
		second = cs[1].Calibrated
	}
	switch {
	case top >= t.THigh-eps && top-second >= t.Lead-eps:
		return models.BandHigh
	case top >= t.TLow-eps:
		return models.BandMedium
	default:
		return models.BandLow
	}
}
