// Package petualangan holds the pure rules of Peta Petualangan: the map
// document, the hunt safety validator, the clue filter, the SVG allow-list,
// the voice (ADTS AAC) inspector and the share snapshot sanitiser. It has no
// database and no HTTP. The Dart app ports the same rules and runs the same
// fixtures in testdata/, so a change here is a change in both repositories.
package petualangan

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Document limits (design.md D-DOC).
const (
	MaxDocBytes        = 65536
	MaxDocDepth        = 8
	MaxItems           = 300
	MaxPathsPerLayer   = 40
	MaxLabelsPerLayer  = 20
	MaxRoomsPerLayer   = 12
	MaxStrokesPerLayer = 40
	MaxDoors           = 3
	MaxPathPoints      = 30
	MaxStrokePoints    = 60
	MaxDocProblems     = 50
	CellSize           = 25
)

// Layer ids.
const (
	LayerDalam = "dalam"
	LayerLuar  = "luar"
)

// Document problem codes.
const (
	DocTooLarge         = "DOC_TOO_LARGE"
	DocTooDeep          = "DOC_TOO_DEEP"
	DocBadJSON          = "DOC_BAD_JSON"
	DocUnknownField     = "DOC_UNKNOWN_FIELD"
	DocMissingField     = "DOC_MISSING_FIELD"
	DocBadValue         = "DOC_BAD_VALUE"
	DocLimit            = "DOC_LIMIT"
	DocDuplicateID      = "DOC_DUPLICATE_ID"
	DocUnknownComponent = "DOC_UNKNOWN_COMPONENT"
	DocLayerMismatch    = "DOC_LAYER_MISMATCH"
	DocOutOfBounds      = "DOC_OUT_OF_BOUNDS"
	DocBadRef           = "DOC_BAD_REF"
)

// Point is a grid cell [x, y].
type Point [2]int

// Rect is [x, y, w, h] in cells.
type Rect [4]int

type PackRef struct {
	ID      string `json:"id"`
	Version int    `json:"version"`
}

type Grid struct {
	Cols int `json:"cols"`
	Rows int `json:"rows"`
	Cell int `json:"cell"`
}

type Item struct {
	ID    string `json:"id"`
	C     string `json:"c"`
	X     int    `json:"x"`
	Y     int    `json:"y"`
	Rot   int    `json:"rot"`
	By    string `json:"by,omitempty"`
	Room  string `json:"room,omitempty"`
	Links string `json:"links,omitempty"`
}

type Path struct {
	ID  string  `json:"id"`
	C   string  `json:"c"`
	Pts []Point `json:"pts"`
	By  string  `json:"by,omitempty"`
}

type Label struct {
	ID   string `json:"id"`
	Text string `json:"text"`
	X    int    `json:"x"`
	Y    int    `json:"y"`
	By   string `json:"by,omitempty"`
}

type Room struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Kind string `json:"kind"`
	Rect Rect   `json:"rect"`
}

// Stroke is free colouring. Points are in quarter-cells.
type Stroke struct {
	ID    string  `json:"id"`
	Color int     `json:"color"`
	Width int     `json:"width"`
	Pts   []Point `json:"pts"`
	By    string  `json:"by,omitempty"`
}

type Layer struct {
	ID      string   `json:"id"`
	Kind    string   `json:"kind"`
	Base    *string  `json:"base"`
	Items   []Item   `json:"items"`
	Paths   []Path   `json:"paths"`
	Labels  []Label  `json:"labels"`
	Rooms   []Room   `json:"rooms"`
	Strokes []Stroke `json:"strokes"`
}

type DoorEnd struct {
	Layer string `json:"layer"`
	X     int    `json:"x"`
	Y     int    `json:"y"`
}

type Door struct {
	ID string  `json:"id"`
	A  DoorEnd `json:"a"`
	B  DoorEnd `json:"b"`
}

