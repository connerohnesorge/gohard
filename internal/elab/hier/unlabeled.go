package hier

import "github.com/connerohnesorge/gohard/v3/internal/sema"

// FirstUnlabeled returns the number of the first statement without a
// label in body, a statement part of in: _p0, _p1 and so on name such
// statements within their scope. An entity and its architecture are one
// scope, so the architecture's numbers follow the entity's.
func (in *Instance) FirstUnlabeled(body []*sema.Stmt) int {
	if in.Kind != KindEntity || in.Arch == nil || len(body) == 0 ||
		len(in.Arch.Body) == 0 || body[0] != in.Arch.Body[0] {
		return 0
	}
	n := 0
	for _, s := range in.Entity.Unit.Body {
		if s.Label == nil && !pslDecl(s.Node) {
			n++
		}
	}
	return n
}
