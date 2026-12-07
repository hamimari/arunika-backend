package petualangan

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestLine_Octants(t *testing.T) {
	for _, end := range []Point{{3, 1}, {1, 3}, {-1, 3}, {-3, 1}, {-3, -1}, {-1, -3}, {1, -3}, {3, -1}} {
		cells := Line(Point{0, 0}, end)
		assert.Equal(t, Point{0, 0}, cells[0], "%v", end)
		assert.Equal(t, end, cells[len(cells)-1], "%v", end)
		assert.Len(t, cells, 4, "%v", end)
		for i := 1; i < len(cells); i++ {
			assert.Equal(t, 1, Chebyshev(cells[i-1], cells[i]), "%v is connected", end)
		}
	}
	assert.Equal(t, []Point{{0, 0}, {0, 1}, {1, 2}, {1, 3}, {1, 4}, {2, 5}, {2, 6}}, Line(Point{0, 0}, Point{2, 6}))
	assert.Nil(t, Line(Point{0, 0}, Point{1 << 30, 0}), "a hostile segment does not spin")
}

func TestPathCells(t *testing.T) {
	assert.Equal(t, []Point{{2, 2}}, PathCells([]Point{{2, 2}}))
	assert.Equal(t, []Point{{2, 2}}, PathCells([]Point{{2, 2}, {2, 2}}))
	assert.Equal(t, []Point{{0, 0}, {1, 0}, {2, 0}}, PathCells([]Point{{0, 0}, {2, 0}, {0, 0}}))
	assert.Empty(t, PathCells(nil))
}

func TestFootprintAndDistance(t *testing.T) {
	m := ComponentMeta{W: 2, H: 1}
	assert.Equal(t, Cells{X: 1, Y: 1, W: 2, H: 1}, Footprint(Item{X: 1, Y: 1}, m))
	assert.Equal(t, Cells{X: 1, Y: 1, W: 1, H: 2}, Footprint(Item{X: 1, Y: 1, Rot: 270}, m))
	c := Cells{X: 2, Y: 2, W: 2, H: 2}
	assert.Zero(t, c.Distance(3, 3))
	assert.Equal(t, 2, c.Distance(0, 3))
	assert.Equal(t, 3, c.Distance(5, 6))
}