// MapDoc is one map, schema 1.
type MapDoc struct {
	Schema   int     `json:"schema"`
	MapID    string  `json:"map_id,omitempty"`
	Name     string  `json:"name"`
	Template string  `json:"template"`
	Pack     PackRef `json:"pack"`
	Grid     Grid    `json:"grid"`
	Layers   []Layer `json:"layers"`
	Doors    []Door  `json:"doors"`
	Rev      int     `json:"rev,omitempty"`
}

// Layer returns the layer with id, or nil.
func (d *MapDoc) Layer(id string) *Layer {
	for i := range d.Layers {
		if d.Layers[i].ID == id {
			return &d.Layers[i]
		}
	}
	return nil
}

// LayerIDs lists the layer ids in document order.
func (d *MapDoc) LayerIDs() []string {
	out := make([]string, 0, len(d.Layers))
	for _, l := range d.Layers {
		out = append(out, l.ID)
	}
	return out
}

// normalise replaces nil collections with empty ones, so a stored document
// always has the same shape.
func (d *MapDoc) normalise() {
	if d.Doors == nil {
		d.Doors = []Door{}
	}
	for i := range d.Layers {
		l := &d.Layers[i]
		if l.Items == nil {
			l.Items = []Item{}
		}
		if l.Paths == nil {
			l.Paths = []Path{}
		}
		if l.Labels == nil {
			l.Labels = []Label{}
		}
		if l.Rooms == nil {
			l.Rooms = []Room{}
		}
		if l.Strokes == nil {
			l.Strokes = []Stroke{}
		}
	}
}

// DocProblem is one reason a document is refused.
type DocProblem struct {
	Path string `json:"path"`
	Code string `json:"code"`
}

// DocError carries the problems of a refused document.
type DocError struct{ Problems []DocProblem }

func (e *DocError) Error() string {
	if len(e.Problems) == 0 {
		return "invalid map document"
	}
	return "invalid map document: " + e.Problems[0].Code
}

func docErr(code string) error { return &DocError{Problems: []DocProblem{{Path: "", Code: code}}} }

var (
	idPattern        = regexp.MustCompile(`^[a-z0-9]{1,12}$`)
	componentPattern = regexp.MustCompile(`^[a-z][a-z0-9_]{1,31}$`)
	doorPattern      = regexp.MustCompile(`^door_[a-z0-9_]{1,16}$`)
	uuidPattern      = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
)

// ValidComponentID reports whether s can name a component, base or template.
func ValidComponentID(s string) bool { return componentPattern.MatchString(s) }

var roomKinds = map[string]bool{
	"kamar": true, "ruang_keluarga": true, "dapur": true, "kamar_mandi": true, "toilet": true,
	"garasi": true, "balkon": true, "tangga": true, "kelas": true, "perpustakaan": true,
	"kantin": true, "lainnya": true,
}

// JSONDepth reports the deepest object/array nesting of raw (root = 1), or an
// error when raw is not one JSON value. It stops as soon as limit is passed,
// returning limit+1.
func JSONDepth(raw []byte, limit int) (int, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	depth, deepest, values := 0, 0, 0
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return 0, err
		}
		switch tok {
		case json.Delim('{'), json.Delim('['):
			if depth == 0 {
				values++
			}
			depth++
			deepest = max(deepest, depth)
			if depth > limit {
				return depth, nil
			}
		case json.Delim('}'), json.Delim(']'):
			depth--
		default:
			if depth == 0 {
				values++
			}
		}
	}
	if depth != 0 || values != 1 {
		return 0, errors.New("not one JSON value")
	}
	return deepest, nil
}

// ParseDoc reads a map document for the map mapID and checks its shape: size,
// depth, unknown and missing fields, types, formats and value ranges. Rules
// that need the component library are in ValidateDoc. The error is a
// *DocError.
func ParseDoc(raw []byte, mapID string) (*MapDoc, error) { return parseDoc(raw, mapID, false) }

// ParseTemplateDoc is ParseDoc for a template, which has no map_id.
func ParseTemplateDoc(raw []byte) (*MapDoc, error) { return parseDoc(raw, "", true) }

