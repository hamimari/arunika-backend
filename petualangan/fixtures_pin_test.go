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
var ppFixtureSHA256 = map[string]string{
	"validator_fixtures.json":   "cd37a0a8b3f47f2a27d35ddf75f52d580c5c0ea4d6d5bbde0a161a248b38c18b",
	"clue_filter_fixtures.json": "b2b8cb8542489f68dc3910f8671bee10a8bcd084880788001a97390cb4a78fad",
	"doc_fixtures.json":         "4ce456001d3a84acfc84da854bb3e9e3d8e56c03d8d960f8143c103593f62c64",
	"svg_fixtures.json":         "1408a4e2ffe2248e557797a1b65b2be2f71c5118d190dea818d8fc5c68b211c6",
	"merge_fixtures.json":       "49ebba81b83a2af78c8a38a7a7ca407a4d0a73ad8b5beb43cc70b9271d1a03da",
	"clue_filter_words.json":    "675dc24ffaa7c5bc3201c93e901447ae9373e9484194e3a112b71c2345dda93c",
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
