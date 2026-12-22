package sat

// Learned clauses of LBD up to tier1 are kept forever, up to tier2
// while they are used now and then.
const (
	tier1 = 2
	tier2 = 6
)

// maintain runs whatever upkeep is due between propagation and the next
// decision. It reports whether it changed the trail, or found the
// clauses contradictory.
func (s *Solver) maintain() bool {
	if s.restartDue() {
		s.Stats.Restarts++
		s.sinceRestart = 0
		back := 0
		if n := len(s.assumps); s.decisionLevel() > n {
			back = min(n, s.decisionLevel())
		}
		s.switchMode()
		s.rephase()
		if s.Stats.Conflicts >= s.reduceAt {
			s.reduce()
			s.reduceN++
			s.reduceAt = s.Stats.Conflicts + 2000 +
				300*min(s.reduceN, 200)
		}
		if s.Stats.Conflicts >= s.vivifyAt {
			s.cancel(0)
			s.simplify()
			if !s.unsat {
				s.vivify()
			}
			s.vivifyAt = s.Stats.Conflicts + 4000
			return true
		}
		s.cancel(back)
		return true
	}
	return false
}

func (s *Solver) restartDue() bool {
	if s.sinceRestart < 2 {
		return false
	}
	if s.stable {
		if s.sinceRestart < s.lubyLeft {
			return false
		}
		s.luby++
		s.lubyLeft = 512 * lubyAt(s.luby)
		return true
	}
	// Fast average above the slow one by an eighth.
	return s.sinceRestart > 5 && s.fast > s.slow+s.slow>>3
}

// lubyAt returns the i-th (from 1) number of the Luby sequence.
func lubyAt(i int64) int64 {
	for {
		k := int64(1)
		for k < i+1 {
			k <<= 1
		}
		if k == i+1 {
			return k / 2
		}
		i -= k/2 - 1
	}
}

// switchMode alternates between focused search, with fast restarts,
// and stable search, with rare ones and the best phases.
func (s *Solver) switchMode() {
	if s.modeLeft > 0 {
		return
	}
	s.stable = !s.stable
	if s.stable {
		s.lubyLeft = 512
		s.luby = 1
		s.bestLen = 0
	} else {
		s.modeLen += s.modeLen / 2
	}
	s.modeLeft = s.modeLen
}

// rephase resets the saved phases now and then in stable search.
func (s *Solver) rephase() {
	if !s.stable || s.Stats.Conflicts < s.rephaseAt {
		return
	}
	s.rephaseN++
	s.rephaseAt = s.Stats.Conflicts + 1000*s.rephaseN
	switch s.rephaseN % 4 {
	case 1, 3:
		copy(s.phase, s.best)
	case 2:
		for v := range s.phase {
			s.phase[v] = false
		}
	case 0:
		for v := range s.phase {
			s.phase[v] = !s.phase[v]
		}
	}
	s.bestLen = 0
}

// locked reports whether the clause is the reason of an assignment.
func (s *Solver) locked(c cref) bool {
	for _, l := range s.lits(c)[:2] {
		if s.vals[l] > 0 && s.reason[l>>1] == c {
			return true
		}
	}
	return false
}

func (s *Solver) kill(c cref) {
	if s.Trace != nil {
		s.Trace.Delete(s.lits(c))
	}
	s.Stats.Deleted++
	s.arena[c+1] |= flagDead
	s.wasted += int(s.arena[c]) + hdr
}

// reduce deletes the worst three quarters of the learned clauses that
// are neither good nor used lately.
func (s *Solver) reduce() {
	var cands []cref
	for _, c := range s.learnts {
		f := s.arena[c+1]
		if s.arena[c] == 2 || f>>lbdPos <= tier1 {
			continue
		}
		if used := f & flagUsed; used != 0 {
			s.arena[c+1] = f - 1<<flagUsedPos
			continue
		}
		if !s.locked(c) {
			cands = append(cands, c)
		}
	}
	sortedByQuality(s, cands)
	for _, c := range cands[:len(cands)*3/4] {
		s.kill(c)
	}
	s.collect()
}

