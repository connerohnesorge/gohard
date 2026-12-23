package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// TestOutcome: only a verdict is one.
func TestOutcome(t *testing.T) {
	bad := errors.New("yosys: ...\nERROR: the port q is gone\nmore")
	for _, c := range []struct {
		verdict, why string
		err          error
		want         string
	}{
		{"FAIL", "", nil, "refuted"},
		{"FAIL", "a name", nil, "refuted"},
		{"PASS", "", nil, "proved"},
		{"PASS", "a name", nil, "proved: a name"},
		{"", "a name", bad, "stopped: ERROR: the port q is gone"},
		{"", "", fmt.Errorf("yosys: %w", errLimit), "undecided"},
		{"", "", errors.New("yosys-abc: nothing"), "undecided"},
		{"", "", errors.New("z3: unknown"), "undecided"},
		{"", "", errors.New("sby: x\nDONE (UNKNOWN, rc=4)"), "undecided"},
	} {
		if got, err := outcome(c.verdict, c.why, c.err); err != nil ||
			got != c.want {
			t.Errorf("%v: %q %v", c, got, err)
		}
	}
	if _, err := outcome("", "", &refusal{bad}); err == nil {
		t.Error("a mutant that the list refuses is a result")
	}
}

// TestMutants: the recording is of these designs and checks, and says of
// each mutant what became of it.
func TestMutants(t *testing.T) {
	x, _ := sliceDesign(t, "soc")
	if !x.fpga("soc").present(x) {
		t.Skip("testdata/neorv32 is not checked out")
	}
	b, err := os.ReadFile(filepath.Join(x.root, rtlOracleDir,
		"mutants.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if p := checkMutants(x, b); len(p) > 0 {
		t.Fatal(strings.Join(p, "\n"))
	}
	const side = "bram ghdl>gohard, bram ir: "
	for _, c := range []struct{ old, new, want string }{
		{"sources ", "sources 0", "of other checks"},
		{side, side + "cell gone: x: proved\n" + side, "nobody said why"},
		{side, side + "cell gone: x: undecided\n" + side,
			"nobody said why"},
		{side, side + "cell gone: x: PASS\n" + side, "cell gone: x: PASS"},
		{side, "bram of others, bram ir: ", "bram of others"},
		{side + "none: all of it: proved", side + "none: all of it: refuted",
			"none: all of it"},
	} {
		p := checkMutants(x, []byte(change(t, string(b), c.old, c.new)))
		if len(p) != 1 || !strings.Contains(p[0], c.want) {
			t.Errorf("%s: %q", c.new, p)
		}
	}
	var few []string
	for l := range strings.Lines(string(b)) {
		if !strings.HasPrefix(l, side) {
			few = append(few, l)
		}
	}
	if p := checkMutants(x, []byte(strings.Join(few,
		""))); len(p) != 1 || !strings.Contains(p[0], "has 0 mutants") {
		t.Errorf("a side without mutants: %q", p)
	}
}

// TestToolLimit: a run that takes too long is an error of its own. Without
// a shell nothing can limit a run, so there it must not start.
func TestToolLimit(t *testing.T) {
	sh := &tool{name: "sh", path: "/bin/sh", limit: 1}
	_, _, err := sh.run("", "-c", "while :; do :; done")
	if runtime.GOOS == "windows" {
		if err == nil || errors.Is(err, errLimit) {
			t.Errorf("a run without a limit: %v", err)
		}
		return
	}
	if !errors.Is(err, errLimit) {
		t.Error(err)
	}
	if out, code, err := sh.run("", "-c",
		`echo "$1"; exit 3`, "sh", "a b"); out != "a b\n" || code != 3 ||
		err != nil {
		t.Errorf("%q %d %v", out, code, err)
	}
}

// hunting writes a miter and stands in for yosys, which says nothing, and
// for its abc, which says abc.
func hunting(t *testing.T, miter, abc string) *proofRun {
	t.Helper()

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "miter.aig"),
		[]byte(miter), 0o644); err != nil {
		t.Fatal(err)
	}
	fake := func(_ string, args []string) (string, int) {
		if args[0] == "-c" { // see abc
			return abc + "\n", 0
		}
		return "", 0
	}
	return &proofRun{dir: dir, tl: &toolset{found: map[string]*tool{
		"yosys": {name: "yosys", fake: fake}}}}
}

// TestHunt: what looks for a fault can refute and never prove.
func TestHunt(t *testing.T) {
	bad := errors.New("no file")
	for _, c := range []struct {
		abc   string
		found bool
		err   error
		want  string
	}{
		{"UNSATISFIABLE", false, nil, "PASS"},
		{"UNSATISFIABLE", true, nil, "FAIL"},
		{"UNSATISFIABLE", false, bad, ""},
		{"SATISFIABLE", false, nil, "FAIL"},
		{"UNDECIDED", false, nil, ""},
	} {
		p := hunting(t, "aig 1 1 0 1 0\n2\n", c.abc)
		p.hunt = func(string) (bool, error) { return c.found, c.err }
		got, err := p.system(&topModule{inputs: 1, bad: []string{"bad"}})
		if got != c.want || (err == nil) != (c.want != "") {
			t.Errorf("%v: %q %v", c, got, err)
		}
	}
}

// TestHuntFault: it finds an output that is 1, also one that needs a
// register and the reset off, and nothing where there is nothing.
func TestHuntFault(t *testing.T) {
	const in = huntInputs // 103: rstn is literal 12, latch 208, gate 210
	for _, c := range []struct {
		text string
		want bool
		err  string
	}{
		{fmt.Sprintf("aig %d %d 0 1 0\n12\n", in, in), true, ""},
		{fmt.Sprintf("aig %d %d 0 1 0\n0\n", in, in), false, ""},
		{fmt.Sprintf("aig %d %d 0 1 0\n1\n", in, in), true, ""},
		// q <= rstn; out = q
		{fmt.Sprintf("aig %d %d 1 1 0\n12\n208\n", in+1, in), true, ""},
		// q <= q, from 0 and from 1
		{fmt.Sprintf("aig %d %d 1 1 0\n208\n208\n", in+1, in), false,
			""},
		{fmt.Sprintf("aig %d %d 1 1 0\n208 1\n208\n", in+1, in), true,
			""},
		// out = q && !q: gate 210 = 209 & 208
		{fmt.Sprintf("aig %d %d 1 1 1\n12\n210\n\x01\x01", in+2, in),
			false, ""},
		// out = q && rstn: gate 210 = 208 & 12
		{fmt.Sprintf("aig %d %d 1 1 1\n12\n210\n\x02\xc4\x01", in+2,
			in), true, ""},
		{"aig 1 1 0 1 0\n2\n", false, "has 1 inputs"},
		{"aag 1 1 0 1 0\n2\n", false, "no binary AIGER"},
		{"aig 2 1 0 1 0\n2\n", false, "no binary AIGER"},
		{"aig 1 1 0 1 0\n9\n", false, "output 0"},
		{"aig 2 1 1 1 0\n2 7\n2\n", false, "latch 4"},
		{"aig 2 1 0 1 1\n4\n\x02", false, "gate 4"},
		{"aig 2 1 0 1 1\n4\n\x00\x00", false, "gate 4"},
		{"", false, "no binary AIGER"},
	} {
		got, err := huntFault(hunting(t, c.text, "").dir)
		if got != c.want || (err == nil) != (c.err == "") ||
			err != nil && !strings.Contains(err.Error(), c.err) {
			t.Errorf("%q: %v %v", c.text, got, err)
		}
	}
	if _, err := huntFault(t.TempDir()); err == nil {
		t.Error("no file is no error")
	}
}
