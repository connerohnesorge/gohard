package main

import (
	"errors"
	"fmt"
	"math/bits"
	"os/exec"
	"path"
	"strings"

	"github.com/connerohnesorge/gohard/v2/internal/elab/hier"
	"github.com/connerohnesorge/gohard/v2/internal/eval"
	"github.com/connerohnesorge/gohard/v2/internal/impl"
	"github.com/connerohnesorge/gohard/v2/internal/sema"
	"github.com/connerohnesorge/gohard/v2/internal/trace"
)

// portsSection records the top-level ports of the unmapped netlist
// (Yosys write_json after ghdl --synth), which are the names constraint
// files use, and compares them with what GoHard says the ports become.
var portsSection = &section{
	name: "ports",
	targets: fpgaTargets("ports_sha256", func(fpgaDesign) []string {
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

// gohardPorts is GoHard's mapping of the top's ports to netlist ports:
// the declared spelling, one port per record element ("Rec[Deep][lo]"),
// and arrays and scalars as one vector.
func gohardPorts(x *ctx, d fpgaDesign) (string, error) {
	res, err := analyzeFPGA(x, d)
	if err != nil {
		return "", err
	}
	h := hier.Build(res, hier.Options{Tops: []string{d.Top}})
	if len(h.Tops) != 1 {
		return "", errors.New("no top " + d.Top)
	}
	in := h.Tops[0]
	all := map[string]string{}
	for _, p := range in.Entity.Region.Decls {
		if p.Kind != sema.DeclPort {
			continue
		}
		dir := map[sema.Mode]string{sema.ModeIn: "input",
			sema.ModeOut: "output", sema.ModeInout: "inout",
			sema.ModeBuffer: "output"}[p.Mode]
		t, err := in.Evaluator().Layout(p.Type)
		if err != nil {
			return "", err
		}
		if err := portBits(all, p.Text, dir, t, p.Type); err != nil {
			return "", fmt.Errorf("%s: %w", p.Text, err)
		}
	}
	var b strings.Builder
	for _, n := range sortedKeys(all) {
		b.WriteString(n + " " + all[n] + "\n")
	}
	return b.String(), nil
}

func portBits(out map[string]string, name, dir string, t *eval.Type,
	st *sema.Type,
) error {
	if t.BaseType().Kind == eval.KindRecord {
		for i, f := range t.Fields {
			e := st.Base().Fields[i]
			if err := portBits(out, name+"["+e.Text+"]", dir, f.Type,
				e.Type); err != nil {
				return err
			}
		}
		return nil
	}
	n, err := width(t)
	out[name] = fmt.Sprintf("%s %d", dir, n)
	return err
}

// width is the number of bits synthesis gives a value of type t.
func width(t *eval.Type) (int, error) {
	switch t.BaseType().Kind {
	case eval.KindEnum:
		if n := t.BaseType().Name; strings.EqualFold(n, "std_ulogic") {
			return 1, nil
		}
		return bits.Len(uint(len(t.BaseType().Literals) - 1)), nil
	case eval.KindInteger:
		lo, hi := t.Range.Low(), t.Range.High()
		if lo >= 0 {
			return bits.Len64(uint64(hi)), nil
		}
		return max(bits.Len64(uint64(max(hi, 0))),
			bits.Len64(uint64(-lo-1))) + 1, nil
	case eval.KindArray:
		n, err := width(t.Elem)
		for _, r := range t.Bounds {
			n *= int(r.Len())
		}
		return n, err
	case eval.KindRecord:
		sum := 0
		for _, f := range t.Fields {
			n, err := width(f.Type)
			if err != nil {
				return 0, err
			}
			sum += n
		}
		return sum, nil
	}
	return 0, fmt.Errorf("type %s has no hardware form", t.Name)
}
