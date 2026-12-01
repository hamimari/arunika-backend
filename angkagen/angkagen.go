// Package angkagen generates Belajar Angka "Hitung Benda" questions.
//
// Questions are never stored: a session keeps only a seed and its snapshots
// (objects, distractor objects, weak counts), and this deterministic
// generator turns (level settings, snapshots, seed) into the same questions
// on the server, in the app (lib/core/angka, Dart) and in the backoffice
// preview. It uses only 32-bit integer arithmetic, so the Go and Dart
// versions agree bit for bit; testdata/generator_golden.json is the parity
// fixture both test suites replay.
package angkagen

// Area is the logical box pictures are placed in; clients scale it to fit.
const (
	AreaWidth  = 320
	AreaHeight = 240
	// Gap is the minimum free space between two scattered pictures.
	Gap = 12
	// ScatterTries is how many candidates a picture gets before the
	// question falls back to a jittered grid.
	ScatterTries = 30
	// RowGap is the space between pictures in row layouts.
	RowGap = 8
	// Margin is kept free on each side in row layouts.
	Margin = 8
	// EasyFirst is how many of the smallest counts lead when easy-first is on.
	EasyFirst = 3
	// TenFrameCell is a ten-frame cell's side; TenFrameGap the space between
	// cells, TenFrameSpace the space between the two frames.
	TenFrameCell  = 40
	TenFrameGap   = 4
	TenFrameSpace = 16
)

// Layouts. LayoutRowsV1 is v1's name for LayoutRow.
const (
	LayoutRow      = "row"
	LayoutDice     = "dice"
	LayoutTwoRows  = "two_rows"
	LayoutScatter  = "scatter"
	LayoutCircle   = "circle"
	LayoutTenFrame = "ten_frame"
	LayoutMixed    = "mixed"
	LayoutRowsV1   = "rows"
)

// Layouts lists every layout a level can use.
var Layouts = []string{LayoutRow, LayoutDice, LayoutTwoRows, LayoutScatter, LayoutCircle, LayoutTenFrame, LayoutMixed}

// NormalizeLayout maps v1 names onto v1.1 ones and leaves the rest as is.
func NormalizeLayout(l string) string {
	if l == LayoutRowsV1 {
		return LayoutRow
	}
	return l
}

// Rand is mulberry32.
type Rand struct{ state uint32 }

func NewRand(seed uint32) *Rand { return &Rand{state: seed} }

// Next returns the next 32-bit value.
func (r *Rand) Next() uint32 {
	r.state += 0x6D2B79F5
	t := r.state
	t = (t ^ (t >> 15)) * (t | 1)
	t = (t + (t^(t>>7))*(t|61)) ^ t
	return t ^ (t >> 14)
}

// Intn returns a value in [0, n).
func (r *Rand) Intn(n int) int { return int(r.Next() % uint32(n)) }

func (r *Rand) shuffle(s []int) {
	for i := len(s) - 1; i > 0; i-- {
		j := r.Intn(i + 1)
		s[i], s[j] = s[j], s[i]
	}
}

// Params are a level's generation settings plus a session's seed and
// snapshots.
type Params struct {
	Min           int      `json:"min"`
	Max           int      `json:"max"`
	Count         int      `json:"count"`
	ObjectIDs     []string `json:"object_ids"`
	Layout        string   `json:"layout"`
	DistractorIDs []string `json:"distractor_ids,omitempty"`
	DistractorMin int      `json:"distractor_min,omitempty"`
	DistractorMax int      `json:"distractor_max,omitempty"`
	ReviewCount   int      `json:"review_count,omitempty"`
	ReviewMin     int      `json:"review_min,omitempty"`
	ReviewMax     int      `json:"review_max,omitempty"`
	EasyFirst     bool     `json:"easy_first,omitempty"`
	Weak          []int    `json:"weak,omitempty"`
	Seed          uint32   `json:"seed"`
}

// Point is a picture's centre in the AreaWidth × AreaHeight box.
type Point struct {
	X int `json:"x"`
	Y int `json:"y"`
}

// Question is one generated question: Count pictures of ObjectID at Points,
// plus, on mixed levels, DistractorPoints pictures of DistractorID that are
// not counted. Cells are the empty ten-frame cells to draw.
type Question struct {
	Count            int     `json:"count"`
	ObjectID         string  `json:"object_id"`
	Size             int     `json:"size"`
	Layout           string  `json:"layout"`
	Points           []Point `json:"points"`
	DistractorID     string  `json:"distractor_id,omitempty"`
	DistractorPoints []Point `json:"distractor_points,omitempty"`
	Cells            []Point `json:"cells,omitempty"`
	Review           bool    `json:"review,omitempty"`
}

