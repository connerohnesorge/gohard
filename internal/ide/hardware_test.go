package ide

import (
	"bytes"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v3/internal/env"
	"github.com/connerohnesorge/gohard/v3/internal/rtl"
	"github.com/connerohnesorge/gohard/v3/internal/server"
)

// hardwareText is everything of h that the editor shows.
func hardwareText(t *testing.T, h *Hardware, uris []string) string {
	t.Helper()
	var b bytes.Buffer
	for _, x := range h.Tops {
		b.WriteString("top " + x.Name + "\n")
		if x.Design != nil {
			b.Write(rtl.Encode(x.Design))
		}
	}
	e := json.NewEncoder(&b)
	for _, v := range []any{h.Check(), h.Broken} {
		if err := e.Encode(v); err != nil {
			t.Fatal(err)
		}
	}
	for _, u := range uris {
		for _, v := range []any{h.lenses(h.Analysis, u, nil),
			h.machines(server.Query{Snap: h.Snap, URI: u, Offset: -1})} {
			if err := e.Encode(v); err != nil {
				t.Fatal(err)
			}
		}
	}
	return b.String()
}

// synthProjects are the synthesis examples, some in one project so that
// it has several tops, and NEORV32.
func synthProjects(t *testing.T) map[string]project {
	t.Helper()

	ps := map[string]project{"many": {}}
	dirs, err := filepath.Glob("../../testdata/synth/*/top.vhd")
	if err != nil || len(dirs) == 0 {
		t.Fatal("no examples", err)
	}
	for _, f := range dirs {
		text, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		n := filepath.Base(filepath.Dir(f))
		ps[n] = project{"top.vhd": text}
		if strings.HasSuffix(n, "-ok") || n == "latch" {
			// One entity name for each file.
			k := strings.ReplaceAll(n, "-", "_")
			ps["many"][k+".vhd"] = bytes.ReplaceAll(text,
				[]byte(" top "), []byte(" "+k+" "))
		}
	}
	if !testing.Short() {
		ps["neorv32"] = neorv(t)
	}
	return ps
}

// TestIncrementalHardware: an analyzer that keeps the tops an edit
// cannot change shows what a fresh one does, after every edit.
func TestIncrementalHardware(t *testing.T) {
	t.Parallel()
	ps := synthProjects(t)
	made, kept := 0, 0
	for _, name := range slices.Sorted(maps.Keys(ps)) {
		p := maps.Clone(ps[name])
		var vhd, uris []string
		for _, k := range slices.Sorted(maps.Keys(p)) {
			if strings.HasSuffix(k, ".vhd") {
				vhd = append(vhd, k)
				uris = append(uris, uri(k))
			}
		}
		steps := 3
		if name == "many" {
			steps = 12
		}
		a := New(Options{ToolVersion: "test"})
		r := env.SplitMix64{State: uint64(len(name))*11 + 97}
		pick := func(n int) int { return int(r.Uint64() % uint64(n)) }
		var prev *Hardware
		for step := range steps {
			if step > 0 {
				f := vhd[pick(len(vhd))]
				text := p[f]
				switch pick(4) {
				case 0: // the positions move
					p[f] = append([]byte("-- moved\n"), text...)
				case 1:
					p[f] = append(slices.Clone(text), "-- end\n"...)
				case 2:
					p[f] = bytes.Replace(text, []byte("'1'"),
						[]byte("'0'"), 1)
				case 3:
					p[f] = bytes.Replace(text, []byte("\nbegin\n"),
						[]byte("\n  signal zz9 : integer;\nbegin\n"), 1)
				}
			}
			snap := snapshotOf(t, p, nil)
			got, _ := run(a.Hardware(snap))
			if step == 0 {
				prev = got // a is a fresh one itself
				continue
			}
			want, _ := run(New(Options{ToolVersion: "test"}).
				Hardware(snap))
			if hardwareText(t, got, uris) != hardwareText(t, want, uris) {
				t.Fatalf("%s step %d: the kept hardware differs from a "+
					"fresh one", name, step)
			}
			made += len(got.Tops)
			if prev != nil {
				for _, x := range got.Tops {
					if slices.ContainsFunc(prev.Tops, func(y Top) bool {
						return x.Design != nil && x.Design == y.Design
					}) {
						kept++
					}
				}
			}
			prev = got
		}
	}
	t.Logf("%d tops, %d kept from the edit before", made, kept)
	if kept < made/4 {
		t.Fatalf("only %d of %d tops kept", kept, made)
	}
}

// TestHardwareReads: a top whose design reads a file is made again,
// since no unit says when the file changes.
func TestHardwareReads(t *testing.T) {
	deps := func(t Top) bool { return t.deps != nil }
	text, err := os.ReadFile("../../testdata/synth/latch/top.vhd")
	if err != nil {
		t.Fatal(err)
	}
	a := New(Options{ToolVersion: "test"})
	h, _ := run(a.Hardware(snapshotOf(t, project{"top.vhd": text}, nil)))
	if len(h.Tops) != 1 || !deps(h.Tops[0]) {
		t.Fatalf("latch: %+v", h.Tops)
	}
	if a.hardwareOf(h.key) != h {
		t.Fatal("the result is not kept")
	}
	h.Tops[0].deps = nil // as synthesize leaves it after a read
	if a.hardwareOf(h.key) != nil {
		t.Fatal("a result that depends on a file is kept")
	}
	r := newReadOnce(nil)
	if r.used() {
		t.Fatal("used before a read")
	}
	r.files["x"] = readResult{}
	if !r.used() {
		t.Fatal("a read is not noticed")
	}
}
