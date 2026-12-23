package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path"
	"strings"

	"github.com/connerohnesorge/gohard/v2/internal/cli"
	"github.com/connerohnesorge/gohard/v2/internal/env/realenv"
	"github.com/connerohnesorge/gohard/v2/internal/env/simenv"
	"github.com/connerohnesorge/gohard/v2/internal/impl"
	"github.com/connerohnesorge/gohard/v2/internal/parts"
	"github.com/connerohnesorge/gohard/v2/internal/trace"
	"github.com/connerohnesorge/gohard/v2/tools/icesim/icebox"
)

// icesimSection checks that the iCE40 bitstreams do what GoHard's
// simulator says (#107): the design's testbench writes <design>.vec in
// `gohard check --sim`, and tools/icesim simulates the decoded
// bitstream against it. The check runs the testbench again, without any
// tool, and requires the verdicts to be of the current vectors and
// bitstreams.
var icesimSection = &section{
	name: "icesim",
	targets: fpgaTargets("icesim_sha256", func(d fpgaDesign) []string {
		if d.Vectors == "" {
			return nil
		}
		if d.native() {
			return []string{"icesim.txt"}
		}
		return []string{d.Name + ".vec", "icesim.txt"}
	}),
	record: func(x *ctx, _ *toolset, t target) ([]goldenFile, error) {
		d := x.fpga(t.Ref.Name)
		if d.native() {
			return recordSlice(x, d)
		}
		vec, err := simVectors(x, d)
		if err != nil {
			return nil, err
		}
		v, err := icebox.ParseVectors(vec)
		if err != nil {
			return nil, err
		}
		var out strings.Builder
		for _, b := range d.Builds {
			part, err := impl.ParsePart(b.Part, b.Chip)
			if err != nil {
				return nil, err
			}
			if part.Family != parts.ICE40 {
				continue
			}
			_, record, bits, err := recordBuild(x, d, b, nil)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", b.Name, err)
			}
			pcf, err := readRepo(x.root, path.Join(d.Path,
				b.Constraints))
			if err != nil {
				return nil, err
			}
			dev, err := icebox.Database(part.Device)
			if err != nil {
				return nil, err
			}
			res, err := runIcebox(icebox.Job{Bitstream: bits, PCF: pcf,
				Device: dev, Package: part.Package, Top: d.Top,
				Vectors: v})
			if err != nil {
				return nil, fmt.Errorf("%s: %w", b.Name, err)
			}
			if res.Mismatches > 0 {
				return nil, fmt.Errorf("%s: the bitstream differs "+
					"from the simulator: %s", b.Name,
					strings.Join(res.Report, "; "))
			}
			line, err := icesimLine(b, record, vec, len(v.Rows))
			if err != nil {
				return nil, err
			}
			out.WriteString(line)
		}
		return []goldenFile{{d.Name + ".vec", vec},
			{"icesim.txt", []byte(out.String())}}, nil
	},
	check: func(x *ctx, t target, golden []goldenFile) []string {
		d := x.fpga(t.Ref.Name)
		if d.native() {
			return checkSlice(x, d, golden[0])
		}
		vec, err := simVectors(x, d)
		if err != nil {
			return []string{err.Error()}
		}
		if n, a, g, ok := trace.FirstDiff(golden[0].Data, vec); ok {
			return []string{fmt.Sprintf("%s line %d: golden %q, "+
				"GoHard %q: %s", golden[0].Name, n, a, g, rerun)}
		}
		v, err := icebox.ParseVectors(vec)
		if err != nil {
			return []string{err.Error()}
		}
		var out strings.Builder
		for _, b := range d.Builds {
			part, err := impl.ParsePart(b.Part, b.Chip)
			if err != nil {
				return []string{err.Error()}
			}
			if part.Family != parts.ICE40 {
				continue
			}
			record, err := readRepo(x.root, path.Join(t.Dir,
				recordName(b)))
			if err != nil {
				return []string{err.Error()}
			}
			line, err := icesimLine(b, record, vec, len(v.Rows))
			if err != nil {
				return []string{err.Error()}
			}
			out.WriteString(line)
		}
		if n, a, g, ok := trace.FirstDiff(golden[1].Data,
			[]byte(out.String())); ok {
			return []string{fmt.Sprintf("icesim.txt line %d: %q, want "+
				"%q: %s", n, a, g, rerun)}
		}
		return nil
	},
}

// icesimLine is the verdict of a bitstream that matches: which vectors
// and which bitstream were compared.
func icesimLine(b fpgaBuild, record, vec []byte, cycles int) (string,
	error,
) {
	r, err := impl.Unmarshal(record)
	if err != nil {
		return "", err
	}
	h := sha256.Sum256(vec)
	return fmt.Sprintf("%s bitstream %s vectors %s cycles %d "+
		"mismatches 0\n", b.Name, r.Bitstream.SHA256,
		hex.EncodeToString(h[:]), cycles), nil
}

// simVectors runs the design's testbench with gohard check --sim in a
// simulated environment and returns the file it writes.
func simVectors(x *ctx, d fpgaDesign) ([]byte, error) {
	files, _, err := d.projectFiles(x)
	if err != nil {
		return nil, err
	}
	w := simenv.New(simenv.Options{Dir: fpgaRoot, Files: rooted(files)})
	e := w.Env()
	var log bytes.Buffer
	e.Transport.Stdout, e.Transport.Stderr = &log, &log
	if code := cli.Run(context.Background(), e, []string{"check",
		"--sim", "--tb", d.Vectors}); code != 0 {
		return nil, fmt.Errorf("gohard check --sim: exit %d: %s", code,
			tail(log.String()))
	}
	runs := fpgaRoot + "/.gohard/run"
	dirs, err := e.FS.ReadDir(runs)
	if err != nil {
		return nil, err
	}
	for _, dir := range dirs {
		data, err := e.FS.ReadFile(runs + "/" + dir.Name() + "/" +
			d.Name + ".vec")
		if err == nil {
			return bytes.Clone(data), nil
		}
	}
	return nil, errors.New(d.Vectors + " wrote no " + d.Name + ".vec")
}

// runIcebox runs j in a folder of its own.
func runIcebox(j icebox.Job) (icebox.Result, error) {
	w, err := newWorkDir(nil, nil)
	if err != nil {
		return icebox.Result{}, err
	}
	defer w.close()
	j.Dir = w.dir
	return icebox.Run(context.Background(),
		realenv.New(realenv.Options{Dir: w.dir}), j)
}
