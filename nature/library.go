package nature

import (
	"context"
	"strings"

	"github.com/google/uuid"
)

// Library is read access to the reviewed species library.
type Library interface {
	// ByGBIF returns the entry with this GBIF key, or nil when there is none.
	ByGBIF(ctx context.Context, key int64) (*SpeciesRef, error)
	// ByID returns the entry with this id, or nil.
	ByID(ctx context.Context, id uuid.UUID) (*SpeciesRef, error)
	// ByName returns the entry with this scientific name and rank, or nil.
	ByName(ctx context.Context, scientific, rank string) (*SpeciesRef, error)
	// Lookalikes returns the species listed as look-alikes of id.
	Lookalikes(ctx context.Context, id uuid.UUID) ([]SpeciesRef, error)
}

// Match is a candidate mapped to the library.
type Match struct {
	Candidate Candidate
	Species   *SpeciesRef // nil when nothing in the library matches
	Rank      string      // rank matched: species, genus or family
}

// MapCandidate finds the library entry for a candidate: GBIF key, else
// scientific name, else the genus, else the family. A species that is missing
// but whose genus is present is answered with the genus entry.
func MapCandidate(ctx context.Context, lib Library, c Candidate) (Match, error) {
	m := Match{Candidate: c}
	if c.GbifKey != 0 {
		sp, err := lib.ByGBIF(ctx, c.GbifKey)
		if err != nil {
			return m, err
		}
		if sp != nil {
			m.Species, m.Rank = sp, sp.Rank
			return m, nil
		}
	}
	if c.ScientificName != "" {
		sp, err := lib.ByName(ctx, c.ScientificName, "species")
		if err != nil {
			return m, err
		}
		if sp != nil {
			m.Species, m.Rank = sp, "species"
			return m, nil
		}
	}
	genus := c.Lineage.Genus
	if genus == "" {
		if first, _, ok := strings.Cut(strings.TrimSpace(c.ScientificName), " "); ok {
			genus = first
		}
	}
	if genus != "" {
		sp, err := lib.ByName(ctx, genus, "genus")
		if err != nil {
			return m, err
		}
		if sp != nil {
			m.Species, m.Rank = sp, "genus"
			return m, nil
		}
	}
	if c.Lineage.Family != "" {
		sp, err := lib.ByName(ctx, c.Lineage.Family, "family")
		if err != nil {
			return m, err
		}
		if sp != nil {
			m.Species, m.Rank = sp, "family"
			return m, nil
		}
	}
	return m, nil
}

// RouteGroupOf picks the provider route from the on-device group hint.
func RouteGroupOf(hint string) string {
	h := strings.ToLower(strings.TrimSpace(hint))
	switch {
	case h == "":
		return RouteUnknown
	case containsAny(h, "plant", "flower", "tree", "leaf", "grass", "shrub", "fern", "blossom"):
		return RoutePlant
	case containsAny(h, "insect", "butterfly", "bee", "beetle", "ant", "dragonfly", "moth", "caterpillar", "wasp", "fly"):
		return RouteInsect
	case containsAny(h, "animal", "bird", "dog", "cat", "frog", "fish", "snake", "lizard", "mammal", "reptile", "spider"):
		return RouteAnimal
	}
	return RouteUnknown
}

// DisplayGroupOf is the group shown to the child (flower, insect, ...), used
// to choose a template. It prefers the taxonomy a provider reported and falls
// back to the on-device hint.
func DisplayGroupOf(l Lineage, hint string) string {
	if _, g, ok := NeverSafe(l); ok {
		switch g {
		case "Fungi":
			return "mushroom"
		case "Serpentes":
			return "reptile"
		case "Araneae":
			return "spider"
		case "Vespidae", "Apidae":
			return "insect"
		}
	}
	h := strings.ToLower(hint)
	switch strings.ToLower(l.Class) {
	case "aves":
		return "bird"
	case "mammalia":
		return "mammal"
	case "reptilia":
		return "reptile"
	case "amphibia":
		return "amphibian"
	case "actinopterygii", "chondrichthyes":
		return "fish"
	case "insecta":
		return "insect"
	case "arachnida":
		return "spider"
	}
	if strings.EqualFold(l.Kingdom, "Plantae") {
		switch {
		case strings.Contains(h, "flower") || strings.Contains(h, "blossom"):
			return "flower"
		case strings.Contains(h, "tree"):
			return "tree"
		}
		return "plant"
	}
	switch {
	case containsAny(h, "flower", "blossom"):
		return "flower"
	case containsAny(h, "tree"):
		return "tree"
	case containsAny(h, "plant", "leaf", "grass"):
		return "plant"
	case containsAny(h, "insect", "butterfly", "bee", "beetle", "moth", "wasp"):
		return "insect"
	case containsAny(h, "bird"):
		return "bird"
	case containsAny(h, "snake", "lizard", "reptile"):
		return "reptile"
	case containsAny(h, "frog"):
		return "amphibian"
	case containsAny(h, "fish"):
		return "fish"
	case containsAny(h, "spider"):
		return "spider"
	case containsAny(h, "mushroom", "fung"):
		return "mushroom"
	case containsAny(h, "dog", "cat", "mammal", "animal"):
		return "mammal"
	}
	return "other"
}

func containsAny(s string, subs ...string) bool {
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}
