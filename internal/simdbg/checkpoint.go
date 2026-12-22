package simdbg

import (
	"math/bits"
	"slices"

	"github.com/connerohnesorge/gohard/v2/internal/simrun"
)

// Interval is the number of kernel cycles between checkpoints: a copy
// of the kernel costs about as much as 0.65 of a cycle on the corpus
// (#74), so one every 64 cycles costs about 1% of the run.
const Interval = 64

// DefaultBudget is the default of debug.checkpoint_bytes: 1 GiB.
const DefaultBudget = 1 << 30

// checkpoint is the run frozen after cyc cycles.
type checkpoint struct {
	cyc  int64
	cp   *simrun.Checkpoint
	size int64
}

func newCheckpoint(cyc int64, r *simrun.Running) checkpoint {
	cp := r.Checkpoint()
	return checkpoint{cyc: cyc, cp: cp, size: cp.Size()}
}

// store keeps the checkpoints of a run, taken every Interval cycles,
// within limit bytes. While they fit it keeps all of them. Then it
// thins them, log-spaced: the one k intervals behind the newest stays
// only when its number is a multiple of 2^i, with 2^i the largest
// power of two at most k/window. window halves until the rest fits, so
// near the newest checkpoint every one is there and a jump back over a
// distance d replays O(d/window) cycles. A checkpoint dropped is never
// wanted again, as the distance only grows. What is kept depends only
// on the run and the limit (P1, P7).
type store struct {
	cps    []checkpoint // in cycle order; the first is cycle 0
	size   int64
	limit  int64
	window int64 // in intervals; 0: keep all
}

// add keeps c, a later checkpoint than every one before it.
func (s *store) add(c checkpoint) {
	s.cps = append(s.cps, c)
	s.size += c.size
	s.thin()
	for s.size > s.limit && s.window != 1 && len(s.cps) > 2 {
		if s.window == 0 {
			s.window = 1 << bits.Len64(uint64(c.cyc/Interval))
		}
		s.window = max(1, s.window/2)
		s.thin()
	}
	// A budget of a few checkpoints: the start and the newest stay.
	for s.size > s.limit && len(s.cps) > 2 {
		s.size -= s.cps[1].size
		s.cps = slices.Delete(s.cps, 1, 2)
	}
}

// thin drops the checkpoints the window does not keep.
func (s *store) thin() {
	if s.window == 0 {
		return
	}
	newest := s.cps[len(s.cps)-1].cyc / Interval
	s.size = 0
	s.cps = slices.DeleteFunc(s.cps, func(c checkpoint) bool {
		if !keeps(newest, c.cyc/Interval, s.window) {
			return true
		}
		s.size += c.size
		return false
	})
}

// keeps reports whether checkpoint number k stays when newest is the
// number of the newest one.
func keeps(newest, k, window int64) bool {
	far := (newest - k) / window
	if far < 2 {
		return true
	}
	return k%(1<<(bits.Len64(uint64(far))-1)) == 0
}

// before returns the latest checkpoint of cps at or before cycle cyc,
// or best when that is later.
func before(cps []checkpoint, cyc int64, best checkpoint) checkpoint {
	for i := len(cps) - 1; i >= 0; i-- {
		if c := cps[i]; c.cyc <= cyc {
			if best.cp == nil || c.cyc > best.cyc {
				return c
			}
			break
		}
	}
	return best
}
