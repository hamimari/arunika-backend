package petualangan

import "sort"

// ComponentMeta is what the rules need to know about a component.
type ComponentMeta struct {
	Layer      string `json:"layer"` // dalam, luar or keduanya
	W          int    `json:"w"`
	H          int    `json:"h"`
	IsPath     bool   `json:"is_path"`
	Unsafe     bool   `json:"unsafe"`
	Blocking   bool   `json:"blocking"`
	Rotatable  bool   `json:"rotatable"`
	LinksLayer bool   `json:"links_layer"`
}

// PackMeta is component id → metadata, from a pack manifest or the library.
type PackMeta map[string]ComponentMeta

func sortProblems(p []DocProblem) []DocProblem {
	sort.Slice(p, func(i, j int) bool {
		if p[i].Path != p[j].Path {
			return p[i].Path < p[j].Path
		}
		return p[i].Code < p[j].Code
	})
	if len(p) > MaxDocProblems {
		p = p[:MaxDocProblems]
	}
	return p
}

// CheckDoc parses and validates raw. Shape problems are reported alone: the
// library rules run only on a document that parsed.
func CheckDoc(raw []byte, mapID string, pack PackMeta) (*MapDoc, []DocProblem) {
	doc, err := ParseDoc(raw, mapID)
	return checked(doc, err, pack)
}

// CheckTemplateDoc is CheckDoc for a template.
func CheckTemplateDoc(raw []byte, pack PackMeta) (*MapDoc, []DocProblem) {
	doc, err := ParseTemplateDoc(raw)
	return checked(doc, err, pack)
}

func checked(doc *MapDoc, err error, pack PackMeta) (*MapDoc, []DocProblem) {
	if err != nil {
		if de, ok := err.(*DocError); ok {
			return nil, de.Problems
		}
		return nil, []DocProblem{{Code: DocBadJSON}}
	}
	if p := ValidateDoc(doc, pack); len(p) > 0 {
		return nil, p
	}
	return doc, nil
}

// ValidateDoc checks the rules that span the document or need the library:
// counts, unique ids, known components, layers, bounds and references. The
// result is ordered by path (byte order) and holds at most MaxDocProblems.
func ValidateDoc(doc *MapDoc, pack PackMeta) []DocProblem {
	var out []DocProblem
	add := func(path, code string) { out = append(out, DocProblem{Path: path, Code: code}) }
	cols, rows := doc.Grid.Cols, doc.Grid.Rows
	inGrid := func(x, y int) bool { return x >= 0 && y >= 0 && x < cols && y < rows }

	if len(doc.Layers) < 1 || len(doc.Layers) > 2 {
		add("layers", DocLimit)
	}
	if len(doc.Doors) > MaxDoors {
		add("doors", DocLimit)
	}
	layers := map[string]bool{}
	for i, l := range doc.Layers {
		if layers[l.ID] {
			add(join(index("layers", i), "id"), DocDuplicateID)
		}
		layers[l.ID] = true
	}
	doors := map[string]bool{}
	for i, d := range doc.Doors {
		p := index("doors", i)
		if doors[d.ID] {
			add(join(p, "id"), DocDuplicateID)
		}
		doors[d.ID] = true
		for _, e := range []struct {
			key string
			end DoorEnd
		}{{"a", d.A}, {"b", d.B}} {
			if !layers[e.end.Layer] {
				add(join(join(p, e.key), "layer"), DocBadRef)
			} else if !inGrid(e.end.X, e.end.Y) {
				add(join(p, e.key), DocOutOfBounds)
			}
		}
	}

	itemIDs, pathIDs, labelIDs, roomIDs, strokeIDs := map[string]bool{}, map[string]bool{}, map[string]bool{}, map[string]bool{}, map[string]bool{}
	unique := func(seen map[string]bool, id, path string) {
		if seen[id] {
			add(join(path, "id"), DocDuplicateID)
		}
		seen[id] = true
	}
	items := 0
	for li, l := range doc.Layers {
		lp := index("layers", li)
		items += len(l.Items)
		for _, lim := range []struct {
			key    string
			n, max int
		}{{"paths", len(l.Paths), MaxPathsPerLayer}, {"labels", len(l.Labels), MaxLabelsPerLayer},
			{"rooms", len(l.Rooms), MaxRoomsPerLayer}, {"strokes", len(l.Strokes), MaxStrokesPerLayer}} {
			if lim.n > lim.max {
				add(join(lp, lim.key), DocLimit)
			}
		}
		rooms := map[string]bool{}
		for i, r := range l.Rooms {
			p := index(join(lp, "rooms"), i)
			unique(roomIDs, r.ID, p)
			rooms[r.ID] = true
			x, y, w, h := r.Rect[0], r.Rect[1], r.Rect[2], r.Rect[3]
			if x < 0 || y < 0 || w > cols-x || h > rows-y {
				add(join(p, "rect"), DocOutOfBounds)
			}
		}
		// component checks c against the library and the layer.
		component := func(c, path string) (ComponentMeta, bool) {
			m, ok := pack[c]
			if !ok {
				add(join(path, "c"), DocUnknownComponent)
				return m, false
			}
			if m.Layer != "keduanya" && m.Layer != l.ID {
				add(join(path, "c"), DocLayerMismatch)
			}
			return m, true
		}
		for i, it := range l.Items {
			p := index(join(lp, "items"), i)
			unique(itemIDs, it.ID, p)
			if it.Room != "" && !rooms[it.Room] {
				add(join(p, "room"), DocBadRef)
			}
			if it.Links != "" && !doors[it.Links] {
				add(join(p, "links"), DocBadRef)
			}
			m, ok := component(it.C, p)
			if !ok {
				continue
			}
			if it.Rot != 0 && !m.Rotatable {
				add(join(p, "rot"), DocBadValue)
			}
			if it.Links != "" && !m.LinksLayer {
				add(join(p, "links"), DocBadValue)
			}
			f := Footprint(it, m)
			if f.X < 0 || f.Y < 0 || f.W > cols-f.X || f.H > rows-f.Y {
				add(p, DocOutOfBounds)
			}
		}
		for i, pa := range l.Paths {
			p := index(join(lp, "paths"), i)
			unique(pathIDs, pa.ID, p)
			if len(pa.Pts) < 2 || len(pa.Pts) > MaxPathPoints {
				add(join(p, "pts"), DocLimit)
			}
			for j, pt := range pa.Pts {
				if !inGrid(pt[0], pt[1]) {
					add(index(join(p, "pts"), j), DocOutOfBounds)
				}
			}
			if m, ok := component(pa.C, p); ok && !m.IsPath {
				add(join(p, "c"), DocBadValue)
			}
		}
		for i, lb := range l.Labels {
			p := index(join(lp, "labels"), i)
			unique(labelIDs, lb.ID, p)
			if !inGrid(lb.X, lb.Y) {
				add(p, DocOutOfBounds)
			}
		}
		for i, s := range l.Strokes {
			p := index(join(lp, "strokes"), i)
			unique(strokeIDs, s.ID, p)
			if len(s.Pts) < 2 || len(s.Pts) > MaxStrokePoints {
				add(join(p, "pts"), DocLimit)
			}
			for j, pt := range s.Pts {
				if pt[0] < 0 || pt[1] < 0 || pt[0] > cols*4 || pt[1] > rows*4 {
					add(index(join(p, "pts"), j), DocOutOfBounds)
				}
			}
		}
	}
	if items > MaxItems {
		add("layers", DocLimit)
	}
	return sortProblems(out)
}
