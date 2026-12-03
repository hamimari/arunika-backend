package nature

import (
	"testing"

	"arunika_backend/models"

	"github.com/stretchr/testify/assert"
)

func TestStrictest(t *testing.T) {
	assert.Equal(t, models.SafetyCare, Strictest())
	assert.Equal(t, models.SafetyOK, Strictest(models.SafetyOK))
	assert.Equal(t, models.SafetyNoTouch, Strictest(models.SafetyOK, models.SafetyNoTouch, models.SafetyCare))
	assert.Equal(t, models.SafetyPoisonEat, Strictest(models.SafetyNoTouch, models.SafetyPoisonEat))
	// Bad data can only make an answer stricter.
	assert.Equal(t, models.SafetyPoisonEat, Strictest(models.SafetyOK, "typo"))
}

func TestNeverSafeGroups(t *testing.T) {
	cases := []struct {
		name  string
		l     Lineage
		level string
		group string
	}{
		{"mushroom by kingdom", Lineage{Kingdom: "Fungi", Family: "Amanitaceae"}, models.SafetyPoisonEat, "Fungi"},
		{"cobra by family", Lineage{Class: "Reptilia", Order: "Squamata", Family: "Elapidae"}, models.SafetyNoTouch, "Serpentes"},
		{"python by family, any case", Lineage{Family: "PYTHONIDAE"}, models.SafetyNoTouch, "Serpentes"},
		{"snake named by suborder", Lineage{Order: "Serpentes"}, models.SafetyNoTouch, "Serpentes"},
		{"spider", Lineage{Class: "Arachnida", Order: "Araneae"}, models.SafetyNoTouch, "Araneae"},
		{"wasp", Lineage{Order: "Hymenoptera", Family: "Vespidae"}, models.SafetyNoTouch, "Vespidae"},
		{"bee", Lineage{Order: "Hymenoptera", Family: "Apidae"}, models.SafetyNoTouch, "Apidae"},
	}
	for _, c := range cases {
		level, group, ok := NeverSafe(c.l)
		assert.True(t, ok, c.name)
		assert.Equal(t, c.level, level, c.name)
		assert.Equal(t, c.group, group, c.name)
	}

	for _, l := range []Lineage{
		{Kingdom: "Plantae", Family: "Rosaceae"},
		{Order: "Lepidoptera", Family: "Nymphalidae"},
		{Order: "Diptera", Family: "Syrphidae"}, // hover fly: safe on its own, see the engine test
		{},
	} {
		_, _, ok := NeverSafe(l)
		assert.False(t, ok, "%+v", l)
	}
}

func TestHintSafety(t *testing.T) {
	level, ok := HintSafety([]string{"Flower", "Snake"})
	assert.True(t, ok)
	assert.Equal(t, models.SafetyNoTouch, level)

	level, _ = HintSafety([]string{"Spider", "Mushroom"})
	assert.Equal(t, models.SafetyPoisonEat, level, "the strictest hint wins")

	level, ok = HintSafety([]string{"Toadstool"})
	assert.True(t, ok)
	assert.Equal(t, models.SafetyPoisonEat, level)

	_, ok = HintSafety([]string{"Flower", "Leaf", "Insect"})
	assert.False(t, ok)
	_, ok = HintSafety(nil)
	assert.False(t, ok)
}
