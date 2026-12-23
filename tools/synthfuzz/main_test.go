package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v3/internal/synth/synthtest"
)

func TestTally(t *testing.T) {
	want := tally{designs: 2, failed: 3, yosys: 4, ice40: 5, ghdl: 6,
		crashed: 7, equal: 8, defined: 9, unknown: 10, lines: 11,
		first: 12, last: 13}
	got, err := parseTally(want.String())
	if err != nil || got != want {
		t.Errorf("%+v, %v, want %+v", got, err, want)
	}
	if _, err := parseTally("seeds 1-x"); err == nil {
		t.Error("a broken line is read")
	}
}

// TestCampaign: a campaign goes on where its log ends and fills gaps.
func TestCampaign(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "log")
	start := func(from, n string) (string, int) {
		var out, errs bytes.Buffer
		code := run([]string{"-tools", "none", "-from", from, "-n", n,
			"-slice", "2", "-log", log, "-out", dir}, &out, &errs)
		return out.String() + errs.String(), code
	}
	if out, code := start("2", "2"); code != 0 ||
		strings.Count(out, "\n") != 2 {
		t.Fatalf("exit %d: %s", code, out)
	}
	out, code := start("0", "5")
	b, err := os.ReadFile(log)
	if err != nil || code != 0 {
		t.Fatalf("exit %d, %v: %s", code, err, out)
	}
	var seeds []string
	for l := range strings.Lines(string(b)) {
		s, _, _ := strings.Cut(l, ":")
		seeds = append(seeds, s)
	}
	if s := strings.Join(seeds, ", "); s != "seeds 2-3, seeds 0-1, "+
		"seeds 4-4" {
		t.Errorf("the log has %s", s)
	}
	if !strings.Contains(out, "total seeds 0-4: 5 designs") {
		t.Errorf("output %s", out)
	}
	if err := os.WriteFile(log, []byte("nonsense\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, code := start("0", "5"); code != 2 {
		t.Errorf("a broken log: exit %d: %s", code, out)
	}
}

func TestArguments(t *testing.T) {
	for _, args := range [][]string{
		{"-slice", "0"}, {"-j", "0"}, {"x"}, {"-nope"},
		{"-tools", "vivado"},
	} {
		var out bytes.Buffer
		if code := run(args, &out, &out); code != 2 {
			t.Errorf("%q: exit %d: %s", args, code, &out)
		}
	}
}

// TestSave: what fails is written small, with its seed.
func TestSave(t *testing.T) {
	x := &subject{seed: 5, text: "-- a line\nentity top is\nend entity;\n"}
	x.d, x.c, x.f = check(x.text, x.seed)
	if x.f == nil {
		t.Fatal("an entity alone has a netlist")
	}
	o := options{budget: 50, out: filepath.Join(t.TempDir(), "new")}
	name, err := o.save(x)
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	if s := string(b); filepath.Base(name) != "synth-5.vhd" ||
		!strings.Contains(s, "\n-- seed: 5\nentity top is\nend entity;") ||
		strings.Contains(s, "a line") {
		t.Errorf("%s:\n%s", name, s)
	}
}

func TestSame(t *testing.T) {
	a := &synthtest.MismatchError{Stage: "map", Err: errors.New("x")}
	b := &synthtest.MismatchError{Stage: "cycle", Err: errors.New("x")}
	if !a.Same(a) || a.Same(b) || a.Same(nil) {
		t.Error("failures are told apart by their stage")
	}
	c := &synthtest.MismatchError{Stage: "synth", Err: errors.New("a:1: x")}
	d := &synthtest.MismatchError{Stage: "synth", Err: errors.New("a:22: x")}
	e := &synthtest.MismatchError{Stage: "synth", Err: errors.New("a:1: y")}
	if !c.Same(d) || c.Same(e) {
		t.Error("errors are told apart by their text without numbers")
	}
}

func TestRepairRemainder(t *testing.T) {
	in := "  assign n2 = a % (* src=\"top.vhd:4.10\" *) b; // srem\n" +
		"  assign n4 = a % (* src=\"top.vhd:4.10\" *) b; // umod\n" +
		"  assign n3 = a % (* src=\"top.vhd:4.24\" *) 4'b0011; // smod\n"
	want := "  assign n2 = ($signed(a) % $signed(b));\n" +
		"  assign n4 = a % (* src=\"top.vhd:4.10\" *) b; // umod\n" +
		"  assign n3 = (R != 0 && (R < 0) != (K < 0)) ? R + K : R;\n"
	want = strings.NewReplacer("R", "($signed(a) % K)").Replace(want)
	want = strings.ReplaceAll(want, "K", "$signed(4'b0011)")
	if got := string(repairRemainder([]byte(in))); got != want {
		t.Errorf("%s\nwant\n%s", got, want)
	}
}
