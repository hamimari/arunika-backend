package angkagen

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var update = flag.Bool("update", false, "rewrite testdata/generator_golden.json")

const goldenPath = "testdata/generator_golden.json"

// goldenCase stores each question compactly as
// [count, object_id, size, layout, [x1, y1, …], distractor_id,
// [dx1, dy1, …], cell_count, review].
type goldenCase struct {
	Params    Params            `json:"params"`
	Questions []json.RawMessage `json:"questions"`
}

func flat(pts []Point) []int {
	out := make([]int, 0, 2*len(pts))
	for _, p := range pts {
		out = append(out, p.X, p.Y)
	}
	return out
}

func compact(qs []Question) []json.RawMessage {
	out := make([]json.RawMessage, len(qs))
	for i, q := range qs {
		review := 0
		if q.Review {
			review = 1
		}
		out[i], _ = json.Marshal([]interface{}{
			q.Count, q.ObjectID, q.Size, q.Layout, flat(q.Points),
			q.DistractorID, flat(q.DistractorPoints), len(q.Cells), review,
		})
	}
	return out
}

// randomParams draws a level the backoffice could publish: a layout within
// its range limit, distractors only on mixed, review below the range.
func randomParams(r *Rand, objects []string) Params {
	layout := Layouts[r.Intn(len(Layouts))]
	maxFor := map[string]int{
		LayoutDice: 6, LayoutRow: 10, LayoutCircle: 10, LayoutScatter: 15,
		LayoutTwoRows: 20, LayoutTenFrame: 20, LayoutMixed: 15,
	}[layout]
	hi := 1 + r.Intn(maxFor)
	lo := 1 + r.Intn(hi)
	p := Params{
		Min: lo, Max: hi, Count: 5 + r.Intn(16), Layout: layout,
		ObjectIDs: objects[:1+r.Intn(len(objects))], EasyFirst: r.Intn(2) == 0,
	}
	if layout == LayoutMixed {
		p.DistractorIDs = []string{"pisang", "bola"}[:1+r.Intn(2)]
		p.DistractorMin = 1 + r.Intn(3)
		p.DistractorMax = p.DistractorMin + r.Intn(3)
		if p.Max+p.DistractorMax > 20 {
			p.DistractorMax = 20 - p.Max
			if p.DistractorMin > p.DistractorMax {
				p.DistractorMin = p.DistractorMax
			}
		}
	}
	// Publish allows 2 × review ≤ questions − 3 (MaxReview).
	if lo > 1 && r.Intn(2) == 0 && MaxReview(p.Count) > 0 {
		p.ReviewCount = 1 + r.Intn(MaxReview(p.Count))
		p.ReviewMin, p.ReviewMax = 1, lo-1
	}
	if r.Intn(2) == 0 {
		for k := 0; k < 1+r.Intn(3); k++ {
			p.Weak = append(p.Weak, lo+r.Intn(hi-lo+1))
		}
	}
	p.Seed = r.Next()
	return p
}

// goldenParams builds the fixture inputs from a fixed seed, forcing the
// design's 16 levels and edge shapes into the first cases.
func goldenParams() []Params {
	r := NewRand(2026)
	objects := []string{"apel", "bola", "ikan", "bebek"}
	fixed := []Params{
		{Min: 1, Max: 3, Count: 10, Layout: LayoutRow, EasyFirst: true},
		{Min: 1, Max: 3, Count: 10, Layout: LayoutScatter, EasyFirst: true},
		{Min: 1, Max: 5, Count: 10, Layout: LayoutRow, EasyFirst: true, Weak: []int{4, 5}},
		{Min: 1, Max: 5, Count: 10, Layout: LayoutDice, EasyFirst: true},
		{Min: 1, Max: 5, Count: 10, Layout: LayoutScatter, EasyFirst: true},
		{Min: 1, Max: 5, Count: 10, Layout: LayoutMixed, DistractorIDs: []string{"pisang"}, DistractorMin: 2, DistractorMax: 3},
		{Min: 6, Max: 10, Count: 10, Layout: LayoutRow, ReviewCount: 2, ReviewMin: 1, ReviewMax: 5},
		{Min: 6, Max: 10, Count: 10, Layout: LayoutTwoRows, ReviewCount: 2, ReviewMin: 1, ReviewMax: 5},
		{Min: 6, Max: 10, Count: 10, Layout: LayoutScatter, ReviewCount: 2, ReviewMin: 1, ReviewMax: 5},
		{Min: 1, Max: 10, Count: 10, Layout: LayoutMixed, DistractorIDs: []string{"pisang", "bola"}, DistractorMin: 3, DistractorMax: 4},
		{Min: 1, Max: 10, Count: 10, Layout: LayoutCircle},
		{Min: 11, Max: 15, Count: 10, Layout: LayoutTenFrame, ReviewCount: 2, ReviewMin: 1, ReviewMax: 10},
		{Min: 11, Max: 20, Count: 10, Layout: LayoutTenFrame, ReviewCount: 2, ReviewMin: 1, ReviewMax: 10},
		{Min: 11, Max: 20, Count: 10, Layout: LayoutTwoRows, ReviewCount: 2, ReviewMin: 1, ReviewMax: 10},
		{Min: 11, Max: 15, Count: 10, Layout: LayoutScatter, ReviewCount: 2, ReviewMin: 1, ReviewMax: 10},
		{Min: 11, Max: 16, Count: 10, Layout: LayoutMixed, DistractorIDs: []string{"pisang"}, DistractorMin: 4, DistractorMax: 4},
		{Min: 3, Max: 3, Count: 5, Layout: LayoutScatter}, // R = 1
		{Min: 1, Max: 20, Count: 5, Layout: LayoutRowsV1}, // R > n, v1 name
		{Min: 1, Max: 2, Count: 20, Layout: LayoutCircle}, // many repeats
		{Min: 1, Max: 3, Count: 10, Layout: LayoutRow, Weak: []int{3}},
	}
	var out []Params
	for i := 0; i < 600; i++ {
		var p Params
		if i < len(fixed) {
			p = fixed[i]
			p.ObjectIDs = objects[:1+i%len(objects)]
			p.Seed = r.Next()
		} else {
			p = randomParams(r, objects)
		}
		out = append(out, p)
	}
	return out
}

