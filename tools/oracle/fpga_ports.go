package main

import (
	"cmp"
	"errors"
	"fmt"
	"os/exec"
	"path"
	"slices"
	"strings"

	"github.com/connerohnesorge/gohard/v2/internal/constraint"
	"github.com/connerohnesorge/gohard/v2/internal/impl"
	"github.com/connerohnesorge/gohard/v2/internal/sema"
	fpgatarget "github.com/connerohnesorge/gohard/v2/internal/target"
	"github.com/connerohnesorge/gohard/v2/internal/trace"
)

// portsSection records the top-level ports of the unmapped netlist
// (Yosys write_json after ghdl --synth), which are the names constraint
// files use, and compares them with what GoHard says the ports become.
var portsSection = &section{
	name: "ports",
	targets: fpgaTargets("ports_sha256", func(d fpgaDesign) []string {
		if len(d.Trees) > 0 {
			return nil // it needs more than its own files
		}
		return []string{"ports.txt"}
	}),
	record: func(x *ctx, tl *toolset, t target) ([]goldenFile, error) {
		d := x.fpga(t.Ref.Name)
		head, err := portsHeader(x, d)
		if err != nil {
			return nil, err
		}
		files := map[string][]byte{}
		for _, f := range d.Files {
			if files[f], err = readRepo(x.root,
				path.Join(d.Path, f)); err != nil {
				return nil, err
			}
		}
		ghdl, err := tl.get("ghdl")
		if err != nil {
			return nil, err
		}
		yosys, err := tl.get("yosys")
		if err != nil {
			return nil, err
		}
		for _, tool := range []*tool{ghdl, yosys} {
			if !strings.HasPrefix(impl.Pinned[tool.name], tool.version) {
				return nil, fmt.Errorf("%s is version %s, not %s",
					tool.name, tool.version, impl.Pinned[tool.name])
			}
		}
		w, err := newWorkDir(files, d.Files)
		if err != nil {
			return nil, err
		}
		defer w.close()
		// Not ghdl.run: that mixes the warnings into the netlist.
		cmd := exec.Command(ghdl.path, append(append([]string{
			"--synth", "--std=08", "--out=verilog"}, d.Files...), "-e",
			d.Top)...)
		cmd.Dir = w.dir
		design, err := cmd.Output()
		if err != nil {
			return nil, fmt.Errorf("ghdl: %w", err)
		}
		if err := writeFile(w.dir, "design.v", design); err != nil {
			return nil, err
		}
		out, code, err := yosys.run(w.dir, "-q", "-p", "read_verilog "+
			"design.v; proc; write_json design.json")
		if err != nil || code != 0 {
			//nolint:errorlint // err may be nil
			return nil, fmt.Errorf("yosys: exit %d: %s%v", code, out,
				err)
		}
		data, err := readRepo(w.dir, "design.json")
		if err != nil {
			return nil, err
		}
		ports, err := yosysPorts(data, d.Top)
		return []goldenFile{{"ports.txt", []byte(head + ports)}}, err
	},
	check: func(x *ctx, t target, golden []goldenFile) []string {
		d := x.fpga(t.Ref.Name)
		head, err := portsHeader(x, d)
		if err != nil {
			return []string{err.Error()}
		}
		ports, err := gohardPorts(x, d)
		if err != nil {
			return []string{err.Error()}
		}
		if n, a, g, ok := trace.FirstDiff(golden[0].Data,
			[]byte(head+ports)); ok {
			return []string{fmt.Sprintf("ports.txt line %d: recorded "+
				"%q, GoHard %q: %s", n, a, g, rerun)}
		}
		return nil
	},
}

func portsHeader(x *ctx, d fpgaDesign) (string, error) {
	h, err := caseHash(x, d, constraintCase{file: d.Files[0]})
	return fmt.Sprintf("sources %s\ntools ghdl %s, yosys %s\n", h,
		impl.Pinned["ghdl"], impl.Pinned["yosys"]), err
}

// gohardPorts is GoHard's mapping of the top's ports to netlist ports,
// the one the constraint checks use (internal/target).
func gohardPorts(x *ctx, d fpgaDesign) (string, error) {
	res, err := analyzeFPGA(x, d)
	if err != nil {
		return "", err
	}
	i := slices.IndexFunc(res.Units, func(u *sema.Unit) bool {
		return u.Kind == sema.UnitEntity && u.Name == sema.IdentKey(d.Top)
	})
	if i < 0 {
		return "", errors.New("no top " + d.Top)
	}
	var lines []string
	for _, p := range fpgatarget.Ports(res, res.Units[i]).Ports {
		if p.Shape == constraint.Unknown {
			return "", errors.New("the bits of " + p.Ident +
				" are not known")
		}
		dir := map[string]string{"in": "input", "out": "output",
			"buffer": "output"}[p.Mode]
		lines = append(lines, fmt.Sprintf("%s %s %d\n", p.Name(),
			cmp.Or(dir, p.Mode), p.Width))
	}
	slices.Sort(lines)
	return strings.Join(lines, ""), nil
}
