package petualangan

import (
	"sort"
	"strings"
	"unicode"
)

// Text a guest sees in place of family text.
const (
	AnonymousMapName = "Peta dari teman"
	AnonymousSender  = "teman"
	HiddenTitle      = "Perburuan dari teman"
)

var roomDefaultNames = map[string]string{
	"kamar": "Kamar", "ruang_keluarga": "Ruang keluarga", "dapur": "Dapur", "kamar_mandi": "Kamar mandi",
	"toilet": "Toilet", "garasi": "Garasi", "balkon": "Balkon", "tangga": "Tangga", "kelas": "Kelas",
	"perpustakaan": "Perpustakaan", "kantin": "Kantin", "lainnya": "Ruangan",
}

// RoomDefaultName is the name of a room of this kind that nobody renamed.
func RoomDefaultName(kind string) string {
	if n, ok := roomDefaultNames[kind]; ok {
		return n
	}
	return "Ruangan"
}

// IsDefaultRoomName reports a room still called after its kind. Such a name is
// app text, not family text, so sharing does not hold it ("Dapur" is on the
// unsafe-place list).
func IsDefaultRoomName(r Room) bool {
	return Normalise(r.Name) == Normalise(RoomDefaultName(r.Kind))
}

// SnapshotClueInput is one clue of the owner's hunt.
type SnapshotClueInput struct {
	SourceID       string
	Position       int
	IsTreasure     bool
	Layer          string
	X, Y           int
	AnchorItem     *string
	RoomID         *string
	Text           *string
	RiddleText     *string
	RiddleAudioURL *string
	HasVoice       bool
	VoiceMs        *int
	CrossesDoor    *string
}

type SnapshotInput struct {
	Title        string
	Doc          *MapDoc
	Clues        []SnapshotClueInput
	ChildNames   []string // every child of the owner
	ShowNickname bool
	Nickname     string
}

type SnapshotMap struct {
	Name   string          `json:"name"`
	Grid   Grid            `json:"grid"`
	Pack   PackRef         `json:"pack"`
	Layers []SnapshotLayer `json:"layers"`
	Doors  []Door          `json:"doors"`
}

// SnapshotLayer is a layer without colouring strokes; entries have no "by".
type SnapshotLayer struct {
	ID     string  `json:"id"`
	Kind   string  `json:"kind"`
	Base   *string `json:"base"`
	Items  []Item  `json:"items"`
	Paths  []Path  `json:"paths"`
	Labels []Label `json:"labels"`
	Rooms  []Room  `json:"rooms"`
}

type SnapshotClue struct {
	ID              string  `json:"id"`
	Position        int     `json:"position"`
	IsTreasure      bool    `json:"is_treasure"`
	Layer           string  `json:"layer"`
	X               int     `json:"x"`
	Y               int     `json:"y"`
	AnchorComponent *string `json:"anchor_component"`
	RoomName        *string `json:"room_name"`
	Text            string  `json:"text"`
	HasVoice        bool    `json:"has_voice"`
	VoiceMs         *int    `json:"voice_ms"`
	CrossesDoor     *string `json:"crosses_door"`
	RiddleAudioURL  *string `json:"riddle_audio_url,omitempty"`
	// SourceID is the owner's clue id. It is never serialised.
	SourceID string `json:"-"`
}

// Snapshot is the frozen copy of a hunt a guest family receives.
type Snapshot struct {
	Schema    int            `json:"schema"`
	Title     string         `json:"title"`
	From      string         `json:"from"`
	Map       SnapshotMap    `json:"map"`
	Clues     []SnapshotClue `json:"clues"`
	ClueCount int            `json:"clue_count"`
}

// Hold fields.
const (
	HoldText  = "text"
	HoldVoice = "voice"
	HoldTitle = "title" // title, map name, labels and room names together
)

// HoldCandidate is family text a moderator must see before it is shared.
type HoldCandidate struct {
	ClueID  *string
	Field   string
	Reasons []string
}

type word struct {
	text       string
	start, end int // byte offsets in the original
}

// words splits on anything that is not a letter or digit.
func words(s string) []word {
	var out []word
	start := -1
	for i, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			if start < 0 {
				start = i
			}
			continue
		}
		if start >= 0 {
			out = append(out, word{strings.ToLower(s[start:i]), start, i})
			start = -1
		}
	}
	if start >= 0 {
		out = append(out, word{strings.ToLower(s[start:]), start, len(s)})
	}
	return out
}

