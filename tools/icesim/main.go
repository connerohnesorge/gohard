// Command icesim checks that an iCE40 bitstream behaves as a file of
// vectors says: it turns the bitstream back into Verilog, repairs and
// completes the model, and runs it in Icarus Verilog (#94, #107; see
// package icebox for the vector format). There is no board in the
// project, so this is what "the design runs" means.
//
// It is developer-only and needs the tools of the .#fpga shell:
//
//	go run ./tools/icesim -part up5k-sg48 -pcf up5k.pcf -top tally \
//	    -vectors tally.vec .gohard/impl/<target>/design.bin
//
// It exits 0 when every compared bit is right, 1 when one is wrong and
// 2 when it has no answer. -keep DIR keeps the intermediate files.
// -faults N then changes the bitstream in N places, one at a time, and
// says which changes the vectors do not notice. -uart PORT:CLOCKS prints
// the characters the bitstream sends on a port.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/connerohnesorge/gohard/v2/internal/env/realenv"
	"github.com/connerohnesorge/gohard/v2/internal/impl"
	"github.com/connerohnesorge/gohard/v2/tools/icesim/icebox"
)

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("icesim", flag.ContinueOnError)
	fs.SetOutput(stderr)
	part := fs.String("part", "", "the part, such as ice40-up5k-sg48")
	pcf := fs.String("pcf", "", "the constraint file of the build")
	top := fs.String("top", "", "name for the decoded module")
	vectors := fs.String("vectors", "", "the vector file")
	keep := fs.String("keep", "", "folder for the intermediate files")
	faults := fs.Int("faults", 0, "try this many faults as well")
	uart := fs.String("uart", "", "decode a serial output, PORT:CLOCKS "+
		"for the clocks of a bit")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	fail := func(err error) int {
		fmt.Fprintln(stderr, "icesim:", err)
		return 2
	}
	port, clocks := "", 0
	if *uart != "" {
		p, n, _ := strings.Cut(*uart, ":")
		c, err := strconv.Atoi(n)
		if err != nil {
			return fail(fmt.Errorf("-uart takes PORT:CLOCKS, not %q",
				*uart))
		}
		port, clocks = p, c
	}
	j, done, err := job(*part, *pcf, *top, *vectors, *keep, fs.Args())
	if err != nil {
		return fail(err)
	}
	defer done()
	ctx, e := context.Background(), realenv.New(realenv.Options{})
	res, err := icebox.Run(ctx, e, j)
	if err != nil {
		return fail(err)
	}
	if port != "" {
		text, err := j.Vectors.Text(res.Out, port, clocks)
		fmt.Fprintf(stdout, "%s: %q\n", port, text)
		if err != nil {
			return fail(err)
		}
	}
	for _, l := range res.Report {
		fmt.Fprintln(stdout, l)
	}
	fmt.Fprintf(stdout, "icesim: %d cycles, %d mismatches\n",
		res.Cycles, res.Mismatches)
	if res.Mismatches > 0 {
		return 1
	}
	if *faults > 0 {
		in, err := icebox.RunFaults(ctx, e, j, *faults)
		if err != nil {
			return fail(err)
		}
		fmt.Fprintf(stdout, "icesim: %d of %d faults caught\n",
			in.All-len(in.Missed), in.All)
		for _, m := range in.Missed {
			fmt.Fprintln(stdout, "missed:", m)
		}
	}
	return 0
}

// job reads the files of the command line; done removes the temporary
// folder.
func job(part, pcf, top, vectors, keep string, args []string) (
	j icebox.Job, done func(), err error,
) {
	none := icebox.Job{}
	if len(args) != 1 || top == "" {
		return none, nil, errors.New("usage: icesim -part PART -pcf FILE " +
			"-top NAME -vectors FILE BITSTREAM")
	}
	p, err := impl.ParsePart(part, "")
	if err != nil {
		return none, nil, err
	}
	dev, err := icebox.Database(p.Device)
	if err != nil {
		return none, nil, err
	}
	j = icebox.Job{Dir: keep, Device: dev, Package: p.Package, Top: top}
	if j.Bitstream, err = os.ReadFile(args[0]); err != nil {
		return none, nil, err
	}
	if j.PCF, err = os.ReadFile(pcf); err != nil {
		return none, nil, err
	}
	text, err := os.ReadFile(vectors)
	if err != nil {
		return none, nil, err
	}
	if j.Vectors, err = icebox.ParseVectors(text); err != nil {
		return none, nil, fmt.Errorf("%s: %w", vectors, err)
	}
	done = func() {}
	if keep == "" {
		if j.Dir, err = os.MkdirTemp("", "icesim-"); err != nil {
			return none, nil, err
		}
		done = func() { _ = os.RemoveAll(j.Dir) }
	} else if err := os.MkdirAll(keep, 0o755); err != nil {
		return none, nil, err
	}
	if j.Dir, err = filepath.Abs(j.Dir); err != nil {
		return none, nil, err
	}
	return j, done, nil
}
