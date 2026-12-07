package petualangan

import (
	"sort"
	"strings"
)

// Mode is how strict Validate is.
type Mode string

const (
	ModeSave  Mode = "save"
	ModeReady Mode = "ready"
)

// Clue limits (riddle clues, without the treasure).
const (
	FreeMaxClues    = 3
	PremiumMaxClues = 10
	MinClues        = 2
)

// Problem codes.
const (
	ProblemBadPositions        = "BAD_POSITIONS"
	ProblemTreasureCount       = "TREASURE_COUNT"
	ProblemTreasureNotLast     = "TREASURE_NOT_LAST"
	ProblemTooFewClues         = "TOO_FEW_CLUES"
	ProblemTooManyClues        = "TOO_MANY_CLUES"
	ProblemPremiumRequired     = "PREMIUM_REQUIRED"
	ProblemKindNotAvailable    = "KIND_NOT_AVAILABLE"
	ProblemUnknownLayer        = "UNKNOWN_LAYER"
	ProblemOutOfBounds         = "OUT_OF_BOUNDS"
	ProblemMapNeedsDoor        = "MAP_NEEDS_DOOR"
	ProblemNoDoor              = "NO_DOOR"
	ProblemBlockedCell         = "BLOCKED_CELL"
	ProblemUnsafeNear          = "UNSAFE_NEAR"
	ProblemUnsafeRoom          = "UNSAFE_ROOM"
	ProblemDuplicateCell       = "DUPLICATE_CELL"
	ProblemEmptyClue           = "EMPTY_CLUE"
	ProblemChecklistIncomplete = "CHECKLIST_INCOMPLETE"

	WarningTextFlagged  = "TEXT_FLAGGED"
	WarningPinNeedsMove = "PIN_NEEDS_MOVE"

	// KindRiddle is the only clue kind of phase 1.
	KindRiddle = "riddle"
)

var unsafeRoomKinds = map[string]bool{
	"dapur": true, "kamar_mandi": true, "toilet": true, "garasi": true, "balkon": true, "tangga": true,
}

var unsafeRoomWords = [][]string{
	{"dapur"}, {"kamar", "mandi"}, {"wc"}, {"toilet"}, {"garasi"}, {"balkon"}, {"tangga"},
}

type Checklist struct {
	Reachable      bool `json:"reachable"`
	NoUnsafePlaces bool `json:"no_unsafe_places"`
	DoorAdult      bool `json:"door_adult"`
	TreatHidden    bool `json:"treat_hidden"`
}

// Complete reports whether all four boxes are ticked.
func (c Checklist) Complete() bool {
	return c.Reachable && c.NoUnsafePlaces && c.DoorAdult && c.TreatHidden
}

// ClueInput is one pin as the validator sees it.
type ClueInput struct {
	ID         string  `json:"id"`
	Position   int     `json:"position"`
	IsTreasure bool    `json:"is_treasure"`
	Kind       string  `json:"kind"`
	Layer      string  `json:"layer"`
	X          int     `json:"x"`
	Y          int     `json:"y"`
	RiddleID   *string `json:"riddle_id"`
	Text       *string `json:"text"`
	HasVoice   bool    `json:"has_voice"`
	Transcript string  `json:"transcript,omitempty"`
	NeedsMove  bool    `json:"needs_move,omitempty"`
}

type HuntInput struct {
	Clues     []ClueInput `json:"clues"`
	Checklist Checklist   `json:"checklist"`
}

type Limits struct {
	MaxClues int `json:"max_clues"`
}

// Problem is one reason a hunt cannot be played. Detail is a component, room
// or door id, never free text.
type Problem struct {
	Code     string  `json:"code"`
	Position *int    `json:"position"`
	Detail   *string `json:"detail"`
}

type Warning struct {
	Code     string   `json:"code"`
	Position int      `json:"position"`
	Reasons  []string `json:"reasons"`
}

// NormalizedClue holds the fields the server computes itself.
type NormalizedClue struct {
	Position    int     `json:"position"`
	AnchorItem  *string `json:"anchor_item"`
	RoomID      *string `json:"room_id"`
	CrossesDoor *string `json:"crosses_door"`
}