func parseDoc(raw []byte, mapID string, template bool) (*MapDoc, error) {
	if len(raw) > MaxDocBytes {
		return nil, docErr(DocTooLarge)
	}
	if !utf8.Valid(raw) {
		return nil, docErr(DocBadJSON)
	}
	depth, err := JSONDepth(raw, MaxDocDepth)
	if err != nil {
		return nil, docErr(DocBadJSON)
	}
	if depth > MaxDocDepth {
		return nil, docErr(DocTooDeep)
	}
	var tree any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&tree); err != nil {
		return nil, docErr(DocBadJSON)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, docErr(DocBadJSON)
	}
	c := &checker{mapID: mapID, template: template}
	doc := c.document(tree)
	if len(c.problems) > 0 {
		return nil, &DocError{Problems: sortProblems(c.problems)}
	}
	doc.normalise()
	return doc, nil
}

// checker walks the decoded tree, building the typed document and collecting
// problems. Keys are matched exactly (encoding/json would also accept "Name").
type checker struct {
	problems []DocProblem
	mapID    string
	template bool
}

func (c *checker) add(path, code string) {
	c.problems = append(c.problems, DocProblem{Path: path, Code: code})
}

func join(path, key string) string {
	if path == "" {
		return key
	}
	return path + "." + key
}

func index(path string, i int) string { return path + "[" + strconv.Itoa(i) + "]" }

// object checks v is an object with only the allowed keys and all required
// ones. A key whose value is null counts as absent.
func (c *checker) object(v any, path string, required, optional []string) (map[string]any, bool) {
	m, ok := v.(map[string]any)
	if !ok {
		c.add(path, DocBadValue)
		return nil, false
	}
	allowed := map[string]bool{}
	for _, k := range required {
		allowed[k] = true
		if m[k] == nil {
			c.add(join(path, k), DocMissingField)
		}
	}
	for _, k := range optional {
		allowed[k] = true
	}
	for k := range m {
		if !allowed[k] {
			c.add(join(path, k), DocUnknownField)
		}
	}
	return m, true
}

func (c *checker) array(m map[string]any, path, key string) []any {
	v := m[key]
	if v == nil {
		return nil
	}
	a, ok := v.([]any)
	if !ok {
		c.add(join(path, key), DocBadValue)
		return nil
	}
	return a
}

func toInt(v any) (int, bool) {
	n, ok := v.(json.Number)
	if !ok {
		return 0, false
	}
	i, err := strconv.ParseInt(n.String(), 10, 32)
	if err != nil {
		return 0, false
	}
	return int(i), true
}

func (c *checker) integer(m map[string]any, path, key string) (int, bool) {
	if m[key] == nil {
		return 0, false
	}
	i, ok := toInt(m[key])
	if !ok {
		c.add(join(path, key), DocBadValue)
	}
	return i, ok
}

// ValidText reports whether s is 1..max characters, trimmed and free of
// control characters.
func ValidText(s string, max int) bool {
	n := utf8.RuneCountInString(s)
	if n < 1 || n > max || !utf8.ValidString(s) || strings.TrimSpace(s) != s {
		return false
	}
	return !HasControl(s)
}

// HasControl reports whether s holds a control character.
func HasControl(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f || r == utf8.RuneError {
			return true
		}
	}
	return false
}

func (c *checker) str(m map[string]any, path, key string, ok func(string) bool) string {
	v := m[key]
	if v == nil {
		return ""
	}
	s, isStr := v.(string)
	if !isStr || !ok(s) {
		c.add(join(path, key), DocBadValue)
		return ""
	}
	return s
}

func matches(re *regexp.Regexp) func(string) bool { return re.MatchString }

func oneOf(values ...string) func(string) bool {
	return func(s string) bool {
		for _, v := range values {
			if s == v {
				return true
			}
		}
		return false
	}
}

func textOf(max int) func(string) bool {
	return func(s string) bool { return ValidText(s, max) }
}

func (c *checker) point(v any, path string) Point {
	a, ok := v.([]any)
	if ok && len(a) == 2 {
		x, okx := toInt(a[0])
		y, oky := toInt(a[1])
		if okx && oky {
			return Point{x, y}
		}
	}
	c.add(path, DocBadValue)
	return Point{}
}

