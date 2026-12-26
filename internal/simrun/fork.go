package simrun

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/connerohnesorge/gohard/v3/internal/sim"
	"github.com/connerohnesorge/gohard/v3/internal/trace"
)

// Force is a signal a fork forces (#74): from the end of the delta
// cycle Delta of time At (the first cycle not before it), so the signal
// changes in the next delta, to the end of the run.
type Force struct {
	At    sim.Time
	Delta uint32
	// Signal is a trace path, which may name one element as in tb.q(3);
	// Value is the value as a native trace writes it
	// (trace.ValueText).
	Signal, Value string
}

// decls remembers the design a run declares to its trace.
type decls struct {
	trace.Writer
	d trace.Design
}

func (t *decls) Begin(h trace.Header, d trace.Design) error {
	t.d = d
	return t.Writer.Begin(h, d)
}

// force applies the forces that are due after the last cycle.
func (r *Running) force() {
	for r.k.Cycles() > 0 && len(r.forces) > 0 {
		f := r.forces[0]
		at, delta := r.k.Now(), r.k.Delta()
		if at < f.At || at == f.At && delta < f.Delta {
			return
		}
		r.forces = r.forces[1:]
		if err := r.apply(f); err != nil {
			r.k.FailForce(fmt.Errorf("forcing %s to %s: %w", f.Signal,
				f.Value, err))
			return
		}
	}
}

func (r *Running) apply(f Force) error {
	ti, elem, err := findSignal(&r.decls.d, f.Signal)
	if err != nil {
		return err
	}
	ty, et := typesOf(&r.decls.d, r.decls.d.Signals[ti].Type)
	if ty == nil {
		return errors.New("it has no type")
	}
	if elem >= 0 {
		ty, et = et, nil
	}
	v, err := trace.ParseValue(ty, et, f.Value)
	if err != nil {
		return err
	}
	return r.k.ForceTraced(ti, elem, v)
}

// findSignal finds the signal at path, or the one path names an element
// of (-1: the whole signal).
func findSignal(d *trace.Design, path string) (ti, elem int, err error) {
	base, index := path, ""
	for range 2 {
		for i := range d.Signals {
			s := &d.Signals[i]
			if s.Path != base {
				continue
			}
			if index == "" {
				return i, -1, nil
			}
			n, err := strconv.ParseInt(index, 10, 64)
			for e := 0; err == nil && e < s.Len(); e++ {
				if s.Index(e) == n {
					if ty, _ := typesOf(d, s.Type); ty != nil &&
						ty.Kind == trace.Array {
						return i, e, nil
					}
				}
			}
			return 0, 0, fmt.Errorf("it has no element (%s)", index)
		}
		i := strings.LastIndexByte(path, '(')
		if i < 0 || !strings.HasSuffix(path, ")") {
			break
		}
		base, index = path[:i], path[i+1:len(path)-1]
	}
	return 0, 0, errors.New("no such signal")
}

func typesOf(d *trace.Design, name string) (ty, et *trace.Type) {
	find := func(n string) *trace.Type {
		for i := range d.Types {
			if d.Types[i].Name == n {
				return &d.Types[i]
			}
		}
		return nil
	}
	if ty = find(name); ty != nil && ty.Kind == trace.Array {
		et = find(ty.Elem)
	}
	return ty, et
}
