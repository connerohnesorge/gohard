package synth

import (
	"slices"
	"strings"

	"github.com/connerohnesorge/gohard/v3/internal/diag"
	"github.com/connerohnesorge/gohard/v3/internal/elab/hier"
	"github.com/connerohnesorge/gohard/v3/internal/rtl"
	"github.com/connerohnesorge/gohard/v3/internal/sema"
)

// Tops returns the entities ("lib.ent") that are the top of a design:
// those with ports that no other such entity instantiates. An entity
// without ports is a testbench, and so are the entities named in
// testbenches (simulation.testbenches); an entity only a testbench
// instantiates is a top.
func Tops(r *sema.Result, testbenches []string) []string {
	return TopsOf(hier.Build(r, hier.Options{}), testbenches)
}

// TopsOf is Tops for the hierarchy of the project.
func TopsOf(h *hier.Result, testbenches []string) []string {
	bench := func(e *sema.Decl) bool {
		return len(ports(e.Region)) == 0 ||
			named(testbenches, nameOf(e), string(e.Name))
	}
	var tops []string
	inside := map[string]bool{}
	var walk func(in *hier.Instance, design bool)
	walk = func(in *hier.Instance, design bool) {
		if in.Kind == hier.KindEntity && in.Entity != nil {
			n := nameOf(in.Entity)
			switch {
			case design:
				inside[n] = true
			case !bench(in.Entity) && in.Arch != nil:
				design = true
				if !slices.Contains(tops, n) {
					tops = append(tops, n)
				}
			}
		}
		for _, c := range in.Children {
			walk(c, design)
		}
	}
	for _, in := range h.Tops {
		walk(in, false)
	}
	return slices.DeleteFunc(tops, func(n string) bool {
		return inside[n]
	})
}

func nameOf(e *sema.Decl) string {
	return string(e.Unit.Library) + "." + string(e.Name)
}

func named(list []string, names ...string) bool {
	return slices.ContainsFunc(list, func(s string) bool {
		return slices.ContainsFunc(names, func(n string) bool {
			return strings.EqualFold(n, s)
		})
	})
}

// Covers returns whether what the designs ds synthesize decides a lint
// finding, which guesses the same hardware (Supersedes). They decide the
// latches of an architecture as a whole. A sensitivity list is wrong
// whatever hardware there is, so only that of a process that was
// synthesized is decided: not one in a generate that no instance has.
func Covers(r *sema.Result, ds ...*rtl.Design) func(g diag.Diagnostic) bool {
	type unit struct{ lib, ent, arch string }
	type place struct{ line, col int }
	type part struct{ from, to place }
	units, lists := map[string][]part{}, map[string][]part{}
	files := map[string]*sema.File{}
	add := func(to map[string][]part, f *sema.File, start, end int) {
		var x part
		x.from.line, x.from.col = f.Lines.LineCol(start)
		x.to.line, x.to.col = f.Lines.LineCol(end)
		to[f.Path] = append(to[f.Path], x)
	}
	have := map[unit]bool{}
	for _, d := range ds {
		if d == nil {
			continue
		}
		for _, m := range d.Modules {
			if m.Kind == rtl.Logic {
				have[unit{m.Library, m.Entity, m.Arch}] = true
			}
		}
	}
	for _, u := range r.Units {
		if u.File == nil {
			continue
		}
		files[u.File.Path] = u.File
		if u.Kind == sema.UnitArchitecture && have[unit{
			string(u.Library), string(u.Of), string(u.Name)}] {
			s := u.Node.Span()
			add(units, u.File, s.Start, s.End)
		}
	}
	for _, d := range ds {
		if d == nil {
			continue
		}
		for _, s := range d.Processes {
			if f := files[d.FilePath(s.File)]; f != nil {
				add(lists, f, s.Start, s.End)
			}
		}
	}
	before := func(a, b place) bool {
		return a.line < b.line || a.line == b.line && a.col <= b.col
	}
	return func(g diag.Diagnostic) bool {
		in, at := units, place{g.Line, g.Col}
		if g.Code == diag.LintSensitivityList {
			in = lists
		}
		return slices.ContainsFunc(in[g.Path], func(x part) bool {
			return before(x.from, at) && before(at, x.to)
		})
	}
}

// Supersedes returns ds without the lint findings that the findings and
// designs of synthesis replace: one code per bug (#97).
func Supersedes(ds, found []diag.Diagnostic,
	covers func(diag.Diagnostic) bool,
) []diag.Diagnostic {
	return slices.DeleteFunc(slices.Clone(ds),
		func(l diag.Diagnostic) bool {
			by := diag.SynthLatch
			switch l.Code {
			case diag.LintLatch:
			case diag.LintSensitivityList:
				by = diag.SynthSensitivityList
			default:
				return false
			}
			return covers(l) ||
				slices.ContainsFunc(found, func(g diag.Diagnostic) bool {
					return g.Code == by && g.Path == l.Path &&
						g.Line == l.Line && g.Col == l.Col
				})
		})
}
