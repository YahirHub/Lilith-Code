package compaction

import "testing"

func TestEffectiveReserve(t *testing.T) {
	cases := []struct{ window, want int }{
		{32_000, DefaultReserveTokens},   // 15% = 4.8k < 16k floor
		{128_000, 19_200},                // 15% wins over the floor
		{200_000, 30_000},                //
		{1_000_000, 150_000},             // large windows keep proportional room
		{0, DefaultReserveTokens},        // unknown window: floor
	}
	for _, c := range cases {
		if got := EffectiveReserve(c.window); got != c.want {
			t.Errorf("EffectiveReserve(%d) = %d, want %d", c.window, got, c.want)
		}
	}
	// The threshold derived from the effective reserve must sit strictly
	// below the flat-reserve threshold for big windows: that gap is what
	// absorbs estimator error before the provider rejects the request.
	if AutoThreshold(1_000_000, EffectiveReserve(1_000_000)) >= AutoThreshold(1_000_000, DefaultReserveTokens) {
		t.Fatal("effective reserve must lower the trigger threshold on large windows")
	}
}
