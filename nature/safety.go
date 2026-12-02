package nature

import (
	"strings"

	"arunika_backend/models"
)

// SafetyRank orders the levels: ok < care < no_touch < poison_eat. An unknown
// level ranks above all of them, so bad data can only make an answer stricter.
func SafetyRank(level string) int {
	switch level {
	case models.SafetyOK:
		return 0
	case models.SafetyCare:
		return 1
	case models.SafetyNoTouch:
		return 2
	case models.SafetyPoisonEat:
		return 3
	default:
		return 4
	}
}

// Strictest returns the most severe of levels. With none it returns care, the
// safe default for anything unidentified. An unknown level is returned as
// poison_eat rather than passed on.
func Strictest(levels ...string) string {
	best := ""
	rank := -1
	for _, l := range levels {
		if r := SafetyRank(l); r > rank {
			best, rank = l, r
		}
	}
	switch {
	case rank < 0:
		return models.SafetyCare
	case rank > SafetyRank(models.SafetyPoisonEat):
		return models.SafetyPoisonEat
	}
	return best
}

// snakeFamilies lists the snake families. Providers report a family, rarely a
// suborder, so Serpentes is recognised by family (or by the word itself).
var snakeFamilies = map[string]bool{
	"colubridae": true, "elapidae": true, "viperidae": true, "pythonidae": true,
	"boidae": true, "typhlopidae": true, "natricidae": true, "lamprophiidae": true,
	"homalopsidae": true, "pareidae": true, "acrochordidae": true, "cylindrophiidae": true,
	"xenopeltidae": true, "uropeltidae": true, "leptotyphlopidae": true, "atractaspididae": true,
	"dipsadidae": true, "anomalepididae": true, "aniliidae": true, "tropidophiidae": true,
	"xenodermidae": true, "calamariidae": true, "sibynophiidae": true, "prosymnidae": true,
	"psammophiidae": true, "pseudoxyrhophiidae": true, "gerrhopilidae": true, "loxocemidae": true,
	"bolyeriidae": true, "xenophidiidae": true, "stenostomidae": true, "pseudaspididae": true,
}

// NeverSafe reports whether a lineage belongs to a group that must never be
// shown as safe, and the minimum level it forces. It runs in code on top of
// the library, so a mistyped entry can not make a snake safe.
//
//	Fungi            -> poison_eat
//	Serpentes        -> no_touch
//	Araneae          -> no_touch
//	Vespidae, Apidae -> no_touch
func NeverSafe(l Lineage) (level string, group string, ok bool) {
	fields := []string{l.Kingdom, l.Phylum, l.Class, l.Order, l.Family, l.Genus}
	for _, f := range fields {
		if strings.EqualFold(f, "Fungi") {
			return models.SafetyPoisonEat, "Fungi", true
		}
	}
	for _, f := range fields {
		if strings.EqualFold(f, "Serpentes") {
			return models.SafetyNoTouch, "Serpentes", true
		}
	}
	if snakeFamilies[strings.ToLower(strings.TrimSpace(l.Family))] {
		return models.SafetyNoTouch, "Serpentes", true
	}
	if strings.EqualFold(l.Order, "Araneae") {
		return models.SafetyNoTouch, "Araneae", true
	}
	switch strings.ToLower(strings.TrimSpace(l.Family)) {
	case "vespidae":
		return models.SafetyNoTouch, "Vespidae", true
	case "apidae":
		return models.SafetyNoTouch, "Apidae", true
	}
	return "", "", false
}

// HintSafety maps the on-device image labels (ML Kit) to a floor. It applies
// even when no provider is called, so a snake photo taken offline of a flaky
// network is never answered as a harmless animal.
func HintSafety(hints []string) (level string, ok bool) {
	level = ""
	for _, h := range hints {
		h = strings.ToLower(strings.TrimSpace(h))
		var l string
		switch {
		case strings.Contains(h, "snake"), strings.Contains(h, "serpent"):
			l = models.SafetyNoTouch
		case strings.Contains(h, "spider"), strings.Contains(h, "arachnid"), strings.Contains(h, "tarantula"):
			l = models.SafetyNoTouch
		case strings.Contains(h, "mushroom"), strings.Contains(h, "fung"), strings.Contains(h, "toadstool"):
			l = models.SafetyPoisonEat
		default:
			continue
		}
		if level == "" || SafetyRank(l) > SafetyRank(level) {
			level = l
		}
	}
	return level, level != ""
}
