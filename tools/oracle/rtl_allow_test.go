package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v3/internal/rtl/export"
)

// realSides are the sides of the proofs that need no tool, by the names of
// sideRules.
func realSides(t *testing.T) map[string][]byte {
	t.Helper()
	x, _ := sliceDesign(t, "soc")
	ps, err := unboundedProofs(x)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]byte{}
	for _, p := range ps {
		design, _, _ := strings.Cut(p.name, " ")
		for _, f := range p.files {
			if p.want == "PASS" && f.name == "gohard.il" {
				out[design+" ir"] = f.data
			}
			if p.want == "PASS" && f.name == "good.json" {
				out[design+" netlist"] = f.data
			}
		}
	}
	return out
}

// TestAllowed: the list has the real designs, and refuses each change that
// no script may see.
func TestAllowed(t *testing.T) {
	texts := realSides(t)
	if len(texts) < 4 {
		t.Fatalf("only %d sides", len(texts))
	}
	made := map[string]int{}
	for _, name := range sortedKeys(texts) {
		if err := allowedText(name, texts[name]); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		times := 12
		if strings.HasPrefix(name, "soc") {
			times = 1
		}
		for _, k := range mutations {
			for i := range times {
				what, text, _, err := mutate(name, texts[name], k, i)
				if err != nil {
					t.Fatalf("%s: %s: %v", name, k.kind, err)
				}
				if what == "" {
					break
				}
				made[k.kind]++
				if bytes.Equal(text, texts[name]) {
					t.Errorf("%s: %s: %s changes nothing", name, k.kind,
						what)
				}
				err = allowedText(name, text)
				if k.refused && err == nil {
					t.Errorf("%s: %s: %s is allowed", name, k.kind, what)
				}
				if testing.Verbose() {
					t.Logf("%s | %s | %s | %v", name, k.kind, what, err)
				}
			}
		}
	}
	for _, k := range mutations {
		if made[k.kind] == 0 {
			t.Errorf("no side has a place for %s", k.kind)
		}
	}
}

