package mc

import "slices"

// A cube is a conjunction of latch values: a sorted list of latch index
// times two, plus one where the latch is 0. As a clause it stands for
// the negation, "never all of these".
type cube []uint32

func (c cube) sign() uint64 {
	var s uint64
	for _, l := range c {
		s |= 1 << (l * 0x9e3779b1 >> 26)
	}
	return s
}

// within reports whether every literal of c is in d.
func (c cube) within(d cube) bool {
	if len(c) > len(d) {
		return false
	}
	i := 0
	for _, l := range d {
		if i < len(c) && c[i] == l {
			i++
		} else if i < len(c) && c[i] < l {
			return false
		}
	}
	return i == len(c)
}

func (c cube) without(i int) cube {
	return slices.Delete(slices.Clone(c), i, i+1)
}

// clause is a blocked cube with its signature.
type clause struct {
	c    cube
	sign uint64
}

func (a clause) subsumes(b clause) bool {
	return a.sign&^b.sign == 0 && a.c.within(b.c)
}
