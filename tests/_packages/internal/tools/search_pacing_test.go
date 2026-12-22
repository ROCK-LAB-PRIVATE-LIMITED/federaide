package tools

import "testing"

func TestSearchPacingIntervalScalesJitterWithBase(t *testing.T) {
	for _, base := range []float64{0.1, 1.1, 9, 70, 600} {
		changed := false
		for range 128 {
			interval := searchPacingInterval(base)
			if interval < base-base/10 || interval > base+base/10 {
				t.Fatalf("base %g produced an interval outside ±10%%: %g", base, interval)
			}
			changed = changed || interval != base
		}
		if !changed {
			t.Fatalf("base %g had no jitter", base)
		}
	}
	for _, base := range []float64{-1, 0} {
		if interval := searchPacingInterval(base); interval != 0 {
			t.Errorf("base %g produced a pacing interval of %g", base, interval)
		}
	}
}