// PictureSize is the largest picture side for a question showing n pictures
// in total; row layouts shrink it further to fit.
func PictureSize(n int) int {
	switch {
	case n <= 3:
		return 64
	case n <= 5:
		return 56
	case n <= 10:
		return 44
	case n <= 15:
		return 34
	default:
		return 28
	}
}

// PickOptions are the three answers offered on a pick-from-3 level.
func PickOptions(count int) []int {
	if count <= 1 {
		return []int{1, 2, 3}
	}
	return []int{count - 1, count, count + 1}
}

// MaxReview is the most review questions a level of n questions may have:
// each needs a main question between it and the next, after the easy ones.
func MaxReview(n int) int {
	if n <= EasyFirst {
		return 0
	}
	m := (n - EasyFirst) / 2
	if m > 5 {
		m = 5
	}
	return m
}

// WeakLimit is the most bag entries weak counts may replace.
func WeakLimit(questions int) int { return (3*questions + 9) / 10 }

type spec struct {
	count  int
	review bool
}

// Generate returns p.Count questions. The PRNG is used in a fixed order: the
// main bag (remainder shuffle, bag shuffle), the review bag (same), then per
// question its object, on mixed levels its distractor count and object, and
// its positions.
func Generate(p Params) []Question {
	r := NewRand(p.Seed)
	specs := counts(r, p)
	layout := NormalizeLayout(p.Layout)
	out := make([]Question, len(specs))
	prev := -1
	for i, s := range specs {
		q := Question{Count: s.count, Layout: layout, Review: s.review}
		if len(p.ObjectIDs) > 0 {
			idx := r.Intn(len(p.ObjectIDs))
			if idx == prev && len(p.ObjectIDs) > 1 {
				idx = (idx + 1) % len(p.ObjectIDs)
			}
			prev = idx
			q.ObjectID = p.ObjectIDs[idx]
		}
		d := 0
		if layout == LayoutMixed && len(p.DistractorIDs) > 0 && p.DistractorMin >= 0 && p.DistractorMax >= p.DistractorMin {
			d = p.DistractorMin + r.Intn(p.DistractorMax-p.DistractorMin+1)
			idx := r.Intn(len(p.DistractorIDs))
			if p.DistractorIDs[idx] == q.ObjectID && len(p.DistractorIDs) > 1 {
				idx = (idx + 1) % len(p.DistractorIDs)
			}
			if d > 0 {
				q.DistractorID = p.DistractorIDs[idx]
			}
		}
		place(r, &q, d)
		out[i] = q
	}
	return out
}

// counts builds the question counts: the main bag, weak weighting, easy
// first, repeat spreading, then review questions spread through the rest.
func counts(r *Rand, p Params) []spec {
	review := p.ReviewCount
	if p.ReviewMin < 1 || p.ReviewMax < p.ReviewMin {
		review = 0
	}
	if review > p.Count-1 {
		review = p.Count - 1
	}
	if review < 0 {
		review = 0
	}
	main := p.Count - review
	bag := fillBag(r, p.Min, p.Max, main)
	bag = applyWeak(bag, p.Weak, p.Min, p.Max, WeakLimit(main))
	if p.EasyFirst {
		bag = easyFront(bag)
	}
	bag = spreadRepeats(bag)
	rv := []int{}
	if review > 0 {
		rv = spreadRepeats(fillBag(r, p.ReviewMin, p.ReviewMax, review))
	}
	out := make([]spec, 0, len(bag)+len(rv))
	base := EasyFirst
	if base > len(bag) {
		base = len(bag)
	}
	// Review k goes before main question at[k]; each at least one main
	// question after the previous, so two reviews never touch.
	span := len(bag) - base
	at := make([]int, len(rv))
	for k := range rv {
		at[k] = base + (k+1)*span/(len(rv)+1)
		if k > 0 && at[k] <= at[k-1] {
			at[k] = at[k-1] + 1
		}
		if at[k] > len(bag) {
			at[k] = len(bag)
		}
	}
	k := 0
	for i := 0; i <= len(bag); i++ {
		for k < len(rv) && at[k] == i {
			out = append(out, spec{count: rv[k], review: true})
			k++
		}
		if i < len(bag) {
			out = append(out, spec{count: bag[i]})
		}
	}
	return out
}

