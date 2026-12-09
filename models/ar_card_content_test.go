package models

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func validCard() ArCards {
	return ArCards{
		EnglishName: " Alpaca ", EnglishAudioURL: "https://media.haloarunika.com/en/alpaca.mp3",
		Habitat: "Gunung", Food: "Rumput", Height: "± 90 cm",
		Facts: ArCardFacts{{Text: " Bulu alpaka lembut. ", Icon: "fur", AudioURL: "https://media.haloarunika.com/f/1.mp3"}},
	}
}

func TestNormalizeContent_TrimsAndDefaults(t *testing.T) {
	c := validCard()
	c.Facts = append(c.Facts, ArCardFact{Text: "Suka berteman."})

	require.NoError(t, c.NormalizeContent())

	assert.Equal(t, "Alpaca", c.EnglishName)
	assert.Equal(t, "Bulu alpaka lembut.", c.Facts[0].Text)
	assert.Equal(t, "star", c.Facts[1].Icon)
}

func TestNormalizeContent_EmptyCardIsValid(t *testing.T) {
	c := ArCards{}
	require.NoError(t, c.NormalizeContent())
}

func TestNormalizeContent_LimitsCountRunesNotBytes(t *testing.T) {
	c := ArCards{Height: strings.Repeat("±", 24), Facts: ArCardFacts{{Text: strings.Repeat("é", 160)}}}
	require.NoError(t, c.NormalizeContent())
}

func TestNormalizeContent_Rejects(t *testing.T) {
	cases := map[string]func(c *ArCards){
		"six facts": func(c *ArCards) {
			c.Facts = ArCardFacts{{Text: "1"}, {Text: "2"}, {Text: "3"}, {Text: "4"}, {Text: "5"}, {Text: "6"}}
		},
		"blank fact":          func(c *ArCards) { c.Facts[0].Text = "   " },
		"long fact":           func(c *ArCards) { c.Facts[0].Text = strings.Repeat("a", 161) },
		"unknown icon":        func(c *ArCards) { c.Facts[0].Icon = "skull" },
		"long english name":   func(c *ArCards) { c.EnglishName = strings.Repeat("a", 61) },
		"long habitat":        func(c *ArCards) { c.Habitat = strings.Repeat("a", 25) },
		"long food":           func(c *ArCards) { c.Food = strings.Repeat("a", 25) },
		"long height":         func(c *ArCards) { c.Height = strings.Repeat("a", 25) },
		"http english audio":  func(c *ArCards) { c.EnglishAudioURL = "http://x.test/a.mp3" },
		"javascript audio":    func(c *ArCards) { c.Facts[0].AudioURL = "javascript:alert(1)" },
		"file audio":          func(c *ArCards) { c.Facts[0].AudioURL = "file:///etc/passwd" },
		"url without host":    func(c *ArCards) { c.Facts[0].AudioURL = "https:///a.mp3" },
		"url with user info":  func(c *ArCards) { c.Facts[0].AudioURL = "https://user:pw@x.test/a.mp3" },
		"very long audio url": func(c *ArCards) { c.EnglishAudioURL = "https://x.test/" + strings.Repeat("a", 2100) },
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			c := validCard()
			change(&c)
			assert.ErrorIs(t, c.NormalizeContent(), ErrInvalidCardContent)
		})
	}
}

func TestArCardFacts_NeverNull(t *testing.T) {
	var facts ArCardFacts

	body, err := json.Marshal(ArCards{})
	require.NoError(t, err)
	assert.Contains(t, string(body), `"facts":[]`)

	value, err := facts.Value()
	require.NoError(t, err)
	assert.Equal(t, "[]", value)

	for _, stored := range []interface{}{nil, []byte("null"), "[]"} {
		require.NoError(t, facts.Scan(stored))
		assert.Empty(t, facts)
		assert.NotNil(t, facts)
	}
	require.NoError(t, facts.Scan([]byte(`[{"text":"a","icon":"star","audio_url":""}]`)))
	assert.Equal(t, "a", facts[0].Text)
	assert.Error(t, facts.Scan(42))
}
