package sat

import "slices"

// decay is what is left of an activity after a conflict.
const decay = 0.85

// Values of Solver.seen during analysis.
const (
	unseen     = 0
	inClause   = 1 // a literal of the learned clause, or resolved
	removable  = 2 // implied by the other literals
	poisonMark = 3 // not implied by them
	reasonMark = 4 // bumped by bumpReasons
)

// mark sets seen for v and remembers to clear it.
func (s *Solver) mark(v int, m uint8) {
	if s.seen[v] == unseen {
		s.toClear = append(s.toClear, v)
	}
	s.seen[v] = m
}

func (s *Solver) clearMarks() {
	for _, v := range s.toClear {
		s.seen[v] = unseen
	}
	s.toClear = s.toClear[:0]
}

// conflict learns from the false clause confl, backjumps and asserts
// the learned clause.
func (s *Solver) conflict(confl cref) {
	back, lbd := s.analyze(confl)
	s.saveBest()
	s.cancel(back)
	if s.Trace != nil {
		s.Trace.Learn(s.learnt)
	}
	s.Stats.Learned++
	if len(s.learnt) == 1 {
		s.enqueue(s.learnt[0], 0)
	} else {
		used := Lit(1)
		if lbd <= tier2 {
			used = 2
		}
		c := s.alloc(s.learnt,
			flagLearnt|used<<flagUsedPos|Lit(lbd)<<lbdPos)
		s.learnts = append(s.learnts, c)
		s.enqueue(s.learnt[0], c)
	}
	s.actInc *= 1 / decay
	s.sinceRestart++
	s.modeLeft--
	s.fast = ema(s.fast, lbd, 5)
	s.slow = ema(s.slow, lbd, 14)
}

// ema moves a fixed-point average towards x by 2^-shift, quickly while
// it is still zero.
func ema(avg int64, x int, shift uint) int64 {
	v := int64(x) << 32
	if avg == 0 {
		return v
	}
	return avg + (v-avg)>>shift
}

// analyze derives the first-UIP clause into s.learnt, its asserting
// literal first and one of the highest remaining level second. It
// returns the level to jump back to and the clause's LBD.
func (s *Solver) analyze(confl cref) (back, lbd int) {
	s.learnt = append(s.learnt[:0], 0)
	open, idx := 0, len(s.trail)-1
	cur := int32(s.decisionLevel())
	p := noLit
	for {
		s.useClause(confl)
		for _, l := range s.lits(confl) {
			v := l.Var()
			if l == p || s.seen[v] != unseen || s.level[v] == 0 {
				continue
			}
			s.mark(v, inClause)
			s.bump(v)
			if s.level[v] >= cur {
				open++
			} else {
				s.learnt = append(s.learnt, l)
			}
		}
		for s.seen[s.trail[idx].Var()] == unseen {
			idx--
		}
		p = s.trail[idx]
		idx--
		confl = s.reason[p.Var()]
		open--
		if open == 0 {
			break
		}
	}
	s.learnt[0] = p ^ 1
	s.minimize()
	s.bumpReasons()
	lbd = s.lbd(s.learnt)
	if len(s.learnt) <= 30 && lbd <= 6 {
		s.minimizeBinary()
	}
	s.clearMarks()
	if len(s.learnt) == 1 {
		return 0, 1
	}
	m := 1
	for i := 2; i < len(s.learnt); i++ {
		if s.level[s.learnt[i]>>1] > s.level[s.learnt[m]>>1] {
			m = i
		}
	}
	s.learnt[1], s.learnt[m] = s.learnt[m], s.learnt[1]
	return int(s.level[s.learnt[1]>>1]), lbd
}

// bumpReasons also bumps the variables whose values imply those of the
// learned clause (Liang et al., "Learning Rate Based Branching
// Heuristic for SAT Solvers", SAT 2016). On the unrolled models of the
// formal engine this and the fast decay halve the conflicts or better.
func (s *Solver) bumpReasons() {
	for _, l := range s.learnt {
		r := s.reason[l>>1]
		if r == 0 {
			continue
		}
		for _, q := range s.lits(r) {
			v := q.Var()
			if m := s.seen[v]; s.level[v] > 0 && m != inClause &&
				m != reasonMark {
				s.bump(v)
				s.mark(v, reasonMark)
			}
		}
	}
}

// useClause refreshes the quality of a learned clause met in analysis.
func (s *Solver) useClause(c cref) {
	f := s.arena[c+1]
	if f&flagLearnt == 0 {
		return
	}
	lbd := f >> lbdPos
	if lbd > tier1 {
		if n := Lit(s.lbd(s.lits(c))); n < lbd {
			lbd = n
		}
	}
	used := Lit(1)
	if lbd <= tier2 {
		used = 2
	}
	s.arena[c+1] = f&(1<<lbdPos-1)&^flagUsed | used<<flagUsedPos |
		lbd<<lbdPos
}

