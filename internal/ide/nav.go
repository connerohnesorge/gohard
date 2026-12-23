package ide

import (
	"errors"
	"strings"

	"github.com/connerohnesorge/gohard/v3/internal/resolve"
	"github.com/connerohnesorge/gohard/v3/internal/sema"
	"github.com/connerohnesorge/gohard/v3/internal/server"
)

// Navigation (#25): hover, go-to-definition, references and rename,
// across files, libraries and into the bundled std/ieee sources.

func init() {
	provide(server.FeatureHover | server.FeatureDefinition |
		server.FeatureReferences | server.FeatureRename)
}

// BundledURI returns the core URI of the bundled file at bundle path
// p (server.BundleURI, #33): gohard-bundle:///ieee/numeric_std.vhdl.
// The server sends the file:// URI of the read-only cached copy
// instead, and maps that copy back to this URI when the editor opens
// it, so queries in it are queries in the bundled unit.
func BundledURI(p string) string { return server.BundleURI(p) }

// BundledSource returns the text of the bundled file at uri.
func BundledSource(uri string) ([]byte, bool) {
	p, ok := server.BundlePath(uri)
	if !ok {
		return nil, false
	}
	f, ok := sema.Bundle().File(p)
	if !ok || !f.Bundled {
		return nil, false
	}
	return f.Text, true
}

// LocationAll converts a resolve location, a bundled one included
// (with its URI from BundledURI and the line index of its text).
func (an *Analysis) LocationAll(l resolve.Location,
) (server.Location, bool) {
	if !l.Bundled {
		return an.Location(l)
	}
	f, ok := an.Result.File(l.Path)
	if !ok || !f.Bundled {
		return server.Location{}, false
	}
	return server.Location{URI: BundledURI(l.Path), Span: Span(l.Span),
		Lines: f.Lines}, true
}

// LocationsAll converts locations with LocationAll, in order.
func (an *Analysis) LocationsAll(ls []resolve.Location,
) []server.Location {
	var out []server.Location
	for _, l := range ls {
		if sl, ok := an.LocationAll(l); ok {
			out = append(out, sl)
		}
	}
	return out
}

// HoverAt is the hover of q: what the name denotes, its doc comment,
// and for a call or operator the overload result (resolve.HoverAt).
func (an *Analysis) HoverAt(q server.Query) *server.Hover {
	path, off, ok := an.query(q)
	if !ok {
		return nil
	}
	h, ok := resolve.HoverAt(an.Result, path, off)
	if !ok {
		return nil
	}
	sp := Span(h.Span)
	return &server.Hover{Markdown: h.Markdown, Span: &sp}
}

// Hover implements server.Analyzer.
func (a *Analyzer) Hover(q server.Query) server.Task[*server.Hover] {
	return Query(a, q.Snap, func(an *Analysis) *server.Hover {
		if h := an.constraintHover(q); h != nil {
			return h
		}
		return a.implHover(an, q, an.portHover(q, an.HoverAt(q)))
	})
}

// Definition implements server.Analyzer: the declaration in any
// project file or bundled std/ieee source.
func (a *Analyzer) Definition(q server.Query,
) server.Task[[]server.Location] {
	return Query(a, q.Snap, func(an *Analysis) []server.Location {
		if ls, ok := an.constraintDefinition(q); ok {
			return ls
		}
		return an.LocationsAll(an.DefinitionAll(q))
	})
}

// ReferencesAll returns References with the bundled declaration of a
// std/ieee name (includeDecl) kept.
func (an *Analysis) ReferencesAll(q server.Query,
	includeDecl bool,
) []server.Location {
	path, off, ok := an.query(q)
	if !ok {
		return nil
	}
	return an.LocationsAll(resolve.References(an.Result, path, off,
		includeDecl))
}

// References implements server.Analyzer.
func (a *Analyzer) References(q server.Query, includeDecl bool,
) server.Task[[]server.Location] {
	return Query(a, q.Snap, func(an *Analysis) []server.Location {
		if d := an.portAt(q); d != nil {
			return append(an.ReferencesOf(d, includeDecl),
				an.constraintUses(d)...)
		}
		return an.ReferencesAll(q, includeDecl)
	})
}

// PrepareRenameAt is the span of the renamable name at q, or nil.
func (an *Analysis) PrepareRenameAt(q server.Query) *server.Span {
	path, off, ok := an.query(q)
	if !ok {
		return nil
	}
	r, ok := resolve.PrepareRename(an.Result, path, off)
	if !ok {
		return nil
	}
	sp := Span(r)
	return &sp
}

// PrepareRename implements server.Analyzer.
func (a *Analyzer) PrepareRename(q server.Query) server.Task[*server.Span] {
	return Query(a, q.Snap, func(an *Analysis) *server.Span {
		if sp := an.constraintName(q); sp != nil {
			return sp
		}
		return an.PrepareRenameAt(q)
	})
}

// RenameAt is the workspace-wide rename of the name at q to newName
// (resolve.Rename): edits grouped per document, documents by URI, or
// why the rename is refused.
func (an *Analysis) RenameAt(q server.Query, newName string,
) server.Renamed {
	path, off, ok := an.query(q)
	if !ok {
		return server.Renamed{Refused: "cannot rename " +
			strings.TrimSpace(newName) + ": the document is not analyzed"}
	}
	edits, err := resolve.Rename(an.Result, path, off, newName)
	if err != nil {
		return server.Renamed{Refused: refusal(an, q, newName, err)}
	}
	var out []server.FileEdit
	for _, e := range edits {
		uri, ok := an.URI(e.Path)
		if !ok {
			continue
		}
		if len(out) == 0 || out[len(out)-1].URI != uri {
			out = append(out, server.FileEdit{URI: uri})
		}
		fe := &out[len(out)-1]
		fe.Edits = append(fe.Edits, server.Edit{Span: Span(e.Span),
			NewText: e.NewText})
	}
	return server.Renamed{Edits: out}
}

func refusal(an *Analysis, q server.Query, newName string,
	err error,
) string {
	if errors.Is(err, resolve.ErrBadName) {
		return "cannot rename to " + newName + ": " + err.Error()
	}
	if errors.Is(err, resolve.ErrNotRenamable) {
		return "cannot rename: " + err.Error()
	}
	name := "this name"
	if t, ok := an.At(q); ok && t.Decl != nil {
		name = t.Decl.Text
	}
	return "cannot rename " + name + ": " + err.Error()
}

// Rename implements server.Analyzer.
func (a *Analyzer) Rename(q server.Query, newName string,
) server.Task[server.Renamed] {
	return Query(a, q.Snap, func(an *Analysis) server.Renamed {
		return an.renamePort(q, newName)
	})
}