type Result struct {
	Problems []Problem        `json:"problems"`
	Warnings []Warning        `json:"warnings"`
	Clues    []NormalizedClue `json:"normalized"`
}

func ptr[T any](v T) *T { return &v }

func nonEmpty(s *string) bool { return s != nil && strings.TrimSpace(*s) != "" }

// Validate applies rules R1–R12, warnings W1–W2 and normalisations N1–N3 of
// design.md D-VAL. Problems are ordered by position (none first) then code.
// Result.Clues follows the clues sorted by position.
func Validate(doc *MapDoc, hunt HuntInput, pack PackMeta, limits Limits, mode Mode) Result {
	res := Result{Problems: []Problem{}, Warnings: []Warning{}, Clues: []NormalizedClue{}}
	add := func(code string, position int, detail string) {
		p := Problem{Code: code}
		if position > 0 {
			p.Position = ptr(position)
		}
		if detail != "" {
			p.Detail = ptr(detail)
		}
		res.Problems = append(res.Problems, p)
	}

	clues := append([]ClueInput(nil), hunt.Clues...)
	sort.SliceStable(clues, func(i, j int) bool { return clues[i].Position < clues[j].Position })
	n := len(clues)

	// R1
	for i, c := range clues {
		if c.Position != i+1 {
			add(ProblemBadPositions, 0, "")
			return res
		}
	}
	// R2
	treasures, treasureAt := 0, 0
	for _, c := range clues {
		if c.IsTreasure {
			treasures++
			treasureAt = c.Position
		}
	}
	switch {
	case treasures != 1:
		add(ProblemTreasureCount, 0, "")
	case treasureAt != n:
		add(ProblemTreasureNotLast, treasureAt, "")
	}
	// R3
	switch riddles := n - 1; {
	case riddles < MinClues:
		add(ProblemTooFewClues, 0, "")
	case riddles > PremiumMaxClues:
		add(ProblemTooManyClues, 0, "")
	case riddles > limits.MaxClues:
		add(ProblemPremiumRequired, 0, "")
	}
	// R6, whole map
	if len(doc.Layers) == 2 && len(doc.Doors) == 0 {
		add(ProblemMapNeedsDoor, 0, "")
	}
	// R12
	if mode == ModeReady && !hunt.Checklist.Complete() {
		add(ProblemChecklistIncomplete, 0, "")
	}

	taken := map[[3]any]bool{}
	for i, c := range clues {
		pos := c.Position
		norm := NormalizedClue{Position: pos}
		// R4
		if c.Kind != KindRiddle {
			add(ProblemKindNotAvailable, pos, "")
		}
		// R5
		layer := doc.Layer(c.Layer)
		placed := true
		switch {
		case layer == nil:
			add(ProblemUnknownLayer, pos, "")
			placed = false
		case c.X < 0 || c.Y < 0 || c.X >= doc.Grid.Cols || c.Y >= doc.Grid.Rows:
			add(ProblemOutOfBounds, pos, "")
			placed = false
		}
		// R6, N3: only between two layers this map has.
		if i > 0 && clues[i-1].Layer != c.Layer && layer != nil && doc.Layer(clues[i-1].Layer) != nil {
			if door := doorBetween(doc, clues[i-1].Layer, c.Layer); door != "" {
				norm.CrossesDoor = ptr(door)
			} else {
				add(ProblemNoDoor, pos, "")
			}
		}
		if placed {
			if comp := blockedBy(layer, pack, c.X, c.Y); comp != "" { // R7
				add(ProblemBlockedCell, pos, comp)
			}
			if comp := unsafeBy(layer, pack, c.X, c.Y); comp != "" { // R8
				add(ProblemUnsafeNear, pos, comp)
			}
			if room := unsafeRoom(layer, c.X, c.Y); room != "" { // R9
				add(ProblemUnsafeRoom, pos, room)
			}
			if id := anchor(layer, pack, c.X, c.Y); id != "" { // N1
				norm.AnchorItem = ptr(id)
			}
			for _, r := range layer.Rooms { // N2
				if roomCells(r).Contains(c.X, c.Y) {
					norm.RoomID = ptr(r.ID)
					break
				}
			}
		}
		// R10
		cell := [3]any{c.Layer, c.X, c.Y}
		if taken[cell] {
			add(ProblemDuplicateCell, pos, "")
		}
		taken[cell] = true
		// R11
		if !nonEmpty(c.Text) && !nonEmpty(c.RiddleID) && !c.HasVoice {
			add(ProblemEmptyClue, pos, "")
		}
		// W1
		text := c.Transcript
		if c.Text != nil {
			text = *c.Text
		}
		reasons := Filter(text)
		if c.Text != nil && c.Transcript != "" {
			reasons = union(reasons, Filter(c.Transcript))
		}
		if len(reasons) > 0 {
			res.Warnings = append(res.Warnings, Warning{Code: WarningTextFlagged, Position: pos, Reasons: reasons})
		}
		// W2
		if c.NeedsMove {
			res.Warnings = append(res.Warnings, Warning{Code: WarningPinNeedsMove, Position: pos, Reasons: []string{}})
		}
		res.Clues = append(res.Clues, norm)
	}

	sort.SliceStable(res.Problems, func(i, j int) bool {
		a, b := res.Problems[i], res.Problems[j]
		pa, pb := 0, 0
		if a.Position != nil {
			pa = *a.Position
		}
		if b.Position != nil {
			pb = *b.Position
		}
		if pa != pb {
			return pa < pb
		}
		return a.Code < b.Code
	})
	sort.SliceStable(res.Warnings, func(i, j int) bool {
		a, b := res.Warnings[i], res.Warnings[j]
		if a.Position != b.Position {
			return a.Position < b.Position
		}
		return a.Code < b.Code
	})
	return res
}

