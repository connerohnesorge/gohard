package main

import (
	"crypto/sha256"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var slow = flag.Bool("oracle.slow", false,
	"simulate the slow FPGA designs again")

// TestSlowVectors is the part of the icesim check that takes minutes:
// the simulator still gives the vectors that the bitstream of a slow
// design was compared with. scripts/ci/fpga-slice.sh runs it.
func TestSlowVectors(t *testing.T) {
	if !*slow {
		t.Skip("takes minutes; run with -args -oracle.slow")
	}
	x, _ := sliceDesign(t, "")
	n := 0
	for _, d := range x.man.FPGA {
		if !d.Slow {
			continue
		}
		n++
		vec, err := simVectors(x, d)
		if err != nil {
			t.Fatal(err)
		}
		want := fmt.Sprintf(" vectors %x cycles ", sha256.Sum256(vec))
		if !strings.Contains(sliceGolden(t, x, d, "icesim.txt"), want) {
			t.Errorf("%s: other vectors", d.Name)
		}
	}
	if n == 0 {
		t.Error("no slow design")
	}
}

func sliceDesign(t *testing.T, name string) (*ctx, fpgaDesign) {
	t.Helper()
	root, err := findRoot()
	if err != nil {
		t.Fatal(err)
	}
	x, err := loadCtx(root)
	if err != nil {
		t.Fatal(err)
	}
	d := x.fpga(name)
	return x, d
}

func sliceGolden(t *testing.T, x *ctx, d fpgaDesign, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(x.root,
		filepath.FromSlash(d.Path), "golden", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// change replaces the first old in s, which must be there.
func change(t *testing.T, s, old, by string) string {
	t.Helper()
	if !strings.Contains(s, old) {
		t.Fatalf("no %q in the recording", old)
	}
	return strings.Replace(s, old, by, 1)
}

// TestFmaxGates: the recording passes, and one of another netlist or
// with a number behind a gate of #107 does not.
func TestFmaxGates(t *testing.T) {
	x, d := sliceDesign(t, "blinky_fsm")
	text := sliceGolden(t, x, d, "fmax.txt")
	if p := checkFmax(x, d, text); len(p) > 0 {
		t.Fatal(p)
	}
	own := func(col int, v string) string {
		lines := strings.Split(text, "\n")
		f := strings.Fields(lines[0])
		f[col] = v
		lines[0] = strings.Join(f, " ")
		return strings.Join(lines, "\n")
	}
	for _, c := range []struct{ name, text, want string }{
		{"empty", "", "two lines"},
		{"netlist", own(3, "0"), "another netlist"},
		{"slow", own(10, "80.00"), "MHz"},
		{"LUTs", own(5, "20/6/2/0/0"), "more cells"},
		{"registers", own(5, "9/60/2/0/0"), "more cells"},
		{"RAMs", own(5, "9/6/2/1/0"), "more cells"},
		{"source", own(19, "1"), "have a source"},
	} {
		p := checkFmax(x, d, c.text)
		if len(p) != 1 || !strings.Contains(p[0], c.want) {
			t.Errorf("%s: %v", c.name, p)
		}
	}
}

// TestSliceStale: icesim.txt must be of these sources, vectors,
// netlists and bitstreams, and every fault must have been noticed.
func TestSliceStale(t *testing.T) {
	x, d := sliceDesign(t, "blinky_fsm")
	text := sliceGolden(t, x, d, "icesim.txt")
	check := func(d fpgaDesign, text string) []string {
		return checkSlice(x, d, goldenFile{"icesim.txt", []byte(text)})
	}
	if p := check(d, text); len(p) > 0 {
		t.Fatal(p)
	}
	for _, c := range []struct{ old, by, want string }{
		{"inputs ", "inputs 0", "other sources"},
		{"up5k seed 1 netlist ", "up5k seed 1 netlist 0", "no verdict"},
		{" bitstream ", " bitstream 0", "no verdict"},
		{" vectors ", " vectors 0", "no verdict"},
		{"cycles 10000", "cycles 9999", "no verdict"},
		{"hx1k seed 5 ", "hx1k seed 6 ", "no verdict"},
		{"noticed 9", "noticed 8", "8 of 9 faults"},
		{"up5k seed 1 faults 9 noticed 9\n", "", "0 of 0 faults"},
	} {
		p := check(d, change(t, text, c.old, c.by))
		if len(p) != 1 || !strings.Contains(p[0], c.want) {
			t.Errorf("%q: %v", c.by, p)
		}
	}
	// Of a slow design the vectors are not made again; the rest holds.
	d.Slow = true
	if p := check(d, change(t, text, " vectors ", " vectors 0")); len(
		p) > 0 {
		t.Error(p)
	}
	if p := check(d, change(t, text, " netlist ",
		" netlist 0")); len(p) != 1 {
		t.Error(p)
	}
}

// TestSlowBuild: the netlist of a design without a replay is compared
// with its record.
func TestSlowBuild(t *testing.T) {
	x, d := sliceDesign(t, "blinky_fsm")
	b := d.Builds[0]
	rec := sliceGolden(t, x, d, recordName(b))
	if err := checkSlow(x, d, b, []byte(rec)); err != nil {
		t.Fatal(err)
	}
	const field = `"netlist_sha256": "`
	at := strings.Index(rec, field) + len(field)
	if at < len(field) {
		t.Fatal("the record has no hash of the netlist")
	}
	bad := rec[:at] + strings.Repeat("0", 64) + rec[at+64:]
	if err := checkSlow(x, d, b, []byte(bad)); err == nil {
		t.Error("another netlist passes")
	}
	// Without the submodule there is nothing to compare.
	d.Trees = []fpgaTree{{From: "testdata/none", To: "core"}}
	if err := checkSlow(x, d, b, []byte(bad)); err != nil {
		t.Error(err)
	}
	own, trees, err := d.inputsHash(x)
	if err != nil || own == "" || trees != "" {
		t.Errorf("%q, %q, %v", own, trees, err)
	}
	// A tree goes to its place, without what is omitted.
	d.Trees = []fpgaTree{{From: "testdata/fpga/tally", To: "core",
		Omit: []string{"tally.vhd"}}}
	files, _, err := d.projectFiles(x)
	if err != nil || files["core/gohard.yaml"] == nil ||
		files["core/tally.vhd"] != nil {
		t.Errorf("%d files, %v", len(files), err)
	}
}

// TestSliceProofs: the recorded proofs are of these designs, and a
// fault that a proof did not find is a problem.
func TestSliceProofs(t *testing.T) {
	x, _ := sliceDesign(t, "blinky_fsm")
	b, err := os.ReadFile(filepath.Join(x.root, rtlOracleDir,
		"slice.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if p := checkSliceProofs(x, b); len(p) > 0 {
		t.Fatal(p)
	}
	for _, c := range [][2]string{
		{"FAIL", "PASS"}, {"PASS", "FAIL"}, {"carry", "x"},
	} {
		if p := checkSliceProofs(x, []byte(change(t, string(b), c[0],
			c[1]))); len(p) != 1 {
			t.Errorf("%v: %v", c, p)
		}
	}
}

// TestSliceVectors: vectors that leave an address line at 0 are refused,
// as they would not notice a wrong one.
func TestSliceVectors(t *testing.T) {
	const head = "clock c\nin a:2\nout q\n"
	if _, err := sliceVectors([]byte(head +
		"00 | 0\n11 | 1\n")); err != nil {
		t.Error(err)
	}
	if _, err := sliceVectors([]byte(head + "00 | 0\n01 | 1\n")); err ==
		nil || !strings.Contains(err.Error(), "never change a[1]") {
		t.Error(err)
	}
	if _, err := sliceVectors(nil); err == nil {
		t.Error("no vectors pass")
	}
}