func TestGolden(t *testing.T) {
	params := goldenParams()
	if *update {
		cases := make([]goldenCase, len(params))
		for i, p := range params {
			cases[i] = goldenCase{Params: p, Questions: compact(Generate(p))}
		}
		b, err := json.Marshal(cases)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(goldenPath, b, 0o644))
	}
	b, err := os.ReadFile(goldenPath)
	require.NoError(t, err)
	var cases []goldenCase
	require.NoError(t, json.Unmarshal(b, &cases))
	require.GreaterOrEqual(t, len(cases), 600)
	for i, c := range cases {
		assert.Equal(t, c.Questions, compact(Generate(c.Params)), "case %d", i)
	}
}

func TestMulberry32KnownValues(t *testing.T) {
	// Reference values from the canonical JavaScript mulberry32.
	r := NewRand(1)
	assert.Equal(t, []uint32{2693262067, 11749833, 2265367787}, []uint32{r.Next(), r.Next(), r.Next()})
}

func requireApart(t *testing.T, pts []Point, min int, name string) {
	for a, pa := range pts {
		for _, pb := range pts[a+1:] {
			dx, dy := pa.X-pb.X, pa.Y-pb.Y
			require.GreaterOrEqual(t, dx*dx+dy*dy, min*min, name)
		}
	}
}

func TestProperties(t *testing.T) {
	r := NewRand(99)
	objects := []string{"a", "b", "c"}
	for i := 0; i < 10000; i++ {
		p := randomParams(r, objects)
		qs := Generate(p)
		name := fmt.Sprintf("case %d %+v", i, p)
		require.Len(t, qs, p.Count, name)
		require.Equal(t, qs, Generate(p), name)

		reviews := 0
		seen := map[int]int{}
		freq := map[int]int{}
		for k, q := range qs {
			if q.Review {
				reviews++
				require.True(t, q.Count >= p.ReviewMin && q.Count <= p.ReviewMax, name)
				lead := EasyFirst
				if main := p.Count - p.ReviewCount; main < lead {
					lead = main
				}
				require.GreaterOrEqual(t, k, lead, "review never leads: "+name)
			} else {
				require.True(t, q.Count >= p.Min && q.Count <= p.Max, name)
				seen[q.Count]++
			}
			freq[q.Count]++
			if k > 0 && len(p.ObjectIDs) > 1 {
				require.NotEqual(t, qs[k-1].ObjectID, q.ObjectID, name)
			}
			require.Len(t, q.Points, q.Count, name)
			all := append(append([]Point{}, q.Points...), q.DistractorPoints...)
			for _, pt := range all {
				require.True(t, pt.X-q.Size/2 >= 0 && pt.X+q.Size/2 <= AreaWidth, name)
				require.True(t, pt.Y-q.Size/2 >= 0 && pt.Y+q.Size/2 <= AreaHeight, name)
			}
			switch q.Layout {
			case LayoutScatter, LayoutMixed:
				requireApart(t, all, q.Size+Gap, name)
			default:
				requireApart(t, all, q.Size, name)
			}
			if q.Layout == LayoutMixed {
				require.Equal(t, q.DistractorID == "", len(q.DistractorPoints) == 0, name)
				require.NotEqual(t, q.ObjectID, q.DistractorID, name)
			} else {
				require.Empty(t, q.DistractorPoints, name)
			}
		}
		require.Equal(t, p.ReviewCount, reviews, name)
		main := p.Count - p.ReviewCount
		span := p.Max - p.Min + 1
		if span <= main {
			require.Len(t, seen, span, "every value covered: "+name)
		}
		top := 0
		for _, c := range freq {
			if c > top {
				top = c
			}
		}
		if span > 1 && 2*top <= p.Count {
			for k := 1; k < len(qs); k++ {
				require.NotEqual(t, qs[k-1].Count, qs[k].Count, "no repeats: "+name)
			}
		}
	}
}

