package resolve

import (
	"slices"

	"github.com/connerohnesorge/gohard/v3/internal/sema"
)

// renamed returns the declarations that a rename of d renames: its group
// and, for a generic or port of a component or of an entity, those of the
// same name that a default binding associates with it (LRM 7.3.3). If only
// one of them got the new name, the instance would not elaborate.
func renamed(r *sema.Result, d *sema.Decl) []*sema.Decl {
	out := group(r, d)
	if d.Parent == nil || d.Parent.Owner == nil ||
		(d.Kind != sema.DeclPort && d.Kind != sema.DeclGeneric) ||
		(d.Parent.Owner.Kind != sema.DeclEntity &&
			d.Parent.Owner.Kind != sema.DeclComponent) {
		return out
	}
	// The component and entity of every default binding.
	var pairs [][2]*sema.Decl
	var walk func(body []*sema.Stmt)
	walk = func(body []*sema.Stmt) {
		for _, s := range body {
			if s.Component != nil {
				if e := r.DefaultEntity(s); e != nil {
					p := [2]*sema.Decl{s.Component, e}
					if !slices.Contains(pairs, p) {
						pairs = append(pairs, p)
					}
				}
			}
			walk(s.Body)
			for _, a := range s.Alts {
				walk(a.Body)
			}
		}
	}
	for _, u := range r.Units {
		walk(u.Body)
	}
	owners := []*sema.Decl{d.Parent.Owner}
	for i := 0; i < len(owners); i++ {
		for _, p := range pairs {
			for k, o := range p {
				if o == owners[i] && !slices.Contains(owners, p[1-k]) {
					owners = append(owners, p[1-k])
				}
			}
		}
	}
	for _, o := range owners[1:] {
		if o.Region == nil {
			continue
		}
		for _, x := range o.Region.Decls {
			if x.Kind == d.Kind && x.Name == d.Name {
				out = append(out, x)
			}
		}
	}
	return out
}

// renamableAll says why the declarations ds, which have one name, cannot
// be renamed, or nil.
func renamableAll(r *sema.Result, ds []*sema.Decl) error {
	for _, d := range ds {
		if err := renamable(r, d); err != nil {
			return err
		}
	}
	return nil
}
