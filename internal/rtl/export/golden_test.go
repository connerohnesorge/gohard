package export_test

import (
	"bytes"
	"flag"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v3/internal/rtl"
	"github.com/connerohnesorge/gohard/v3/internal/rtl/export"
	"github.com/connerohnesorge/gohard/v3/internal/rtl/rtltest"
	"github.com/connerohnesorge/gohard/v3/internal/span"
)

var update = flag.Bool("update", false, "rewrite the golden files")

var examples = []string{"counter", "fsm", "ram"}

func example(t testing.TB, name string) (*rtl.Design, rtl.Texts) {
	t.Helper()
	read := func(ext string) []byte {
		b, err := os.ReadFile(filepath.Join("..", "testdata", name+ext))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	d, err := rtl.Decode(read(".rtl"))
	if err != nil {
		t.Fatal(err)
	}
	text := span.NewIndex(read(".vhd"))
	return d, func(span.FileID) *span.Index { return text }
}

func golden(t *testing.T, name string, got []byte) {
	t.Helper()
	file := filepath.Join("testdata", name)
	if *update {
		if err := os.WriteFile(file, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("%s: %s", name, firstDiff(got, want))
	}
}

func exportAll(t testing.TB, d *rtl.Design, o export.Options) (
	il, js, blif []byte,
) {
	t.Helper()
	var err [3]error
	il, err[0] = export.RTLIL(d, o)
	js, err[1] = export.JSON(d, o)
	blif, err[2] = export.BLIF(d, o)
	for _, e := range err {
		if e != nil {
			t.Fatal(e)
		}
	}
	return il, js, blif
}

// TestGolden pins the three formats and both harnesses of the examples.
func TestGolden(t *testing.T) {
	for _, name := range examples {
		d, texts := example(t, name)
		il, js, blif := exportAll(t, d, export.Options{
			Texts: texts, Root: "tb.dut",
		})
		golden(t, name+".il", il)
		golden(t, name+".json", js)
		golden(t, name+".blif", blif)
		for _, p := range append(export.CheckJSON(js),
			export.CheckBLIF(blif)...) {
			t.Errorf("%s: %s", name, p)
		}
		e := export.Equiv{
			Gold: export.EquivSide{Read: []string{
				"ghdl --std=08 " + name + ".vhd -e " + name,
			}},
			Gate:  export.EquivSide{Read: []string{"read_rtlil gate.il"}},
			Files: []string{name + ".vhd", "gate.il"},
		}
		sby, err := export.SBY(d, e)
		fatal(t, err)
		golden(t, name+".sby", sby)
		eqy, err := export.EQY(d, e)
		fatal(t, err)
		golden(t, name+".eqy", eqy)
	}
}

// TestSameTwice: maps must not reach the output, and neither the order
// in which nets and cells were made.
func TestSameTwice(t *testing.T) {
	for seed := range uint64(20) {
		d := random(t, seed, noLoops)
		rtltest.OneWriteClock(d)
		shuffled := *d
		shuffled.Modules = slices.Clone(d.Modules)
		slices.Reverse(shuffled.Modules)
		for i, m := range shuffled.Modules {
			shuffled.Modules[i] = reversed(m)
		}
		fatal(t, rtl.Validate(&shuffled))
		a1, b1, c1 := exportAll(t, d, export.Options{Texts: texts})
		a2, b2, c2 := exportAll(t, d, export.Options{Texts: texts})
		if !bytes.Equal(a1, a2) || !bytes.Equal(b1, b2) ||
			!bytes.Equal(c1, c2) {
			t.Fatalf("seed %d: the second run differs", seed)
		}
		a2, b2, c2 = exportAll(t, &shuffled, export.Options{Texts: texts})
		if !bytes.Equal(a1, a2) {
			t.Fatalf("seed %d: RTLIL depends on the order: %s", seed,
				firstDiff(a2, a1))
		}
		if !bytes.Equal(b1, b2) {
			t.Fatalf("seed %d: JSON depends on the order: %s", seed,
				firstDiff(b2, b1))
		}
		if !bytes.Equal(c1, c2) {
			t.Fatalf("seed %d: BLIF depends on the order: %s", seed,
				firstDiff(c2, c1))
		}
	}
}

// reversed returns m with its nets and cells in the opposite order.
func reversed(m *rtl.Module) *rtl.Module {
	out := *m
	k := len(m.Nets)
	id := func(n rtl.NetID) rtl.NetID {
		if n == 0 {
			return 0
		}
		return rtl.NetID(k) - n
	}
	sig := func(s rtl.Sig) rtl.Sig {
		s = slices.Clone(s)
		for i := range s {
			s[i].Net = id(s[i].Net)
		}
		return s
	}
	out.Nets, out.Cells = make([]rtl.Net, k), make([]rtl.Cell, len(m.Cells))
	for i := 1; i < k; i++ {
		n := m.Nets[i]
		n.Assign = sig(n.Assign)
		out.Nets[k-i] = n
	}
	out.Ports = slices.Clone(m.Ports)
	for i := range out.Ports {
		out.Ports[i].Net = id(out.Ports[i].Net)
	}
	out.Aliases = nil
	for i := 1; i < len(m.Cells); i++ {
		c := m.Cells[i]
		if c.Reg != nil {
			r := *c.Reg
			c.Reg = &r
		}
		if c.Mem != nil {
			x := *c.Mem
			x.Reads, x.Writes = slices.Clone(x.Reads), slices.Clone(x.Writes)
			for j := range x.Reads {
				x.Reads[j].Data = id(x.Reads[j].Data)
			}
			c.Mem = &x
		}
		if c.Inst != nil {
			x := *c.Inst
			x.Conns = slices.Clone(x.Conns)
			c.Inst = &x
		}
		each := func(_ string, s *rtl.Sig) { *s = sig(*s) }
		c.Inputs(each)
		c.Buses(each)
		if c.Inst != nil {
			for j := range c.Inst.Conns {
				if x := &c.Inst.Conns[j]; x.Dir == rtl.Out {
					x.Sig = sig(x.Sig)
				}
			}
		}
		c.Y = id(c.Y)
		out.Cells[len(m.Cells)-i] = c
	}
	return &out
}

// TestChecks: every export of a random design passes the checks.
func TestChecks(t *testing.T) {
	for seed := range uint64(60) {
		d := random(t, seed, noLoops)
		rtltest.OneWriteClock(d)
		_, js, blif := exportAll(t, d, export.Options{Texts: texts})
		for _, p := range append(export.CheckJSON(js),
			export.CheckBLIF(blif)...) {
			t.Errorf("seed %d: %s", seed, p)
		}
	}
}

func TestCheckJSONFinds(t *testing.T) {
	good, err := os.ReadFile("testdata/fsm.json")
	fatal(t, err)
	for _, c := range []struct{ from, to, want string }{
		{`"creator"`, `"author"`, "creator is missing"},
		{`"direction": "input"`, `"direction": "in"`, "is not one of"},
		{`"hide_name": 0`, `"hide_name": 2`, "more than 1"},
		{`"hide_name": 0`, `"hide_name": 0.5`, "no integer"},
		{`"bits": [ 2 ]`, `"bits": [ 1 ]`, "not allowed"},
		{`"bits": [ 2 ]`, `"bits": 2`, "no array"},
		{`"bits": [ 2 ]`, `"bits": [ 3 ]`, "no net of the same bits"},
		{`"attributes": {`, `"extra": {}, "attributes": {`, "unknown key"},
		{`"Y": "output"`, `"Y": "input", "Q": "output"`,
			"no connection Q"},
		{`"A": "input"`, `"A": "output"`, "two drivers"},
		{`"port_directions"`, `"port_dirs"`, "unknown key"},
		{`{`, `[`, "invalid character"},
	} {
		bad := strings.Replace(string(good), c.from, c.to, 1)
		if bad == string(good) {
			t.Fatalf("%s is not in the golden file", c.from)
		}
		got := strings.Join(export.CheckJSON([]byte(bad)), "\n")
		if !strings.Contains(got, c.want) {
			t.Errorf("%s -> %s: got %q, want %q", c.from, c.to, got,
				c.want)
		}
	}
}

func TestCheckBLIFFinds(t *testing.T) {
	const head = ".model m\n.inputs a b\n.outputs y\n"
	good := head + ".names a b y\n1- 1\n-1 1\n.end\n"
	if p := export.CheckBLIF([]byte(good)); len(p) > 0 {
		t.Fatal(p)
	}
	for _, c := range []struct{ body, want string }{
		{".names a b y\n1 1\n.end", "bad line of a table"},
		{".names a b y\n12 1\n.end", "bad line of a table"},
		{".names a b y\n11 1\n00 0\n.end", "both 0 and 1"},
		{".names a y\n1 1\n", "without .end"},
		{".latch a y\n.end", "without a clock"},
		{".latch a y xx b 0\n.end", "bad kind"},
		{".latch a y re b 7\n.end", "power-up"},
		{".subckt $_NOT_ A=a A=b Y=y\n.end", "bad connection"},
		{".subckt nothing A=a Y=y\n.end", "no model"},
		{".exdc\n.end", "unknown command"},
		{"1 1\n.end", "unexpected"},
		{".end", "nothing drives y"},
		{".names a y\n1 1\n.names b y\n1 1\n.end", "two drivers"},
		{".names a a\n1 1\n.names a y\n1 1\n.end", "two drivers"},
		{".param X 1\n.end", "without a cell"},
	} {
		got := strings.Join(export.CheckBLIF([]byte(head+c.body)), "\n")
		if !strings.Contains(got, c.want) {
			t.Errorf("%q: got %q, want %q", c.body, got, c.want)
		}
	}
	wide := ".names" + strings.Repeat(" a", 16) + " y\n"
	_, err := export.ReadBLIF([]byte(head + strings.Repeat(wide, 3000)))
	if err == nil || !strings.Contains(err.Error(), "too large") {
		t.Errorf("3000 tables of 65536 entries: %v", err)
	}
	if p := export.CheckBLIF([]byte(".names a\n")); len(p) != 1 {
		t.Errorf("a command outside a model: %v", p)
	}
}

// TestMapped: a netlist for place and route has primitives only.
func TestMapped(t *testing.T) {
	d, _ := example(t, "fsm")
	o := export.Options{Mapped: true}
	_, e1 := export.RTLIL(d, o)
	_, e2 := export.JSON(d, o)
	_, e3 := export.BLIF(d, o)
	for _, err := range []error{e1, e2, e3} {
		if err == nil || !strings.Contains(err.Error(), "primitive") {
			t.Errorf("got %v", err)
		}
	}
	// The netlist synth_ice40 made of this design's RTLIL, with the
	// models of the cells it uses only.
	b, err := os.ReadFile("testdata/fsm.ice40.json")
	fatal(t, err)
	if p := export.CheckJSON(b); len(p) > 0 {
		t.Fatal(p)
	}
	n, err := export.ReadJSON(b)
	fatal(t, err)
	back, err := n.Design("fsm", export.ReadOptions{})
	fatal(t, err)
	out, err := export.JSON(back, o)
	fatal(t, err)
	if p := export.CheckJSON(out); len(p) > 0 {
		t.Fatal(p)
	}
	for _, s := range []string{`"SB_LUT4"`, `"SB_DFFESR"`, `"LUT_INIT"`} {
		if !bytes.Contains(out, []byte(s)) {
			t.Errorf("no %s in the netlist", s)
		}
	}
	for _, f := range []func(*rtl.Design, export.Options) ([]byte, error){
		export.RTLIL, export.BLIF,
	} {
		_, err := f(back, o)
		fatal(t, err)
	}
}

func TestEquivErrors(t *testing.T) {
	m := rtl.NewModule("m")
	d := &rtl.Design{Top: "m", Modules: []*rtl.Module{m}}
	if _, err := export.SBY(d, export.Equiv{}); err == nil {
		t.Error("a design without outputs has a proof")
	}
	id := rtl.NewBuilder(d, m).Port("pad", rtl.InOut, 1)
	m.Nets[id].Tri = true
	for _, f := range []func(*rtl.Design, export.Equiv) ([]byte, error){
		export.SBY, export.EQY,
	} {
		if _, err := f(d, export.Equiv{}); err == nil ||
			!strings.Contains(err.Error(), "inout") {
			t.Errorf("inout port: %v", err)
		}
	}
	if _, err := export.SBY(&rtl.Design{}, export.Equiv{}); err == nil {
		t.Error("no top module")
	}
}

// TestPortChecks: both sides of every harness are held to the ports of
// the design, each way, and the miter to its outputs.
func TestPortChecks(t *testing.T) {
	d := &rtl.Design{Top: "top"}
	b := newStepBuilder(d)
	s := b.Input("a;b", 3)
	b.Output("q", s)
	b.Output("r", s)
	e := export.Equiv{Gate: export.EquivSide{Top: "other"}}
	sby, err := export.SBY(d, e)
	fatal(t, err)
	eqy, err := export.EQY(d, e)
	fatal(t, err)
	for _, top := range []string{"top", "other"} {
		want := "hierarchy -check -top " + top + "\ncd " + top + `
select -assert-count 1 i:a?b s:3 %i o:a?b %d
select -assert-count 1 o:q s:3 %i i:q %d
select -assert-count 1 o:r s:3 %i i:r %d
select -assert-count 3 x:*
cd ..
`
		for name, out := range map[string][]byte{"sby": sby, "eqy": eqy} {
			if strings.Count(string(out), want) != 1 {
				t.Errorf("%s has no\n%s in\n%s", name, want, out)
			}
		}
	}
	if !strings.Contains(string(sby),
		"opt_clean\nselect -assert-count 2 t:$assert\n") {
		t.Errorf("a lost output is no error:\n%s", sby)
	}
	if c := export.PortChecks("m", []export.PortShape{
		{Name: "io", Width: 1, Dir: rtl.InOut},
	}); c[1] != "select -assert-count 1 i:io s:1 %i o:io %i" {
		t.Error(c)
	}
}

// TestNames: an identifier leads back to the name it was made of, and
// is one that every format can hold.
func TestNames(t *testing.T) {
	check(t, "u0.gen(3).q", "$add$q", "u0.$add$q", "a b", "é", "a%20b",
		"$%", `\x\`, "$", `\`, ".", "$.x", "q[3]", "\x00", "\n")
}

func FuzzNames(f *testing.F) {
	f.Add("u0.$add$q")
	f.Fuzz(func(t *testing.T, s string) {
		if s != "" { // no net or cell is called that
			check(t, s)
		}
	})
}

func check(t *testing.T, names ...string) {
	t.Helper()

	seen := map[string]string{}
	for _, s := range names {
		id := export.ID(s)
		if back, ok := export.Name(id); !ok || back != s {
			t.Errorf("%q: %q leads to %q, %v", s, id, back, ok)
		}
		if old, ok := seen[id]; ok {
			t.Errorf("%q and %q are both %q", old, s, id)
		}
		seen[id] = s
		if len(id) < 2 || id[0] != '\\' && id[0] != '$' ||
			strings.ContainsFunc(id, func(r rune) bool {
				return r <= ' ' || r > '~' || r == '"' || r == '#'
			}) {
			t.Errorf("%q: bad identifier %q", s, id)
		}
	}
}

func seeds(f *testing.F, ext string) {
	f.Helper()

	files, err := filepath.Glob("testdata/*." + ext)
	if err != nil || len(files) == 0 {
		f.Fatal(err, "no seeds")
	}
	for _, n := range files {
		b, err := os.ReadFile(n)
		if err != nil {
			f.Fatal(err)
		}
		f.Add(b)
	}
}

// fuzzRead: a reader never panics, and what becomes a design is valid
// and can be written.
func fuzzRead(f *testing.F, read func([]byte) (*export.Netlist, error)) {
	f.Helper()

	f.Fuzz(func(t *testing.T, src []byte) {
		n, err := read(src)
		if err != nil {
			return
		}
		n.RTLIL()
		n.JSON()
		d, err := n.Design("", export.ReadOptions{})
		if err != nil {
			return
		}
		if err := rtl.Validate(d); err != nil {
			t.Fatal(err)
		}
		if _, err := export.RTLIL(d, export.Options{}); err != nil {
			t.Log(err) // a collision rule no format has
		}
	})
}

// TestMutations is a short fuzz run with a fixed seed.
func TestMutations(t *testing.T) {
	r := rtltest.NewRand(1)
	for _, c := range []struct {
		ext  string
		read func([]byte) (*export.Netlist, error)
	}{
		{"il", export.ReadRTLIL}, {"json", export.ReadJSON},
		{"blif", export.ReadBLIF},
	} {
		read := 0
		for i := range 600 {
			src, err := os.ReadFile("testdata/" + examples[i%3] + "." + c.ext)
			fatal(t, err)
			for range 1 + r.Intn(3) {
				at := r.Intn(len(src))
				end := min(len(src), at+r.Intn(60))
				switch r.Intn(3) {
				case 0:
					src[at] = byte(r.Intn(256))
				case 1:
					src = slices.Delete(src, at, end)
				case 2:
					src = slices.Insert(src, at, src[at:end]...)
				}
			}
			export.CheckJSON(src)
			n, err := c.read(src)
			if err != nil {
				continue
			}
			read++
			n.JSON()
			n.RTLIL()
			if d, err := n.Design("", export.ReadOptions{}); err == nil {
				fatal(t, rtl.Validate(d))
			}
		}
		if read == 0 {
			t.Errorf("%s: no mutation was read", c.ext)
		}
	}
}

func FuzzReadRTLIL(f *testing.F) {
	seeds(f, "il")
	fuzzRead(f, export.ReadRTLIL)
}

func FuzzCheckJSON(f *testing.F) {
	seeds(f, "json")
	f.Fuzz(func(_ *testing.T, src []byte) { export.CheckJSON(src) })
}

func FuzzReadJSON(f *testing.F) {
	seeds(f, "json")
	fuzzRead(f, export.ReadJSON)
}

func FuzzReadBLIF(f *testing.F) {
	seeds(f, "blif")
	fuzzRead(f, export.ReadBLIF)
}

// TestGHDL reads the netlists GHDL makes of the examples, as Yosys 0.72
// writes them:
//
//	yosys -m ghdl -p "ghdl --std=08 X.vhd -e X; memory_collect;
//	    write_rtlil X.ghdl.il"
//
// GoHard's design must refine them, and a changed one must not.
func TestGHDL(t *testing.T) {
	for _, name := range examples {
		b, err := os.ReadFile("testdata/" + name + ".ghdl.il")
		fatal(t, err)
		n, err := export.ReadRTLIL(b)
		fatal(t, err)
		gold, err := n.Design(name, export.ReadOptions{})
		fatal(t, err)
		gate, _ := example(t, name)
		bits := 0
		for seed := range uint64(20) {
			n, unknown, err := rtltest.Refines(gold, gate, seed, 200)
			if err != nil || unknown > 0 {
				t.Fatalf("%s: seed %d: %d unknown, %v", name, seed,
					unknown, err)
			}
			bits += n
		}
		if bits < 1000 {
			t.Errorf("%s: only %d bits compared", name, bits)
		}
	}
	b, err := os.ReadFile("testdata/counter.ghdl.il")
	fatal(t, err)
	bad := bytes.Replace(b, []byte("4'0001"), []byte("4'0011"), 1)
	n, err := export.ReadRTLIL(bad)
	fatal(t, err)
	gold, err := n.Design("counter", export.ReadOptions{})
	fatal(t, err)
	gate, _ := example(t, "counter")
	if _, _, err := rtltest.Refines(gold, gate, 1, 200); err == nil {
		t.Error("a counter by 3 is refined by one by 1")
	}
}
