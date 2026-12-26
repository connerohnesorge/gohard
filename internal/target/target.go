// Package target resolves the targets of gohard.yaml (#82, #83): the
// part or board of each, its constraint files (internal/constraint) and
// the ports of its top entity as synthesis names them, and checks them
// against each other. `gohard check`, `gohard impl` and the language
// server share it. It reads files only through the Reader it is given
// and starts no tool.
package target

import (
	"crypto/sha256"
	"errors"
	"path"
	"path/filepath"
	"strings"

	"github.com/connerohnesorge/gohard/v3/internal/config"
	"github.com/connerohnesorge/gohard/v3/internal/constraint"
	"github.com/connerohnesorge/gohard/v3/internal/diag"
	"github.com/connerohnesorge/gohard/v3/internal/env"
	"github.com/connerohnesorge/gohard/v3/internal/parts"
	"github.com/connerohnesorge/gohard/v3/internal/sema"
)

// Reader reads a file by a path written in gohard.yaml: relative to the
// project root, or absolute.
type Reader func(name string) ([]byte, error)

// ErrSkipped is what a Reader returns for a constraint file it does not
// read by design; there is no diagnostic for it.
var ErrSkipped = errors.New("not read")

// maxFile bounds a file FSReader reads; the largest chip database is
// 5 MB compressed.
const maxFile = 50_000_000

