package synth

import (
	"slices"
	"strings"

	"github.com/connerohnesorge/gohard/v2/internal/diag"
	"github.com/connerohnesorge/gohard/v2/internal/elab/hier"
	"github.com/connerohnesorge/gohard/v2/internal/rtl"
	"github.com/connerohnesorge/gohard/v2/internal/sema"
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

// Covers returns whether a place is in an architecture that the designs
// ds synthesize. What synthesis says about it wins over the lint rules
// that guess the same hardware (Supersedes).
func Covers(r *sema.Result, ds ...*rtl.Design) func(g diag.Diagnostic) bool {
	type unit struct{ lib, ent, arch string }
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
	type lines struct{ from, to int }
	in := map[string][]lines{}
	for _, u := range r.Units {
		if u.Kind != sema.UnitArchitecture || u.File == nil ||
			!have[unit{string(u.Library), string(u.Of),
				string(u.Name)}] {
			continue
		}
		s := u.Node.Span()
		a, _ := u.File.Lines.LineCol(s.Start)
		b, _ := u.File.Lines.LineCol(s.End)
		in[u.File.Path] = append(in[u.File.Path], lines{a, b})
	}
	return func(g diag.Diagnostic) bool {
		return slices.ContainsFunc(in[g.Path], func(l lines) bool {
			return l.from <= g.Line && g.Line <= l.to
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