// TestReadSide: nothing in a file is lost before the list reads it.
func TestReadSide(t *testing.T) {
	texts := realSides(t)
	il, js := string(texts["bram ir"]), string(texts["bram netlist"])
	for _, c := range []struct{ name, file, text, want string }{
		{"a comment", "gohard.il", "# x\n" + il, "not what GoHard"},
		{"a process", "gohard.il", change(t, il, "\nend\n",
			"\n  process $p\n  end\nend\n"), "process"},
		{"a memory object", "gohard.il", change(t, il, "\nend\n",
			"\n  memory width 8 size 4 \\m\nend\n"), "memory"},
		{"a key twice", "good.json", change(t, js, `"creator":`,
			`"creator": "", "creator":`), "two keys creator"},
		{"another key", "good.json", change(t, js, `"creator":`,
			`"models": {}, "creator":`), "models"},
		{"more text", "good.json", js + "{}", ""},
		// Yosys reads the number as 2, which is another net.
		{"a net above an int", "good.json", strings.ReplaceAll(js,
			"[ 2 ]", "[ 4294967298 ]"), "is not allowed"},
	} {
		if _, err := readSide(c.file, []byte(c.text), true); err == nil ||
			!strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}

// ruleCells is a design whose cells are those of the text. s has one bit
// more than it needs, so that an index may be outside of a.
const ruleCells = `
module \t
  wire width 3 input 1 \s
  wire width 8 input 2 \a
  wire output 3 \y
  wire input 4 \clk
  wire width 2 \is
  wire width 6 \n
%s
end
`

// ruleCell returns a cell with two inputs, or a $shiftx.
func ruleCell(typ, id, a, b, y string, wa, wb, wy, sign int) string {
	return fmt.Sprintf(`  cell %s \%s
    parameter \A_SIGNED %d
    parameter \A_WIDTH %d
    parameter \B_SIGNED %[3]d
    parameter \B_WIDTH %[5]d
    parameter \Y_WIDTH %d
    connect \A %s
    connect \B %s
    connect \Y %s
  end
`, typ, id, sign, wa, wb, wy, a, b, y)
}

// TestCellRules: what the list says of single cells, which the designs do
// not have in a wrong form.
func TestCellRules(t *testing.T) {
	r := sideRule{top: "t", init: true, ports: []proofPort{
		{"s", 3, false}, {"a", 8, false}, {"y", 1, true},
		{"clk", 1, false}}}
	shiftx := func(b string, w int) string {
		return ruleCell("$shiftx", "x", `\a`, b, `\y`, 8, w, 1, 0)
	}
	mul := func(a, b string, wa int) string {
		return ruleCell("$mul", "m", a, b, `\n`, wa, 6, 6, 0) +
			shiftx(`\n`, 6)
	}
	pmux := func(b string, wb, sign int) string {
		return ruleCell("$eq", "e0", `\s`, "3'111", `\is [0]`, 3, 3, 1,
			sign) + ruleCell("$eq", "e1", `\s`, b, `\is [1]`, 3, wb, 1,
			sign) + `  cell $pmux \p
    parameter \S_WIDTH 2
    parameter \WIDTH 1
    connect \A 1'0
    connect \B \a [1:0]
    connect \S \is
    connect \Y \y
  end
`
	}
	// A module r with an output Q, which is no register.
	sub := func(d string) string {
		return `  attribute \init 1'1
  wire \q
  connect \y \q
` + d + "end\nmodule \\r\n  wire output 1 \\Q\n  connect \\Q 1'0\n"
	}
	for _, c := range []struct{ name, cells, want string }{
		{"an index inside", shiftx(`\s`, 3), ""},
		{"a constant inside", shiftx("6'000111", 6), ""},
		{"a constant outside", shiftx("6'001000", 6), "it may be 8"},
		{"a long constant", shiftx("40'1"+strings.Repeat("0", 39), 40),
			"it may be 2147483648"},
		{"any index", shiftx(`{ 1'0 \a [4:0] }`, 6), "it may be 31"},
		{"a product inside", mul(`\s [1:0]`, "6'000010", 2), ""},
		{"a product outside", mul(`\s`, "6'000010", 3), "it may be 14"},
		{"a product too long", mul(`\s`, "6'011111", 3),
			"it may be 63"},
		{"a sum inside", ruleCell("$add", "m", `\s [1:0]`, "3'100",
			`\n`, 2, 3, 6, 0) + shiftx(`\n`, 6), ""},
		{"a sum outside", ruleCell("$add", "m", `\s`, "3'001", `\n`,
			3, 3, 6, 0) + shiftx(`\n`, 6), "it may be 8"},
		{"a sum with signs", ruleCell("$add", "m", `\s [1:0]`, "3'100",
			`\n`, 2, 3, 6, 1) + shiftx(`\n`, 6), "it may be 63"},
		{"an index below 0", strings.Replace(shiftx(`\s`, 3),
			`\B_SIGNED 0`, `\B_SIGNED 1`, 1), "less than 0"},

		{"two selects", pmux("3'011", 3, 0), ""},
		{"two selects without signs", pmux("2'11", 2, 0), ""},
		{"a sign makes them one", pmux("2'11", 2, 1),
			"no comparison with a constant"},

		{"a module Q with an init", sub("  cell \\r \\i\n" +
			"    connect \\Q \\q\n  end\n"), "is no register"},
		{"a module with the name of a cell", strings.ReplaceAll(
			ruleCell("$xor", "x", `\a [0]`, `\a [1]`, `\y`, 1, 1, 1, 0),
			"cell $xor", `cell \$xor`), `\$xor is not on the list`},
	} {
		n, err := export.ReadRTLIL(fmt.Appendf(nil, ruleCells, c.cells))
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		err = r.allowed(n)
		if (err == nil) != (c.want == "") ||
			err != nil && !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}

// TestChecksHash: the hash of the proofs covers the code of their checks,
// but no comment, and every file of the section is there or known to have
// none.
func TestChecksHash(t *testing.T) {
	code := func(s string) string {
		b, err := codeOf([]byte(s))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	src := "package p\n\n// F is.\nfunc F() string { return `prove; x` }\n"
	if code(src) != code("// p\n"+change(t, src, "// F is.",
		"// F was, /* once */")) {
		t.Error("a comment changes the code")
	}
	if code(src) == code(change(t, src, "prove", "print")) {
		t.Error("a command does not change the code")
	}
	if code(src) == code(change(t, src, "prove; x", "prove;  x")) {
		t.Error("a blank in a string does not change the code")
	}
	if code("package p\n\nvar x = f(1,\n\t2,\n)\n") !=
		code("package p\n\nvar x = f(1, 2)\n") {
		t.Error("the layout changes the code")
	}
	if _, err := codeOf([]byte("package")); err == nil {
		t.Error("no Go is code")
	}
	x, err := loadCtx("../..")
	if err != nil {
		t.Fatal(err)
	}
	a, err := checksHash(x, checkSources...)
	if err != nil {
		t.Fatal(err)
	}
	if b, err := checksHash(x, checkSources[1:]...); err != nil || a == b {
		t.Error("a file without a part in the hash", err)
	}
	if _, err := checksHash(x, "tools/oracle/none.go"); err == nil {
		t.Error("a file that is not there has a hash")
	}
	runs, err := withChecks(x, []equivRun{{name: "a"}})
	if err != nil || runs[0].hash() == (equivRun{name: "a"}).hash() {
		t.Error("the hash of a proof does not cover the checks", err)
	}
	// rtl_checks.go is what makes the hash; the others are of other
	// recordings.
	// rtl_reasons.go says why, which changes no result.
	other := []string{
		"rtl_reasons.go",
		"rtl.go",
		"rtl_cases.go",
		"rtl_cells.go",
		"rtl_checks.go",
		"rtl_ice40.go",
		"rtl_run.go",
		"rtl_techmap.go",
	}
	files, err := filepath.Glob("rtl*.go")
	if err != nil || len(files) == 0 {
		t.Fatal(files, err)
	}
	for _, f := range files {
		in := "tools/oracle/" + f
		if !strings.HasSuffix(f, "_test.go") &&
			!slices.Contains(other, f) &&
			!slices.Contains(checkSources, in) &&
			!slices.Contains(mutantSources, in) {
			t.Errorf("no hash covers %s", f)
		}
	}
}

// TestGiven: a problem that has lost something is an error.
func TestGiven(t *testing.T) {
	dir := t.TempDir()
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text),
			0o644); err != nil {
			t.Fatal(err)
		}
	}
	wrong := func(what, want string, err error) {
		t.Helper()
		if want == "" && err != nil || want != "" && (err == nil ||
			!strings.Contains(err.Error(), want)) {
			t.Errorf("%s: %v", what, err)
		}
	}
	p := &proofRun{dir: dir}
	write("miter.aig", "aig 9 3 1 2 5\n")
	wrong("as it is", "", p.miter(3, 2, 0))
	wrong("an output less", "3 inputs and 2 outputs", p.miter(3, 3, 0))
	wrong("an input less", "3 inputs and 2 outputs", p.miter(4, 2, 0))
	wrong("a claim less", "3 inputs and 2 outputs", p.miter(3, 2, 1))
	write("miter.aig", "aig\n")
	wrong("no AIGER", "begins with", p.miter(3, 2, 0))

	ports := []proofPort{{"a", 2, false}, {"q", 1, true}}
	const text = "; yosys-smt2-input a 2\n; yosys-smt2-output q 1\n" +
		"; yosys-smt2-memory m 1 2 1 1 sync\n; yosys-smt2-wire w 1\n"
	m := "memory m 1 2 1 1 sync"
	wrong("as it is", "", smt("s", []byte(text), ports, m))
	wrong("no memory", "has the memory", smt("s", []byte(text), ports))
	wrong("no output", "s has no output q 1", smt("s",
		[]byte(change(t, text, "output q 1", "wire q 1")), ports, m))
	wrong("a narrow port", "has the input a 1", smt("s",
		[]byte(change(t, text, "input a 2", "input a 1")), ports, m))
	wrong("no register", "s has no register r 1", smt("s", []byte(text),
		ports, m, "register r 1"))

	top := &topModule{}
	top.sides[0] = ports
	side := func(cells, q string) string {
		return `{"modules": {"soc": {"attributes": {}, "ports": {` +
			`"a": {"direction": "input", "bits": [2, 3]}, ` +
			`"q": {"direction": "output", "bits": [` + q + `]}}, ` +
			`"cells": {` + cells + `}, "netnames": {}}}}`
	}
	const reg = `"r": {"type": "$_DFF_P_", "connections": ` +
		`{"C": [2], "D": [3], "Q": [4]}}`
	given := func() error {
		return p.systemGiven(top, 0, "s.json", "none", true,
			map[string]string{})
	}
	write("s.json", side(reg, "4"))
	wrong("a register more", "has 1 registers, the design 0", given())
	const inv = `"n": {"type": "$_NOT_", "connections": ` +
		`{"A": [2], "Y": [4]}}`
	write("s.json", side(inv, "4"))
	wrong("as it is", "", given())
	write("s.json", side(inv, "5"))
	wrong("an open output", "q is open", given())
	write("s.json", side(inv, `"0"`))
	wrong("a constant output", "q is 0, not .", given())
	write("s.json", change(t, side(inv, "4"), `"q"`, `"p"`))
	wrong("an output less", "port q", given())
	write("s.json", side(change(t, inv, "$_NOT_", "$mem_v2"), "4"))
	wrong("a memory", "has the memory", given())
	write("s.json", side("", "4"))
	wrong("nothing", "is empty", given())
}

