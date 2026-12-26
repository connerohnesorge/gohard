package impl

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/connerohnesorge/gohard/v3/internal/elab/hier"
	"github.com/connerohnesorge/gohard/v3/internal/eval"
	"github.com/connerohnesorge/gohard/v3/internal/sema"
)

// Design is what the flow takes from an analyzed project.
type Design struct {
	// Top is the entity as it is spelled in its declaration, which is
	// how the netlist names the top module.
	Top string
	// Files are the VHDL files the top needs, in analysis order.
	Files []File
	// Signals are the signals and ports of the elaborated hierarchy
	// under the names the netlist gives them.
	Signals []Signal
	// Instances are the design entities of the hierarchy, the top
	// first.
	Instances []Instance
}

// Instance is an instantiated design entity.
type Instance struct {
	// Path is its path from the top entity, Entity "library.name".
	Path, Entity string
}

// Select finds the design below the top-level entity top ("name" or
// "library.name"). An empty top stands for the only entity that has
// ports and that nothing instantiates.
func Select(r *sema.Result, top string) (Design, error) {
	if top == "" {
		var found []string
		for _, t := range hier.Build(r, hier.Options{}).Tops {
			if t.Entity != nil && hasPorts(t.Entity) {
				found = append(found, string(t.Entity.Name))
			}
		}
		slices.Sort(found)
		found = slices.Compact(found)
		switch len(found) {
		case 0:
			return Design{}, errors.New("no top-level entity with " +
				"ports; name one with --top")
		case 1:
			top = found[0]
		default:
			return Design{}, fmt.Errorf("several entities can be the "+
				"top (%s); name one with --top",
				strings.Join(found, ", "))
		}
	}
	h := hier.Build(r, hier.Options{Tops: []string{top}})
	if len(h.Tops) != 1 || h.Tops[0].Entity == nil ||
		h.Tops[0].Entity.Unit == nil {
		return Design{}, fmt.Errorf("no entity %q in the project", top)
	}
	in := h.Tops[0]
	d := Design{Top: in.Entity.Text, Files: files(r, in.Entity.Unit)}
	signals(in, "", &d.Signals)
	d.Instances = entities(in, nil)
	return d, nil
}

func entities(in *hier.Instance, out []Instance) []Instance {
	if in.Kind == hier.KindEntity && in.Entity != nil &&
		in.Entity.Unit != nil {
		out = append(out, Instance{Path: in.Path, Entity: string(
			in.Entity.Unit.Library) + "." + string(in.Entity.Name)})
	}
	for _, c := range in.Children {
		out = entities(c, out)
	}
	return out
}

func hasPorts(ent *sema.Decl) bool {
	return ent.Region != nil && slices.ContainsFunc(ent.Region.Decls,
		func(d *sema.Decl) bool { return d.Kind == sema.DeclPort })
}

// Files are the files the design unit top needs, as in Design.
func Files(r *sema.Result, top *sema.Unit) []File { return files(r, top) }

