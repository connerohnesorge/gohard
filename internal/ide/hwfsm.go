package ide

import (
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"github.com/connerohnesorge/gohard/v2/internal/rtl/infer"
	"github.com/connerohnesorge/gohard/v2/internal/sema"
	"github.com/connerohnesorge/gohard/v2/internal/server"
)

// StateMachines implements server.Synthesizer. It synthesizes the text
// it is asked about.
func (a *Analyzer) StateMachines(q server.Query,
) server.Task[[]server.StateMachine] {
	return server.Chain(a.Hardware(q.Snap),
		func(h *Hardware) server.Task[[]server.StateMachine] {
			return server.Done(h.machines(q))
		})
}

// machines returns the state machines at q: that of the register q
// names, else those of the architecture around it, else (also for a
// negative offset) those of the document.
func (h *Hardware) machines(q server.Query) []server.StateMachine {
	path, ok := h.Path(q.URI)
	if !ok || h.Result == nil {
		return nil
	}
	f, ok := h.Result.File(path)
	if !ok {
		return nil
	}
	var units []*sema.Unit
	for _, u := range f.Units {
		if u.Kind == sema.UnitArchitecture && !u.Duplicate {
			units = append(units, u)
		}
	}
	if q.Offset >= 0 {
		if d, field := h.object(q); d != nil {
			if u := unitAt(d.File, d.Span.Start); u != nil {
				if ms := h.machinesOf(u, d, field); len(ms) > 0 {
					return ms
				}
			}
		}
		if u := unitAt(f, q.Offset); slices.Contains(units, u) {
			units = []*sema.Unit{u}
		}
	}
	var out []server.StateMachine
	for _, u := range units {
		out = append(out, h.machinesOf(u, nil, "")...)
	}
	return out
}

// machinesOf returns the state machines of the architecture or entity
// u; with d, only those that are the register d or its element field.
func (h *Hardware) machinesOf(u *sema.Unit, d *sema.Decl, field string,
) []server.StateMachine {
	var out []server.StateMachine
	for _, p := range h.modules(u) {
		var want []string
		if d != nil {
			for _, n := range p.objects(d.File.Path, d.Span.Start) {
				want = append(want, strings.ToLower(n+field))
			}
		}
		z := infer.NewDescriber(p.d, p.m)
		z.Text = h.source(p.d)
		for _, m := range infer.Extract(p.d, p.m, 0) {
			if d != nil && !slices.ContainsFunc(want, func(n string) bool {
				return m.Name == n || strings.HasPrefix(m.Name, n+".")
			}) {
				continue
			}
			x := h.machine(p, z, m)
			// Generics make several modules of one architecture.
			if !slices.ContainsFunc(out, func(y server.StateMachine,
			) bool {
				y.Module = x.Module
				return reflect.DeepEqual(x, y)
			}) {
				out = append(out, x)
			}
		}
	}
	return out
}

func (h *Hardware) machine(p place, z *infer.Describer, m infer.FSM,
) server.StateMachine {
	out := server.StateMachine{Name: m.Name, Module: p.m.Name,
		Encoding: m.Encoding, Reset: m.Reset, Partial: m.Partial}
	var literals []*sema.Decl
	if srcs := p.m.Net(m.Net).Srcs; len(srcs) > 0 {
		path := p.d.FilePath(srcs[0].File)
		if d, ok := h.Result.DeclAt(path, srcs[0].Start); ok {
			out.At = h.declared(d)
			literals = literalsOf(d.Type, m.States, 0)
		}
	}
	for i, s := range m.States {
		x := server.MachineState{Name: s.Name, Code: string(s.Code),
			Unreachable: s.Unreachable, DeadEnd: s.DeadEnd}
		if i < len(literals) {
			x.At = h.declared(literals[i])
		}
		out.States = append(out.States, x)
	}
	for _, e := range m.Edges {
		t := server.Transition{From: e.From, To: e.To}
		for _, w := range e.When {
			c := []string{}
			for _, b := range w {
				c = append(c, z.Cond(b))
			}
			t.When = append(t.When, c)
		}
		out.Transitions = append(out.Transitions, t)
	}
	return out
}

// declared is where d is declared, nil if that is no document.
func (h *Hardware) declared(d *sema.Decl) *server.Location {
	if d == nil || d.File == nil || d.File.Bundled {
		return nil
	}
	uri, ok := h.URI(d.File.Path)
	if !ok {
		return nil
	}
	return &server.Location{URI: uri, Span: Span(d.Span)}
}

// literalsOf finds the literals of the states in the type t or that of
// an element of it.
func literalsOf(t *sema.Type, states []infer.State, depth int,
) []*sema.Decl {
	if t == nil || depth > 8 {
		return nil
	}
	b := t.Base()
	if len(b.Literals) == len(states) && len(states) > 0 &&
		slices.EqualFunc(b.Literals, states,
			func(d *sema.Decl, s infer.State) bool {
				return strings.EqualFold(d.Text, s.Name)
			}) {
		return b.Literals
	}
	if ls := literalsOf(b.Elem, states, depth+1); ls != nil {
		return ls
	}
	for _, f := range b.Fields {
		if ls := literalsOf(f.Type, states, depth+1); ls != nil {
			return ls
		}
	}
	return nil
}

// diagrams are the source actions that write the state machines at q
// as files next to the document: for the editors without the view.
func (h *Hardware) diagrams(q server.Query) []server.CodeAction {
	d, _ := h.object(q)
	if d == nil {
		return nil
	}
	var out []server.CodeAction
	for _, m := range h.machines(q) {
		if m.At == nil || m.At.URI != q.URI {
			continue
		}
		doc, ok := h.Snap.Document(q.URI)
		if !ok || doc.Path == "" {
			return nil
		}
		base := strings.Map(func(r rune) rune {
			switch {
			case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '_':
				return r
			}
			return '_'
		}, strings.ToLower(m.Name))
		for _, f := range []struct{ ext, kind, text string }{
			{".mmd", "Mermaid", m.Mermaid()},
			{".dot", "Graphviz", m.Graphviz()},
		} {
			uri := server.PathToURI(filepath.Join(
				filepath.Dir(doc.Path), base+f.ext))
			out = append(out, server.CodeAction{
				Title: "Create state diagram " + base + f.ext + " (" +
					f.kind + ")",
				Kind: server.ActionSource,
				Edits: []server.FileEdit{{URI: uri, Create: true,
					Edits: []server.Edit{{NewText: f.text}}}}})
		}
		break // one machine: that of the register at q
	}
	return out
}
