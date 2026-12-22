package ide

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/impl"
	"github.com/connerohnesorge/gohard/v2/internal/server"
)

// built is a design of testdata/fpga with the records of its recorded
// builds, as gohard impl leaves them.
func built(t testing.TB, design string, targets ...string) project {
	t.Helper()
	dir := filepath.Join("../../testdata/fpga", design)
	p := project{}
	es, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range es {
		if !e.IsDir() {
			if p[e.Name()], err = os.ReadFile(filepath.Join(dir,
				e.Name())); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, n := range targets {
		b, err := os.ReadFile(filepath.Join(dir, "golden",
			n+".record.json"))
		if err != nil {
			t.Fatal(err)
		}
		p[".gohard/impl/"+n+"/record.json"] = b
	}
	return p
}

func record(t testing.TB, p project, target string) *impl.Record {
	t.Helper()
	r, err := impl.Unmarshal(p[".gohard/impl/"+target+"/record.json"])
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// implDiags are the diagnostics of the records as "FILE:LINE CODE
// MESSAGE".
func implDiags(snap *server.Snapshot) []string {
	fds, _ := run(New(Options{ToolVersion: "test"}).Diagnostics(snap))
	var out []string
	for _, f := range fds {
		for _, d := range f.Diagnostics {
			if strings.HasPrefix(string(d.Code), "impl/") {
				out = append(out, fmt.Sprintf("%s:%d %s %s", d.Path,
					d.Line, d.Code, d.Message))
			}
		}
	}
	return out
}

func lensTitles(snap *server.Snapshot, rel string) []string {
	ls, _ := run(New(Options{ToolVersion: "test"}).CodeLens(snap,
		uri(rel)))
	var out []string
	d, _ := snap.Document(uri(rel))
	for _, l := range ls {
		out = append(out, string(d.Text()[l.Span.Start:l.Span.End])+": "+
			l.Title)
	}
	return out
}

func same(t *testing.T, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("got\n  %s\nwant\n  %s", strings.Join(got, "\n  "),
			strings.Join(want, "\n  "))
	}
}

// TestImplDiagnostics is the first "Done when" of #87 in the editor:
// the failing path is on the right process with GoHard's netlists, on
// the right signals with the GHDL plugin's, which are approximate.
func TestImplDiagnostics(t *testing.T) {
	for target, want := range map[string][]string{
		"up5k": {
			"mixer.vhd:30 impl/timing-failed the critical path of " +
				"clock clk of target up5k reaches 26.10 MHz, below " +
				"its constraint of 100.00 MHz; u_mixer.state to " +
				"u_mixer.state, 38.32 ns, 3 of 119 steps have no " +
				"VHDL source",
			"mixer.vhd:30 impl/late-register u_mixer.state gets its " +
				"data 28.32 ns too late for clock clk of target up5k",
			"slow.vhd:33 impl/late-register answer.sum[15] gets its " +
				"data 0.06 ns too late for clock clk of target up5k",
		},
		"plugin": {
			"slow.vhd:15 impl/timing-failed the critical path of " +
				"clock clk of target plugin reaches 24.72 MHz, below " +
				"its constraint of 100.00 MHz; taps (approximate) to " +
				"digest (approximate), 40.46 ns",
			"slow.vhd:16 impl/late-register digest gets its data " +
				"30.46 ns too late for clock clk of target plugin " +
				"(approximate: found by its name)",
		},
	} {
		same(t, implDiags(snapshotOf(t, built(t, "slow", target), nil)),
			want)
	}
	got := implDiags(snapshotOf(t, built(t, "slow", "ecp5"), nil))
	if len(got) != 3 || !strings.HasPrefix(got[1],
		"slow.vhd:21 impl/timing-failed") || !strings.HasPrefix(got[0],
		"mixer.vhd:30 impl/late-register") {
		t.Errorf("got %s", strings.Join(got, "\n"))
	}
	// A build that meets its timing says nothing.
	same(t, implDiags(snapshotOf(t, built(t, "blinky", "up5k", "hx1k",
		"ecp5"), nil)), nil)
}

// TestImplRelated: the related places are the steps in their order, and
// tell all of the time of the path.
func TestImplRelated(t *testing.T) {
	ps := built(t, "slow", "up5k")
	fds, _ := run(New(Options{}).Diagnostics(snapshotOf(t, ps, nil)))
	time := regexp.MustCompile(`: ([\d.]+) ns, ([\d.]+) ns from|then ` +
		`([\d.]+) ns without`)
	n := 0
	for _, f := range fds {
		for _, d := range f.Diagnostics {
			if len(d.Related) == 0 {
				continue
			}
			n++
			sum, last := 0.0, 0.0
			for _, r := range d.Related {
				if r.Line == 0 {
					t.Errorf("%+v", r)
				}
				for _, m := range time.FindAllStringSubmatch(r.Message,
					-1) {
					a, _ := strconv.ParseFloat(m[1]+m[3], 64)
					sum += a
					if m[2] != "" {
						b, _ := strconv.ParseFloat(m[2], 64)
						if b < last {
							t.Errorf("%s is before %g", r.Message, last)
						}
						last = b
					}
				}
			}
			want := record(t, ps, "up5k").CriticalPaths[0].DelayNS
			if sum < want-0.5 || sum > want+0.5 {
				t.Errorf("the steps take %g ns of %g", sum, want)
			}
		}
	}
	if n != 1 {
		t.Errorf("%d diagnostics have related places", n)
	}
}

// TestImplLenses: the numbers are the record's.
func TestImplLenses(t *testing.T) {
	snap := snapshotOf(t, built(t, "slow", "up5k", "ecp5"), nil)
	same(t, lensTitles(snap, "slow.vhd"), []string{
		"rtl: impl ecp5: 65 LUT4 · 40 CCU2C · 49 FF · fmax 75.32 MHz " +
			"(target 400.00)",
		"rtl: impl up5k: 141 LUT4 · 49 FF · fmax 26.10 MHz (target " +
			"100.00)",
		"u_mixer: impl up5k: 124 LUT4 · 16 FF"})
	same(t, lensTitles(snap, "mixer.vhd"), []string{
		"rtl: impl up5k: 124 LUT4 · 16 FF"})
	for _, design := range []string{"blinky", "tally", "rom", "mac",
		"slow"} {
		p := built(t, design, "up5k")
		r := record(t, p, "up5k")
		luts := 0
		for _, c := range r.Cells {
			if c.Type == "SB_LUT4" {
				luts = c.Count
			}
		}
		want := "impl up5k: "
		if luts > 0 {
			want += strconv.Itoa(luts) + " LUT4 · "
		}
		fmax := ""
		for _, c := range r.Clocks {
			fmax = fmt.Sprintf("fmax %.2f MHz (target %.2f)",
				c.AchievedMHz, c.ConstraintMHz)
		}
		found := false
		snap := snapshotOf(t, p, nil)
		for f := range p {
			if strings.HasSuffix(f, ".vhd") {
				for _, l := range lensTitles(snap, f) {
					found = found || strings.Contains(l, want) &&
						strings.HasSuffix(l, fmax)
				}
			}
		}
		if !found {
			t.Errorf("%s: no lens has %s and %s", design, want, fmax)
		}
	}
}

// TestImplLensSums: the instances of a generate statement are one lens
// with their sum, also that of their entity; what is not known for sure
// is a lower bound.
func TestImplLensSums(t *testing.T) {
	p := built(t, "tally", "up5k")
	r := record(t, p, "up5k")
	use := func(path string, n int, partial bool) impl.InstanceUse {
		return impl.InstanceUse{Path: path, Entity: "work.lane",
			Cells: []impl.CellCount{{Type: "SB_LUT4", Count: n},
				{Type: "SB_CARRY", Count: 9}}, Partial: partial}
	}
	r.Instances = []impl.InstanceUse{r.Instances[0],
		use("tally.lanes_g(0).u_lane", 3, false),
		use("tally.lanes_g(1).u_lane", 4, true),
		use("tally.gone", 50, false)}
	p[".gohard/impl/up5k/record.json"] = marshal(t, r)
	snap := snapshotOf(t, p, nil)
	want := "impl up5k: 2 instances, ≥ 7 LUT4"
	n := 0
	for f := range p {
		if strings.HasSuffix(f, ".vhd") {
			for _, l := range lensTitles(snap, f) {
				if strings.HasSuffix(l, want) {
					n++
				}
			}
		}
	}
	if n != 2 {
		t.Errorf("%d lenses say %s", n, want)
	}
}

func marshal(t testing.TB, r *impl.Record) []byte {
	t.Helper()
	b, err := impl.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func hoverAt(t *testing.T, snap *server.Snapshot, rel, text string,
) string {
	t.Helper()
	d, ok := snap.Document(uri(rel))
	if !ok {
		t.Fatal(rel)
	}
	i := strings.Index(string(d.Text()), text)
	h, _ := run(New(Options{}).Hover(server.Query{Snap: snap,
		URI: uri(rel), Offset: i}))
	if h == nil {
		return ""
	}
	return h.Markdown
}

func TestImplHover(t *testing.T) {
	snap := snapshotOf(t, built(t, "slow", "up5k"), nil)
	for text, want := range map[string]string{
		"digest <=": "",
		"state <=":  "**impl up5k**: fan-out 8 · worst slack -28.32 ns",
		"rounds":    "", "v :=": "",
	} {
		got := hoverAt(t, snap, "mixer.vhd", text)
		if want != "" && !strings.HasSuffix(got, want) ||
			want == "" && strings.Contains(got, "slack") &&
				text != "digest <=" {
			t.Errorf("%s: %s", text, got)
		}
	}
	if got := hoverAt(t, snap, "slow.vhd", "work.mixer"); strings.
		Contains(got, "impl up5k") {
		t.Errorf("an entity has a slack: %s", got)
	}
}

// TestImplStale: an edit is seen by the next analysis, without a run of
// the tools. What is in the edited file goes, the rest says it is old.
func TestImplStale(t *testing.T) {
	p := built(t, "slow", "up5k")
	edited := string(p["slow.vhd"]) + "\n"
	snap := snapshotOf(t, p, map[string]string{"slow.vhd": edited})
	got := implDiags(snap)
	if len(got) != 2 {
		t.Errorf("got %s", strings.Join(got, "\n"))
	}
	for _, g := range got {
		if !strings.HasPrefix(g, "mixer.vhd:") ||
			!strings.HasSuffix(g, " · stale (edited since impl)") {
			t.Errorf("got %s", g)
		}
	}
	for _, f := range []string{"slow.vhd", "mixer.vhd"} {
		for _, l := range lensTitles(snap, f) {
			if !strings.HasSuffix(l, " · stale (edited since impl)") {
				t.Errorf("got %s", l)
			}
		}
	}
	if h := hoverAt(t, snap, "slow.vhd", "digest :"); strings.Contains(h,
		"impl") {
		t.Errorf("hover in the edited file: %s", h)
	}
	if h := hoverAt(t, snap, "mixer.vhd", "state :"); !strings.HasSuffix(
		h, " · stale (edited since impl)") {
		t.Errorf("hover: %s", h)
	}
	// Open, but as it was: not stale. Changed on disk, or gone: stale.
	open := map[string]string{"slow.vhd": string(p["slow.vhd"])}
	if g := strings.Join(implDiags(snapshotOf(t, p, open)), "\n"); strings.
		Contains(g, "stale") || g == "" {
		t.Errorf("got %s", g)
	}
	p["up5k.pcf"] = append(slices.Clone(p["up5k.pcf"]), '\n')
	if g := implDiags(snapshotOf(t, p, nil)); len(g) != 3 ||
		!strings.HasSuffix(g[0], "stale (edited since impl)") {
		t.Errorf("a changed constraint file: %q", g)
	}
	delete(p, "slow.vhd")
	for _, g := range implDiags(snapshotOf(t, p, nil)) {
		if !strings.HasSuffix(g, "stale (edited since impl)") {
			t.Errorf("a file is gone: %s", g)
		}
	}
	// An input the server does not read cannot be compared.
	p = built(t, "slow", "up5k")
	r := record(t, p, "up5k")
	r.Inputs = append(r.Inputs, impl.Input{Path: "../../pins.pcf"})
	p[".gohard/impl/up5k/record.json"] = marshal(t, r)
	if g := implDiags(snapshotOf(t, p, nil)); len(g) != 3 ||
		!strings.HasSuffix(g[0], " · not compared: ../../pins.pcf") {
		t.Errorf("got %q", g)
	}
}

func TestCriticalPaths(t *testing.T) {
	p := built(t, "slow", "up5k", "ecp5")
	snap := snapshotOf(t, p, nil)
	a := New(Options{})
	all, _ := run(a.CriticalPaths(snap, ""))
	one, _ := run(a.CriticalPaths(snap, "up5k"))
	none, _ := run(a.CriticalPaths(snap, "nope"))
	r := record(t, p, "up5k")
	if len(one) != len(r.CriticalPaths) || len(all) <= len(one) ||
		len(none) != 0 {
		t.Fatalf("%d, %d and %d paths", len(all), len(one), len(none))
	}
	for i, h := range one[0].Hops {
		if (h.Location == nil) != (len(r.CriticalPaths[0].Hops[i].
			Spans) == 0) || (h.Location == nil) == (h.Missing == "") ||
			h.Name == "" {
			t.Errorf("hop %d: %+v", i, h)
		}
	}
	if l := one[0].Hops[len(one[0].Hops)-1]; l.ArrivalNS !=
		one[0].DelayNS {
		t.Errorf("the last step ends at %g ns of %g", l.ArrivalNS,
			one[0].DelayNS)
	}
	// The steps in a file that changed have no place.
	snap = snapshotOf(t, p, map[string]string{"mixer.vhd": "-- x\n" +
		string(p["mixer.vhd"])})
	one, _ = run(a.CriticalPaths(snap, "up5k"))
	if h := one[0].Hops[2]; !one[0].Stale || h.Location != nil ||
		h.Missing != "mixer.vhd was edited since impl" {
		t.Errorf("%+v", h)
	}
}

func TestPathAction(t *testing.T) {
	p := built(t, "slow", "up5k")
	for _, c := range []struct {
		file, at string
		open     map[string]string
		want     bool
	}{
		{"mixer.vhd", "state <= mixed", nil, true},
		{"mixer.vhd", "v := rotate", nil, true},
		{"mixer.vhd", "library", nil, false},
		{"slow.vhd", "architecture", nil, false},
		{"mixer.vhd", "state <= mixed", map[string]string{"mixer.vhd": "\n" +
			string(p["mixer.vhd"])}, false},
	} {
		snap := snapshotOf(t, p, c.open)
		d, _ := snap.Document(uri(c.file))
		i := strings.Index(string(d.Text()), c.at)
		as, _ := run(New(Options{}).CodeActions(server.Query{Snap: snap,
			URI: d.URI, Offset: i}, server.Span{Start: i, End: i}, true))
		got := slices.ContainsFunc(as, func(a server.CodeAction) bool {
			return a.Title == "Show critical path of target up5k" &&
				a.Command == server.CmdCriticalPath &&
				string(a.Args[0]) == `{"target":"up5k"}`
		})
		if got != c.want {
			t.Errorf("%s at %q: %v", c.file, c.at, got)
		}
	}
}

func TestResources(t *testing.T) {
	for cells, want := range map[string]string{
		"SB_LUT4 SB_DFFESR SB_DFF SB_CARRY SB_IO": "1 LUT4 · 2 FF",
		"LUT1 LUT4 ALU DFFRE ALU54D MULT18X18 SPX9B SP": "1 LUT4 · 1 " +
			"LUT · 2 ALU · 1 FF · 2 BRAM · 1 DSP",
		"TRELLIS_FF CCU2C DP16KD MULT18X18D TRELLIS_DPR16X4": "1 CCU2C" +
			" · 1 FF · 1 BRAM · 1 RAM · 1 DSP",
		"SB_RAM40_4K SB_SPRAM256KA SB_MAC16": "1 BRAM · 1 SPRAM · 1 DSP",
		"SB_IO SB_GB TRELLIS_IO GSR":         "no logic", "": "no logic",
	} {
		var u impl.InstanceUse
		for _, c := range strings.Fields(cells) {
			u.Cells = append(u.Cells, impl.CellCount{Type: c, Count: 1})
		}
		if got := resources([]impl.InstanceUse{u}); got != want {
			t.Errorf("%s: %s", cells, got)
		}
	}
}

// FuzzImplRecord: whatever a record holds, the editor features answer
// without a panic and never point outside a document.
func FuzzImplRecord(f *testing.F) {
	p := built(f, "slow", "up5k")
	r := record(f, p, "up5k")
	r.CriticalPaths[0].Hops = r.CriticalPaths[0].Hops[:4]
	r.Signals = r.Signals[:3]
	f.Add(marshal(f, r))
	f.Add([]byte(`{"schema":1,"top":"slow","critical_paths":[{"clock":` +
		`"c","slack_ns":-1,"hops":[]}],"clocks":[{"net":"c"}]}`))
	f.Add([]byte(`{"schema":1,"top":"","late_registers":[{"spans":[{` +
		`"path":"slow.vhd","line":-4,"column":99999999}]}]}`))
	f.Add([]byte(`{"schema":2}`))
	f.Fuzz(func(t *testing.T, b []byte) {
		p[".gohard/impl/up5k/record.json"] = b
		snap := snapshotOf(t, p, nil)
		a := New(Options{})
		run(a.Diagnostics(snap))
		for _, n := range []string{"slow.vhd", "mixer.vhd"} {
			run(a.CodeLens(snap, uri(n)))
			run(a.CodeActions(server.Query{Snap: snap, URI: uri(n)},
				server.Span{End: 1 << 20}, true))
		}
		ps, _ := run(a.CriticalPaths(snap, ""))
		for _, x := range ps {
			for _, h := range x.Hops {
				if h.Location == nil {
					continue
				}
				d, ok := snap.Document(h.Location.URI)
				if !ok || h.Location.Span.End > len(d.Text()) ||
					h.Location.Span.Start < 0 ||
					h.Location.Span.Start > h.Location.Span.End {
					t.Errorf("%+v", h)
				}
			}
		}
		if _, err := json.Marshal(ps); err != nil {
			t.Error(err)
		}
	})
}

// TestImplAfterSynthesis: what a save publishes in place of the
// diagnostics still has those of the records, each once, and the lenses
// of the build are above the same names as those of the hardware.
func TestImplAfterSynthesis(t *testing.T) {
	a := New(Options{ToolVersion: "test"})
	snap := snapshotOf(t, built(t, "slow", "up5k"), nil)
	codes := func(fds []server.FileDiagnostics) []string {
		var out []string
		for _, fd := range fds {
			for _, d := range fd.Diagnostics {
				if strings.HasPrefix(string(d.Code), "impl/") {
					out = append(out, fd.URI+" "+d.Message)
				}
			}
		}
		return out
	}
	before, _ := run(a.Diagnostics(snap))
	after, _ := run(a.Synthesis(snap))
	if after == nil || len(codes(before)) == 0 {
		t.Fatal("nothing to compare")
	}
	same(t, codes(after.Diagnostics), codes(before))
	ls, _ := run(a.CodeLens(snap, uri("slow.vhd")))
	hs, _ := run(a.HardwareLenses(snap, snap, uri("slow.vhd")))
	if len(ls) == 0 || len(hs) == 0 || ls[0].Span != hs[0].Span {
		t.Errorf("the build has %v, the hardware %v", ls, hs)
	}
}

// TestImplStaleProject: a build is also old when gohard.yaml changed, or
// when a file that it was not made from is in the design now; a file
// that has nothing to do with it changes nothing.
func TestImplStaleProject(t *testing.T) {
	yaml := []byte("standard: \"2008\"\n")
	stale := func(yaml []byte, more project) bool {
		t.Helper()
		p := built(t, "slow", "up5k")
		r := record(t, p, "up5k")
		r.Inputs = append(r.Inputs, impl.NewInput(impl.File{
			Path: "gohard.yaml", Role: impl.RoleConfig, Data: yaml}))
		p[".gohard/impl/up5k/record.json"] = marshal(t, r)
		p["gohard.yaml"] = []byte("standard: \"2008\"\n")
		maps.Copy(p, more)
		n := 0
		ls := lensTitles(snapshotOf(t, p, nil), "slow.vhd")
		for _, l := range ls {
			if strings.HasSuffix(l, staleNote) {
				n++
			}
		}
		if len(ls) == 0 || n != 0 && n != len(ls) {
			t.Fatalf("%d of %d lenses are stale", n, len(ls))
		}
		return n > 0
	}
	arch := func(entity string) project {
		return project{"later.vhd": []byte("architecture later of " +
			entity + " is\nbegin\nend architecture;\n")}
	}
	other := []byte("entity other is end entity;\n")
	for _, c := range []struct {
		name string
		yaml []byte
		more project
		want bool
	}{
		{"as it was", yaml, nil, false},
		{"another gohard.yaml", []byte("standard: \"2019\"\n"), nil, true},
		{"gohard.yaml is new", nil, nil, true},
		{"an unrelated file", yaml, project{"other.vhd": other}, false},
		{"another architecture", yaml, arch("mixer"), true},
	} {
		if got := stale(c.yaml, c.more); got != c.want {
			t.Errorf("%s: stale is %t", c.name, got)
		}
	}
}

// TestImplLateBound: only the worst late registers get a diagnostic.
func TestImplLateBound(t *testing.T) {
	p := built(t, "slow", "up5k")
	r := record(t, p, "up5k")
	if len(r.Late) == 0 {
		t.Fatal("no late register")
	}
	one := r.Late[0]
	for i := range 3 * maxLate {
		one.Net = "n" + strconv.Itoa(i)
		one.Signal = one.Net
		r.Late = append(r.Late, one)
	}
	p[".gohard/impl/up5k/record.json"] = marshal(t, r)
	n := 0
	for _, d := range implDiags(snapshotOf(t, p, nil)) {
		if strings.Contains(d, " impl/late-register ") {
			n++
		}
	}
	if n != maxLate {
		t.Errorf("%d diagnostics of %d late registers", n, len(r.Late))
	}
}
