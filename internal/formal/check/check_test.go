package check_test

import (
	"bytes"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/config"
	"github.com/connerohnesorge/gohard/v2/internal/diag"
	"github.com/connerohnesorge/gohard/v2/internal/env"
	"github.com/connerohnesorge/gohard/v2/internal/formal/check"
	"github.com/connerohnesorge/gohard/v2/internal/formal/prove"
	"github.com/connerohnesorge/gohard/v2/internal/replay"
	"github.com/connerohnesorge/gohard/v2/internal/sema"
	"github.com/connerohnesorge/gohard/v2/internal/simrun"
	"github.com/connerohnesorge/gohard/v2/internal/synth"
	"github.com/connerohnesorge/gohard/v2/internal/trace"
)

var update = flag.Bool("update", false, "rewrite testdata/seeds/formal")

const (
	data  = "../../../testdata/"
	seeds = data + "seeds/formal/"
)

// designs are the ones whose certificates and traces are committed.
var designs = []struct{ top, dir string }{
	{"directives", "formal/"},
	{"samples", "formal/"},
	{"md_resolve", "corpus/md_resolve/"},
	{"psl_comments", "corpus/psl_comments/"},
	{"psl_halt", "corpus/psl_halt/"},
	{"psl_named", "corpus/psl_named/"},
	{"psl_simple", "corpus/psl_simple/"},
	{"psl_vunit", "corpus/psl_vunit/"},
}

// backwards does the last job first.
type backwards struct{}

func (backwards) Run(_, n int, job func(int)) {
	for i := n - 1; i >= 0; i-- {
		job(i)
	}
}

func options(t testing.TB, top, dir string) check.Options {
	t.Helper()
	pattern := "*.vhd"
	if dir == "formal/" {
		pattern = top + ".vhd"
	}
	cfg := config.Defaults()
	cfg.PSL.Comments = top == "psl_comments"
	names, err := filepath.Glob(data + dir + pattern)
	if err != nil || len(names) == 0 {
		t.Fatal(dir, err)
	}
	in := sema.Input{Config: cfg, Jobs: env.Sequential{}}
	texts := map[string][]byte{}
	for _, n := range names {
		b, err := os.ReadFile(n)
		if err != nil {
			t.Fatal(err)
		}
		n = filepath.Base(n)
		if n == "psl_named_formals.vhd" {
			continue // another version of the same design
		}
		texts[n] = b
		in.Files = append(in.Files, sema.Source{Path: n, Text: b})
	}
	return lower(t, in, top, texts)
}

func lower(t testing.TB, in sema.Input, top string,
	texts map[string][]byte,
) check.Options {
	t.Helper()
	res := sema.Analyze(in)
	d, ds := synth.Elaborate(res, synth.Options{Top: top,
		Properties: true})
	for _, x := range append(slices.Clone(res.Diagnostics), ds...) {
		if x.Severity == diag.Error {
			t.Fatalf("%s:%d: %s", x.Path, x.Line, x.Message)
		}
	}
	return check.Options{D: d, Top: top, Config: in.Config,
		Text: func(p string) []byte { return texts[p] },
		Sim: simrun.Options{Result: res, Sim: in.Config.Simulation,
			Code: simrun.DefaultCode},
		Limit: 1, Budget: 5_000_000}
}

// TestSeeds: the certificates and traces of testdata/seeds/formal are
// what the engines give, in any order of the jobs; a separate checker
// accepts each certificate; and each trace reaches its property in the
// simulator, in the same step at seeds 0 to 3.
func TestSeeds(t *testing.T) {
	for _, c := range designs {
		t.Run(c.top, func(t *testing.T) {
			o := options(t, c.top, c.dir)
			r, err := check.Run(o)
			if err != nil {
				t.Fatal(err)
			}
			o.Jobs = backwards{}
			again, err := check.Run(o)
			if err != nil {
				t.Fatal(err)
			}
			if a, b := all(r), all(again); a != b {
				t.Errorf("in another order:\n%s\nnot\n%s", b, a)
			}
			dir := seeds + c.top + "/"
			if *update {
				write(t, dir, r)
			}
			names := map[string]bool{"verdicts.txt": true}
			compare(t, dir+"verdicts.txt", []byte(verdicts(r)))
			for _, f := range r.Files {
				n := filepath.Base(f.Name)
				names[n] = true
				compare(t, dir+n, f.Data)
			}
			for _, e := range entries(t, dir) {
				if !names[e] {
					t.Errorf("%s%s: nothing makes this file", dir, e)
				}
			}
			for _, f := range r.Findings {
				if f.Witness != nil {
					repeat(t, o, f)
				}
			}
			proofs(t, o, r, dir)
		})
	}
}