func TestEasyFirst(t *testing.T) {
	for seed := uint32(0); seed < 200; seed++ {
		qs := Generate(Params{Min: 1, Max: 5, Count: 10, Layout: LayoutRow, EasyFirst: true, Seed: seed})
		// The bag holds two of each count; the three smallest are 1, 1, 2,
		// spread to 1, 2, 1.
		assert.Equal(t, []int{1, 2, 1}, []int{qs[0].Count, qs[1].Count, qs[2].Count}, "seed %d", seed)
	}
}

func TestWeakWeighting(t *testing.T) {
	more := 0
	for seed := uint32(0); seed < 200; seed++ {
		base := Generate(Params{Min: 1, Max: 5, Count: 10, Layout: LayoutRow, Seed: seed})
		qs := Generate(Params{Min: 1, Max: 5, Count: 10, Layout: LayoutRow, Weak: []int{4, 5}, Seed: seed})
		n, b := 0, 0
		seen := map[int]bool{}
		for i := range qs {
			seen[qs[i].Count] = true
			if qs[i].Count >= 4 {
				n++
			}
			if base[i].Count >= 4 {
				b++
			}
		}
		assert.Len(t, seen, 5, "every count still appears")
		assert.LessOrEqual(t, n-b, WeakLimit(10))
		if n > b {
			more++
		}
	}
	assert.Equal(t, 200, more)
}

func TestReviewPlacement(t *testing.T) {
	qs := Generate(Params{Min: 6, Max: 10, Count: 10, Layout: LayoutRow, ReviewCount: 2, ReviewMin: 1, ReviewMax: 5, Seed: 7})
	var at []int
	for i, q := range qs {
		if q.Review {
			at = append(at, i)
		}
	}
	// main = 8, base 3, span 5: before main index 3 + 5/3 = 4 and
	// 3 + 10/3 = 6, which is output index 7 after the first insert.
	assert.Equal(t, []int{4, 7}, at)
}

func TestLayouts(t *testing.T) {
	t.Run("dice five", func(t *testing.T) {
		pts := dice(5, 56)
		assert.Equal(t, pts[0].Y, pts[1].Y)
		assert.Equal(t, AreaWidth/2, pts[2].X)
		assert.Equal(t, AreaHeight/2, pts[2].Y)
	})
	t.Run("two rows five and the rest", func(t *testing.T) {
		_, pts := leftRows(44, 8, 5)
		assert.Equal(t, pts[0].Y, pts[4].Y)
		assert.NotEqual(t, pts[4].Y, pts[5].Y)
		assert.Equal(t, pts[0].X, pts[5].X, "left-aligned")
	})
	t.Run("two rows of ten", func(t *testing.T) {
		size, pts := leftRows(28, 14, 10)
		assert.Equal(t, pts[0].Y, pts[9].Y)
		assert.Greater(t, pts[5].X-pts[4].X, size+RowGap, "group gap after five")
		assert.LessOrEqual(t, pts[9].X+size/2, AreaWidth-Margin)
	})
	t.Run("ten frame", func(t *testing.T) {
		q := Generate(Params{Min: 14, Max: 14, Count: 5, Layout: LayoutTenFrame})[0]
		assert.Len(t, q.Cells, 20)
		assert.Equal(t, q.Cells[:14], q.Points)
	})
	t.Run("circle starts at the top", func(t *testing.T) {
		pts := circle(4, 56)
		assert.Equal(t, AreaWidth/2, pts[0].X)
		assert.Less(t, pts[0].Y, AreaHeight/2)
		assert.Greater(t, pts[1].X, AreaWidth/2, "clockwise")
	})
	t.Run("v1 rows name", func(t *testing.T) {
		q := Generate(Params{Min: 3, Max: 3, Count: 5, Layout: LayoutRowsV1})[0]
		assert.Equal(t, LayoutRow, q.Layout)
	})
	t.Run("pick options", func(t *testing.T) {
		assert.Equal(t, []int{1, 2, 3}, PickOptions(1))
		assert.Equal(t, []int{3, 4, 5}, PickOptions(4))
	})
}
