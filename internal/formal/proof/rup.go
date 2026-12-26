package proof

import (
	"fmt"
	"slices"

	"github.com/connerohnesorge/gohard/v3/internal/formal/sat"
)

// RUP checks the clauses a SAT solver learns, as its Tracer: each one
// must follow from the clauses before it by unit propagation alone
// (reverse unit propagation). It shares no code with the solver. When
// Err is nil, every clause the checker holds is implied by the inputs.
type RUP struct {
	// Err is the first clause that did not follow.
	Err error
	// Learned counts the clauses checked.
	Learned int64

	clauses [][]sat.Lit
	index   map[uint64][]int32 // by hash: clauses, for Delete
	watch   [][]int32          // by literal: clauses watching it
	val     []int8             // by literal: 1 true, -1 false
	trail   []sat.Lit
	done    int  // trail literals propagated
	empty   bool // the clauses are contradictory
}

// Input implements sat.Tracer.
func (r *RUP) Input(lits []sat.Lit) { r.add(lits) }

// Learn implements sat.Tracer.
func (r *RUP) Learn(lits []sat.Lit) {
	r.Learned++
	if r.Err == nil && !r.Implied(lits) {
		r.Err = fmt.Errorf("learned clause %d does not follow by unit "+
			"propagation: %v", r.Learned, lits)
	}
	r.add(lits)
}

// Delete implements sat.Tracer. Deleting a clause can only make later
// checks fail, never pass, so an unknown clause is ignored.
func (r *RUP) Delete(lits []sat.Lit) {
	h := hash(lits)
	same := func(i int32) bool {
		c := r.clauses[i]
		if len(c) != len(lits) {
			return false
		}
		for _, l := range lits {
			if !slices.Contains(c, l) {
				return false
			}
		}
		return true
	}
	ids := r.index[h]
	at := slices.IndexFunc(ids, same)
	if at < 0 {
		return
	}
	id := ids[at]
	if ids = slices.Delete(ids, at, at+1); len(ids) == 0 {
		delete(r.index, h)
	} else {
		r.index[h] = ids
	}
	r.clauses[id] = nil // its watches go when propagation meets them
}

// Implied reports whether the clause follows from the clauses held by
// unit propagation.
func (r *RUP) Implied(lits []sat.Lit) bool {
	if r.empty {
		return true
	}
	mark := len(r.trail)
	ok := false
	for _, l := range lits {
		r.grow(l)
		if r.val[l] > 0 {
			ok = true
			break
		}
		if r.val[l] == 0 {
			r.set(l ^ 1)
		}
	}
	ok = ok || !r.propagate()
	for _, l := range r.trail[mark:] {
		r.val[l], r.val[l^1] = 0, 0
	}
	r.trail = r.trail[:mark]
	r.done = mark
	return ok
}

// hash does not depend on the order of the literals.
func hash(lits []sat.Lit) uint64 {
	var h uint64
	for _, l := range lits {
		x := (uint64(l) + 1) * 0x9e3779b97f4a7c15
		h += x ^ x>>29
	}
	return h
}

func (r *RUP) grow(l sat.Lit) {
	for int(l|1) >= len(r.val) {
		r.val = append(r.val, 0, 0)
		r.watch = append(r.watch, nil, nil)
	}
}

func (r *RUP) set(l sat.Lit) {
	r.val[l], r.val[l^1] = 1, -1
	r.trail = append(r.trail, l)
}

func (r *RUP) add(lits []sat.Lit) {
	c := make([]sat.Lit, 0, len(lits))
	taut := false
	for _, l := range lits {
		r.grow(l)
		taut = taut || slices.Contains(c, l^1)
		if !slices.Contains(c, l) {
			c = append(c, l)
		}
	}
	if taut || r.empty {
		return
	}
	// Watch literals that are not false for good, if there are any.
	n := 0
	for i, l := range c {
		if n < 2 && r.val[l] >= 0 {
			c[i], c[n] = c[n], c[i]
			n++
		}
	}
	switch {
	case n == 0:
		r.empty = true
		return
	case n == 1 && r.val[c[0]] == 0:
		r.set(c[0])
		if !r.propagate() {
			r.empty = true
			return
		}
	}
	if len(c) < 2 {
		return
	}
	id := int32(len(r.clauses))
	r.clauses = append(r.clauses, c)
	if r.index == nil {
		r.index = map[uint64][]int32{}
	}
	h := hash(lits)
	r.index[h] = append(r.index[h], id)
	r.watch[c[0]] = append(r.watch[c[0]], id)
	r.watch[c[1]] = append(r.watch[c[1]], id)
}

// propagate returns false when a clause became false.
func (r *RUP) propagate() bool {
	for r.done < len(r.trail) {
		f := r.trail[r.done] ^ 1
		r.done++
		ids := r.watch[f]
		keep := ids[:0]
		for i, id := range ids {
			c := r.clauses[id]
			if c == nil {
				continue
			}
			if c[0] == f {
				c[0], c[1] = c[1], c[0]
			}
			if r.val[c[0]] > 0 {
				keep = append(keep, id)
				continue
			}
			moved := false
			for k := 2; k < len(c); k++ {
				if r.val[c[k]] >= 0 {
					c[1], c[k] = c[k], c[1]
					r.watch[c[1]] = append(r.watch[c[1]], id)
					moved = true
					break
				}
			}
			if moved {
				continue
			}
			keep = append(keep, id)
			if r.val[c[0]] < 0 {
				r.watch[f] = append(keep, ids[i+1:]...)
				return false
			}
			r.set(c[0])
		}
		r.watch[f] = keep
	}
	return true
}
