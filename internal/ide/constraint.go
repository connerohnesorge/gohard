package ide

import (
	"cmp"
	"io/fs"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/connerohnesorge/gohard/v2/internal/config"
	"github.com/connerohnesorge/gohard/v2/internal/constraint"
	"github.com/connerohnesorge/gohard/v2/internal/diag"
	"github.com/connerohnesorge/gohard/v2/internal/env"
	"github.com/connerohnesorge/gohard/v2/internal/sema"
	"github.com/connerohnesorge/gohard/v2/internal/server"
	"github.com/connerohnesorge/gohard/v2/internal/target"
)

// Constraint files (#82): the documents that the targets of
// gohard.yaml name are checked with the VHDL, and navigation goes from
// a port to the constraints on it and back.

// constraintDoc returns the document of a constraint file by its path
// in gohard.yaml.
func constraintDoc(snap *server.Snapshot, p string,
) (*server.Document, bool) {
	return snap.Document(server.PathToURI(env.Abs(snap.Root,
		filepath.FromSlash(target.Clean(p)))))
}

// constraintDocs are the constraint files of snap's targets.
func constraintDocs(snap *server.Snapshot) []*server.Document {
	var out []*server.Document
	for _, t := range snap.Config.Targets {
		for _, f := range t.Constraints {
			if d, ok := constraintDoc(snap, f.Path); ok {
				out = append(out, d)
			}
		}
	}
	return out
}

// targets checks the targets of cfg and stores them in an.
func (a *Analyzer) targets(an *Analysis, cfg config.Config,
) []diag.Diagnostic {
	if len(cfg.Targets) == 0 {
		return nil
	}
	snap := an.Snap
	an.consURI = map[string]string{}
	ts := slices.Clone(cfg.Targets)
	for i, t := range ts {
		if a.opts.Files == nil {
			ts[i].ChipDB = config.Folder{} // a replay has no disk
		}
		for _, f := range t.Constraints {
			if d, ok := constraintDoc(snap, f.Path); ok {
				an.consURI[target.Clean(f.Path)] = d.URI
			}
		}
	}
	cfg.Targets = ts
	a.mu.Lock()
	defer a.mu.Unlock()
	a.loader.Read = func(p string) ([]byte, error) {
		if d, ok := constraintDoc(snap, p); ok {
			return d.Text(), nil
		}
		if constraint.FormatOf(p) == constraint.FormatNone &&
			a.opts.Files != nil {
			return target.FSReader(a.opts.Files, snap.Root)(p)
		}
		// The server does not read files outside the root.
		if rel := rootRelative(snap.Root, p); rel == ".." ||
			strings.HasPrefix(rel, "../") {
			return nil, target.ErrSkipped
		}
		return nil, fs.ErrNotExist
	}
	var ds []diag.Diagnostic
	an.targets, ds = target.Check(&a.loader, cfg, an.Result)
	return ds
}

// site is a constraint file in one target.
type site struct {
	t *target.Target
	f *constraint.File
}

// site returns the constraint file uri in the first target that names
// it, one with a known top entity if there is one.
func (an *Analysis) site(uri string) (site, bool) {
	var out site
	d, ok := an.Snap.Document(uri)
	if !ok {
		return out, false
	}
	for _, t := range an.targets {
		for _, f := range t.Files {
			if an.consURI[f.Path] == d.URI && (out.f == nil ||
				out.t.Top == nil && t.Top != nil) {
				out = site{t, f}
			}
		}
	}
	return out, out.f != nil
}

// top is the top entity with the names of the file.
func (s site) top() *constraint.Top {
	return s.t.Top.For(s.f.Format, s.t.Part.Family)
}

// lookup returns the port that k names, and its declaration; the
// declaration is nil when there is none.
func (s site) lookup(k constraint.Constraint) (constraint.Match,
	*sema.Decl,
) {
	if s.t.Top == nil || k.Pattern || k.Port.Text == "" {
		return constraint.Match{Port: -1}, nil
	}
	m := s.top().Lookup(k.Port.Text)
	if m.Port < 0 {
		return m, nil
	}
	return m, target.PortDecl(s.t.Entity,
		s.t.Top.Ports[m.Port].Decl)
}

