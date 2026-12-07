package petualangan

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The files shared byte for byte with the app, which pins the same hashes in
// test/features/peta_petualangan/fixtures_pin_test.dart. Print new ones with
// scripts/pp-fixture-hashes.sh.
//
// Conventions the Dart port must follow:
//   - doc_fixtures: a case may carry "map_id", the id the document is read
//     for (default 11111111-1111-4111-8111-111111111111). Shape problems (the
//     parser's) are reported alone; library problems only for a document that
//     parsed. A null value counts as an absent key. Problems are sorted by
//     path then code, byte order.
//   - merge_fixtures: documents carry no "rev"; every layer lists all five
//     collections.
//   - clue_filter_words (version 2): every rule first folds the text. Per code
//     point: drop categories Mn, Me, Cf; else replace by fold.chars; else by
//     fold.digit_runs ([first code point in hex, its value, count]); else by
//     fold.letter_runs (first of 26 code points for a..z); then lowercase the
//     whole string. Normalise and the rude form both start from the folded
//     text (@ and $ are replaced after folding). PHONE looks at the folded
//     text with every character that is not \p{L} or \p{N} removed.
//   - svg_fixtures: at most 50 <use> elements ("too_many_uses", checked while
//     reading); no <use> may point at an id that is, or contains, a <use>
//     ("use_nested", checked after the whole document is read).
var ppFixtureSHA256 = map[string]string{
	"validator_fixtures.json":   "cd37a0a8b3f47f2a27d35ddf75f52d580c5c0ea4d6d5bbde0a161a248b38c18b",
	"clue_filter_fixtures.json": "3f39707560fab4880f4deabc7449d98d14c73ff098325cc87fb6d742d844243e",
	"doc_fixtures.json":         "4ce456001d3a84acfc84da854bb3e9e3d8e56c03d8d960f8143c103593f62c64",
	"svg_fixtures.json":         "0f6a8a0c23f09cd42dc36933b3208b3db6b9d8ffddff93972802a830277baa6a",
	"merge_fixtures.json":       "49ebba81b83a2af78c8a38a7a7ca407a4d0a73ad8b5beb43cc70b9271d1a03da",
	"clue_filter_words.json":    "3ecdc37cc1838611ca2ad7903daee8fc4c7e92c0eed3985acb239382a5335c0b",
}

func TestPpFixturesArePinned(t *testing.T) {
	require.Len(t, ppFixtureSHA256, 6)
	for name, want := range ppFixtureSHA256 {
		path := "testdata/" + name
		if name == "clue_filter_words.json" {
			path = name
		}
		raw, err := os.ReadFile(path)
		require.NoError(t, err)
		sum := sha256.Sum256(raw)
		assert.Equal(t, want, hex.EncodeToString(sum[:]), "%s changed: update both pin maps", name)
	}
}
