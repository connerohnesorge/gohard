package check

import (
	"slices"
	"strings"

	"github.com/connerohnesorge/gohard/v2/internal/config"
	"github.com/connerohnesorge/gohard/v2/internal/formal/model"
	"github.com/connerohnesorge/gohard/v2/internal/parts"
	"github.com/connerohnesorge/gohard/v2/internal/sema"
	"github.com/connerohnesorge/gohard/v2/internal/target"
)

// Model returns the options of a model of the unit top of the project r
// under a configuration, and what they say of declared initial values.
func Model(cfg config.Config, top string, r *sema.Result) (
	o model.Options, rule string,
) {
	o.KeepInit, o.FreeLatches, rule = initialValues(cfg, top, r)
	o.FreeImplied = o.FreeLatches
	switch cfg.Formal.Reset {
	case "once":
		o.Reset = model.ResetOnce
	case "free":
		o.Reset = model.ResetFree
	}
	return o, rule
}

// initialValues decides whether a proof may rely on the initial values
// that the declarations of top give (docs/semantics.md, Q3): what
// formal.initial_values says or, by default, whether every target that
// may build top loads them. Only iCE40 parts are known to do it. Their
// registers power up at 0 and the mapper inverts one that starts at 1; a
// latch is a LUT and cannot be loaded (docs/techmap.md,
// synth/init-ignored). Of the front ends of gohard impl, GHDL drops the
// value of a signal that only its type gives, so on a target only
// written values count.
func initialValues(cfg config.Config, top string, r *sema.Result) (
	keep, written bool, rule string,
) {
	const key = " (formal.initial_values)"
	switch cfg.Formal.InitialValues {
	case "declared":
		return true, false, "used" + key
	case "free":
		return false, false, "free" + key
	}
	if len(cfg.Targets) == 0 {
		return false, false, "free (no target is configured)"
	}
	var names []string
	why := make([]string, len(cfg.Targets)) // "" if it loads them
	for i, t := range cfg.Targets {
		names = append(names, t.Name)
		if p, _, err := target.Resolve(t); err != nil {
			why[i] = "free (the part of target " + t.Name +
				" is not known)"
		} else if p.Family != parts.ICE40 {
			why[i] = "free (target " + t.Name +
				" is not known to load them)"
		}
	}
	loads := func(s string) bool { return s == "" }
	fails := func(s string) bool { return s != "" }
	if slices.ContainsFunc(why, loads) &&
		slices.ContainsFunc(why, fails) {
		// Only here it matters which of them build the unit.
		if build := builders(cfg.Targets, top, r); len(build) > 0 {
			names, why = pick(names, build), pick(why, build)
		}
	}
	if i := slices.IndexFunc(why, fails); i >= 0 {
		return false, false, why[i]
	}
	what := "target "
	if len(names) > 1 {
		what = "targets "
	}
	return true, true, "used where they are written, but for latches " +
		"(iCE40 " + what + strings.Join(names, ", ") + ")"
}

func pick(xs []string, at []int) []string {
	var out []string
	for _, i := range at {
		out = append(out, xs[i])
	}
	return out
}

// builders returns the targets whose top is the unit or may contain it.
// With none, or without a project, every target may.
func builders(ts []config.Target, top string, r *sema.Result) []int {
	var out []int
	for i, t := range ts {
		if sameUnit(t.Top, top) || r == nil || contains(r, t.Top, top) {
			out = append(out, i)
		}
	}
	return out
}

// contains reports whether the design of the unit outer may have an
// instance of the entity inner. It takes a unit that names an entity,
// a configuration or a package for one that needs it, whatever the
// generics, the architecture and the binding are, so it may say yes too
// often. It also does if there is no unit outer.
func contains(r *sema.Result, outer, inner string) bool {
	outer, _, _ = strings.Cut(outer, "(")
	units := map[string][]*sema.Unit{} // by name, with their bodies
	var todo []string
	for _, u := range r.Units {
		if u.File == nil || u.File.Bundled {
			continue
		}
		n := strings.ToLower(string(u.Name))
		if u.Kind == sema.UnitArchitecture ||
			u.Kind == sema.UnitPackageBody {
			n = strings.ToLower(string(u.Of))
		} else if len(todo) == 0 &&
			sameUnit(string(u.Library)+"."+n, outer) {
			todo = append(todo, n)
		}
		units[n] = append(units[n], u)
	}
	if len(todo) == 0 {
		return true
	}
	seen := map[string]bool{todo[0]: true}
	for len(todo) > 0 {
		n := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		if sameUnit(n, inner) {
			return true
		}
		for _, u := range units[n] {
			if u.Opaque {
				return true
			}
			for t := range u.Node.DescendantTokens() {
				w := strings.ToLower(t.Text())
				if len(units[w]) > 0 && !seen[w] {
					seen[w] = true
					todo = append(todo, w)
				}
			}
		}
	}
	return false
}

// sameUnit compares two unit names, of which either may lack the
// library.
func sameUnit(a, b string) bool {
	la, na, oka := strings.Cut(a, ".")
	lb, nb, okb := strings.Cut(b, ".")
	if !oka {
		la, na = "", la
	}
	if !okb {
		lb, nb = "", lb
	}
	return strings.EqualFold(na, nb) &&
		(la == "" || lb == "" || strings.EqualFold(la, lb))
}