// fillBag holds n/R full copies of min..max plus the first n%R values of a
// shuffled copy, shuffled.
func fillBag(r *Rand, min, max, n int) []int {
	if n <= 0 || max < min {
		return []int{}
	}
	span := max - min + 1
	full := make([]int, span)
	for i := range full {
		full[i] = min + i
	}
	bag := make([]int, 0, n)
	for c := 0; c < n/span; c++ {
		bag = append(bag, full...)
	}
	if rem := n % span; rem > 0 {
		extra := append([]int(nil), full...)
		r.shuffle(extra)
		bag = append(bag, extra[:rem]...)
	}
	r.shuffle(bag)
	return bag
}

// applyWeak replaces up to limit bag entries with the weak counts in
// min..max, cycling through them in order. Each replacement takes, from the
// end of the bag, a value that isn't weak and still appears more than once,
// so every count keeps at least one appearance. It stops before a weak count
// would fill more than half the bag, which would force repeats.
func applyWeak(bag, weak []int, min, max, limit int) []int {
	ws := []int{}
	isWeak := map[int]bool{}
	for _, w := range weak {
		if w >= min && w <= max && !isWeak[w] {
			isWeak[w] = true
			ws = append(ws, w)
		}
	}
	if len(ws) == 0 {
		return bag
	}
	out := append([]int(nil), bag...)
	for k := 0; k < limit; k++ {
		seen := map[int]int{}
		for _, v := range out {
			seen[v]++
		}
		at := -1
		for i := len(out) - 1; i >= 0; i-- {
			if !isWeak[out[i]] && seen[out[i]] > 1 {
				at = i
				break
			}
		}
		w := ws[k%len(ws)]
		if at < 0 || 2*(seen[w]+1) > len(out) {
			break
		}
		out[at] = w
	}
	return out
}

// easyFront moves EasyFirst small values to the front: each step takes the
// smallest remaining value that differs from the one before it (the
// smallest overall when none does), earliest first on ties. The rest keep
// their order. So 1–3 starts 1, 2, 1 rather than 1, 1, 1.
func easyFront(bag []int) []int {
	n := EasyFirst
	if n > len(bag) {
		n = len(bag)
	}
	taken := make([]bool, len(bag))
	out := make([]int, 0, len(bag))
	for k := 0; k < n; k++ {
		best, any := -1, -1
		for i, v := range bag {
			if taken[i] {
				continue
			}
			if any < 0 || v < bag[any] {
				any = i
			}
			if (k == 0 || v != out[k-1]) && (best < 0 || v < bag[best]) {
				best = i
			}
		}
		if best < 0 {
			best = any
		}
		taken[best] = true
		out = append(out, bag[best])
	}
	for i, v := range bag {
		if !taken[i] {
			out = append(out, v)
		}
	}
	return out
}

// spreadRepeats re-reads bag in order, each step taking the first remaining
// value that differs from the previous one — unless one value fills more
// than half of what remains, which must then go next. No two neighbours are
// equal whenever such an order exists (only R = 1 forces repeats).
func spreadRepeats(bag []int) []int {
	rest := append([]int(nil), bag...)
	out := make([]int, 0, len(bag))
	for len(rest) > 0 {
		pick := -1
		counts := map[int]int{}
		for _, v := range rest {
			counts[v]++
		}
		for i, v := range rest {
			if counts[v]*2 > len(rest) {
				pick = i
				break
			}
		}
		if pick < 0 {
			pick = 0
			for i, v := range rest {
				if len(out) == 0 || v != out[len(out)-1] {
					pick = i
					break
				}
			}
		}
		out = append(out, rest[pick])
		rest = append(rest[:pick], rest[pick+1:]...)
	}
	return out
}

