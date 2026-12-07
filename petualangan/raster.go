package petualangan

// Cells is a rectangle of grid cells: X ≤ cx < X+W, Y ≤ cy < Y+H.
type Cells struct{ X, Y, W, H int }

// Contains reports whether the cell is inside.
func (c Cells) Contains(x, y int) bool {
	return x >= c.X && y >= c.Y && x < c.X+c.W && y < c.Y+c.H
}

// Distance is the Chebyshev distance from the cell to the nearest cell of c.
func (c Cells) Distance(x, y int) int {
	gap := func(v, lo, size int) int {
		switch {
		case v < lo:
			return lo - v
		case v > lo+size-1:
			return v - (lo + size - 1)
		}
		return 0
	}
	return max(gap(x, c.X, c.W), gap(y, c.Y, c.H))
}

// Footprint is the cells an item covers; a quarter turn swaps width and height.
func Footprint(it Item, m ComponentMeta) Cells {
	w, h := m.W, m.H
	if it.Rot == 90 || it.Rot == 270 {
		w, h = h, w
	}
	return Cells{X: it.X, Y: it.Y, W: w, H: h}
}

// Chebyshev is the king-move distance between two cells.
func Chebyshev(a, b Point) int {
	return max(abs(a[0]-b[0]), abs(a[1]-b[1]))
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// maxLine bounds one segment, so a hostile point list cannot spin: every
// stored point is inside a grid of at most 32 cells.
const maxLine = 4096

// Line is the integer line of design.md D-DOC, both ends included.
func Line(a, b Point) []Point {
	x0, y0, x1, y1 := a[0], a[1], b[0], b[1]
	if Chebyshev(a, b) > maxLine {
		return nil
	}
	dx, sx := abs(x1-x0), 1
	if x0 >= x1 {
		sx = -1
	}
	dy, sy := -abs(y1-y0), 1
	if y0 >= y1 {
		sy = -1
	}
	err := dx + dy
	var out []Point
	for {
		out = append(out, Point{x0, y0})
		if x0 == x1 && y0 == y1 {
			return out
		}
		e2 := 2 * err
		if e2 >= dy {
			err += dy
			x0 += sx
		}
		if e2 <= dx {
			err += dx
			y0 += sy
		}
	}
}

// PathCells is the union of the lines between consecutive points, in order of
// first appearance. A single point covers its own cell.
func PathCells(pts []Point) []Point {
	var out []Point
	seen := map[Point]bool{}
	add := func(p Point) {
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	if len(pts) == 1 {
		add(pts[0])
	}
	for i := 1; i < len(pts); i++ {
		for _, p := range Line(pts[i-1], pts[i]) {
			add(p)
		}
	}
	return out
}
