#!/bin/sh
# SHA-256 of every file shared byte for byte with the app. After changing one,
# update ppFixtureSHA256 in petualangan/fixtures_pin_test.go and the app's
# ppFixtureSha256 (copy the files with the app's scripts/sync-pp-fixtures.sh).
set -eu
cd "$(dirname "$0")/../petualangan"
for f in testdata/validator_fixtures.json testdata/clue_filter_fixtures.json testdata/doc_fixtures.json \
	testdata/svg_fixtures.json testdata/merge_fixtures.json clue_filter_words.json; do
	printf '%s  %s\n' "$(shasum -a 256 "$f" | cut -d' ' -f1)" "$(basename "$f")"
done
