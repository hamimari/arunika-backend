// Package nature identifies what a child photographed and decides what the
// child is told. The golden rule: an AI picks the species, but every word the
// child hears comes from a reviewed library entry or a group template, never
// from a provider or a model. Safety is decided by the most dangerous likely
// candidate, not the most likely one.
package nature

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
)

// Route groups choose the provider. They are not the species groups shown to
// the child (flower, insect, ...); see RouteGroupOf.
const (
	RoutePlant   = "plant"
	RouteInsect  = "insect"
	RouteAnimal  = "animal"
	RouteUnknown = "unknown"
)

// Provider names, as stored in settings and in the identification log.
const (
	ProviderPlantNet = "plantnet"
	ProviderBioCLIP  = "bioclip"
)

// Lineage is the taxonomy a provider reports for a candidate. Any field may be
// empty; the never-safe rules only fire on what is present.
type Lineage struct {
	Kingdom string `json:"kingdom,omitempty"`
	Phylum  string `json:"phylum,omitempty"`
	Class   string `json:"class,omitempty"`
	Order   string `json:"order,omitempty"`
	Family  string `json:"family,omitempty"`
	Genus   string `json:"genus,omitempty"`
}

// Candidate is one provider answer. Score is the provider's raw score in
// [0,1]; Calibrated is set by the engine. Neither is ever sent to the app.
type Candidate struct {
	Provider       string  `json:"provider"`
	GbifKey        int64   `json:"gbif_key,omitempty"`
	ScientificName string  `json:"scientific_name"`
	CommonName     string  `json:"common_name,omitempty"` // provider text: only used if it passes the blocklist
	Lineage        Lineage `json:"lineage"`
	Score          float64 `json:"score"`
	Calibrated     float64 `json:"calibrated"`
}

// TaxonKey identifies a candidate for the writing queue: the GBIF key when
// there is one, else the scientific name.
func (c Candidate) TaxonKey() string {
	if c.GbifKey != 0 {
		return "gbif:" + itoa(c.GbifKey)
	}
	return "name:" + c.ScientificName
}

// Image is a photo handed to a provider.
type Image struct {
	Bytes       []byte
	ContentType string
}

// Provider identifies a photo. Implementations call an external or internal
// service and map its answer to Candidates sorted by Score, best first.
type Provider interface {
	Name() string
	Identify(ctx context.Context, img Image, group string) ([]Candidate, error)
}

// Errors a provider or the router can return.
var (
	// ErrProviderUnavailable means the provider could not answer (down,
	// timeout, over its free-tier guard). The router tries the fallback.
	ErrProviderUnavailable = errors.New("nature: provider unavailable")
	// ErrNoProvider means the route for the group has no provider; the caller
	// answers with the group template.
	ErrNoProvider = errors.New("nature: no provider for this group")
)

// Timeouts from the plan: 3.5 s per provider call, 5 s for the whole identify.
const (
	CallTimeout = 3500 * time.Millisecond
	TotalBudget = 5 * time.Second
)

// SpeciesRef is the library data the engine needs about a species. Words for
// the child live in Content.
type SpeciesRef struct {
	ID             uuid.UUID
	ScientificName string
	Rank           string
	ParentID       *uuid.UUID
	Group          string
	Safety         string
	NeverSafe      bool
	Live           bool
	ARCardID       *uuid.UUID
}

func itoa(n int64) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}
