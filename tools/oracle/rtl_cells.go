package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/connerohnesorge/gohard/v2/internal/rtl"
	"github.com/connerohnesorge/gohard/v2/internal/techmap/ice40/icetest"
)

// recordCells runs the iCE40 cells of Yosys's cells_sim.v in Icarus
// Verilog, for the models of the technology mapper (#99).
func recordCells(_ *ctx, tl *toolset) ([]byte, error) {
	yosys, err := tl.get("yosys")
	if err != nil {
		return nil, err
	}
	iverilog, err := tl.get("iverilog")
	if err != nil {
		return nil, err
	}
	bin, err := filepath.EvalSymlinks(yosys.path)
	if err != nil {
		return nil, err
	}
	lib := ""
	for _, p := range []string{yosys.path, bin} {
		f := filepath.Join(filepath.Dir(p), "..", "share", "yosys",
			"ice40", "cells_sim.v")
		if _, err := os.Stat(f); err == nil {
			lib = f
			break
		}
	}
	if lib == "" {
		return nil, errors.New("no ice40/cells_sim.v beside yosys")
	}
	w, err := newWorkDir(nil, nil)
	if err != nil {
		return nil, err
	}
	defer w.close()
	cases := icetest.Cases()
	if err := os.WriteFile(filepath.Join(w.dir, "tb.v"),
		[]byte(icetest.Verilog(cases)), 0o644); err != nil {
		return nil, err
	}
	out, code, err := iverilog.run(w.dir, "-g2012", "-o", "tb.vvp", "tb.v",
		lib)
	if err != nil || code != 0 {
		//nolint:errorlint // err may be nil
		return nil, fmt.Errorf("iverilog: %v %s", err, tail(out))
	}
	vvp := *iverilog
	vvp.name = "vvp"
	vvp.path = filepath.Join(filepath.Dir(vvp.path), "vvp")
	if out, code, err = vvp.run(w.dir, "tb.vvp"); err != nil || code != 0 {
		//nolint:errorlint // err may be nil
		return nil, fmt.Errorf("vvp: %v %s", err, tail(out))
	}
	got := map[string][]string{}
	for line := range strings.Lines(out) {
		if f := strings.Fields(line); len(f) == 2 {
			got[f[0]] = append(got[f[0]], icetest.Pack(rtl.Const(f[1])))
		}
	}
	var b bytes.Buffer
	b.WriteString(rtlHeader)
	fmt.Fprintf(&b, "# yosys %s ice40/cells_sim.v, iverilog %s\n",
		yosys.version, iverilog.version)
	b.WriteString("# cell, then its outputs in hex after every step\n")
	for i := range cases {
		n := cases[i].Name
		fmt.Fprintln(&b, n, strings.Join(got[n], " "))
	}
	return b.Bytes(), nil
}

func checkCells(_ *ctx, data []byte) []string {
	_, probs := icetest.Compare(string(data), icetest.Cases())
	return probs
}