func union(a, b []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, s := range append(append([]string{}, a...), b...) {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	sort.Strings(out)
	return out
}

func doorBetween(doc *MapDoc, from, to string) string {
	for _, d := range doc.Doors {
		if (d.A.Layer == from && d.B.Layer == to) || (d.A.Layer == to && d.B.Layer == from) {
			return d.ID
		}
	}
	return ""
}

func blockedBy(l *Layer, pack PackMeta, x, y int) string {
	for _, it := range l.Items {
		if m, ok := pack[it.C]; ok && m.Blocking && Footprint(it, m).Contains(x, y) {
			return it.C
		}
	}
	return ""
}

// unsafeBy is the first unsafe component, items before paths, whose cells are
// within one cell of (x, y).
func unsafeBy(l *Layer, pack PackMeta, x, y int) string {
	for _, it := range l.Items {
		if m, ok := pack[it.C]; ok && m.Unsafe && Footprint(it, m).Distance(x, y) <= 1 {
			return it.C
		}
	}
	for _, p := range l.Paths {
		if m, ok := pack[p.C]; ok && m.Unsafe {
			for _, cell := range PathCells(p.Pts) {
				if Chebyshev(cell, Point{x, y}) <= 1 {
					return p.C
				}
			}
		}
	}
	return ""
}

func roomCells(r Room) Cells { return Cells{X: r.Rect[0], Y: r.Rect[1], W: r.Rect[2], H: r.Rect[3]} }

func unsafeRoom(l *Layer, x, y int) string {
	if l.ID != LayerDalam {
		return ""
	}
	for _, r := range l.Rooms {
		if !roomCells(r).Contains(x, y) {
			continue
		}
		if unsafeRoomKinds[r.Kind] {
			return r.ID
		}
		words := strings.Fields(Normalise(r.Name))
		for _, w := range unsafeRoomWords {
			if hasPhrase(words, w, false) {
				return r.ID
			}
		}
	}
	return ""
}

// anchor is the safe, non-path item nearest the cell, within two cells.
func anchor(l *Layer, pack PackMeta, x, y int) string {
	best, bestDist, bestArea := "", 3, 0
	for _, it := range l.Items {
		m, ok := pack[it.C]
		if !ok || m.Unsafe || m.IsPath {
			continue
		}
		f := Footprint(it, m)
		dist, area := f.Distance(x, y), f.W*f.H
		if dist > 2 {
			continue
		}
		if dist < bestDist || (dist == bestDist && (area < bestArea || (area == bestArea && it.ID < best))) {
			best, bestDist, bestArea = it.ID, dist, area
		}
	}
	return best
}
