package replay

import (
	"encoding/binary"

	"github.com/connerohnesorge/gohard/v3/internal/sim"
)

// AppendState implements sim.StateAppender: where the player is in the
// trace, and the last value of every drive. The steps read ahead follow
// from that and the trace.
func (y *player) AppendState(b []byte) []byte {
	c := &y.cur
	flag := uint64(0)
	if c.done {
		flag = 1
	}
	for _, n := range []uint64{uint64(y.i), uint64(len(c.batch)),
		uint64(len(c.carry)), uint64(c.next), uint64(c.nextDelta),
		uint64(c.at), uint64(c.delta), flag} {
		b = binary.AppendUvarint(b, n)
	}
	for _, e := range y.edges {
		b = binary.AppendUvarint(b, e)
	}
	for _, vs := range c.last {
		b = binary.AppendUvarint(b, uint64(len(vs)))
		for _, v := range vs {
			b = v.AppendState(b)
		}
	}
	return b
}

// CloneSize implements sim.Sizer. The copies share the steps read ahead,
// of which each may come to hold a batch of its own.
func (y *player) CloneSize() int64 {
	n := int64(256) + 8*int64(len(y.edges)) + 24*int64(len(y.cur.last))
	for _, st := range [][]step{y.cur.batch, y.cur.carry} {
		n += 40 * int64(len(st))
		for i := range st {
			n += 32 * int64(len(st[i].sets))
			for _, x := range st[i].sets {
				n += sim.SizeValue * int64(len(x.val))
			}
		}
	}
	return n
}