// FSReader reads the files of the project at root through fsys.
func FSReader(fsys env.FS, root string) Reader {
	return func(p string) ([]byte, error) {
		name := env.Abs(root, filepath.FromSlash(strings.ReplaceAll(p,
			`\`, "/")))
		fi, err := fsys.Stat(name)
		if err != nil {
			return nil, err
		}
		if fi.IsDir() {
			return nil, errors.New("it is a folder")
		}
		if fi.Size() > maxFile {
			return nil, errors.New("it is larger than 50 MB")
		}
		return fsys.ReadFile(name)
	}
}

// Loader loads targets.
type Loader struct {
	Read Reader
	// dbs are the chip databases read so far, so that a language
	// server decompresses each once.
	dbs map[string]*parts.ChipDB
	// bad are the files that are no chip database: the hash of what
	// was read and the error, so that each is decompressed once too.
	bad map[string]badDB
}

type badDB struct {
	hash [sha256.Size]byte
	err  error
}

// Target is a resolved target.
type Target struct {
	Config config.Target
	// Generics are the overrides "NAME=VALUE" of the top's generics
	// (gohard impl --generic), and AllowUnconstrained lets the tool
	// place ports without a pin. Set them before Bind and Check.
	Generics           []string
	AllowUnconstrained bool
	// Board is set when the configuration names one.
	Board *parts.Board
	// Part is the zero Part when it is not known.
	Part  parts.Part
	Files []*constraint.File
	// Entity is the top entity and Top its ports, set by Bind.
	Entity *sema.Unit
	Top    *constraint.Top

	notClock func(port int) bool
	// incomplete reports that a constraint file is missing from Files.
	incomplete bool
}

// Resolve returns the part a target names, and its board if it names
// one. The error says what is wrong in one line.
func Resolve(t config.Target) (parts.Part, *parts.Board, error) {
	if t.Board == "" {
		p, err := parts.Resolve(t.Part, t.Family)
		return p, nil, err
	}
	b, ok := parts.LookupBoard(t.Board)
	if !ok {
		return parts.Part{}, nil, errors.New("unknown board " +
			t.Board + "; the boards are " +
			strings.Join(parts.BoardNames(), ", "))
	}
	die := t.Family
	if die == "" {
		die = b.Die
	}
	p, err := parts.Resolve(b.Part, die)
	return p, &b, err
}

// Clean is the root-relative slash form of a path of gohard.yaml, as
// diagnostics show it.
func Clean(p string) string {
	return path.Clean(strings.ReplaceAll(p, `\`, "/"))
}

// Load resolves the part of t and reads its files. A Target is always
// returned; what could not be found is missing from it and reported at
// its line of gohard.yaml.
func (l *Loader) Load(t config.Target) (*Target, []diag.Diagnostic) {
	out := &Target{Config: t}
	var ds []diag.Diagnostic
	report := func(at config.Pos, c diag.Code, args ...string) {
		ds = append(ds, diag.New(c, args...).At(config.FileName,
			at.Line, at.Col))
	}
	var err error
	out.Part, out.Board, err = Resolve(t)
	if err != nil {
		report(t.PartPos, diag.ConstraintUnknownPart, t.Name,
			err.Error())
	}
	if db := t.ChipDB; db.Path != "" && err == nil {
		if err := l.pins(out); err != nil {
			report(db.Pos, diag.ConstraintUnreadable, db.Path,
				config.Reason(err))
		}
	}
	read := 0
	for _, f := range t.Constraints {
		format := constraint.FormatOf(f.Path)
		if format == constraint.FormatNone {
			report(f.Pos, diag.ConstraintUnreadable, f.Path,
				"a constraint file ends in "+strings.Join(
					constraint.Extensions(), ", "))
			continue
		}
		src, err := l.Read(f.Path)
		if errors.Is(err, ErrSkipped) {
			continue
		}
		if err != nil {
			report(f.Pos, diag.ConstraintUnreadable, f.Path,
				config.Reason(err))
			continue
		}
		read++
		out.Files = append(out.Files, constraint.Parse(Clean(f.Path),
			format, src))
	}
	out.incomplete = read < len(t.Constraints)
	return out, ds
}

// pins gives the part the pins of the target's chip database.
func (l *Loader) pins(t *Target) error {
	name := t.Config.ChipDB.Path
	db := l.dbs[name]
	if db == nil {
		src, err := l.Read(name)
		if err != nil {
			return err
		}
		h := sha256.Sum256(src)
		if b, ok := l.bad[name]; ok && b.hash == h {
			return b.err
		}
		if db, err = parts.ReadChipDB(src); err != nil {
			if l.bad == nil {
				l.bad = map[string]badDB{}
			}
			l.bad[name] = badDB{h, err}
			return err
		}
		delete(l.bad, name)
		if l.dbs == nil {
			l.dbs = map[string]*parts.ChipDB{}
		}
		l.dbs[name] = db
	}
	p, ok := t.Part.WithPins(db)
	if !ok {
		return errors.New("it has no part " + t.Part.Name)
	}
	t.Part = p
	return nil
}

// Bind finds the top entity in the analyzed project. An entity GoHard
// cannot read (an encrypted one) leaves Top nil without a diagnostic.
func (t *Target) Bind(res *sema.Result) []diag.Diagnostic {
	lib, name, ok := strings.Cut(t.Config.Top, ".")
	if !ok {
		lib, name = "", t.Config.Top
	}
	for _, u := range res.Units {
		if u.Kind != sema.UnitEntity || u.Duplicate ||
			u.Name != sema.IdentKey(name) ||
			lib != "" && u.Library != sema.IdentKey(lib) {
			continue
		}
		t.Entity = u
		if u.Decl != nil && !u.Opaque {
			t.Top = Ports(res, u, t.Generics...)
			t.notClock = notClock(res, u, t.Top)
		}
		return nil
	}
	return []diag.Diagnostic{diag.New(diag.ConstraintUnknownTop,
		t.Config.Name, t.Config.Top).At(config.FileName,
		t.Config.TopPos.Line, t.Config.TopPos.Col)}
}

// Check compares the files with the ports and the part.
func (t *Target) Check() []diag.Diagnostic {
	return constraint.Check(constraint.Input{Target: t.Config.Name,
		Files: t.Files, Incomplete: t.incomplete, Top: t.Top,
		Part: t.Part, NotClock: t.notClock,
		AllowUnconstrained: t.AllowUnconstrained})
}

// Check loads, binds and checks every target of cfg.
func Check(l *Loader, cfg config.Config, res *sema.Result) ([]*Target,
	[]diag.Diagnostic,
) {
	var out []*Target
	var ds []diag.Diagnostic
	for _, c := range cfg.Targets {
		t, bad := l.Load(c)
		ds = append(ds, bad...)
		if res != nil {
			ds = append(ds, t.Bind(res)...)
		}
		ds = append(ds, t.Check()...)
		out = append(out, t)
	}
	return out, diag.Normalize(ds)
}
