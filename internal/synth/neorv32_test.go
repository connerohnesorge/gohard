package synth_test

import (
	"bytes"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/config"
	"github.com/connerohnesorge/gohard/v2/internal/diag"
	"github.com/connerohnesorge/gohard/v2/internal/elab/hier"
	"github.com/connerohnesorge/gohard/v2/internal/env/realenv"
	"github.com/connerohnesorge/gohard/v2/internal/rtl"
	"github.com/connerohnesorge/gohard/v2/internal/rtl/rtltest"
	"github.com/connerohnesorge/gohard/v2/internal/sema"
	"github.com/connerohnesorge/gohard/v2/internal/synth"
)

func neorv32(t testing.TB) project {
	t.Helper()
	const root = "testdata/neorv32"
	list, err := os.ReadFile("../../" + root + "/rtl/file_list_core.f")
	if err != nil {
		t.Skip("NEORV32 is not checked out")
	}
	var fs []string
	for _, f := range strings.Fields(string(list)) {
		fs = append(fs, strings.Replace(f, "$NEORV32_HOME", root, 1))
	}
	var p project
	p.read(t, "neorv32", fs...)
	return p
}

func generics(list string) []hier.Override {
	var out []hier.Override
	for _, g := range strings.Fields(list) {
		n, v, _ := strings.Cut(g, "=")
		out = append(out, hier.Override{Name: n, Value: v})
	}
	return out
}

// up5k is the configuration of the NEORV32 system on the UP5K (#107).
const up5k = `CLOCK_FREQUENCY=12000000 BOOT_MODE_SELECT=2 IMEM_EN=true
	IMEM_SIZE=8192 DMEM_EN=true DMEM_SIZE=8192 IO_GPIO_NUM=4
	IO_UART0_EN=true IO_CLINT_EN=true`

// program is a random NEORV32 program that first loads every register.
func program(seed uint64) []uint32 {
	r := rtltest.NewRand(seed)
	reg := func() uint32 { return uint32(r.Intn(32)) }
	imm := func() uint32 { return uint32(r.Intn(1 << 12)) }
	var p []uint32
	for i := uint32(1); i < 32; i++ {
		p = append(p, imm()<<20|i<<7|0x13) // addi xi, x0, imm
	}
	p = append(p, 0x340<<20|2<<12|0x73) // csrr x0, mscratch
	for len(p) < 250 {
		rd, a, b := reg(), reg(), reg()
		f := uint32(r.Intn(8))
		switch r.Intn(8) {
		case 0, 1: // register operations
			f7 := uint32(0)
			if (f == 0 || f == 5) && r.Bool(2) {
				f7 = 0x20
			}
			p = append(p, f7<<25|b<<20|a<<15|f<<12|rd<<7|0x33)
		case 2: // immediate operations
			i := imm()
			if f == 1 || f == 5 {
				i &= 31
			}
			p = append(p, i<<20|a<<15|f<<12|rd<<7|0x13)
		case 3: // lui and auipc
			p = append(p, uint32(r.Uint64())&^0xfff|rd<<7|
				[]uint32{0x37, 0x17}[r.Intn(2)])
		case 4: // aligned load
			p = append(p, imm()&^3<<20|2<<12|rd<<7|0x03)
		case 5: // aligned store
			i := imm() &^ 3
			p = append(p, i>>5<<25|b<<20|2<<12|i&31<<7|0x23)
		case 6: // a branch over the next instruction
			f = []uint32{0, 1, 4, 5, 6, 7}[r.Intn(6)]
			p = append(p, b<<20|a<<15|f<<12|8<<7|0x63,
				imm()<<20|rd<<7|0x13)
		case 7: // mscratch and mtvec
			p = append(p, []uint32{0x340, 0x305}[r.Intn(2)]<<20|a<<15|
				uint32(1+r.Intn(3))<<12|rd<<7|0x73)
		}
	}
	return append(p, 0x6f) // jal x0, 0
}

// cpuBench is a testbench that runs program on neorv32_cpu, from
// memories that answer in the next cycle.
func cpuBench(prog []uint32, cycles int) string {
	var b strings.Builder
	for i, w := range prog {
		fmt.Fprintf(&b, "    %d => x\"%08x\",\n", i, w)
	}
	return `library ieee, neorv32;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;
use neorv32.neorv32_package.all;
entity synth_tb is end entity;
architecture a of synth_tb is
  type mem_t is array (0 to 1023) of std_ulogic_vector(31 downto 0);
  constant prog : mem_t := (
` + b.String() + `    others => x"0000006f");
  signal data : mem_t := (others => x"deadbeef");
  signal clk, rstn : std_ulogic := '0';
  signal ireq, dreq : bus_req_t;
  signal irsp, drsp : bus_rsp_t := rsp_terminate_c;
  signal trc : trace_port_t;
  signal slp, ife, dfe : std_ulogic;
begin
  dut : entity neorv32.neorv32_cpu port map (
    clk_i => clk, rstn_i => rstn, mtime_i => (others => '0'),
    trace_o => trc, sleep_o => slp, msi_i => '0', mei_i => '0',
    mti_i => '0', firq_i => (others => '0'), dbi_i => '0',
    ifence_o => ife, ibus_req_o => ireq, ibus_rsp_i => irsp,
    dfence_o => dfe, dbus_req_o => dreq, dbus_rsp_i => drsp);
  process
  begin
    wait for 10 ns;
    rstn <= '1';
    for i in 1 to ` + fmt.Sprint(cycles) + ` loop
      wait for 5 ns;
      clk <= '1';
      wait for 5 ns;
      clk <= '0';
    end loop;
    wait;
  end process;
  process (clk)
  begin
    if rising_edge(clk) then
      irsp <= (ireq.stb, '0',
        prog(to_integer(unsigned(ireq.addr(11 downto 2)))));
      drsp <= (dreq.stb, '0',
        data(to_integer(unsigned(dreq.addr(11 downto 2)))));
      if dreq.stb = '1' and dreq.rw = '1' then
        data(to_integer(unsigned(dreq.addr(11 downto 2)))) <= dreq.data;
      end if;
    end if;
  end process;
end architecture;
`
}

