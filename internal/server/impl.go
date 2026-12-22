package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"path"
	"path/filepath"
	"slices"

	"github.com/connerohnesorge/gohard/v2/internal/constraint"
	"github.com/connerohnesorge/gohard/v2/internal/env"
	"github.com/connerohnesorge/gohard/v2/internal/workspace"
)

// The results of place and route on the source (#87): the server reads
// the implementation records of the project as documents, and the
// analyzer makes diagnostics, lenses, hovers and paths from them.

// recordGlob matches the implementation records below the root.
const recordGlob = ".gohard/impl/*/record.json"

// IsRecord reports whether rel, a slash path below the project root, is
// an implementation record (docs/impl.md).
func IsRecord(rel string) bool {
	ok, err := path.Match(recordGlob, rel)
	return ok && err == nil
}

// recordFiles are the implementation records below root, then the
// constraint files they were built with that are below root too: the
// analyzer compares those with the record. Both are sorted.
func recordFiles(e env.Env, root string) []string {
	dir := path.Dir(path.Dir(recordGlob))
	es, err := e.FS.ReadDir(filepath.Join(root, filepath.FromSlash(dir)))
	if err != nil {
		return nil // nothing was built
	}
	var out, inputs []string
	for _, d := range es {
		rel := path.Join(dir, d.Name(), path.Base(recordGlob))
		name := filepath.Join(root, filepath.FromSlash(rel))
		fi, err := e.FS.Stat(name)
		if err != nil || fi.IsDir() || fi.Size() > workspace.MaxFileSize {
			continue
		}
		b, err := e.FS.ReadFile(name)
		if err != nil {
			continue
		}
		out = append(out, rel)
		var r struct {
			Inputs []struct {
				Path string `json:"path"`
			} `json:"inputs"`
		}
		_ = json.Unmarshal(b, &r)
		for _, in := range r.Inputs {
			if filepath.IsLocal(filepath.FromSlash(in.Path)) &&
				constraint.FormatOf(in.Path) != constraint.FormatNone {
				inputs = append(inputs, path.Clean(in.Path))
			}
		}
	}
	slices.Sort(inputs)
	return append(out, slices.Compact(inputs)...)
}

// otherFiles are the files besides VHDL that a load reads: the
// constraint files of the targets, the records and the constraint files
// of those, each once.
func otherFiles(e env.Env, l LoadWorkspace) []string {
	l.Constraints = slices.Clone(l.Constraints)
	var out []string
	for _, p := range recordFiles(e, l.Root) {
		if IsRecord(p) {
			out = append(out, p)
		} else if !slices.Contains(l.Constraints, p) {
			l.Constraints = append(l.Constraints, p)
		}
	}
	return append(constraintFiles(e, l), out...)
}

// sameRecords reports that a and b hold the same records.
func sameRecords(a, b []*Document) bool {
	records := func(ds []*Document) []*Document {
		var out []*Document
		for _, d := range ds {
			if IsRecord(d.Rel) {
				out = append(out, d)
			}
		}
		return out
	}
	return slices.EqualFunc(records(a), records(b),
		func(x, y *Document) bool {
			return x.Rel == y.Rel && bytes.Equal(x.text, y.text)
		})
}

// CmdCriticalPath answers the critical paths of the implementation
// records. Its argument is a CriticalPathArgs.
const CmdCriticalPath = "gohard.criticalPath"

// CriticalPathArgs is the argument of CmdCriticalPath.
type CriticalPathArgs struct {
	// Target limits the answer to one target.
	Target string `json:"target,omitempty"`
}

// TimingPath is a critical path of one target (impl.Path).
type TimingPath struct {
	Target   string
	Clock    string
	From, To string
	DelayNS  float64
	SlackNS  *float64
	// Stale reports that an input changed since the build.
	Stale bool
	Hops  []TimingHop
}

// TimingHop is a step of a TimingPath. ArrivalNS is the time from the
// start of the path to its end.
type TimingHop struct {
	Name, Type         string
	DelayNS, ArrivalNS float64
	// Location is where the step comes from in the VHDL, or nil; then
	// Missing says why there is none.
	Location    *Location
	Missing     string
	Approximate bool
}

func (c conv) timingPaths(ps []TimingPath) any {
	type hop struct {
		Name        string       `json:"name"`
		Type        string       `json:"type"`
		DelayNS     float64      `json:"delayNs"`
		ArrivalNS   float64      `json:"arrivalNs"`
		Location    *lspLocation `json:"location,omitempty"`
		Missing     string       `json:"missing,omitempty"`
		Approximate bool         `json:"approximate,omitempty"`
	}
	type timing struct {
		Target  string   `json:"target"`
		Clock   string   `json:"clock,omitempty"`
		From    string   `json:"from"`
		To      string   `json:"to"`
		DelayNS float64  `json:"delayNs"`
		SlackNS *float64 `json:"slackNs,omitempty"`
		Stale   bool     `json:"stale,omitempty"`
		Hops    []hop    `json:"hops"`
	}
	out := make([]timing, 0, len(ps))
	for _, p := range ps {
		t := timing{Target: p.Target, Clock: p.Clock, From: p.From,
			To: p.To, DelayNS: p.DelayNS, SlackNS: p.SlackNS,
			Stale: p.Stale, Hops: make([]hop, 0, len(p.Hops))}
		for _, h := range p.Hops {
			v := hop{Name: h.Name, Type: h.Type, DelayNS: h.DelayNS,
				ArrivalNS: h.ArrivalNS, Missing: h.Missing,
				Approximate: h.Approximate}
			if h.Location != nil {
				l := c.location(*h.Location)
				v.Location = &l
			}
			t.Hops = append(t.Hops, v)
		}
		out = append(out, t)
	}
	return out
}

// implCommand returns the runner of CmdCriticalPath.
func (s *State) implCommand(cmd string, raw []json.RawMessage, c conv,
) (runner, bool) {
	if cmd != CmdCriticalPath ||
		!slices.Contains(s.an.Features().Commands, cmd) {
		return nil, false
	}
	var a CriticalPathArgs
	if len(raw) > 0 {
		_ = json.Unmarshal(raw[0], &a)
	}
	return runTask(s.an.CriticalPaths(c.snap, a.Target), func(
		ps []TimingPath,
	) any {
		if len(ps) == 0 {
			what := "no implementation record has a critical path"
			if a.Target != "" {
				what += " for target " + a.Target
			}
			return failure{what + "; run gohard impl"}
		}
		return c.timingPaths(ps)
	}), true
}

func init() {
	RegisterAction(Action{Name: "critical-path",
		Method: "workspace/executeCommand", Args: "[TARGET]",
		Summary: "the critical paths of the last gohard impl run, " +
			"as places in the VHDL",
		Params: func(_ string, _ Position, args []string) (any, error) {
			var a CriticalPathArgs
			switch len(args) {
			case 0:
			case 1:
				a.Target = args[0]
			default:
				return nil, errors.New("gohard lsp critical-path takes " +
					"at most one argument, the target")
			}
			return struct {
				Command   string             `json:"command"`
				Arguments []CriticalPathArgs `json:"arguments"`
			}{CmdCriticalPath, []CriticalPathArgs{a}}, nil
		}})
}
