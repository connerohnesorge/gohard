package diff

import (
	"fmt"
	"slices"

	"github.com/connerohnesorge/gohard/v2/internal/trace"
)

// Combine returns the declarations and settled steps of a trace with the
// signals of a below the scope a, and those of b below the scope b, for
// an exporter (trace.Exporter): a viewer then shows both runs on one
// time axis.
func Combine(a, b *trace.Reader) (*trace.Trace, trace.Steps, error) {
	var d trace.Design
	types := map[string]trace.Type{}
	for k, r := range []*trace.Reader{a, b} {
		t := r.Decls()
		prefix := string(rune('a'+k)) + "."
		name := map[string]string{}
		// Element types first: an array names its own.
		for _, arrays := range []bool{false, true} {
			for _, ty := range t.Types {
				if (ty.Kind == trace.Array) != arrays {
					continue
				}
				old := ty.Name
				if arrays {
					ty.Elem = name[ty.Elem]
				}
				for {
					x, taken := types[ty.Name]
					if !taken {
						types[ty.Name] = ty
						d.Types = append(d.Types, ty)
						break
					}
					if sameType(x, ty) {
						break
					}
					ty.Name += "_" + string(rune('a'+k))
				}
				name[old] = ty.Name
			}
		}
		d.Scopes = append(d.Scopes, trace.Scope{Path: prefix[:1],
			Kind: trace.Block})
		for _, s := range t.Scopes {
			s.Path = prefix + s.Path
			d.Scopes = append(d.Scopes, s)
		}
		for _, s := range t.Signals {
			s.Path, s.Type, s.Stream = prefix+s.Path, name[s.Type], 0
			d.Signals = append(d.Signals, s)
		}
	}
	t, err := trace.Declare(trace.Header{Testbench: "diff"}, d)
	if err != nil {
		return nil, nil, fmt.Errorf("combining the traces: %w", err)
	}
	t.Header.End = max(a.Header().End, b.Header().End)
	// Declare sorts by path, which keeps the order of each trace.
	n := len(a.Decls().Signals)
	return t, merge(a.Steps(), b.Steps(), n), nil
}

func sameType(a, b trace.Type) bool {
	return a.Kind == b.Kind && a.Low == b.Low && a.High == b.High &&
		a.Elem == b.Elem && slices.Equal(a.Literals, b.Literals) &&
		slices.Equal(a.Units, b.Units)
}

// merge puts the steps of a and b in one order; the signals of b start
// at n.
func merge(a, b trace.Steps, n int) trace.Steps {
	return func(yield func(trace.Step, error) bool) {
		x, y := trace.ReadSteps(a), trace.ReadSteps(b)
		defer x.Close()
		defer y.Close()
		for {
			s, okA := x.Peek()
			t, okB := y.Peek()
			for _, err := range []error{x.Err(), y.Err()} {
				if err != nil {
					yield(trace.Step{}, err)
					return
				}
			}
			if !okA && !okB {
				return
			}
			var out trace.Step
			takeA := okA && (!okB || s.Time <= t.Time)
			takeB := okB && (!okA || t.Time <= s.Time)
			if takeA {
				out = trace.Step{Time: s.Time,
					Changes: slices.Clone(s.Changes)}
				x.Next()
			}
			if takeB {
				out.Time = t.Time
				for _, c := range t.Changes {
					c.Signal += n
					out.Changes = append(out.Changes, c)
				}
				y.Next()
			}
			if !yield(out, nil) {
				return
			}
		}
	}
}
