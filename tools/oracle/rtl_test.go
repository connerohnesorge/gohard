package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v3/internal/rtl"
	"github.com/connerohnesorge/gohard/v3/internal/rtl/rtltest"
)

func rtlCase1(t *testing.T) (rtlCase, *rtlRun) {
	t.Helper()
	c := rtlCase{name: "add", d: rtltest.Single(3, rtl.Add), seed: 3}
	r, err := runRTL(c, c.d, false)
	if err != nil {
		t.Fatal(err)
	}
	return c, r
}

// TestCompareRTL: the law has one direction, and one wrong bit is
// enough.
func TestCompareRTL(t *testing.T) {
	_, r := rtlCase1(t)
	n, err := compareRTL(r, r.res, true)
	if err != nil || n.bits == 0 || n.unknown != 0 {
		t.Fatalf("the reference against itself: %v, %v", n, err)
	}
	change := func(f func(b byte) byte) [][]rtl.Const {
		out := make([][]rtl.Const, len(r.res))
		for i := range out {
			out[i] = slices.Clone(r.res[i])
		}
		last := out[len(out)-1]
		last[0] = rtl.Const([]byte{f(last[0][0])}) + last[0][1:]
		return out
	}
	n, err = compareRTL(r, change(func(byte) byte { return 'x' }), true)
	if err != nil || n.unknown != 1 {
		t.Errorf("an x: %v, %v", n, err)
	}
	if _, err := compareRTL(r, change(func(b byte) byte {
		return b ^ 1
	}), true); err == nil {
		t.Error("a wrong bit is no mismatch")
	}
	if _, err := compareRTL(r, r.res[1:], true); err == nil {
		t.Error("a missing step is no mismatch")
	}
}

// TestCheckRTL: a recording is stale once the design, an export or the
// evaluator changes, and one that compares nothing is none.
func TestCheckRTL(t *testing.T) {
	c, r := rtlCase1(t)
	f, err := rtlExport(c)
	if err != nil {
		t.Fatal(err)
	}
	n, _ := compareRTL(r, r.res, true)
	s := n.String()
	good := strings.Join([]string{"add", f.hash(), s, s, s, s}, " ")
	if p := checkRTL([]rtlCase{c}, []byte(rtlHeader+good)); len(p) > 0 {
		t.Fatal(p)
	}
	other := c
	other.d = rtltest.Single(4, rtl.Add)
	for _, x := range []struct {
		name, line string
		c          rtlCase
	}{
		{"another design", good, other},
		{"no line", "", c},
		{"another name", strings.Replace(good, "add", "sub", 1), c},
		{"no result", strings.Replace(good, s, "-", 1), c},
		{"nothing compared", strings.Replace(good, s, "0/0", 1), c},
		{"an unknown bit", strings.Replace(good, "/0", "/1", 1), c},
	} {
		if p := checkRTL([]rtlCase{x.c}, []byte(x.line)); len(p) == 0 {
			t.Errorf("%s: no problem", x.name)
		}
	}
}

// TestRTLCoversKinds: every cell kind has cases that compare it.
func TestRTLCoversKinds(t *testing.T) {
	seen := map[rtl.Kind]bool{}
	for _, g := range rtlGroups {
		if g.name == "random" {
			continue
		}
		for _, c := range g.cases() {
			for _, m := range c.d.Modules {
				for i := range m.Cells {
					seen[m.Cells[i].Kind] = true
				}
			}
		}
	}
	for _, k := range rtl.Kinds() {
		switch k {
		case rtl.Inst, rtl.Assert, rtl.Assume, rtl.Cover:
			continue // random designs have instances; no output shows a property
		}
		if !seen[k] {
			t.Errorf("no case for %s", k)
		}
	}
}

// TestReadSimVCD reads what Yosys 0.72 writes: the first time is 0 and
// a value stays until it changes.
func TestReadSimVCD(t *testing.T) {
	r := &rtlRun{
		out: []rtl.Net{{Name: "q", Width: 3}, {Name: "a b", Width: 1}},
		res: make([][]rtl.Const, 3),
	}
	vcd := `$scope module top $end
$var wire 3 n1 q [2:0] $end
$var wire 1 n2 a%20b $end
$scope module u0 $end
$var wire 3 n3 q [2:0] $end
$upscope $end
$upscope $end
#0
b10 n1
b1 n2
b111 n3
#10
#20
bxxz n1
#50
b0 n2
#60
`
	got, err := readSimVCD(r, []byte(vcd))
	if err != nil {
		t.Fatal(err)
	}
	want := [][]rtl.Const{{"010", "1"}, {"xxz", "1"}, {"xxz", "0"}}
	if !slices.EqualFunc(got, want, slices.Equal) {
		t.Errorf("got %v, want %v", got, want)
	}
	if _, err := readSimVCD(r, []byte("#0\n")); err == nil {
		t.Error("missing outputs are no error")
	}
}

func TestPathSources(t *testing.T) {
	n, m, err := pathSources([]byte(`{"critical_paths": [{"path": [
{"type": "logic"}, {"net": "a", "sources": ["rtl/a.vhd:3.1-3.2"]},
{"net": "b", "sources": ["cells_map.v:6.1-6.2"]}, {"net": "c"}]}]}`))
	if n != 3 || m != 1 || err != nil {
		t.Errorf("%d nets, %d traced, %v", n, m, err)
	}
}

// TestEquivStale: another harness, or a fault that a proof missed, is a
// problem.
func TestEquivStale(t *testing.T) {
	root, err := findRoot()
	if err != nil {
		t.Fatal(err)
	}
	x := &ctx{root: root}
	b, err := os.ReadFile(filepath.Join(root, rtlOracleDir, "equiv.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if p := checkEquiv(x, b); len(p) > 0 {
		t.Fatal(p)
	}
	for _, c := range [][2]string{
		{"FAIL", "PASS"}, {"PASS", "FAIL"}, {"counter", "x"},
	} {
		bad := strings.Replace(string(b), c[0], c[1], 1)
		if p := checkEquiv(x, []byte(bad)); len(p) != 1 {
			t.Errorf("%v: %v", c, p)
		}
	}
}

func TestToolVersions(t *testing.T) {
	for _, c := range [][3]string{
		{"yosys", "Yosys 0.72+post (git sha1 v0.72)", "0.72+post"},
		{"z3", "Z3 version 5.4.1 - 64 bit", "5.4.1"},
		{"iverilog", "Icarus Verilog version 12.0 (stable) ()", "12.0"},
		{"nextpnr-ice40", `"nextpnr-ice40" -- Next Generation Place and ` +
			`Route (Version 0.11.1)`, "0.11.1"},
		{"sby", "unknown SBY version", "unknown"},
	} {
		if v, err := parseVersion(c[0], c[1]+"\nmore"); v != c[2] {
			t.Errorf("%s: %q, %v", c[0], v, err)
		}
	}
}
