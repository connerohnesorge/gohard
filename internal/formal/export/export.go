package export

import (
	"bytes"
	"fmt"
	"strings"

	"github.com/connerohnesorge/gohard/v3/internal/formal/model"
	"github.com/connerohnesorge/gohard/v3/internal/formal/ts"
	"github.com/connerohnesorge/gohard/v3/internal/rtl"
)

// Options configures a writer.
type Options struct {
	// Texts gives the line index of the source files; without it the
	// symbols have no places.
	Texts rtl.Texts
	// Limit bounds the nodes of the output, model.DefaultLimit if 0.
	Limit int
}

// writer is what the writers share.
type writer struct {
	bytes.Buffer
	s *ts.System
	d *rtl.Design
	o Options
}

func newWriter(m *model.Model, o Options) (*writer, error) {
	if o.Limit <= 0 {
		o.Limit = model.DefaultLimit
	}
	s, _, err := m.Determined(o.Limit)
	if err != nil {
		return nil, err
	}
	return &writer{s: s, d: m.Design, o: o}, nil
}

func (w *writer) linef(format string, args ...any) {
	fmt.Fprintf(w, format+"\n", args...)
}

// symbol returns the fields of an object in the symbol table.
func (w *writer) symbol(kind, name string, srcs []rtl.Span) string {
	out := kind + " " + escape(name)
	if w.o.Texts != nil {
		if at := w.d.Src(srcs, w.o.Texts); at != "" {
			out += " " + strings.ReplaceAll(at, " ", "%20")
		}
	}
	return out
}

// escape writes a name without spaces, control characters and what
// starts a comment or ends a quoted symbol.
func escape(name string) string {
	var b strings.Builder
	for i := range len(name) {
		c := name[i]
		if c <= ' ' || c > '~' || strings.IndexByte("%;|\\\"", c) >= 0 {
			fmt.Fprintf(&b, "%%%02X", c)
		} else {
			b.WriteByte(c)
		}
	}
	return b.String()
}

func kind(p *ts.Prop) string {
	if p.Cover {
		return "cover"
	}
	return "assert"
}

// AIGER returns the model in AIGER 1.9: a bad state for each property,
// invariant constraints for the assumptions and justice properties for
// liveness.
func AIGER(m *model.Model, binary bool, o Options) ([]byte, error) {
	w, err := newWriter(m, o)
	if err != nil {
		return nil, err
	}
	g, err := w.s.Blast(w.o.Limit)
	if err != nil {
		return nil, err
	}
	if binary {
		w.Write(g.Binary())
	} else {
		w.Write(g.ASCII())
	}
	w.linef("c\ngohard 1")
	bits := func(kind byte, bs []ts.Bit, vars []ts.Var, what string) {
		for i, b := range bs {
			v := &vars[b.Var]
			k := what
			if k == "" {
				k = v.Kind.String()
			}
			w.linef("%c%d %s", kind, i, w.symbol(k, ts.BitName(v.Name,
				b.Bit, w.s.Width(v.Node)), v.Srcs))
		}
	}
	bits('i', g.InputBits, w.s.Inputs, "")
	bits('l', g.LatchBits, w.s.States, "state")
	for i := range w.s.Props {
		p := &w.s.Props[i]
		w.linef("b%d %s", i, w.symbol(kind(p), p.Name, p.Srcs))
	}
	for _, l := range []struct {
		kind byte
		name string
		all  []ts.Named
	}{
		{'c', "assume", w.s.Constraints}, {'j', "live", w.s.Justice},
		{'f', "fair", w.s.Fairness},
	} {
		for i, x := range l.all {
			w.linef("%c%d %s", l.kind, i,
				w.symbol(l.name, x.Name, x.Srcs))
		}
	}
	return w.Bytes(), nil
}