// collect drops the dead clauses from every list, and compacts the
// arena when a quarter of it is waste.
func (s *Solver) collect() {
	move := s.wasted*4 > len(s.arena)
	var arena []Lit
	if move {
		arena = make([]Lit, 1, len(s.arena)-s.wasted+len(s.arena)/8)
	}
	list := func(cs []cref) []cref {
		j := 0
		for _, c := range cs {
			if s.arena[c+1]&flagDead != 0 {
				continue
			}
			if move {
				n := cref(len(arena))
				arena = append(arena,
					s.arena[c:c+hdr+cref(s.arena[c])]...)
				s.arena[c], s.arena[c+1] = Lit(n), flagMoved
				c = n
			}
			cs[j] = c
			j++
		}
		return cs[:j]
	}
	s.origs = list(s.origs)
	s.learnts = list(s.learnts)
	for i, ws := range s.watches {
		j := 0
		for _, w := range ws {
			c := w.c &^ binary
			if s.arena[c+1]&flagDead != 0 {
				continue
			}
			if move {
				w.c = cref(s.arena[c]) | w.c&binary
			}
			ws[j] = w
			j++
		}
		s.watches[i] = ws[:j]
	}
	if move {
		for _, l := range s.trail {
			if r := s.reason[l>>1]; r != 0 {
				s.reason[l>>1] = cref(s.arena[r])
			}
		}
		s.arena = arena
		s.wasted = 0
	}
}

// simplify removes the clauses that hold at level 0 and the literals
// that are false there. Call it at level 0.
func (s *Solver) simplify() {
	if s.propagate() != 0 {
		s.contradiction()
		return
	}
	if len(s.trail) == s.simplified || s.Stats.Steps < s.simplifyAt {
		return
	}
	s.simplified = len(s.trail)
	// Pay for the walk over the arena before the next one.
	s.simplifyAt = s.Stats.Steps + int64(len(s.arena))/8
	for _, l := range s.trail {
		s.reason[l>>1] = 0
	}
	dead := false
	for _, cs := range [][]cref{s.origs, s.learnts} {
		for _, c := range cs {
			sat, open := false, 0
			ls := s.lits(c)
			for _, l := range ls {
				if v := s.vals[l]; v > 0 {
					sat = true
				} else if v == 0 {
					open++
				}
			}
			if sat {
				s.kill(c)
				dead = true
			} else if open < len(ls) {
				s.shrink(c, func(l Lit) bool { return s.vals[l] == 0 })
				dead = true
			}
		}
	}
	if dead {
		s.collect()
	}
}

// shrink keeps only the literals of c that keep accepts, at least two,
// at level 0 and with both watches among them. A clause that becomes
// binary has its watches marked so. A propagated clause at level 0
// watches two open literals, or one is true, so the watches survive.
func (s *Solver) shrink(c cref, keep func(Lit) bool) {
	ls := s.lits(c)
	if s.Trace != nil {
		s.buf = s.buf[:0]
		for _, l := range ls {
			if keep(l) {
				s.buf = append(s.buf, l)
			}
		}
		s.Trace.Learn(s.buf)
		s.Trace.Delete(ls)
	}
	n := 0
	for _, l := range ls {
		if keep(l) {
			ls[n] = l
			n++
		}
	}
	s.setSize(c, n)
}

// setSize cuts c to its first n literals. The rest of its space in the
// arena is waste.
func (s *Solver) setSize(c cref, n int) {
	s.wasted += int(s.arena[c]) - n
	s.arena[c] = Lit(n)
	if n != 2 {
		return
	}
	a, b := s.arena[c+hdr], s.arena[c+hdr+1]
	for _, p := range [][2]Lit{{a, b}, {b, a}} {
		ws := s.watches[p[0]]
		for i := range ws {
			if ws[i].c == c {
				ws[i] = watch{p[1], c | binary}
			}
		}
	}
}
