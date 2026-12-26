package server

import (
	"path/filepath"
	"slices"

	"github.com/connerohnesorge/gohard/v3/internal/config"
	"github.com/connerohnesorge/gohard/v3/internal/constraint"
	"github.com/connerohnesorge/gohard/v3/internal/env"
	"github.com/connerohnesorge/gohard/v3/internal/target"
	"github.com/connerohnesorge/gohard/v3/internal/workspace"
)

// constraintPaths are the constraint files of the targets of cfg
// below root, sorted. The server does not read those outside it: a
// recorded session holds paths below its folder only.
func constraintPaths(root string, cfg config.Config) []string {
	var out []string
	for _, t := range cfg.Targets {
		for _, f := range t.Constraints {
			p := target.Clean(f.Path)
			if constraint.FormatOf(p) == constraint.FormatNone {
				continue
			}
			name := env.Abs(root, filepath.FromSlash(p))
			if rel, err := filepath.Rel(root, name); err == nil &&
				within(root, name) {
				out = append(out, filepath.ToSlash(rel))
			}
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// constraintFiles are the constraint files of l that can be read: the
// others are reported by the analysis as missing.
func constraintFiles(e env.Env, l LoadWorkspace) []string {
	var out []string
	for _, p := range l.Constraints {
		fi, err := e.FS.Stat(filepath.Join(l.Root,
			filepath.FromSlash(p)))
		if err == nil && !fi.IsDir() &&
			fi.Size() <= workspace.MaxFileSize {
			out = append(out, p)
		}
	}
	return out
}

// loadWorkspace is the effect that reads the project's files.
func (s *State) loadWorkspace() LoadWorkspace {
	s.constraints = constraintPaths(s.root, s.cfg)
	s.exclude = s.cfg.Exclude
	return LoadWorkspace{Root: s.root, Constraints: s.constraints,
		Exclude: s.exclude}
}