// ident is the length of the VHDL identifier in a name: what is left
// without the index and the record element.
func (s site) ident(m constraint.Match) int {
	return m.Base - len(s.top().Ports[m.Port].Field)
}

func spanOf(s constraint.Span) server.Span {
	return server.Span{Start: s.Start, End: s.End}
}

// constraintHover is the hover in a constraint file: the port or the
// pin.
func (an *Analysis) constraintHover(q server.Query) *server.Hover {
	s, ok := an.site(q.URI)
	if !ok {
		return nil
	}
	if k, pin, ok := s.f.PinAt(q.Offset); ok {
		sp := spanOf(pin.Span)
		return &server.Hover{Markdown: s.pin(pin.Text, k), Span: &sp}
	}
	k, ok := s.f.PortAt(q.Offset)
	if !ok {
		return nil
	}
	m, d := s.lookup(k)
	if d == nil || d.File == nil {
		return nil
	}
	h := an.HoverAt(server.Query{Snap: an.Snap,
		URI: an.uriOf[d.File.Path], Offset: d.Span.Start})
	if h == nil {
		return nil
	}
	p := s.top().Ports[m.Port]
	if m.Status == constraint.Found && m.Bit >= 0 {
		h.Markdown = "`" + p.Net(m.Bit) + "` is `" + p.Element(m.Bit) +
			"`\n\n" + h.Markdown
	}
	sp := spanOf(k.Port.Span)
	h.Span = &sp
	return h
}

// pin describes a package pin.
func (s site) pin(name string, k constraint.Constraint) string {
	var b strings.Builder
	b.WriteString("pin `" + name + "`")
	if s.t.Part.Name != "" {
		b.WriteString(" of " + s.t.Part.Name)
	}
	if k.Port.Text != "" {
		b.WriteString(", given to `" + k.Port.Text + "`")
	}
	if p, ok := s.t.Part.Pin(name); ok {
		if p.Bank >= 0 {
			b.WriteString("\n\nbank " + strconv.Itoa(p.Bank))
		}
		if p.Clock {
			b.WriteString("\n\ncan drive a global clock")
		}
		if len(p.Functions) > 0 {
			b.WriteString("\n\nfunctions: " +
				strings.Join(p.Functions, ", "))
		}
	} else if s.t.Part.HasPins() {
		b.WriteString("\n\nthe package has no such user pin")
	}
	if w := s.wired(name); w != "" {
		b.WriteString("\n\non " + s.t.Board.Name + ": " + w)
	}
	return b.String()
}

// wired names what the board connects to a pin.
func (s site) wired(pin string) string {
	if s.t.Board == nil {
		return ""
	}
	var out []string
	for _, r := range s.t.Board.Pin(pin) {
		n := r.Name
		if len(r.Pins) > 1 {
			n += "[" + strconv.Itoa(slices.Index(r.Pins, pin)) + "]"
		}
		out = append(out, n)
	}
	return strings.Join(out, ", ")
}

// use is a constraint on a port.
type use struct {
	site
	k constraint.Constraint
	m constraint.Match
}

// usesOf are the constraints on the port d, in the order of the
// targets, each file once.
func (an *Analysis) usesOf(d *sema.Decl) []use {
	var out []use
	seen := map[string]bool{}
	for _, t := range an.targets {
		if d == nil || d.Kind != sema.DeclPort || t.Top == nil ||
			!slices.Contains(t.Entity.Region.Decls, d) {
			continue
		}
		for _, f := range t.Files {
			if seen[f.Path] {
				continue
			}
			seen[f.Path] = true
			for _, k := range f.Constraints {
				s := site{t, f}
				if m, pd := s.lookup(k); pd == d {
					out = append(out, use{s, k, m})
				}
			}
		}
	}
	return out
}

// constraintUses are the locations of usesOf.
func (an *Analysis) constraintUses(d *sema.Decl) []server.Location {
	var out []server.Location
	for _, u := range an.usesOf(d) {
		l := server.Location{URI: an.consURI[u.f.Path],
			Span: spanOf(u.k.Port.Span)}
		// One name may carry several constraints.
		if !slices.Contains(out, l) {
			out = append(out, l)
		}
	}
	return out
}

// maxPortHover bounds the constraints a port hover lists.
const maxPortHover = 16

