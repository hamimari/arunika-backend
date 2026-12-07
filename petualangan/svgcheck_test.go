package petualangan

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type svgCase struct {
	Name     string  `json:"name"`
	SVG      string  `json:"svg"`
	MaxBytes int     `json:"max_bytes"`
	Expected *string `json:"expected"`
}

func TestCheckSVG_Fixtures(t *testing.T) {
	cases := loadFixtures[svgCase](t, "svg_fixtures.json")
	require.GreaterOrEqual(t, len(cases), 25)
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			err := CheckSVG([]byte(c.SVG), c.MaxBytes)
			if c.Expected == nil {
				assert.NoError(t, err)
				return
			}
			var se *SVGError
			require.ErrorAs(t, err, &se)
			assert.Equal(t, *c.Expected, se.Reason)
		})
	}
}

func TestCheckSVG_Bytes(t *testing.T) {
	ok := `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 1 1"/>`
	assert.NoError(t, CheckSVG([]byte("\xef\xbb\xbf"+ok), 100))
	assert.EqualError(t, CheckSVG([]byte(ok+"\xff"), 100), "invalid svg: not_svg")
	assert.EqualError(t, CheckSVG([]byte(ok+"\x00"), 100), "invalid svg: not_svg")
	assert.EqualError(t, CheckSVG([]byte(ok+ok), 200), "invalid svg: not_svg")
	assert.EqualError(t, CheckSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 1 1" id="a" id="b"/>`), 200), "invalid svg: attr:id")
}
