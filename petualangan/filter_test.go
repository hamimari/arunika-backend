package petualangan

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type filterCase struct {
	Name     string   `json:"name"`
	Text     string   `json:"text"`
	Expected []string `json:"expected"`
}

func TestFilter_Fixtures(t *testing.T) {
	cases := loadFixtures[filterCase](t, "clue_filter_fixtures.json")
	require.GreaterOrEqual(t, len(cases), 80)
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			assert.Equal(t, c.Expected, Filter(c.Text), "text %q", c.Text)
		})
	}
}

func TestNormalise(t *testing.T) {
	assert.Equal(t, "jl melati no 12", Normalise("Jl. Melati no. 12"))
}