// proofs checks that the certificates save the search.
func proofs(t *testing.T, o check.Options, want *check.Report,
	dir string,
) {
	t.Helper()
	o.Budget = 1
	o.Kept = func(name string) []byte {
		b, _ := os.ReadFile(dir + filepath.Base(name))
		return b
	}
	r, err := check.Run(o)
	if err != nil {
		t.Fatal(err)
	}
	for i, f := range want.Findings {
		if s := f.Status; (s == prove.Proved || s == prove.Unreachable) &&
			r.Findings[i].Status != s {
			t.Errorf("%s: %s with its certificate, want %s", f.Name,
				r.Findings[i].Status, s)
		}
	}
}

func repeat(t *testing.T, o check.Options, f check.Finding) {
	t.Helper()
	if !f.Confirmed {
		if f.Bus == "" {
			t.Errorf("%s: the simulator does not repeat it", f.Name)
		}
		return
	}
	first := ""
	for seed := range uint64(4) {
		rd, err := trace.NewReader(trace.Encode(f.Witness.Trace), nil)
		if err != nil {
			t.Fatal(err)
		}
		s := o.Sim
		s.Seed, s.Testbench = seed, f.Witness.Trace.Header.Testbench
		s.Sim.StopLevel = "failure"
		s.Replay = &replay.Source{Trace: rd, Name: f.Name}
		out := simrun.Run(s)
		if out.Trace == nil {
			t.Fatalf("%s at seed %d: %v", f.Name, seed, out.Diagnostics)
		}
		at := ""
		for _, e := range out.Trace.Events {
			if e.File == f.At.Path && e.Line == f.At.Line {
				at += fmt.Sprintln(e.Time, e.Kind, e.Message)
			}
		}
		if seed == 0 {
			first = at
		}
		if at == "" || at != first {
			t.Errorf("%s at seed %d: events %q, at seed 0 %q", f.Name,
				seed, at, first)
		}
	}
}

func verdicts(r *check.Report) string {
	var b strings.Builder
	for _, f := range r.Findings {
		fmt.Fprintf(&b, "%s: %s", f.Name, f.Status)
		if f.Property.Trace != nil {
			fmt.Fprintf(&b, " in step %d", f.Property.Trace.Steps()-1)
		}
		b.WriteString("\n")
	}
	return b.String()
}

func all(r *check.Report) string {
	var b bytes.Buffer
	b.WriteString(verdicts(r) + r.Summary + "\n")
	for _, d := range r.Diagnostics() {
		fmt.Fprintln(&b, d.Path, d.Line, d.Col, d.Code, d.Message)
	}
	for _, f := range r.Files {
		fmt.Fprintf(&b, "%s\n%s", f.Name, f.Data)
	}
	return b.String()
}

func entries(t *testing.T, dir string) []string {
	t.Helper()
	es, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("%v (run go test ./internal/formal/check -update)", err)
	}
	var out []string
	for _, e := range es {
		out = append(out, e.Name())
	}
	return out
}

func compare(t *testing.T, name string, got []byte) {
	t.Helper()
	want, err := os.ReadFile(name)
	if err != nil || !bytes.Equal(want, got) {
		t.Errorf("%s is not what the engines give (%v); run go test "+
			"./internal/formal/check -update and review the diff", name,
			err)
	}
}

func write(t *testing.T, dir string, r *check.Report) {
	t.Helper()
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	files := append([]check.File{{Name: "verdicts.txt",
		Data: []byte(verdicts(r))}}, r.Files...)
	for _, f := range files {
		if err := os.WriteFile(dir+filepath.Base(f.Name), f.Data,
			0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestFileName(t *testing.T) {
	seen := map[string]string{}
	long := strings.Repeat("x", 200)
	for _, c := range []struct{ top, prop string }{
		{"work.Top", "p"}, {"top", "g(0).p"}, {"top", "g(1).p"},
		{"top", "g_0_.p"}, {"top", "../p"}, {"top", "P"},
		{"top", long + "a"}, {"top", long + "b"},
	} {
		n := check.FileName(c.top, c.prop, ".trace")
		if o, ok := seen[n]; ok || strings.ContainsAny(n, "/\\ ()") ||
			len(n) > 130 {
			t.Errorf("%v: %q (also %q)", c, n, o)
		}
		seen[n] = c.prop
	}
	if n := check.FileName("work.Top", "p", ".x"); n != "top-p.x" {
		t.Errorf("a plain name became %q", n)
	}
}
