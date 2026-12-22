package simdbg

import "testing"

// TestThinning: with a budget the store keeps the start and the newest
// checkpoint, never more bytes than the budget, and log-spaced
// checkpoints between: the gap below any distance d from the newest is
// at most 4*d/window+1 intervals. What it keeps is a function of the
// sizes alone.
func TestThinning(t *testing.T) {
	const size = 100
	for _, limit := range []int64{1 << 40, 100 * size, 40 * size,
		12 * size, 3 * size} {
		s := store{limit: limit}
		for k := range int64(5000) {
			s.add(checkpoint{cyc: k * Interval, size: size})
			sum := int64(0)
			for _, c := range s.cps {
				sum += c.size
			}
			if sum != s.size || sum > limit {
				t.Fatalf("limit %d: %d bytes kept, counted %d", limit,
					sum, s.size)
			}
			n := len(s.cps)
			if s.cps[0].cyc != 0 || s.cps[n-1].cyc != k*Interval {
				t.Fatalf("limit %d: kept cycles %d to %d of %d", limit,
					s.cps[0].cyc, s.cps[n-1].cyc, k*Interval)
			}
			if s.window == 0 {
				if int64(n) != k+1 {
					t.Fatalf("limit %d: %d of %d kept with no need",
						limit, n, k+1)
				}
				continue
			}
			if limit < 20*size {
				continue // the oldest ones are dropped
			}
			for i := 1; i < n; i++ {
				gap := (s.cps[i].cyc - s.cps[i-1].cyc) / Interval
				d := k - s.cps[i-1].cyc/Interval
				if gap > 4*d/s.window+1 {
					t.Fatalf("limit %d, newest %d: gap %d at distance "+
						"%d, window %d", limit, k, gap, d, s.window)
				}
			}
		}
		t.Logf("limit %d: %d kept, window %d", limit, len(s.cps),
			s.window)
	}
}

// TestThinningKeepsOnlyKept: the checkpoints a window wants at a later
// time are among those it wanted before.
func TestThinningKeepsOnlyKept(t *testing.T) {
	for _, w := range []int64{1, 2, 8, 64} {
		for newest := int64(1); newest < 600; newest++ {
			for k := range newest {
				if keeps(newest, k, w) && !keeps(newest-1, k, w) &&
					k < newest {
					t.Fatalf("window %d: %d wanted at %d, not before",
						w, k, newest)
				}
			}
		}
	}
}

func TestBefore(t *testing.T) {
	cps := []checkpoint{{cyc: 0, size: 1}, {cyc: 64, size: 2},
		{cyc: 256, size: 3}}
	for _, c := range []struct{ at, want int64 }{{0, 0}, {63, 0},
		{64, 64}, {255, 64}, {256, 256}, {9999, 256}} {
		if got := before(cps, c.at, checkpoint{}).cyc; got != c.want {
			t.Errorf("before %d: %d, want %d", c.at, got, c.want)
		}
	}
}
