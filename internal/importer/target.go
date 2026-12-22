package importer

import (
	"path"
	"strings"

	"github.com/connerohnesorge/gohard/v2/internal/config"
	"github.com/connerohnesorge/gohard/v2/internal/constraint"
)

// Target is the FPGA target a project file sets (#83): the part, the
// top entity and the constraint files. gohard import writes it as an
// entry of the targets key when both the part and the top are known.
type Target struct {
	Name, Top, Part string
	// Constraints are the constraint files, with paths like those of
	// Entries.
	Constraints []Entry
}

// newTarget returns the target name, the project file's base name, or
// nil when the project names no part or no usable top entity.
func newTarget(file, top, part string, cons []Entry) *Target {
	part = strings.TrimSpace(part)
	if !config.IsIdentifier(top) || part == "" || !printable(part) ||
		strings.EqualFold(part, "AUTO") {
		return nil
	}
	name := strings.TrimSuffix(path.Base(file), path.Ext(file))
	if !config.IsTargetName(name) {
		name = "imported"
	}
	return &Target{Name: name, Top: top, Part: part, Constraints: cons}
}

// constraint returns the entry of a constraint file; ok is false for a
// file GoHard does not read.
func (l lines) constraint(p string, off int) (Entry, bool) {
	p = strings.ReplaceAll(p, `\`, "/")
	return l.entry(p, "", "", off), printable(p) &&
		constraint.FormatOf(p) != constraint.FormatNone
}

// render writes t as the targets key.
func (t *Target) render(b *strings.Builder) {
	b.WriteString("targets:\n  " + scalar(t.Name) + ":\n    top: " +
		scalar(t.Top) + "\n    part: " + scalar(t.Part) + "\n")
	if len(t.Constraints) > 0 {
		b.WriteString("    constraints:\n")
	}
	for _, c := range t.Constraints {
		b.WriteString("      - " + scalar(c.Path) + "\n")
	}
}
