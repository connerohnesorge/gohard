package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/connerohnesorge/gohard/v2/internal/rtl"
	"github.com/connerohnesorge/gohard/v2/internal/rtl/export"
	"github.com/connerohnesorge/gohard/v2/internal/synth/synthtest"
)

// tools are the paths of the programs to use, "" for those not used.
type tools struct{ yosys, ghdl string }

func findTools(names string) (tools, error) {
	var t tools
	if names == "none" {
		return t, nil
	}
	for n := range strings.SplitSeq(names, ",") {
		p, err := exec.LookPath(map[string]string{
			"yosys": "yosys", "ghdl": "ghdl",
		}[n])
		if err != nil {
			return t, fmt.Errorf("tool %q: run in nix develop .#fpga, or "+
				"with -tools none: %w", n, err)
		}
		if n == "yosys" {
			t.yosys = p
		} else {
			t.ghdl = p
		}
	}
	if t.ghdl != "" && t.yosys == "" {
		return t, errors.New("ghdl needs yosys to read its netlist")
	}
	return t, nil
}

// command runs a program in dir and returns what it prints and whether
// it succeeds.
func command(dir, name string, args ...string) (out []byte, ok bool,
	err error,
) {
	c := exec.Command(name, args...)
	c.Dir = dir
	var b bytes.Buffer
	c.Stdout, c.Stderr = &b, &b
	err = c.Run()
	if x := (*exec.ExitError)(nil); errors.As(err, &x) {
		return b.Bytes(), false, nil
	}
	return b.Bytes(), err == nil, err
}

// compare compares every design without a failure with what the tools
// make of it.
func (t tools) compare(xs []*subject, jobs int) error {
	if t.yosys == "" {
		return nil
	}
	dir, err := os.MkdirTemp("", "synthfuzz-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	// Yosys starts slowly, so one process takes many designs.
	const batch = 25
	errs := make([]error, (len(xs)+batch-1)/batch)
	each(jobs, len(errs), func(i int) {
		errs[i] = t.synthesize(dir, i,
			xs[i*batch:min((i+1)*batch, len(xs))])
	})
	if err := errors.Join(errs...); err != nil {
		return err
	}
	errs = make([]error, len(xs))
	each(jobs, len(xs), func(i int) {
		if x := xs[i]; x.f == nil && t.ghdl != "" {
			errs[i] = t.compareGHDL(dir, x)
		}
	})
	return errors.Join(errs...)
}

// synthesize compares the IR of designs with Yosys's netlists of its
// export.
func (t tools) synthesize(dir string, id int, xs []*subject) error {
	var script strings.Builder
	n := 0
	for _, x := range xs {
		if x.f != nil {
			continue
		}
		il, err := export.RTLIL(x.d, export.Options{})
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dir,
			fmt.Sprintf("%d.il", x.seed)), il, 0o644); err != nil {
			return err
		}
		for _, s := range [][2]string{
			{"synth", "synth -flatten -top"},
			{"ice", "synth_ice40 -flatten -top"},
		} {
			fmt.Fprintf(&script, "design -reset\nread_rtlil %d.il\n"+
				"%s %s\nwrite_rtlil %d.%s.il\n", x.seed, s[1],
				export.TopID(x.d), x.seed, s[0])
		}
		n++
	}
	if n == 0 {
		return nil
	}
	name := fmt.Sprintf("batch%d.ys", id)
	if err := os.WriteFile(filepath.Join(dir, name),
		[]byte(script.String()), 0o644); err != nil {
		return err
	}
	out, ok, err := command(dir, t.yosys, "-q", name)
	if err != nil {
		return err
	}
	if !ok {
		if n == 1 {
			for _, x := range xs {
				if x.f == nil {
					x.f = &synthtest.MismatchError{Stage: "yosys",
						Err: errors.New(lastLine(out))}
				}
			}
			return nil
		}
		for i := range xs { // find the one
			if err := t.synthesize(dir, 1000*(id+1)+i,
				xs[i:i+1]); err != nil {
				return err
			}
		}
		return nil
	}
	for _, x := range xs {
		if x.f != nil {
			continue
		}
		for _, s := range []struct {
			stage, ext string
			count      *int
		}{{"yosys", "synth", &x.yosys}, {"ice40", "ice", &x.ice40}} {
			gate, err := readNetlist(filepath.Join(dir,
				fmt.Sprintf("%d.%s.il", x.seed, s.ext)))
			if err == nil {
				x.f = x.c.Refines(s.stage, x.d, gate, x.seed)
			} else {
				x.f = &synthtest.MismatchError{Stage: s.stage, Err: err}
			}
			if x.f != nil {
				break
			}
			*s.count++
		}
	}
	return nil
}

