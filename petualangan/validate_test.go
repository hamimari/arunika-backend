package petualangan

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func loadFixtures[T any](t *testing.T, name string) []T {
	t.Helper()
	raw, err := os.ReadFile("testdata/" + name)
	require.NoError(t, err)
	var out []T
	require.NoError(t, json.Unmarshal(raw, &out))
	require.NotEmpty(t, out)
	return out
}

type validatorCase struct {
	Name     string          `json:"name"`
	Doc      json.RawMessage `json:"doc"`
	Pack     PackMeta        `json:"pack"`
	Hunt     HuntInput       `json:"hunt"`
	Limits   Limits          `json:"limits"`
	Mode     Mode            `json:"mode"`
	Expected json.RawMessage `json:"expected"`
}

func TestValidate_Fixtures(t *testing.T) {
	cases := loadFixtures[validatorCase](t, "validator_fixtures.json")
	require.Len(t, cases, 60)
	seen := map[string]bool{}
	for _, c := range cases {
		require.False(t, seen[c.Name], "duplicate case %s", c.Name)
		seen[c.Name] = true
		t.Run(c.Name, func(t *testing.T) {
			var id struct {
				MapID string `json:"map_id"`
			}
			require.NoError(t, json.Unmarshal(c.Doc, &id))
			// Every validator fixture is also a valid document.
			doc, problems := CheckDoc(c.Doc, id.MapID, c.Pack)
			require.Empty(t, problems)
			got, err := json.Marshal(Validate(doc, c.Hunt, c.Pack, c.Limits, c.Mode))
			require.NoError(t, err)
			assert.JSONEq(t, string(c.Expected), string(got))
		})
	}
}

func TestValidate_DoesNotReorderCallerClues(t *testing.T) {
	doc := &MapDoc{Grid: Grid{Cols: 8, Rows: 8}, Layers: []Layer{{ID: LayerDalam}}}
	in := HuntInput{Clues: []ClueInput{{Position: 2}, {Position: 1}}}
	Validate(doc, in, PackMeta{}, Limits{MaxClues: 3}, ModeSave)
	assert.Equal(t, 2, in.Clues[0].Position)
}

func TestValidate_NoClues(t *testing.T) {
	doc := &MapDoc{Grid: Grid{Cols: 8, Rows: 8}, Layers: []Layer{{ID: LayerDalam}}}
	res := Validate(doc, HuntInput{}, PackMeta{}, Limits{MaxClues: 3}, ModeSave)
	require.Len(t, res.Problems, 2)
	assert.Equal(t, ProblemTooFewClues, res.Problems[0].Code)
	assert.Equal(t, ProblemTreasureCount, res.Problems[1].Code)
}

func TestValidate_TranscriptWarns(t *testing.T) {
	doc := &MapDoc{Grid: Grid{Cols: 8, Rows: 8}, Layers: []Layer{{ID: LayerDalam}}}
	text := "di dapur"
	res := Validate(doc, HuntInput{Clues: []ClueInput{
		{Position: 1, Kind: KindRiddle, Layer: LayerDalam, Text: &text, Transcript: "bego", IsTreasure: true},
	}}, PackMeta{}, Limits{MaxClues: 3}, ModeSave)
	require.Len(t, res.Warnings, 1)
	assert.Equal(t, []string{ReasonRude, ReasonUnsafePlace}, res.Warnings[0].Reasons)
}
