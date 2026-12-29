package money

import "testing"

func TestCDFToUSDCentsCeil(t *testing.T) {
	cases := []struct {
		cdf, rate, want int64
	}{
		{0, 2800, 0},
		{-100, 2800, 0},
		{2800, 2800, 100},
		{2801, 2800, 101},
		{1, 2800, 1},
		{5600, 2800, 200},
		{100000, 2500, 4000},
	}

	for _, c := range cases {
		if got := CDFToUSDCentsCeil(c.cdf, c.rate); got != c.want {
			t.Fatalf("CDFToUSDCentsCeil(%d, %d) = %d, attendu %d", c.cdf, c.rate, got, c.want)
		}
	}
}

func TestUSDCentsToCDF(t *testing.T) {
	if got := USDCentsToCDFFloor(100, 2800); got != 2800 {
		t.Fatalf("floor: obtenu %d, attendu 2800", got)
	}
	if got := USDCentsToCDFFloor(1, 2850); got != 28 {
		t.Fatalf("floor: obtenu %d, attendu 28", got)
	}
	if got := USDCentsToCDFCeil(1, 2850); got != 29 {
		t.Fatalf("ceil: obtenu %d, attendu 29", got)
	}
	if got := USDCentsToCDFCeil(3, 2850); got != 86 {
		t.Fatalf("ceil: obtenu %d, attendu 86", got)
	}
}

func TestRoundTripNeverUnderEstimates(t *testing.T) {
	const rate = 2850
	for _, cdf := range []int64{1, 27, 28, 29, 2800, 12345, 999999} {
		cents := CDFToUSDCentsCeil(cdf, rate)
		back := USDCentsToCDFFloor(cents, rate)
		if back < cdf {
			t.Fatalf("aller-retour CDF %d -> %d cents -> %d CDF : perte d'argent", cdf, cents, back)
		}
	}
}