// portHover adds the constraints on a VHDL port to its hover.
func (an *Analysis) portHover(q server.Query, h *server.Hover,
) *server.Hover {
	t, ok := an.At(q)
	if h == nil || !ok {
		return h
	}
	var lines []string
	for _, u := range an.usesOf(t.Decl) {
		line, _ := u.f.Position(u.k.Port.Start)
		s := "- " + u.f.Path + ":" + strconv.Itoa(line) + ": `" +
			u.k.Port.Text + "`"
		var pins []string
		for _, p := range u.k.Pins {
			pins = append(pins, p.Text)
		}
		switch {
		case len(pins) > 0:
			s += " at pin " + strings.Join(pins, ", ")
			if w := u.wired(pins[0]); w != "" {
				s += " (" + w + ")"
			}
		case u.k.MHz > 0:
			s += " at " + strconv.FormatFloat(u.k.MHz, 'g', 6, 64) +
				" MHz"
		}
		for _, a := range u.k.Attrs {
			s += " " + a.Name.Text + "=" + a.Value.Text
		}
		if !slices.Contains(lines, s) {
			lines = append(lines, s)
		}
	}
	if len(lines) == 0 {
		return h
	}
	if n := len(lines) - maxPortHover; n > 0 {
		lines = append(lines[:maxPortHover], "- and "+strconv.Itoa(n)+
			" more")
	}
	out := *h
	out.Markdown += "\n\nConstraints:\n" + strings.Join(lines, "\n")
	return &out
}

// portAt is the port denoted at q, in a constraint file or in VHDL,
// that a constraint can name; nil when there is none.
func (an *Analysis) portAt(q server.Query) *sema.Decl {
	if s, ok := an.site(q.URI); ok {
		if k, ok := s.f.PortAt(q.Offset); ok {
			_, d := s.lookup(k)
			return d
		}
		return nil
	}
	if t, ok := an.At(q); ok && len(an.usesOf(t.Decl)) > 0 {
		return t.Decl
	}
	return nil
}

// constraintDefinition goes from a constraint to the port, and from
// the declaration of a port to the constraints on it; ok is false
// everywhere else.
func (an *Analysis) constraintDefinition(q server.Query,
) ([]server.Location, bool) {
	if s, ok := an.site(q.URI); ok {
		k, _ := s.f.PortAt(q.Offset)
		_, d := s.lookup(k)
		if d == nil || d.File == nil {
			return nil, true
		}
		return []server.Location{{URI: an.uriOf[d.File.Path],
			Span: Span(d.Span)}}, true
	}
	if t, ok := an.At(q); ok && !t.IsRef {
		ls := an.constraintUses(t.Decl)
		return ls, len(ls) > 0
	}
	return nil, false
}

// constraintName is the renamable part of a port name in a constraint
// file: the name without its index.
func (an *Analysis) constraintName(q server.Query) *server.Span {
	s, ok := an.site(q.URI)
	if !ok {
		return nil
	}
	k, _ := s.f.PortAt(q.Offset)
	m, d := s.lookup(k)
	if d == nil {
		return nil
	}
	return &server.Span{Start: k.Port.Start, End: k.Port.Start + s.ident(m)}
}