func (c *checker) points(m map[string]any, path string) []Point {
	var out []Point
	p := join(path, "pts")
	for i, v := range c.array(m, path, "pts") {
		out = append(out, c.point(v, index(p, i)))
	}
	return out
}

var byOK = oneOf("child", "parent")

func (c *checker) document(tree any) *MapDoc {
	d := &MapDoc{}
	required := []string{"schema", "name", "template", "pack", "grid", "layers"}
	optional := []string{"doors", "rev"}
	if c.template {
		optional = append(optional, "map_id")
	} else {
		required = append(required, "map_id")
	}
	m, ok := c.object(tree, "", required, optional)
	if !ok {
		return d
	}
	if n, ok := c.integer(m, "", "schema"); ok {
		if n != 1 {
			c.add("schema", DocBadValue)
		}
		d.Schema = n
	}
	if !c.template {
		d.MapID = c.str(m, "", "map_id", func(s string) bool { return uuidPattern.MatchString(s) && s == c.mapID })
	}
	d.Name = c.str(m, "", "name", textOf(40))
	d.Template = c.str(m, "", "template", matches(componentPattern))
	if n, ok := c.integer(m, "", "rev"); ok {
		d.Rev = n
	}
	if m["pack"] != nil {
		if p, ok := c.object(m["pack"], "pack", []string{"id", "version"}, nil); ok {
			d.Pack.ID = c.str(p, "pack", "id", oneOf("komponen"))
			if n, ok := c.integer(p, "pack", "version"); ok {
				if n < 0 {
					c.add("pack.version", DocBadValue)
				}
				d.Pack.Version = n
			}
		}
	}
	if m["grid"] != nil {
		if g, ok := c.object(m["grid"], "grid", []string{"cols", "rows", "cell"}, nil); ok {
			side := func(key string) int {
				n, ok := c.integer(g, "grid", key)
				if ok && (n < 8 || n > 32) {
					c.add("grid."+key, DocBadValue)
				}
				return n
			}
			d.Grid.Cols, d.Grid.Rows = side("cols"), side("rows")
			if n, ok := c.integer(g, "grid", "cell"); ok {
				if n != CellSize {
					c.add("grid.cell", DocBadValue)
				}
				d.Grid.Cell = n
			}
		}
	}
	for i, v := range c.array(m, "", "layers") {
		d.Layers = append(d.Layers, c.layer(v, index("layers", i)))
	}
	for i, v := range c.array(m, "", "doors") {
		d.Doors = append(d.Doors, c.door(v, index("doors", i)))
	}
	return d
}