func readNetlist(name string) (*rtl.Design, error) {
	b, err := os.ReadFile(name)
	if err != nil {
		return nil, err
	}
	n, err := export.ReadRTLIL(b)
	if err != nil {
		return nil, err
	}
	return n.Design("", export.ReadOptions{})
}

// signedRemainder is how GHDL 6.1.0 writes the rem and mod of signed
// values in Verilog: as the % of unsigned ones (testdata/synth/oracle,
// operators-ghdl).
var signedRemainder = regexp.MustCompile(
	`= (\S+) % \(\*.*?\*\) (\S+); // (srem|smod)`)

// repairRemainder writes them as they are meant.
func repairRemainder(v []byte) []byte {
	return signedRemainder.ReplaceAllFunc(v, func(l []byte) []byte {
		m := signedRemainder.FindSubmatch(l)
		b := fmt.Sprintf("$signed(%s)", m[2])
		r := fmt.Sprintf("($signed(%s) %% %s)", m[1], b)
		if string(m[3]) == "smod" {
			r = fmt.Sprintf("(%s != 0 && (%s < 0) != (%s < 0)) ? %s + %s : %s",
				r, r, b, r, b, r)
		}
		return []byte("= " + r + ";")
	})
}

// compareGHDL compares GHDL's netlist with the IR. It comes by way of
// the plugin of Yosys or, where that crashes, by Verilog.
func (t tools) compareGHDL(dir string, x *subject) error {
	base := fmt.Sprintf("g%d", x.seed)
	vhd := base + ".vhd"
	if err := os.WriteFile(filepath.Join(dir, vhd), []byte(x.text),
		0o644); err != nil {
		return err
	}
	const finish = "; hierarchy -top top; proc; flatten; memory_collect; " +
		"opt_clean; write_rtlil "
	// Each in a directory of its own: GHDL writes its library there.
	work := filepath.Join(dir, base)
	if err := os.Mkdir(work, 0o755); err != nil {
		return err
	}
	_, ok, err := command(work, t.yosys, "-m", "ghdl", "-q", "-p",
		"ghdl --std=08 ../"+vhd+" -e top"+finish+"g.il")
	if err != nil {
		return err
	}
	if !ok {
		v, ok, err := command(work, t.ghdl, "--synth", "--std=08",
			"--out=verilog", "../"+vhd, "-e", "top")
		if err != nil {
			return err
		}
		i := bytes.Index(v, []byte("module "))
		if !ok || i < 0 {
			x.crashed++
			return nil
		}
		if err := os.WriteFile(
			filepath.Join(work, "g.v"),
			repairRemainder(v[i:]),
			0o644,
		); err != nil {
			return err
		}
		out, ok, err := command(work, t.yosys, "-q", "-p",
			"read_verilog g.v"+finish+"g.il")
		if err != nil {
			return err
		}
		if !ok {
			x.f = &synthtest.MismatchError{Stage: "ghdl",
				Err: errors.New(lastLine(out))}
			return nil
		}
	}
	gold, err := readNetlist(filepath.Join(work, "g.il"))
	if err != nil {
		x.f = &synthtest.MismatchError{Stage: "ghdl", Err: err}
		return nil //nolint:nilerr // x.f has it
	}
	if x.f = x.c.Refines("ghdl", gold, x.d, x.seed); x.f == nil {
		x.ghdl++
	}
	return nil
}

func lastLine(out []byte) string {
	ls := strings.Split(strings.TrimSpace(string(out)), "\n")
	for _, l := range ls {
		if strings.Contains(l, "ERROR") {
			return l
		}
	}
	return ls[len(ls)-1]
}