// renamePort is RenameAt with the constraint files: it starts from
// either side and renames the port in both. The new name is written as
// the tools spell it (constraint.NetName).
func (an *Analysis) renamePort(q server.Query, newName string,
) server.Renamed {
	d := an.portAt(q)
	if d == nil || d.File == nil {
		return an.RenameAt(q, newName)
	}
	r := an.RenameAt(server.Query{Snap: an.Snap,
		URI: an.uriOf[d.File.Path], Offset: d.Span.Start}, newName)
	if r.Refused != "" {
		return r
	}
	name := constraint.NetName(strings.TrimSpace(newName))
	at := map[string][]server.Edit{}
	for _, u := range an.usesOf(d) {
		if strings.ContainsAny(name, " \t\"{}[]$;#") ||
			strings.Contains(name, "//") ||
			strings.HasPrefix(name, `\`) && u.f.Format.Tcl() {
			return server.Renamed{Refused: "cannot rename " + d.Text +
				": " + u.f.Path + " cannot name " + name}
		}
		uri := an.consURI[u.f.Path]
		e := server.Edit{Span: server.Span{Start: u.k.Port.Start,
			End: u.k.Port.Start + u.ident(u.m)}, NewText: name}
		if !slices.Contains(at[uri], e) {
			at[uri] = append(at[uri], e)
		}
	}
	for _, uri := range slices.Sorted(maps.Keys(at)) {
		es := at[uri]
		slices.SortFunc(es, func(a, b server.Edit) int {
			return cmp.Compare(a.Span.Start, b.Span.Start)
		})
		r.Edits = append(r.Edits, server.FileEdit{URI: uri, Edits: es})
	}
	slices.SortFunc(r.Edits, func(a, b server.FileEdit) int {
		return strings.Compare(a.URI, b.URI)
	})
	return r
}

// complete proposes the ports, pins and attributes that fit at off.
func (s site) complete(off int) []server.CompletionItem {
	want, start, attr := s.f.Context(off)
	c := completer{span: server.Span{Start: start, End: off},
		prefix: strings.ToLower(s.f.Text[start:off]),
		seen:   map[string]bool{}}
	placed := func(match func(constraint.Constraint) string) string {
		for _, k := range s.f.Constraints {
			if p := match(k); p != "" && (off < k.Span.Start ||
				off > k.Span.End) {
				return ", " + p
			}
		}
		return ""
	}
	native := s.f.Format == constraint.Native(s.t.Part.Family)
	switch want {
	case constraint.WantPort:
		if s.t.Top == nil {
			return nil
		}
		for _, p := range s.top().Ports {
			for bit, n := range p.Nets() {
				c.add(n, compVariable, p.Mode+" "+p.Element(bit)+
					placed(func(k constraint.Constraint) string {
						if k.Kind != constraint.Location ||
							k.Port.Text != n || len(k.Pins) == 0 {
							return ""
						}
						return "at pin " + k.Pins[0].Text
					}))
			}
		}
	case constraint.WantPin:
		for _, p := range s.t.Part.Pins() {
			var detail []string
			if w := s.wired(p.Name); w != "" {
				detail = append(detail, w)
			}
			if p.Bank >= 0 {
				detail = append(detail, "bank "+strconv.Itoa(p.Bank))
			}
			detail = append(detail, p.Functions...)
			c.add(p.Name, compConstant, strings.Join(detail, ", ")+
				placed(func(k constraint.Constraint) string {
					for _, u := range k.Pins {
						if u.Text == p.Name {
							return "used by " + k.Port.Text
						}
					}
					return ""
				}))
		}
	case constraint.WantAttr:
		if native {
			for _, a := range s.t.Part.Family.IOAttrs() {
				c.add(a, compProperty, "")
			}
		}
	case constraint.WantValue:
		if native {
			for _, v := range s.t.Part.Family.IOValues(attr) {
				c.add(v, compEnumMember, "")
			}
		}
	}
	return c.out
}

// constraintFixes are the quick fixes of a constraint file: a name
// that matches no port becomes the port it resembles.
func (an *Analysis) constraintFixes(s site, r server.Span,
) []server.CodeAction {
	var out []server.CodeAction
	if s.t.Top == nil {
		return nil
	}
	top := s.top()
	for _, k := range s.f.Constraints {
		if k.Port.Start > r.End || r.Start > k.Port.End || k.Pattern ||
			k.Net || k.Port.Text == "" {
			continue
		}
		name := ""
		switch m := top.Lookup(k.Port.Text); m.Status {
		case constraint.NoPort:
			name = top.Suggest(k.Port.Text)
		case constraint.WrongCase, constraint.NotVector:
			name = top.Ports[m.Port].Net(max(m.Bit, 0))
		}
		a := server.CodeAction{Title: "Change " + k.Port.Text + " to " +
			name, Kind: server.ActionQuickFix, Preferred: true,
			Edits: []server.FileEdit{{URI: an.consURI[s.f.Path],
				Edits: []server.Edit{{Span: spanOf(k.Port.Span),
					NewText: name}}}}}
		if name != "" && !slices.ContainsFunc(out,
			func(b server.CodeAction) bool {
				return a.Title == b.Title
			}) {
			out = append(out, a)
		}
	}
	return out
}