// files is the transitive closure of the files top depends on, each
// file after the files it depends on. A component stands for the entity
// of its name, also in a generate alternative that the default generics
// do not choose, since a generic may be overridden.
func files(r *sema.Result, top *sema.Unit) []File {
	need := map[*sema.File]map[*sema.File]bool{} // file: its needs
	seen := map[*sema.Unit]bool{}
	stack := []*sema.Unit{top}
	for len(stack) > 0 {
		u := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if u == nil || seen[u] || u.File == nil || u.File.Bundled {
			continue
		}
		seen[u] = true
		if need[u.File] == nil {
			need[u.File] = map[*sema.File]bool{}
		}
		for _, d := range u.Deps {
			if d.File != nil && !d.File.Bundled && d.File != u.File {
				need[u.File][d.File] = true
			}
			stack = append(stack, d)
		}
		// Every unit of a file is analyzed with it.
		stack = append(stack, u.File.Units...)
		if l, ok := r.Library(u.Library); ok {
			switch u.Kind {
			case sema.UnitEntity, sema.UnitPackage:
				stack = append(stack, l.Secondary(u.Name)...)
			}
		}
		instances(u.Body, func(s *sema.Stmt) {
			switch {
			case s.Entity != nil:
				stack = append(stack, s.Entity.Unit)
			case s.Component != nil:
				stack = append(stack, component(r, u, s.Component))
			}
		})
	}
	all := slices.SortedFunc(maps.Keys(need), func(a, b *sema.File) int {
		return cmp.Or(cmp.Compare(a.Library, b.Library),
			cmp.Compare(a.Path, b.Path))
	})
	var out []File
	done := map[*sema.File]bool{}
	var visit func(f *sema.File)
	visit = func(f *sema.File) {
		if done[f] {
			return
		}
		done[f] = true // also ends a cycle, which GHDL then reports
		for _, d := range all {
			if need[f][d] {
				visit(d)
			}
		}
		out = append(out, File{Path: f.Path, Data: f.Text,
			Role: "vhdl", Library: string(f.Library)})
	}
	for _, f := range all {
		visit(f)
	}
	return out
}

func instances(ss []*sema.Stmt, f func(*sema.Stmt)) {
	for _, s := range ss {
		f(s)
		instances(s.Body, f)
		for _, a := range s.Alts {
			instances(a.Body, f)
		}
	}
}

// component is the entity a component is bound to by default: the one
// of its name in the library of the instantiating unit, else in that of
// the component's declaration.
func component(r *sema.Result, u *sema.Unit, c *sema.Decl) *sema.Unit {
	libs := []sema.Key{u.Library}
	if c.Unit != nil {
		libs = append(libs, c.Unit.Library)
	}
	for _, k := range libs {
		if l, ok := r.Library(k); ok {
			if e, ok := l.Unit(c.Name); ok && e.Kind == sema.UnitEntity {
				return e
			}
		}
	}
	return nil
}

// signals lists the ports and signals of in and its children with GHDL's
// names: instances and blocks add "label.", generates "label_" or
// "label[i]_" for an iteration.
func signals(in *hier.Instance, prefix string, out *[]Signal) {
	var regions []*sema.Region
	switch in.Kind {
	case hier.KindEntity:
		if in.Entity != nil {
			regions = append(regions, in.Entity.Region)
		}
		if in.Arch != nil {
			regions = append(regions, in.Arch.Region)
		}
	case hier.KindUnbound:
		return
	default:
		switch {
		case in.Alt != nil:
			regions = append(regions, in.Alt.Region)
		case in.Stmt != nil:
			regions = append(regions, in.Stmt.Region)
		}
	}
	_, path, _ := strings.Cut(in.Path, ".")
	if path != "" {
		path += "."
	}
	for _, r := range regions {
		if r == nil {
			continue
		}
		for _, d := range r.Decls {
			if d.Kind != sema.DeclSignal && d.Kind != sema.DeclPort ||
				d.File == nil || d.File.Bundled {
				continue
			}
			line, col := d.File.Lines.LineCol(d.Span.Start)
			eline, ecol := d.File.Lines.LineCol(d.Span.End)
			*out = append(*out, Signal{Name: prefix + d.Text,
				Path: path + d.Text, Port: d.Kind == sema.DeclPort,
				Span: Span{Path: d.File.Path, Line: line, Column: col,
					EndLine: eline, EndColumn: ecol}})
		}
	}
	for _, c := range in.Children {
		label := "_"
		if c.Stmt != nil && c.Stmt.Label != nil {
			label = string(c.Stmt.Label.Name)
		}
		switch {
		case c.Kind != hier.KindGenerate:
			label += "."
		case c.Stmt != nil && c.Stmt.Kind == sema.StmtForGenerate:
			label += "[" + index(c.Param) + "]_"
		default:
			label += "_"
		}
		signals(c, prefix+label, out)
	}
}

func index(v eval.Value) string { return v.Image() }
