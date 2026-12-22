package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestEdits: every edit still applies to its design, once, and every
// testbench has the loop that is made longer.
func TestEdits(t *testing.T) {
	n := 0
	for _, g := range append(groups[:len(groups):len(groups)], ecp5) {
		dir := filepath.Join("../../testdata/fpga", g.Design)
		if g.Testbench != "" {
			b, err := os.ReadFile(filepath.Join(dir,
				g.Testbench+".vhd"))
			if err != nil {
				t.Fatal(err)
			}
			if bytes.Count(b, []byte(g.Cycles)) != 1 {
				t.Errorf("%s: no loop %q", g.Testbench, g.Cycles)
			}
			n += len(g.Edits)
		}
		for _, e := range g.Edits {
			b, err := os.ReadFile(filepath.Join(dir, e.File))
			if err != nil {
				t.Fatal(err)
			}
			if c := bytes.Count(b, []byte(e.Old)); c != 1 ||
				e.Old == e.New {
				t.Errorf("%s, %s: %q is %d times in %s", g.Design,
					e.Name, e.Old, c, e.File)
			}
		}
	}
	if n < 20 {
		t.Errorf("%d edits with vectors, want 20", n)
	}
}

// TestLogic: the netlists of two placed designs are equal whatever the
// numbers of their nets, and differ when a wire or a LUT does.
func TestLogic(t *testing.T) {
	placed := func(lut, net, input string) string {
		return `{"modules": {"top": {"cells": {
			"a": {"type": "LUT", "parameters": {"INIT": "` + lut + `"},
				"attributes": {"NEXTPNR_BEL": "X` + net + `"},
				"port_directions": {"O": "output"},
				"connections": {"O": [` + net + `]}},
			"b": {"type": "FF", "parameters": {},
				"port_directions": {"D": "input", "E": "input"},
				"connections": {"` + input + `": [` + net + `]}}}}}}`
	}
	dir := t.TempDir()
	write := func(name, text string) {
		t.Helper()
		d := filepath.Join(dir, name, ".gohard/impl/t")
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "placed.json"),
			[]byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("was", placed("01", "7", "D"))
	for _, c := range []struct {
		name, text string
		same       bool
	}{
		{"number", placed("01", "9", "D"), true},
		{"lut", placed("10", "7", "D"), false},
		{"wire", placed("01", "7", "E"), false},
	} {
		write(c.name, c.text)
		same, err := sameNetlist(filepath.Join(dir, "was"),
			filepath.Join(dir, c.name), "t")
		if err != nil || same != c.same {
			t.Errorf("%s: %v, %v", c.name, same, err)
		}
	}
	write("bad", "{")
	if _, err := sameNetlist(filepath.Join(dir, "was"),
		filepath.Join(dir, "bad"), "t"); err == nil {
		t.Error("a broken netlist was read")
	}
}

func TestUsage(t *testing.T) {
	var out, errs strings.Builder
	if code := run(nil, &out, &errs); code != 2 ||
		!strings.Contains(errs.String(), "-gohard and -work") {
		t.Errorf("exit %d: %s", code, errs.String())
	}
}
