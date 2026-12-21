// Command constraintoracle records what yosys, nextpnr and the
// bitstream packers do with the constraint files of
// internal/target/testdata/nextpnr (#82):
//
//	go run ./tools/constraintoracle [-tools DIR] FILE.txtar...
//
// Each archive holds a part, a top.vhd and case files (NAME.pcf, .sdc,
// .lpf or .cst). The command synthesizes the top once, runs each case
// through place, route and pack, and rewrites the archive's want
// section: one line a case, "accepted", or the tool that refused the
// file and its first error, then its warnings about constraints. It is
// developer-only: TestNextpnr compares the recorded results with
// GoHard's diagnostics and needs no tool.
package main

import (
	"bytes"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"golang.org/x/tools/txtar"
)

func main() {
	tools := flag.String("tools", "", "folder of yosys and nextpnr "+
		"(default: PATH)")
	flag.Parse()
	for _, name := range flag.Args() {
		if err := record(name, *tools); err != nil {
			fmt.Fprintln(os.Stderr, "constraintoracle:", name, err)
			os.Exit(1)
		}
	}
}

// flow is the commands of one family; {pins} is the case file and
// {out} the routed design.
type flow struct{ synth, pnr, pack string }

var flows = map[string]flow{
	".pcf": {"synth_ice40", "nextpnr-ice40 --json top.json " +
		"--pcf {pins} --asc {out}", "icepack {out} bits"},
	// An SDC file goes with the clean PCF.
	".sdc": {"synth_ice40", "nextpnr-ice40 --json top.json " +
		"--pcf clean.pcf --sdc {pins} --asc {out}",
		"icepack {out} bits"},
	".lpf": {"synth_ecp5", "nextpnr-ecp5 --json top.json " +
		"--lpf {pins} --textcfg {out}", "ecppack {out} bits"},
	".cst": {"synth_gowin", "nextpnr-himbaechel --json top.json " +
		"--vopt cst={pins} --write {out}", "gowin_pack -d {die} " +
		"-o bits {out}"},
}

func record(name, tools string) error {
	a, err := txtar.ParseFile(name)
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "constraintoracle")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	run := func(line string) (string, error) {
		f := strings.Fields(line)
		if tools != "" {
			f[0] = filepath.Join(tools, f[0])
		}
		cmd := exec.Command(f[0], f[1:]...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	var part string
	files := a.Files[:0]
	for _, f := range a.Files {
		switch f.Name {
		case "want":
			continue
		case "part":
			part = strings.TrimSpace(string(f.Data))
		}
		files = append(files, f)
		if err := os.WriteFile(filepath.Join(dir, f.Name), f.Data,
			0o644); err != nil {
			return err
		}
	}
	a.Files = files
	die := ""
	if _, d, ok := strings.Cut(part, "family="); ok {
		die = d
	}
	var want bytes.Buffer
	synth := ""
	for _, f := range a.Files {
		fl, ok := flows[filepath.Ext(f.Name)]
		if !ok {
			continue
		}
		if synth == "" {
			synth = fl.synth
			script := "ghdl --std=08 top.vhd -e top; " + synth +
				" -json top.json"
			cmd := exec.Command(filepath.Join(tools, "yosys"), "-q",
				"-m", "ghdl", "-p", script)
			cmd.Dir = dir
			if out, err := cmd.CombinedOutput(); err != nil {
				return fmt.Errorf("yosys: %w\n%s", err, out)
			}
		}
		fill := strings.NewReplacer("{pins}", f.Name, "{out}", "out",
			"{die}", die)
		out, err := run(fill.Replace(fl.pnr) + " " + part)
		tool := strings.Fields(fl.pnr)[0]
		verdict := "accepted"
		if err == nil {
			var packed string
			if packed, err = run(fill.Replace(fl.pack)); err != nil {
				tool = strings.Fields(fl.pack)[0]
				verdict = tool + ": " + lastLine(packed)
			}
		} else {
			verdict = tool + ": " + firstError(out)
		}
		fmt.Fprintf(&want, "%s: %s\n", f.Name, verdict)
		for line := range strings.Lines(out) {
			if warning.MatchString(line) &&
				!strings.Contains(line, "psram") {
				fmt.Fprintf(&want, "\t%s\n", strings.TrimSpace(line))
			}
		}
	}
	a.Files = append(a.Files, txtar.File{Name: "want",
		Data: want.Bytes()})
	return os.WriteFile(name, txtar.Format(a), 0o644)
}

// warning selects the messages about constraints.
var warning = regexp.MustCompile("^(Warning: .*(PCF|LPF|SDC|onstraint|" +
	"IOBUF|not found)|Info: Cell .* not found)")

func firstError(out string) string {
	for line := range strings.Lines(out) {
		if s, ok := strings.CutPrefix(line, "ERROR: "); ok {
			return strings.TrimSpace(s)
		}
	}
	return "crashed"
}

func lastLine(out string) string {
	lines := strings.Split(strings.TrimSpace(out), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}
