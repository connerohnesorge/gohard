package synth_test

import (
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/rtl"
	"github.com/connerohnesorge/gohard/v2/internal/rtl/infer"
	"github.com/connerohnesorge/gohard/v2/internal/synth"
)

// TestNEORV32Report pins what is found in the CPU and in the UP5K system.
// Mapped by Yosys, these are the flip-flops and block RAMs of
// docs/inference.md.
func TestNEORV32Report(t *testing.T) {
	p := neorv32(t)
	p.prev = analyze(t, p)
	const cpu = `exec.state: state machine, 11 states, binary, ` +
		`starts in s_restart
fetch.state: state machine, 3 states, binary, starts in s_restart
fifo: RAM 2x17, 1 write port, 1 read port combinational
fifo: RAM 2x17, 1 write port, 1 read port combinational
regfile: RAM 32x32, 1 write port, 2 read ports read-first`
	const spram = `
spram: RAM 2048x8, 1 write port, 1 read port read-first`
	for _, x := range []struct{ top, generics, sum, lines string }{
		{"neorv32.neorv32_cpu", "", "34 registers (629 bits), " +
			"3 memories, 2 state machines, 6 counters, " +
			"1 shift register", cpu},
		{"neorv32.neorv32_top", strings.ReplaceAll(up5k,
			"IO_CLINT_EN=true", ""), "95 registers (931 bits), " +
			"8 memories, 4 state machines, 12 counters, " +
			"10 shift registers",
			`keeper.state: state machine, 3 states, binary, ` +
				`starts in s_idle
state: state machine, 3 states, binary, starts in s_idle
` + cpu + spram + spram + spram + spram + `
$rom$rom_access: ROM 256x32, 1 read port clocked, with contents`},
	} {
		p.generics = generics(x.generics)
		d, ds := synth.Elaborate(p.prev, p.options(x.top))
		if d == nil {
			t.Fatal(show(ds))
		}
		r, err := infer.Collect(d, nil)
		if err != nil {
			t.Fatal(err)
		}
		if got := r.Summary(); got != x.sum {
			t.Errorf("%s: %s, want %s", x.top, got, x.sum)
		}
		var lines []string
		for _, i := range r.Items {
			if i.Kind == "memory" || i.Kind == infer.NoteFSM {
				_, name, _ := strings.Cut(i.Path, "_inst.")
				for strings.Contains(name, "_inst.") {
					_, name, _ = strings.Cut(name, "_inst.")
				}
				if i.Kind == "memory" {
					name = name[strings.LastIndex(name, ".")+1:]
				}
				lines = append(lines, name+": "+i.Text)
			}
		}
		if got := strings.Join(lines, "\n"); got != x.lines {
			t.Errorf("%s:\n%s\nwant:\n%s", x.top, got, x.lines)
		}
	}
}

// TestInferCorpus: running the passes on a design that has them already
// changes neither the notes nor what it computes.
func TestInferCorpus(t *testing.T) {
	for _, name := range corpus(t) {
		if rejects[name] != "" {
			continue
		}
		p := corpusProject(t, name)
		d, ds := synth.Elaborate(analyze(t, p), p.options("top"))
		if d == nil {
			t.Fatal(show(ds))
		}
		text := string(rtl.Encode(d))
		infer.Run(d, infer.Options{})
		if name != "fsm-encoding" && string(rtl.Encode(d)) != text {
			t.Errorf("%s: a second run changes the design", name)
		}
	}
}

// TestInferBudget: a machine past the budget is noted as partial, and
// the design stays valid.
func TestInferBudget(t *testing.T) {
	p := corpusProject(t, "fsm-ok")
	d, ds := synth.Elaborate(analyze(t, p), p.options("top"))
	if d == nil {
		t.Fatal(show(ds))
	}
	m := d.Module(d.Top)
	for _, steps := range []int{1, 10, 100, 1000} {
		for _, f := range infer.Extract(d, m, steps) {
			if f.Partial != (len(f.Edges) == 0) {
				t.Errorf("%d steps: %s has %d edges, partial %v", steps,
					f.Name, len(f.Edges), f.Partial)
			}
		}
	}
	if fs := infer.Extract(d, m, 1); len(fs) == 0 || !fs[0].Partial {
		t.Error("one step is enough")
	}
}