// place fills q's size and positions for its layout; d distractors join the
// pictures on mixed levels.
func place(r *Rand, q *Question, d int) {
	n := q.Count
	t := n + d
	size := PictureSize(t)
	switch q.Layout {
	case LayoutRow:
		q.Size, q.Points = rowLayout(size, n)
	case LayoutTwoRows:
		per := 5
		if n > 10 {
			per = 10
		}
		q.Size, q.Points = leftRows(size, n, per)
	case LayoutDice:
		if n > 6 {
			q.Size, q.Points = rowLayout(size, n)
		} else {
			q.Size, q.Points = size, dice(n, size)
		}
	case LayoutCircle:
		q.Size, q.Points = size, circle(n, size)
	case LayoutTenFrame:
		q.Cells = tenFrameCells()
		q.Size = TenFrameCell - 8
		q.Points = append([]Point{}, q.Cells[:clamp(n, 0, len(q.Cells))]...)
	case LayoutMixed:
		pts := scatterOrGrid(r, t, &size)
		q.Size = size
		order := make([]int, t)
		for i := range order {
			order[i] = i
		}
		r.shuffle(order)
		isDistractor := make([]bool, t)
		for _, i := range order[:d] {
			isDistractor[i] = true
		}
		q.Points = make([]Point, 0, n)
		for i, p := range pts {
			if isDistractor[i] {
				q.DistractorPoints = append(q.DistractorPoints, p)
			} else {
				q.Points = append(q.Points, p)
			}
		}
	default: // scatter, and anything unknown
		q.Layout = LayoutScatter
		q.Points = scatterOrGrid(r, n, &size)
		q.Size = size
	}
	if q.Points == nil {
		q.Points = []Point{}
	}
}