// lbd counts the decision levels of the literals.
func (s *Solver) lbd(lits []Lit) int {
	for len(s.levels) <= s.decisionLevel() {
		s.levels = append(s.levels, 0)
	}
	s.stamp++
	n := 0
	for _, l := range lits {
		lv := s.level[l>>1]
		if lv != 0 && int(lv) < len(s.levels) &&
			s.levels[lv] != s.stamp {
			s.levels[lv] = s.stamp
			n++
		}
	}
	return n
}

// minimize drops the literals the others imply through reasons.
func (s *Solver) minimize() {
	levels := uint32(0)
	for _, l := range s.learnt[1:] {
		levels |= 1 << (uint32(s.level[l>>1]) & 31)
	}
	j := 1
	for _, l := range s.learnt[1:] {
		if s.reason[l>>1] == 0 || !s.redundant(l, levels) {
			s.learnt[j] = l
			j++
		}
	}
	s.learnt = s.learnt[:j]
}

// redundant reports whether every path of reasons from l ends in the
// learned clause or at level 0.
func (s *Solver) redundant(l Lit, levels uint32) bool {
	s.stack = append(s.stack[:0], l)
	top := len(s.toClear)
	for len(s.stack) > 0 {
		p := s.stack[len(s.stack)-1]
		s.stack = s.stack[:len(s.stack)-1]
		for _, q := range s.lits(s.reason[p>>1]) {
			v := q.Var()
			if v == p.Var() || s.level[v] == 0 ||
				s.seen[v] == inClause || s.seen[v] == removable {
				continue
			}
			if s.reason[v] == 0 || s.seen[v] == poisonMark ||
				1<<(uint32(s.level[v])&31)&levels == 0 {
				for _, u := range s.toClear[top:] {
					s.seen[u] = poisonMark
				}
				return false
			}
			s.mark(v, removable)
			s.stack = append(s.stack, q)
		}
	}
	return true
}

// minimizeBinary drops literals that a binary clause with the
// asserting literal makes redundant.
func (s *Solver) minimizeBinary() {
	s.markStmp++
	for _, l := range s.learnt[1:] {
		s.marks[l] = s.markStmp
	}
	p := s.learnt[0]
	n := 0
	for _, w := range s.watches[p] {
		// p | b with !b in the clause makes !b redundant.
		if w.c&binary != 0 && s.marks[w.blocker^1] == s.markStmp {
			s.marks[w.blocker^1] = 0
			n++
		}
	}
	if n == 0 {
		return
	}
	j := 1
	for _, l := range s.learnt[1:] {
		if s.marks[l] == s.markStmp {
			s.learnt[j] = l
			j++
		}
	}
	s.learnt = s.learnt[:j]
}

// finalCore puts into core the assumptions that imply the negation of
// the assumption l.
func (s *Solver) finalCore(l Lit) {
	s.core = append(s.core[:0], l)
	if s.level[l>>1] > 0 {
		s.mark(l.Var(), inClause)
		for i := len(s.trail) - 1; i >= s.limits[0]; i-- {
			p := s.trail[i]
			v := p.Var()
			if s.seen[v] == unseen {
				continue
			}
			r := s.reason[v]
			if r == 0 {
				if p != l {
					s.core = append(s.core, p)
				}
				continue
			}
			for _, q := range s.lits(r) {
				if q.Var() != v && s.level[q>>1] > 0 {
					s.mark(q.Var(), inClause)
				}
			}
		}
		s.clearMarks()
	}
	if s.Trace != nil {
		s.buf = s.buf[:0]
		for _, c := range s.core {
			s.buf = append(s.buf, c^1)
		}
		s.Trace.Learn(s.buf)
	}
}

// saveBest remembers the phases of the longest trail without conflict.
func (s *Solver) saveBest() {
	if !s.stable || len(s.limits) == 0 {
		return
	}
	if n := s.limits[len(s.limits)-1]; n > s.bestLen {
		s.bestLen = n
		for _, l := range s.trail[:n] {
			s.best[l>>1] = l&1 == 0
		}
	}
}

func sortedByQuality(s *Solver, cs []cref) {
	slices.SortStableFunc(cs, func(a, b cref) int {
		la, lb := s.arena[a+1]>>lbdPos, s.arena[b+1]>>lbdPos
		if la != lb {
			return int(lb) - int(la)
		}
		return int(s.arena[b]) - int(s.arena[a])
	})
}