type privateNames [][]string // phrases of lowercase words, longest first

// privateTokens are the name parts that must not leave the family: each full
// name, every later part of three letters or more, and, when the nickname is
// hidden, the first names and the nickname too.
func privateTokens(childNames []string, showNickname bool, nickname string) privateNames {
	seen := map[string]bool{}
	var out privateNames
	add := func(parts []string) {
		if len(parts) == 0 {
			return
		}
		key := strings.Join(parts, " ")
		if !seen[key] {
			seen[key] = true
			out = append(out, parts)
		}
	}
	split := func(s string) []string {
		var parts []string
		for _, w := range words(s) {
			parts = append(parts, w.text)
		}
		return parts
	}
	for _, name := range childNames {
		parts := split(name)
		if len(parts) > 1 {
			add(parts)
			for _, p := range parts[1:] {
				if len([]rune(p)) >= 3 {
					add([]string{p})
				}
			}
		}
		if !showNickname && len(parts) > 0 && len([]rune(parts[0])) >= 2 {
			add(parts[:1])
		}
	}
	if !showNickname {
		parts := split(nickname)
		add(parts)
		for _, p := range parts {
			if len([]rune(p)) >= 2 {
				add([]string{p})
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return len(out[i]) > len(out[j]) })
	return out
}

func wordMatches(w, name string) bool { return w == name || hasSuffixed(w, name) }

func matchAt(ws []word, i int, phrase []string) bool {
	if i+len(phrase) > len(ws) {
		return false
	}
	for j, p := range phrase {
		if !wordMatches(ws[i+j].text, p) {
			return false
		}
	}
	return true
}

func (p privateNames) contains(s string) bool {
	ws := words(s)
	for _, phrase := range p {
		for i := range ws {
			if matchAt(ws, i, phrase) {
				return true
			}
		}
	}
	return false
}

// replace swaps every private name in s for "teman".
func (p privateNames) replace(s string) string {
	ws := words(s)
	var b strings.Builder
	last := 0
	for i := 0; i < len(ws); {
		n := 0
		for _, phrase := range p {
			if matchAt(ws, i, phrase) {
				n = len(phrase)
				break
			}
		}
		if n == 0 {
			i++
			continue
		}
		b.WriteString(s[last:ws[i].start])
		b.WriteString(AnonymousSender)
		last = ws[i+n-1].end
		i += n
	}
	b.WriteString(s[last:])
	return b.String()
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n])
	}
	return s
}

