package services

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const elevenPercent = 1100

func TestPlayGross_MatchesGooglesSheet(t *testing.T) {
	// Seen on a real device for card_cow.
	assert.Equal(t, int64(5550), playGross(5000, elevenPercent))
	assert.Equal(t, int64(4999), playGross(4504, elevenPercent))
	assert.Equal(t, int64(5001), playGross(4505, elevenPercent))
}

func TestPlayNetFor_NeverChargesMoreThanThePrice(t *testing.T) {
	for price, want := range map[int64][2]int64{
		5000:  {4504, 4999},
		10000: {9009, 10000},
		15000: {13513, 14999},
	} {
		net := playNetFor(price, elevenPercent)
		assert.Equal(t, want[0], net, "net for %d", price)
		assert.Equal(t, want[1], playGross(net, elevenPercent), "gross for %d", price)
	}
}

func TestPlayNetFor_EveryThousandIsWithinTolerance(t *testing.T) {
	for price := int64(1000); price <= 1_000_000; price += 1000 {
		gross := playGross(playNetFor(price, elevenPercent), elevenPercent)
		require.True(t, playPriceMatches(price, gross), "price %d gives %d", price, gross)
	}
}

func TestPlayPriceMatches(t *testing.T) {
	assert.True(t, playPriceMatches(5000, 5000))
	assert.True(t, playPriceMatches(5000, 4999))
	assert.False(t, playPriceMatches(5000, 4998))
	assert.False(t, playPriceMatches(5000, 5001))
	assert.False(t, playPriceMatches(15000, 16650))
}

func TestPlayPPNBasisPoints(t *testing.T) {
	t.Setenv("PLAY_ID_PPN_PERCENT", "")
	bp, err := playPPNBasisPoints()
	require.NoError(t, err)
	assert.Equal(t, int64(1100), bp)

	t.Setenv("PLAY_ID_PPN_PERCENT", "12")
	bp, err = playPPNBasisPoints()
	require.NoError(t, err)
	assert.Equal(t, int64(1200), bp)

	for _, bad := range []string{"abc", "-1", "100"} {
		t.Setenv("PLAY_ID_PPN_PERCENT", bad)
		_, err = playPPNBasisPoints()
		assert.Error(t, err, bad)
	}
}

func TestSplitTax_AddsUpToTheGross(t *testing.T) {
	net, tax := splitTax(15000, elevenPercent)
	assert.Equal(t, int64(13514), net)
	assert.Equal(t, int64(1486), tax)
}