func (c *checker) layer(v any, path string) Layer {
	l := Layer{}
	m, ok := c.object(v, path, []string{"id", "kind"}, []string{"base", "items", "paths", "labels", "rooms", "strokes"})
	if !ok {
		return l
	}
	l.ID = c.str(m, path, "id", oneOf(LayerDalam, LayerLuar))
	l.Kind = c.str(m, path, "kind", func(s string) bool {
		return (l.ID == LayerDalam && s == "inside") || (l.ID == LayerLuar && s == "outside") ||
			(l.ID == "" && (s == "inside" || s == "outside"))
	})
	if m["base"] != nil {
		if base := c.str(m, path, "base", matches(componentPattern)); base != "" {
			l.Base = &base
		}
	}
	for i, e := range c.array(m, path, "items") {
		p := index(join(path, "items"), i)
		it := Item{}
		if o, ok := c.object(e, p, []string{"id", "c", "x", "y", "rot", "by"}, []string{"room", "links"}); ok {
			it.ID = c.str(o, p, "id", matches(idPattern))
			it.C = c.str(o, p, "c", matches(componentPattern))
			it.X, _ = c.integer(o, p, "x")
			it.Y, _ = c.integer(o, p, "y")
			if n, ok := c.integer(o, p, "rot"); ok {
				if n != 0 && n != 90 && n != 180 && n != 270 {
					c.add(join(p, "rot"), DocBadValue)
				}
				it.Rot = n
			}
			it.By = c.str(o, p, "by", byOK)
			it.Room = c.str(o, p, "room", matches(idPattern))
			it.Links = c.str(o, p, "links", matches(doorPattern))
		}
		l.Items = append(l.Items, it)
	}
	for i, e := range c.array(m, path, "paths") {
		p := index(join(path, "paths"), i)
		pa := Path{}
		if o, ok := c.object(e, p, []string{"id", "c", "pts", "by"}, nil); ok {
			pa.ID = c.str(o, p, "id", matches(idPattern))
			pa.C = c.str(o, p, "c", matches(componentPattern))
			pa.Pts = c.points(o, p)
			pa.By = c.str(o, p, "by", byOK)
		}
		l.Paths = append(l.Paths, pa)
	}
	for i, e := range c.array(m, path, "labels") {
		p := index(join(path, "labels"), i)
		lb := Label{}
		if o, ok := c.object(e, p, []string{"id", "text", "x", "y", "by"}, nil); ok {
			lb.ID = c.str(o, p, "id", matches(idPattern))
			lb.Text = c.str(o, p, "text", textOf(24))
			lb.X, _ = c.integer(o, p, "x")
			lb.Y, _ = c.integer(o, p, "y")
			lb.By = c.str(o, p, "by", byOK)
		}
		l.Labels = append(l.Labels, lb)
	}
	rooms := c.array(m, path, "rooms")
	if len(rooms) > 0 && l.ID == LayerLuar {
		c.add(join(path, "rooms"), DocBadValue)
	}
	for i, e := range rooms {
		p := index(join(path, "rooms"), i)
		r := Room{}
		if o, ok := c.object(e, p, []string{"id", "name", "kind", "rect"}, nil); ok {
			r.ID = c.str(o, p, "id", matches(idPattern))
			r.Name = c.str(o, p, "name", textOf(24))
			r.Kind = c.str(o, p, "kind", func(s string) bool { return roomKinds[s] })
			if o["rect"] != nil {
				a, ok := o["rect"].([]any)
				good := ok && len(a) == 4
				if good {
					for j := range a {
						n, ok := toInt(a[j])
						if !ok || (j >= 2 && n < 1) {
							good = false
						}
						r.Rect[j] = n
					}
				}
				if !good {
					c.add(join(p, "rect"), DocBadValue)
				}
			}
		}
		l.Rooms = append(l.Rooms, r)
	}
	for i, e := range c.array(m, path, "strokes") {
		p := index(join(path, "strokes"), i)
		s := Stroke{}
		if o, ok := c.object(e, p, []string{"id", "color", "width", "pts"}, []string{"by"}); ok {
			s.ID = c.str(o, p, "id", matches(idPattern))
			if n, ok := c.integer(o, p, "color"); ok {
				if n < 0 || n > 11 {
					c.add(join(p, "color"), DocBadValue)
				}
				s.Color = n
			}
			if n, ok := c.integer(o, p, "width"); ok {
				if n < 1 || n > 3 {
					c.add(join(p, "width"), DocBadValue)
				}
				s.Width = n
			}
			s.Pts = c.points(o, p)
			s.By = c.str(o, p, "by", byOK)
		}
		l.Strokes = append(l.Strokes, s)
	}
	return l
}

func (c *checker) door(v any, path string) Door {
	d := Door{}
	m, ok := c.object(v, path, []string{"id", "a", "b"}, nil)
	if !ok {
		return d
	}
	d.ID = c.str(m, path, "id", matches(doorPattern))
	end := func(key string) DoorEnd {
		e := DoorEnd{}
		if m[key] == nil {
			return e
		}
		p := join(path, key)
		if o, ok := c.object(m[key], p, []string{"layer", "x", "y"}, nil); ok {
			e.Layer = c.str(o, p, "layer", oneOf(LayerDalam, LayerLuar))
			e.X, _ = c.integer(o, p, "x")
			e.Y, _ = c.integer(o, p, "y")
		}
		return e
	}
	d.A, d.B = end("a"), end("b")
	if d.A.Layer != "" && d.A.Layer == d.B.Layer {
		c.add(path, DocBadValue)
	}
	return d
}