// BuildSnapshot freezes a hunt for sharing (design.md D-SHARE): no "by", no
// strokes, private names removed, no owner ids. It also returns the family
// text the clue filter wants a moderator to see.
func BuildSnapshot(in SnapshotInput, newID func() string) (Snapshot, []HoldCandidate) {
	names := privateTokens(in.ChildNames, in.ShowNickname, in.Nickname)
	snap := Snapshot{Schema: 1, Title: truncate(names.replace(in.Title), 40), From: AnonymousSender}
	if in.ShowNickname && in.Nickname != "" {
		snap.From = in.Nickname
	}
	snap.Map = SnapshotMap{Name: in.Doc.Name, Grid: in.Doc.Grid, Pack: in.Doc.Pack, Layers: []SnapshotLayer{},
		Doors: append([]Door{}, in.Doc.Doors...)}
	if !in.ShowNickname || names.contains(in.Doc.Name) {
		snap.Map.Name = AnonymousMapName
	}

	var shared []string // family text outside the clues
	shared = append(shared, snap.Title)
	if snap.Map.Name != AnonymousMapName {
		shared = append(shared, snap.Map.Name)
	}
	items := map[string]string{}
	roomNames := map[string]string{}
	for _, l := range in.Doc.Layers {
		out := SnapshotLayer{ID: l.ID, Kind: l.Kind, Base: l.Base, Items: []Item{}, Paths: []Path{},
			Labels: []Label{}, Rooms: []Room{}}
		for _, it := range l.Items {
			items[l.ID+"/"+it.ID] = it.C
			it.By = ""
			out.Items = append(out.Items, it)
		}
		for _, p := range l.Paths {
			p.By = ""
			out.Paths = append(out.Paths, p)
		}
		for _, lb := range l.Labels {
			if names.contains(lb.Text) {
				continue
			}
			lb.By = ""
			out.Labels = append(out.Labels, lb)
			shared = append(shared, lb.Text)
		}
		for _, r := range l.Rooms {
			if names.contains(r.Name) {
				r.Name = RoomDefaultName(r.Kind)
			}
			if !IsDefaultRoomName(r) {
				shared = append(shared, r.Name)
			}
			roomNames[l.ID+"/"+r.ID] = r.Name
			out.Rooms = append(out.Rooms, r)
		}
		snap.Map.Layers = append(snap.Map.Layers, out)
	}

	var holds []HoldCandidate
	var titleReasons []string
	for _, s := range shared {
		titleReasons = union(titleReasons, Filter(s))
	}
	if len(titleReasons) > 0 {
		holds = append(holds, HoldCandidate{Field: HoldTitle, Reasons: titleReasons})
	}

	clues := append([]SnapshotClueInput(nil), in.Clues...)
	sort.SliceStable(clues, func(i, j int) bool { return clues[i].Position < clues[j].Position })
	snap.Clues = []SnapshotClue{}
	for _, c := range clues {
		out := SnapshotClue{ID: newID(), SourceID: c.SourceID, Position: c.Position, IsTreasure: c.IsTreasure,
			Layer: c.Layer, X: c.X, Y: c.Y, HasVoice: c.HasVoice, CrossesDoor: c.CrossesDoor,
			RiddleAudioURL: c.RiddleAudioURL}
		if c.HasVoice {
			out.VoiceMs = c.VoiceMs
		}
		if c.AnchorItem != nil {
			if comp, ok := items[c.Layer+"/"+*c.AnchorItem]; ok {
				out.AnchorComponent = &comp
			}
		}
		if c.RoomID != nil {
			if name, ok := roomNames[c.Layer+"/"+*c.RoomID]; ok {
				out.RoomName = &name
			}
		}
		switch {
		case nonEmpty(c.Text):
			out.Text = names.replace(*c.Text)
			if r := Filter(out.Text); len(r) > 0 {
				id := out.ID
				holds = append(holds, HoldCandidate{ClueID: &id, Field: HoldText, Reasons: r})
			}
		case c.RiddleText != nil:
			out.Text = *c.RiddleText // library text, already checked
		}
		snap.Clues = append(snap.Clues, out)
	}
	snap.ClueCount = len(snap.Clues)
	return snap, holds
}

// HideSharedText blanks the family text outside the clues that the filter
// flags: what a moderator's "hide" on a title hold does.
func HideSharedText(s *Snapshot) {
	flagged := func(v string) bool { return len(Filter(v)) > 0 }
	if flagged(s.Title) {
		s.Title = HiddenTitle
	}
	if flagged(s.Map.Name) {
		s.Map.Name = AnonymousMapName
	}
	for i := range s.Map.Layers {
		l := &s.Map.Layers[i]
		labels := []Label{}
		for _, lb := range l.Labels {
			if !flagged(lb.Text) {
				labels = append(labels, lb)
			}
		}
		l.Labels = labels
		for j := range l.Rooms {
			r := &l.Rooms[j]
			if !IsDefaultRoomName(*r) && flagged(r.Name) {
				old := r.Name
				r.Name = RoomDefaultName(r.Kind)
				for k := range s.Clues {
					if c := &s.Clues[k]; c.Layer == l.ID && c.RoomName != nil && *c.RoomName == old {
						name := r.Name
						c.RoomName = &name
					}
				}
			}
		}
	}
}

// FlaggedSharedText lists the family text outside the clues that the filter
// flags, for the moderator.
func FlaggedSharedText(s Snapshot) []string {
	out := []string{}
	add := func(v string) {
		if len(Filter(v)) > 0 {
			out = append(out, v)
		}
	}
	add(s.Title)
	add(s.Map.Name)
	for _, l := range s.Map.Layers {
		for _, lb := range l.Labels {
			add(lb.Text)
		}
		for _, r := range l.Rooms {
			if !IsDefaultRoomName(r) {
				add(r.Name)
			}
		}
	}
	return out
}
