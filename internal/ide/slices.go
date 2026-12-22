package ide

import (
	"iter"

	"github.com/connerohnesorge/gohard/v2/internal/server"
)

// inSlices runs work as a task that ends a slice wherever work calls
// pause, for work that cannot return in the middle of what it does.
// pause returns false once nobody waits for the result: work has to
// return soon then, and what it returns does not matter.
//
// work must be pure. It is a coroutine of the server's one thread, and
// the copies of the task share it: slice n is the same in each however
// often it runs, as for any Task.
func inSlices[T any](work func(pause func(server.Report) bool) T,
) server.Task[T] {
	return sliced[T]{c: &coroutine[T]{work: work}}
}

// coroutine is work and what its slices gave so far.
type coroutine[T any] struct {
	work    func(pause func(server.Report) bool) T
	reports []server.Report
	done    bool
	out     T
	// next and stop are nil while no work is begun.
	next func() (server.Report, bool)
	stop func()
}

func (c *coroutine[T]) begin() {
	c.next, c.stop = iter.Pull(func(yield func(server.Report) bool) {
		gone := false
		v := c.work(func(r server.Report) bool {
			gone = gone || !yield(r)
			return !gone
		})
		if !gone {
			c.out, c.done = v, true
		}
	})
	for range c.reports { // begun again after a drop
		c.next()
	}
}

// drop ends work that is paused. The next slice begins it again.
func (c *coroutine[T]) drop() {
	if c.stop != nil {
		c.stop()
		c.next, c.stop = nil, nil
	}
}

// sliced is a coroutine after its first n slices.
type sliced[T any] struct {
	c *coroutine[T]
	n int
}

func (t sliced[T]) Run(int) server.Slice[T] {
	c := t.c
	if t.n == len(c.reports) && !c.done {
		if c.next == nil {
			c.begin()
		}
		if r, ok := c.next(); ok {
			c.reports = append(c.reports, r)
		}
	}
	if t.n == len(c.reports) {
		return server.Slice[T]{Done: true, Value: c.out}
	}
	return server.Slice[T]{Next: sliced[T]{c, t.n + 1}, Drop: c.drop,
		Report: &c.reports[t.n]}
}
