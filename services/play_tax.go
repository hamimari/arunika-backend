package services

import (
	"fmt"
	"math"
	"os"
	"strconv"
)

// Indonesia is not one of Google Play's tax-inclusive countries: the Play
// price is pre-tax and Google adds PPN on the purchase sheet, rounding to the
// nearest rupiah (pre-tax 4504 -> Rp 4.999, 4505 -> Rp 5.001 at 11%, seen on a
// real device). Google's API reports Indonesia's tax as 0, so the rate is
// configured here.

const (
	defaultPlayPPNPercent = 11
	// playPriceToleranceIdr is how far below the backoffice price Google's
	// total may land and still count as synced. At 11% each rupiah of pre-tax
	// price adds Rp 1 or 2 to the total, so some totals can't be hit exactly.
	playPriceToleranceIdr = 1
)

// playPPNBasisPoints is Indonesia's PPN rate in hundredths of a percent, from
// PLAY_ID_PPN_PERCENT (default 11).
func playPPNBasisPoints() (int64, error) {
	raw := os.Getenv("PLAY_ID_PPN_PERCENT")
	if raw == "" {
		return defaultPlayPPNPercent * 100, nil
	}
	percent, err := strconv.ParseFloat(raw, 64)
	if err != nil || percent < 0 || percent >= 100 {
		return 0, fmt.Errorf("PLAY_ID_PPN_PERCENT must be a percentage from 0 to under 100, got %q", raw)
	}
	return int64(math.Round(percent * 100)), nil
}

// playGross is what Google charges for a pre-tax price: PPN added, rounded
// half up to the rupiah.
func playGross(net, bp int64) int64 {
	return (net*(10_000+bp) + 5_000) / 10_000
}

// playNetFor is the highest pre-tax price whose total is not above gross.
func playNetFor(gross, bp int64) int64 {
	net := gross * 10_000 / (10_000 + bp)
	for playGross(net+1, bp) <= gross {
		net++
	}
	for net > 0 && playGross(net, bp) > gross {
		net--
	}
	return net
}

// playPriceMatches reports whether Google's total is close enough to the
// backoffice price: equal, or at most the tolerance below it.
func playPriceMatches(priceIdr, gross int64) bool {
	return gross <= priceIdr && gross >= priceIdr-playPriceToleranceIdr
}

// splitTax divides a tax-included amount into pre-tax and tax.
func splitTax(grossIdr, bp int64) (net, tax int64) {
	net = (grossIdr*10_000 + (10_000+bp)/2) / (10_000 + bp)
	return net, grossIdr - net
}
