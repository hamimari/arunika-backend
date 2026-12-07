package petualangan

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type docCase struct {
	Name     string          `json:"name"`
	Doc      json.RawMessage `json:"doc"`
	MapID    string          `json:"map_id"`
	Pack     PackMeta        `json:"pack"`
	Expected []DocProblem    `json:"expected"`
}

const testMapID = "11111111-1111-4111-8111-111111111111"

func TestPpDocFixtures(t *testing.T) {
	cases := loadFixtures[docCase](t, "doc_fixtures.json")
	require.GreaterOrEqual(t, len(cases), 30)
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			mapID := c.MapID
			if mapID == "" {
				mapID = testMapID
			}
			doc, problems := CheckDoc(c.Doc, mapID, c.Pack)
			if len(c.Expected) == 0 {
				assert.Empty(t, problems)
				assert.NotNil(t, doc)
				return
			}
			assert.Equal(t, c.Expected, problems)
			assert.Nil(t, doc)
		})
	}
}

const minimalDoc = `{"schema":1,"map_id":"` + testMapID + `","name":"A","template":"halaman",
"pack":{"id":"komponen","version":0},"grid":{"cols":8,"rows":8,"cell":25},"layers":[{"id":"luar","kind":"outside"}]}`

func TestParseDoc_SizeDepthAndSyntax(t *testing.T) {
	code := func(err error) string {
		var de *DocError
		require.ErrorAs(t, err, &de)
		return de.Problems[0].Code
	}
	doc, err := ParseDoc([]byte(minimalDoc), testMapID)
	require.NoError(t, err)
	assert.NotNil(t, doc.Doors)
	assert.NotNil(t, doc.Layers[0].Items)
	assert.Equal(t, []string{LayerLuar}, doc.LayerIDs())
	assert.Nil(t, doc.Layer(LayerDalam))

	pad := minimalDoc + strings.Repeat(" ", MaxDocBytes-len(minimalDoc))
	_, err = ParseDoc([]byte(pad), testMapID)
	assert.NoError(t, err, "exactly 65536 bytes")
	_, err = ParseDoc([]byte(pad+" "), testMapID)
	assert.Equal(t, DocTooLarge, code(err))

	_, err = ParseDoc([]byte(strings.Repeat("[", 9)+strings.Repeat("]", 9)), testMapID)
	assert.Equal(t, DocTooDeep, code(err))
	_, err = ParseDoc([]byte(strings.Repeat("[", 60000)), testMapID)
	assert.Equal(t, DocTooDeep, code(err))

	for _, bad := range []string{``, `{`, `{}{}`, `1 2`, "{\"a\":\"\xff\"}", `{"a":}`} {
		_, err = ParseDoc([]byte(bad), testMapID)
		assert.Equal(t, DocBadJSON, code(err), "%q", bad)
	}
	_, err = ParseDoc([]byte(`5`), testMapID)
	assert.Equal(t, DocBadValue, code(err))
	assert.Equal(t, "invalid map document: DOC_BAD_VALUE", err.Error())
	assert.Equal(t, "invalid map document", (&DocError{}).Error())
}

func TestParseTemplateDoc_NeedsNoMapID(t *testing.T) {
	tpl := strings.Replace(minimalDoc, `"map_id":"`+testMapID+`",`, "", 1)
	doc, problems := CheckTemplateDoc([]byte(tpl), PackMeta{})
	require.Empty(t, problems)
	assert.Equal(t, "halaman", doc.Template)
	_, err := ParseDoc([]byte(tpl), testMapID)
	assert.Error(t, err)
}

func TestValidateDoc_CapsProblems(t *testing.T) {
	doc := &MapDoc{Grid: Grid{Cols: 8, Rows: 8}, Layers: []Layer{{ID: LayerDalam}}}
	for i := 0; i < 80; i++ {
		doc.Layers[0].Items = append(doc.Layers[0].Items, Item{ID: "x", C: "nope"})
	}
	assert.Len(t, ValidateDoc(doc, PackMeta{}), MaxDocProblems)
}
