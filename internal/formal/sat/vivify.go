package sat

import "slices"

// vivify shortens learned clauses at level 0: it assumes the negated
// literals of a clause one by one, without the clause itself, and when
// that conflicts, or implies another literal of it, the literals used
// are the clause. It spends at most a twentieth of the search steps.
func (s *Solver) vivify() {
	limit := s.Stats.Steps + (s.Stats.Steps-s.viviSteps)/20 - s.viviSteps
	start := s.Stats.Steps
	defer func() { s.viviSteps += s.Stats.Steps - start }()
	if b := s.Budget.Steps; b >= 0 {
		limit = min(limit, b)
	}
	var cands []cref
	for _, c := range s.learnts {
		f := s.arena[c+1]
		if s.arena[c] > 2 && f>>lbdPos <= tier2 && f&flagVivi == 0 {
			cands = append(cands, c)
		}
	}
	sortedByQuality(s, cands)
	slices.Reverse(cands)
	saved := s.phase
	s.phase = slices.Clone(s.phase)
	for _, c := range cands {
		if s.Stats.Steps >= limit || s.unsat {
			break
		}
		s.vivifyClause(c)
	}
	s.phase = saved
	if !s.unsat {
		s.simplified, s.simplifyAt = -1, 0
		s.simplify()
	}
}

func (s *Solver) vivifyClause(c cref) {
	ls := slices.Clone(s.lits(c))
	for _, l := range ls {
		if s.vals[l] > 0 {
			return // satisfied at level 0; simplify drops it
		}
	}
	s.arena[c+1] |= flagVivi
	s.detach(c)
	slices.SortStableFunc(ls, func(a, b Lit) int {
		switch x, y := s.act[a>>1], s.act[b>>1]; {
		case x > y:
			return -1
		case x < y:
			return 1
		}
		return int(a) - int(b)
	})
	short := ls[:0:0]
	for _, l := range ls {
		if v := s.vals[l]; v < 0 {
			continue
		} else if v > 0 {
			short = s.decisionsOf(s.reason[l>>1], l)
			short = append(short, l)
			break
		}
		s.limits = append(s.limits, len(s.trail))
		s.enqueue(l^1, 0)
		short = append(short, l)
		if confl := s.propagate(); confl != 0 {
			short = s.decisionsOf(confl, noLit)
			break
		}
	}
	s.cancel(0)
	if len(short) >= len(ls) {
		s.attach(c)
		return
	}
	if s.Trace != nil {
		s.Trace.Learn(short)
	}
	f := s.arena[c+1]
	switch len(short) {
	case 0:
		s.unsat = true
		return
	case 1:
		s.enqueue(short[0], 0)
		if s.propagate() != 0 {
			s.contradiction()
			return
		}
	default:
		lbd := min(f>>lbdPos, Lit(len(short)-1))
		n := s.alloc(short, f&(1<<lbdPos-1)|lbd<<lbdPos)
		s.learnts = append(s.learnts, n)
	}
	s.kill(c)
}

// decisionsOf returns the negations of the decisions that made the
// clause c false, or all of it but the literal but.
func (s *Solver) decisionsOf(c cref, but Lit) []Lit {
	var out []Lit
	for _, l := range s.lits(c) {
		if l != but && s.level[l>>1] > 0 {
			s.mark(l.Var(), inClause)
		}
	}
	for i := len(s.trail) - 1; len(s.limits) > 0 && i >= s.limits[0]; i-- {
		p := s.trail[i]
		if s.seen[p>>1] == unseen {
			continue
		}
		r := s.reason[p>>1]
		if r == 0 {
			out = append(out, p^1)
			continue
		}
		for _, q := range s.lits(r) {
			if q>>1 != p>>1 && s.level[q>>1] > 0 {
				s.mark(q.Var(), inClause)
			}
		}
	}
	s.clearMarks()
	return out
}

// detach removes the watches of c.
func (s *Solver) detach(c cref) {
	for _, l := range s.lits(c)[:2] {
		ws := s.watches[l]
		i := slices.IndexFunc(ws,
			func(w watch) bool { return w.c&^binary == c })
		s.watches[l] = slices.Delete(ws, i, i+1)
	}
}
