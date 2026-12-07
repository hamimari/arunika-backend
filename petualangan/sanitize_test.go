package petualangan

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func sp(s string) *string { return &s }

func ids() func() string {
	n := 0
	return func() string { n++; return fmt.Sprintf("new-%d", n) }
}

func snapshotInput(show bool) SnapshotInput {
	doc := &MapDoc{
		Schema: 1, MapID: testMapID, Name: "Rumah hamiz", Template: "rumah_halaman", Rev: 7,
		Grid: Grid{Cols: 14, Rows: 18, Cell: 25},
		Layers: []Layer{{
			ID: LayerDalam, Kind: "inside",
			Items:  []Item{{ID: "i1", C: "kasur", X: 1, Y: 1, By: "child"}},
			Paths:  []Path{{ID: "p1", C: "pagar", Pts: []Point{{0, 0}, {1, 1}}, By: "parent"}},
			Labels: []Label{{ID: "l1", Text: "Kamar Hamiz Akbar", By: "child"}, {ID: "l2", Text: "Pintu", By: "parent"}},
			Rooms: []Room{
				{ID: "r1", Name: "Kamar Akbar", Kind: "kamar", Rect: Rect{0, 0, 6, 7}},
				{ID: "r2", Name: "Dapur", Kind: "dapur", Rect: Rect{10, 0, 4, 4}},
				{ID: "r3", Name: "Kamar Putri", Kind: "kamar", Rect: Rect{6, 0, 4, 4}},
			},
			Strokes: []Stroke{{ID: "s1", Pts: []Point{{0, 0}, {1, 1}}}},
		}},
		Doors: []Door{},
	}
	ms := 8200
	return SnapshotInput{
		Title: "Harta Hamiz Akbar", Doc: doc, ShowNickname: show, Nickname: "hamiz",
		ChildNames: []string{"Hamiz Akbar", "Putri Salsabila"},
		Clues: []SnapshotClueInput{
			{SourceID: "owner-clue-2", Position: 2, Layer: LayerDalam, X: 2, Y: 2, RiddleText: sp("Aku empuk"), RiddleAudioURL: sp("https://x/a.aac")},
			{SourceID: "owner-clue-1", Position: 1, Layer: LayerDalam, X: 1, Y: 2, AnchorItem: sp("i1"), RoomID: sp("r1"),
				Text: sp("Cari di bantal hamiz, Salsabila!"), HasVoice: true, VoiceMs: &ms},
		},
	}
}

func TestPpSnapshotSanitised(t *testing.T) {
	snap, holds := BuildSnapshot(snapshotInput(true), ids())
	assert.Empty(t, holds)
	raw, err := json.Marshal(snap)
	require.NoError(t, err)
	body := string(raw)
	for _, forbidden := range []string{`"by"`, "strokes", "owner-clue", testMapID, "map_id", "template", "Akbar", "Salsabila"} {
		assert.NotContains(t, body, forbidden)
	}
	assert.Equal(t, "hamiz", snap.From)
	assert.Equal(t, "Rumah hamiz", snap.Map.Name, "the nickname may stay when shown")
	assert.Equal(t, "Harta teman", snap.Title, "the full name goes as one")
	require.Len(t, snap.Map.Layers[0].Labels, 1)
	assert.Equal(t, "Pintu", snap.Map.Layers[0].Labels[0].Text)
	assert.Equal(t, "Kamar", snap.Map.Layers[0].Rooms[0].Name)
	assert.Equal(t, "Kamar Putri", snap.Map.Layers[0].Rooms[2].Name, "a first name stays while nicknames show")
	require.Len(t, snap.Clues, 2)
	first := snap.Clues[0]
	assert.Equal(t, "new-1", first.ID)
	assert.Equal(t, "kasur", *first.AnchorComponent)
	assert.Equal(t, "Kamar", *first.RoomName)
	assert.Equal(t, "Cari di bantal hamiz, teman!", first.Text)
	assert.Equal(t, "Aku empuk", snap.Clues[1].Text)
	assert.Equal(t, 2, snap.ClueCount)
}

func TestPpSnapshotNicknameOff(t *testing.T) {
	snap, _ := BuildSnapshot(snapshotInput(false), ids())
	raw, err := json.Marshal(snap)
	require.NoError(t, err)
	low := strings.ToLower(string(raw))
	for _, name := range []string{"hamiz", "akbar", "putri", "salsabila"} {
		assert.NotContains(t, low, name)
	}
	assert.Equal(t, AnonymousMapName, snap.Map.Name)
	assert.Equal(t, "teman", snap.From)
}

func TestPpSnapshotHoldsAndHide(t *testing.T) {
	in := snapshotInput(true)
	in.Title = "Telp 081234567890"
	in.Doc.Layers[0].Labels = append(in.Doc.Layers[0].Labels, Label{ID: "l3", Text: "Jl. Mawar 3"})
	in.Doc.Layers[0].Rooms[0].Name = "Pojok tangga"
	in.Clues[1].Text = sp("di bawah tangga")
	snap, holds := BuildSnapshot(in, ids())
	require.Len(t, holds, 2)
	assert.Equal(t, HoldTitle, holds[0].Field)
	assert.Nil(t, holds[0].ClueID)
	assert.Equal(t, []string{ReasonAddress, ReasonPhone, ReasonUnsafePlace}, holds[0].Reasons)
	assert.Equal(t, HoldText, holds[1].Field)
	assert.Equal(t, snap.Clues[0].ID, *holds[1].ClueID)
	assert.ElementsMatch(t, []string{"Telp 081234567890", "Jl. Mawar 3", "Pojok tangga"}, FlaggedSharedText(snap))

	HideSharedText(&snap)
	assert.Equal(t, HiddenTitle, snap.Title)
	assert.Len(t, snap.Map.Layers[0].Labels, 1)
	assert.Equal(t, "Kamar", snap.Map.Layers[0].Rooms[0].Name)
	assert.Equal(t, "Kamar", *snap.Clues[0].RoomName)
	assert.Empty(t, FlaggedSharedText(snap))

	snap.Map.Name = "Jl. Mawar 3"
	HideSharedText(&snap)
	assert.Equal(t, AnonymousMapName, snap.Map.Name)
}

func TestRoomDefaultName(t *testing.T) {
	assert.Equal(t, "Ruangan", RoomDefaultName("nope"))
	assert.True(t, IsDefaultRoomName(Room{Name: "Kamar mandi", Kind: "kamar_mandi"}))
}