// TestPairs: the problem of the equivalence passes has every register of
// both sides in a pair, and every output is one.
func TestPairs(t *testing.T) {
	ports := []proofPort{{"d", 1, false}, {"q", 1, true}}
	const il = `module \macc
  wire input 1 \d
  wire output 2 \q
  cell $dff $r
    parameter \CLK_POLARITY 1'1
    parameter \WIDTH 1
    connect \CLK \d
    connect \D \d
    connect \Q \q
  end
end
`
	n, err := export.ReadRTLIL([]byte(il))
	if err != nil {
		t.Fatal(err)
	}
	const text = `{"modules": {"equiv": {"ports": {` +
		`"d": {"direction": "input", "bits": [2]}, ` +
		`"q": {"direction": "output", "bits": [5]}}, "cells": {` +
		`"a": {"type": "$_DFF_P_", "connections": {"Q": [3]}}, ` +
		`"b": {"type": "$_DFF_P_", "connections": {"Q": [4]}}, ` +
		`"e": {"type": "$equiv", "connections": ` +
		`{"A": [3], "B": [4], "Y": [5]}}}, "netnames": {}}}}`
	p := &proofRun{dir: t.TempDir(), sides: map[string]*export.Netlist{
		"macc ir": n, "macc ghdl": n}}
	for _, c := range []struct{ what, old, new, want string }{
		{"as it is", "equiv", "equiv", ""},
		{"a register without a pair", `"B": [4]`, `"B": [3]`,
			"the register b is in no pair"},
		{"a register less", `"b": {"type": "$_DFF_P_"`,
			`"b": {"type": "$_NOT_"`, "1 registers in 1 pairs"},
		{"an output that is no pair", `"bits": [5]`, `"bits": [3]`,
			"bit 0 of q is not compared"},
		{"an output less", `"q": {`, `"p": {`, "port q"},
	} {
		if err := os.WriteFile(filepath.Join(p.dir, "pairs.json"),
			[]byte(change(t, text, c.old, c.new)), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := p.pairs("macc ghdl", "macc ir", ports); c.want == "" &&
			err != nil || c.want != "" && (err == nil ||
			!strings.Contains(err.Error(), c.want)) {
			t.Errorf("%s: %v", c.what, err)
		}
	}
}