// neorv32_cpu runs random programs as in the simulator, once every
// register is loaded.
func TestNEORV32CPU(t *testing.T) {
	p := neorv32(t)
	p.prev = analyze(t, p)
	d := p.lower(t, "neorv32.neorv32_cpu")
	seeds := uint64(4)
	if testing.Short() {
		seeds = 1
	}
	for seed := range seeds {
		tr := simulate(t, p, cpuBench(program(seed), 1500))
		// 31 instructions of at most 5 cycles, and the reset.
		a, err := replay(tr, d, 2000_000_000)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("seed %d: %v", seed, a.Counts)
		if err := a.Err(); err != nil {
			t.Errorf("seed %d: %v", seed, err)
		}
		if a.Counts[rtl.Equal] < 100_000 {
			t.Errorf("seed %d: only %d values compared", seed,
				a.Counts[rtl.Equal])
		}
	}
}

// The UP5K system of #107 lowers without a report, and agrees under
// random inputs.
func TestNEORV32System(t *testing.T) {
	p := neorv32(t)
	p.prev = analyze(t, p)
	p.generics = generics(up5k)
	d, ds := synth.Elaborate(p.prev, p.options("neorv32.neorv32_top"))
	if d == nil || len(ds) > 0 {
		t.Fatalf("diagnostics:\n%s", show(ds))
	}
	if err := rtl.Validate(d); err != nil {
		t.Fatal(err)
	}
	if testing.Short() {
		return
	}
	a, err := agree(t, p, d, 1, 200, warmUp)
	if err != nil {
		t.Fatal(err)
	}
	t.Log(a.Counts)
	if a.Counts[rtl.Mismatch] > 0 || a.Counts[rtl.Equal] == 0 {
		t.Error(a.Err())
	}
}

// The IR is the same for every file order, job count and run (P1).
func TestDeterminism(t *testing.T) {
	p := neorv32(t)
	p.generics = generics(up5k)
	const top = "neorv32.neorv32_top"
	want := rtl.Encode(p.lower(t, top))
	check := func(what string, p project) {
		if !bytes.Equal(rtl.Encode(p.lower(t, top)), want) {
			t.Errorf("%s changes the IR", what)
		}
	}
	check("a second run", p)
	r := rtltest.NewRand(1)
	for range 2 {
		q := p
		q.files = slices.Clone(p.files)
		for i := range q.files {
			j := i + r.Intn(len(q.files)-i)
			q.files[i], q.files[j] = q.files[j], q.files[i]
		}
		check("the file order", q)
	}
	for _, n := range []int{1, 16} {
		q := p
		cfg := config.Defaults()
		cfg.Libraries = p.libs
		q.prev = sema.Analyze(sema.Input{Config: cfg, Files: p.files,
			Jobs: realenv.New(realenv.Options{}).Jobs, Limit: n})
		check(fmt.Sprintf("-p %d", n), q)
	}
}

// Every limit gives synth/budget-exceeded or the design, never a panic,
// and the same one every time (P7).
func TestBudget(t *testing.T) {
	p := neorv32(t)
	p.prev = analyze(t, p)
	o := p.options("neorv32.neorv32_cpu")
	stopped, done := 0, 0
	for n := int64(1); n < 200_000; n = n*3 + 1 {
		o.StepBudget = n
		d, ds := synth.Elaborate(p.prev, o)
		_, again := synth.Elaborate(p.prev, o)
		if show(ds) != show(again) {
			t.Errorf("%d steps: %q, then %q", n, show(ds), show(again))
		}
		if d != nil {
			done++
			continue
		}
		stopped++
		last := ds[len(ds)-1]
		if last.Code != diag.SynthBudgetExceeded ||
			last.Class() != diag.Tool {
			t.Errorf("%d steps: %s", n, show(ds))
		}
	}
	if stopped == 0 || done == 0 {
		t.Errorf("%d runs stopped, %d did not", stopped, done)
	}
}

// BenchmarkElaborate is the lowering of neorv32_cpu from its cached
// analysis (#75: at most 0.5 s).
func BenchmarkElaborate(b *testing.B) {
	p := neorv32(b)
	r := analyze(b, p)
	for b.Loop() {
		d, _ := synth.Elaborate(r, p.options("neorv32.neorv32_cpu"))
		if d == nil {
			b.Fatal("no design")
		}
	}
}