func clamp(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// fitSize is the largest side up to max for which width(side) fits the area
// between the margins.
func fitSize(max int, width func(int) int) int {
	s := max
	for s > 8 && width(s) > AreaWidth-2*Margin {
		s--
	}
	return s
}

// rowLayout is one centred row up to 5 pictures, else two (the top one
// taking the extra picture), the block centred vertically.
func rowLayout(max, n int) (int, []Point) {
	lens := []int{n}
	if n > 5 {
		lens = []int{(n + 1) / 2, n / 2}
	}
	widest := lens[0]
	size := fitSize(max, func(s int) int { return widest*s + (widest-1)*RowGap })
	height := len(lens)*size + (len(lens)-1)*Gap
	y := (AreaHeight-height)/2 + size/2
	pts := make([]Point, 0, n)
	for _, k := range lens {
		width := k*size + (k-1)*RowGap
		x := (AreaWidth-width)/2 + size/2
		for i := 0; i < k; i++ {
			pts = append(pts, Point{X: x + i*(size+RowGap), Y: y})
		}
		y += size + Gap
	}
	return size, pts
}

// leftRows lays n pictures out in rows of per, left-aligned in a centred
// block, with an extra half-picture gap after every 5 so "5 and the rest"
// stays visible.
func leftRows(max, n, per int) (int, []Point) {
	groups := (per - 1) / 5
	size := fitSize(max, func(s int) int { return per*s + (per-1)*RowGap + groups*(s/2) })
	lines := (n + per - 1) / per
	if lines < 1 {
		lines = 1
	}
	width := per*size + (per-1)*RowGap + groups*(size/2)
	height := lines*size + (lines-1)*Gap
	x0 := (AreaWidth-width)/2 + size/2
	y := (AreaHeight-height)/2 + size/2
	pts := make([]Point, 0, n)
	for i := 0; i < n; i++ {
		col := i % per
		if col == 0 && i > 0 {
			y += size + Gap
		}
		pts = append(pts, Point{X: x0 + col*(size+RowGap) + (col/5)*(size/2), Y: y})
	}
	return size, pts
}

// dicePips are the 3 × 3 grid cells (column, row) of each dice face.
var dicePips = [][][2]int{
	{},
	{{1, 1}},
	{{0, 0}, {2, 2}},
	{{0, 0}, {1, 1}, {2, 2}},
	{{0, 0}, {2, 0}, {0, 2}, {2, 2}},
	{{0, 0}, {2, 0}, {1, 1}, {0, 2}, {2, 2}},
	{{0, 0}, {2, 0}, {0, 1}, {2, 1}, {0, 2}, {2, 2}},
}

func dice(n, size int) []Point {
	step := size + 16
	box := 2*step + size
	ox := (AreaWidth-box)/2 + size/2
	oy := (AreaHeight-box)/2 + size/2
	pts := make([]Point, 0, n)
	for _, c := range dicePips[clamp(n, 0, 6)] {
		pts = append(pts, Point{X: ox + c[0]*step, Y: oy + c[1]*step})
	}
	return pts
}

// cos5 holds round(1000 × cos(5° × i)) for i = 0..18.
var cos5 = []int{1000, 996, 985, 966, 940, 906, 866, 819, 766, 707, 643, 574, 500, 423, 342, 259, 174, 87, 0}

// cosStep is 1000 × cos(5° × a), for any a.
func cosStep(a int) int {
	a = ((a % 72) + 72) % 72
	switch {
	case a <= 18:
		return cos5[a]
	case a <= 36:
		return -cos5[36-a]
	case a <= 54:
		return -cos5[a-36]
	default:
		return cos5[72-a]
	}
}

// circle puts n pictures on a circle, starting at the top and going
// clockwise, in 5° steps; a single picture sits in the middle.
func circle(n, size int) []Point {
	cx, cy := AreaWidth/2, AreaHeight/2
	if n <= 1 {
		if n == 1 {
			return []Point{{X: cx, Y: cy}}
		}
		return []Point{}
	}
	side := AreaWidth
	if AreaHeight < side {
		side = AreaHeight
	}
	radius := side/2 - size/2 - 8
	pts := make([]Point, 0, n)
	for k := 0; k < n; k++ {
		a := (k*72 + n/2) / n
		pts = append(pts, Point{
			X: cx + radius*cosStep(a+54)/1000,
			Y: cy - radius*cosStep(a)/1000,
		})
	}
	return pts
}

// tenFrameCells are the centres of two stacked 2 × 5 frames, row by row.
func tenFrameCells() []Point {
	fw := 5*TenFrameCell + 4*TenFrameGap
	fh := 2*TenFrameCell + TenFrameGap
	ox := (AreaWidth-fw)/2 + TenFrameCell/2
	oy := (AreaHeight-(2*fh+TenFrameSpace))/2 + TenFrameCell/2
	cells := make([]Point, 0, 20)
	for f := 0; f < 2; f++ {
		for i := 0; i < 10; i++ {
			cells = append(cells, Point{
				X: ox + (i%5)*(TenFrameCell+TenFrameGap),
				Y: oy + f*(fh+TenFrameSpace) + (i/5)*(TenFrameCell+TenFrameGap),
			})
		}
	}
	return cells
}

// scatterOrGrid scatters t pictures, falling back to a jittered grid (which
// may shrink *size to fit its cells).
func scatterOrGrid(r *Rand, t int, size *int) []Point {
	if pts, ok := scatter(r, t, *size); ok {
		return pts
	}
	return jitterGrid(r, t, size)
}

// scatter places n pictures by dart throwing; ok is false when one picture
// found no free spot in ScatterTries candidates.
func scatter(r *Rand, n, size int) ([]Point, bool) {
	minDist := (size + Gap) * (size + Gap)
	half := size / 2
	pts := make([]Point, 0, n)
	for k := 0; k < n; k++ {
		placed := false
		for try := 0; try < ScatterTries; try++ {
			c := Point{
				X: half + r.Intn(AreaWidth-size+1),
				Y: half + r.Intn(AreaHeight-size+1),
			}
			free := true
			for _, q := range pts {
				dx, dy := c.X-q.X, c.Y-q.Y
				if dx*dx+dy*dy < minDist {
					free = false
					break
				}
			}
			if free {
				pts = append(pts, c)
				placed = true
				break
			}
		}
		if !placed {
			return nil, false
		}
	}
	return pts, true
}

// jitterGrid puts t pictures in shuffled cells of a grid, each nudged by a
// random offset inside its cell, so no two overlap.
func jitterGrid(r *Rand, t int, size *int) []Point {
	cols := 5
	if t <= 6 {
		cols = 3
	} else if t <= 12 {
		cols = 4
	}
	rows := (t + cols - 1) / cols
	cw, ch := AreaWidth/cols, AreaHeight/rows
	s := *size
	if cw-Gap < s {
		s = cw - Gap
	}
	if ch-Gap < s {
		s = ch - Gap
	}
	*size = s
	slots := make([]int, cols*rows)
	for i := range slots {
		slots[i] = i
	}
	r.shuffle(slots)
	pts := make([]Point, 0, t)
	for i := 0; i < t; i++ {
		c, row := slots[i]%cols, slots[i]/cols
		pts = append(pts, Point{
			X: c*cw + Gap/2 + s/2 + r.Intn(cw-s-Gap+1),
			Y: row*ch + Gap/2 + s/2 + r.Intn(ch-s-Gap+1),
		})
	}
	return pts
}
