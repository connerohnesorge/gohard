package synth

import (
	"slices"
	"strings"

	"github.com/connerohnesorge/gohard/v2/internal/elab/hier"
	"github.com/connerohnesorge/gohard/v2/internal/sema"
)

// Tops returns the entities ("lib.ent") that are the top of a design:
// those with ports that no other such entity instantiates. An entity
// without ports is a testbench, and so are the entities named in
// testbenches (simulation.testbenches); an entity only a testbench
// instantiates is a top.
func Tops(r *sema.Result, testbenches []string) []string {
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
	for _, in := range hier.Build(r, hier.Options{}).Tops {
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
