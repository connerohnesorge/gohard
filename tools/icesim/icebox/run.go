package icebox

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/connerohnesorge/gohard/v3/internal/env"
)

// Job is one bitstream to check.
type Job struct {
	// Dir is an existing folder for the intermediate files; the
	// programs run there.
	Dir string
	// Bitstream is the packed .bin file, PCF the constraint file it was
	// built with.
	Bitstream []byte
	PCF       []byte
	// Device is the chip database, "1k" or "5k"; Package is as nextpnr
	// names it.
	Device  string
	Package string
	Top     string
	Vectors *Vectors
	// Change, when set, changes the text bitstream before it is decoded:
	// a fault that the vectors should find (Faults).
	Change func(asc []byte) []byte
}

// Result is the outcome of a Job. Report has one line for each wrong
// bit, up to a limit.
type Result struct {
	Cycles, Mismatches int
	Report             []string
	// Out is what the outputs were: a line of bits for each row, as in
	// Vectors.Rows, 0, 1, x or z.
	Out []string
}

const timeout = 10 * time.Minute

var summary = regexp.MustCompile(
	`(?m)^icesim: (\d+) cycles, (\d+) mismatches$`)

// Run decodes the bitstream and simulates it with iceunpack,
// icebox_vlog, iverilog and vvp, which must be on PATH, as must Yosys,
// whose cell library has the block models. An error means there is no
// answer; a design that behaves differently is a Result with
// mismatches.
func Run(ctx context.Context, e env.Env, j Job) (Result, error) {
	var none Result
	run := func(name string, args ...string) ([]byte, error) {
		file, err := e.Executor.LookPath(name)
		if err != nil {
			return nil, fmt.Errorf("%s was not found on PATH (run in "+
				"nix develop .#fpga)", name)
		}
		res, err := e.Executor.Run(ctx, env.Command{Path: file,
			Args: args, Dir: j.Dir, Timeout: timeout})
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		if res.ExitCode != 0 {
			return nil, fmt.Errorf("%s: exit %d: %s", name,
				res.ExitCode, strings.TrimSpace(string(res.Stderr)))
		}
		return res.Stdout, nil
	}
	write := func(name string, data []byte) error {
		return env.WriteAtomic(e.FS, filepath.Join(j.Dir, name), data,
			0o644)
	}
	err := errors.Join(write("in.bin", j.Bitstream),
		write("in.pcf", j.PCF))
	if err != nil {
		return none, err
	}
	if _, err := run("iceunpack", "in.bin", "in.asc"); err != nil {
		return none, err
	}
	asc, err := e.FS.ReadFile(filepath.Join(j.Dir, "in.asc"))
	if err != nil {
		return none, err
	}
	if j.Change != nil {
		asc = j.Change(asc)
		if err := write("in.asc", asc); err != nil {
			return none, err
		}
	}
	raw, err := run("icebox_vlog", "-S", "-n", j.Top, "-p", "in.pcf",
		"-d", j.Package, "in.asc")
	if err != nil {
		return none, err
	}
	db, err := share(e, "icebox_vlog", "icebox/chipdb-"+j.Device+".txt")
	if err != nil {
		return none, err
	}
	cells, err := share(e, "yosys", "yosys/ice40/cells_sim.v")
	if err != nil {
		return none, err
	}
	model, err := Model(Input{Verilog: raw, Config: asc, ChipDB: db,
		Pins: Pins(j.PCF), Package: j.Package})
	if err != nil {
		return none, err
	}
	if err := j.Vectors.covers(model); err != nil {
		return none, err
	}
	err = errors.Join(write("model.v", model), write("cells.v", cells),
		write("tb.v", j.Vectors.Bench(j.Top)),
		write(RowsFile, j.Vectors.RowBits()))
	if err != nil {
		return none, err
	}
	if _, err := run("iverilog", "-g2012", "-s", "icesim_tb", "-o",
		"sim.vvp", "tb.v", "model.v", "cells.v"); err != nil {
		return none, err
	}
	out, err := run("vvp", "-n", "sim.vvp")
	if err != nil {
		return none, err
	}
	m := summary.FindSubmatch(out)
	if m == nil {
		return none, fmt.Errorf("vvp: no summary in %q", out)
	}
	res := Result{}
	res.Cycles, _ = strconv.Atoi(string(m[1]))
	res.Mismatches, _ = strconv.Atoi(string(m[2]))
	for line := range strings.Lines(string(out)) {
		if strings.HasPrefix(line, "mismatch: ") {
			res.Report = append(res.Report, strings.TrimSpace(line))
		}
	}
	if res.Cycles != len(j.Vectors.Rows) {
		return none, fmt.Errorf("vvp ran %d of %d cycles", res.Cycles,
			len(j.Vectors.Rows))
	}
	text, err := e.FS.ReadFile(filepath.Join(j.Dir, OutFile))
	if err != nil {
		return none, err
	}
	res.Out = strings.Fields(string(text))
	if len(res.Out) != res.Cycles {
		return none, fmt.Errorf("vvp wrote %d of %d rows",
			len(res.Out), res.Cycles)
	}
	return res, nil
}

// share reads a data file of the package that program is in.
func share(e env.Env, program, name string) ([]byte, error) {
	file, err := e.Executor.LookPath(program)
	if err != nil {
		return nil, err
	}
	for range 40 {
		p := filepath.Join(filepath.Dir(filepath.Dir(file)), "share",
			filepath.FromSlash(name))
		data, err := e.FS.ReadFile(p)
		if err == nil {
			return data, nil
		}
		to, lerr := e.FS.Readlink(file)
		if lerr != nil {
			return nil, err
		}
		file = env.Abs(filepath.Dir(file), to)
	}
	return nil, fmt.Errorf("%s: too many links", program)
}
