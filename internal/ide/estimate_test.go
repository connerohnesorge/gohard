package ide

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v3/internal/rtl"
	"github.com/connerohnesorge/gohard/v3/internal/server"
	"github.com/connerohnesorge/gohard/v3/internal/techmap"
)

// targeted is the project of the codelens/estimate fixture for a part.
func targeted(t *testing.T, part string) project {
	t.Helper()
	text, err := os.ReadFile(
		"../../testdata/lsp/codelens/estimate/in/top.vhd")
	if err != nil {
		t.Fatal(err)
	}
	return project{"top.vhd": text, "gohard.yaml": []byte("targets:\n" +
		"  board:\n    top: top\n    part: " + part + "\n")}
}

func architectureLens(t *testing.T, a *Analyzer, now, hw *server.Snapshot,
	entity string,
) string {
	t.Helper()
	ls, _ := run(a.HardwareLenses(now, hw, uri("top.vhd")))
	d, _ := now.Document(uri("top.vhd"))
	at := strings.Index(string(d.Text()), "architecture rtl of "+entity)
	for _, l := range ls {
		if l.Span.Start == at+len("architecture ") {
			return l.Title
		}
	}
	t.Fatalf("no lens on %s: %+v", entity, ls)
	return ""
}

// TestEstimate: the lens of the top has the numbers of the mapper, only
// for a part it knows, and only once Estimate has run.
func TestEstimate(t *testing.T) {
	for _, c := range []struct {
		part string
		dev  techmap.Device
		ok   bool
	}{
		{"ICE40UP5K-SG48", techmap.UP5K, true},
		{"iCE40HX1K-TQ144", techmap.HX1K, true},
		{"iCE40HX8K-CT256", techmap.HX8K, true},
		{"iCE40LP8K-CM81", 0, false},
		{"LFE5U-25F-6BG381C", 0, false},
	} {
		a := New(Options{ToolVersion: "test"})
		snap := snapshotOf(t, targeted(t, c.part), nil)
		h, _ := run(a.Hardware(snap))
		if s := architectureLens(t, a, snap, snap, "top"); strings.
			Contains(s, "estimate") {
			t.Errorf("%s: before the mapper ran: %q", c.part, s)
		}
		changed, slices := run(a.Estimate(snap))
		if changed != c.ok {
			t.Errorf("%s: changed %v", c.part, changed)
		}
		s := architectureLens(t, a, snap, snap, "top")
		if !c.ok {
			if strings.Contains(s, "estimate") {
				t.Errorf("%s: %q", c.part, s)
			}
			continue
		}
		if slices < 10 {
			t.Errorf("%s: all in %d slices", c.part, slices)
		}
		_, r, err := techmap.Map(h.Tops[0].Design,
			techmap.Options{Device: c.dev})
		if err != nil {
			t.Fatal(err)
		}
		want := fmt.Sprintf("estimate for iCE40 %s: %d LUT4, %d FF, "+
			"%d carries, depth %d", strings.ToUpper(c.dev.String()),
			r.LUTs, r.FFs, r.Carries, r.Timing.Depth)
		if !strings.HasSuffix(s, " · "+want) {
			t.Errorf("%s: %q, want %q", c.part, s, want)
		}
		if again, n := run(a.Estimate(snap)); again || n > 3 {
			t.Errorf("%s: mapped the same design again", c.part)
		}
	}
}

// TestEstimateEdit: an edit keeps the numbers, marked as old, until a
// new synthesis; then the lens has none until the mapper has run.
func TestEstimateEdit(t *testing.T) {
	a := New(Options{ToolVersion: "test"})
	p := targeted(t, "ICE40UP5K-SG48")
	saved := snapshotOf(t, p, nil)
	run(a.Hardware(saved))
	run(a.Estimate(saved))
	was := architectureLens(t, a, saved, saved, "top")
	p["top.vhd"] = []byte(strings.Replace(string(p["top.vhd"]),
		"generic map (16)", "generic map (12)", 1))
	p["top.vhd"] = []byte(strings.Replace(string(p["top.vhd"]),
		"en, a)", "en, a(11 downto 0))", 1))
	p["top.vhd"] = []byte(strings.Replace(string(p["top.vhd"]),
		"begin\n  u_a", "begin\n  a(15 downto 12) <= x\"0\";\n  u_a", 1))
	now := snapshotOf(t, p, nil)
	if s := architectureLens(t, a, now, saved, "top"); s !=
		was+" (when last saved)" {
		t.Errorf("after an edit: %q", s)
	}
	h, _ := run(a.Hardware(now))
	if len(h.Tops) != 1 || h.Tops[0].Design == nil {
		t.Fatalf("%+v", h.Check())
	}
	if s := architectureLens(t, a, now, now, "top"); strings.Contains(s,
		"estimate") {
		t.Errorf("the estimate of another design: %q", s)
	}
	run(a.Estimate(now))
	if s := architectureLens(t, a, now, now, "top"); !strings.Contains(s,
		"20 FF") {
		t.Errorf("after the mapper: %q", s)
	}
}

// TestEstimateCopies: a copied task goes on by itself, although the
// mapper works in place.
func TestEstimateCopies(t *testing.T) {
	a := New(Options{ToolVersion: "test"})
	snap := snapshotOf(t, targeted(t, "ICE40UP5K-SG48"), nil)
	run(a.Hardware(snap))
	task := a.Estimate(snap)
	var copies []server.Task[bool]
	for {
		copies = append(copies, task)
		sl := task.Run(server.SliceBudget)
		if sl.Done {
			break
		}
		task = sl.Next
	}
	want := architectureLens(t, a, snap, snap, "top")
	for i, c := range copies[1:] {
		a.estimates = nil
		run(c)
		if s := architectureLens(t, a, snap, snap, "top"); s != want {
			t.Fatalf("copy %d: %q, want %q", i, s, want)
		}
	}
}

const soc = `library ieee, neorv32;
use ieee.std_logic_1164.all;
entity soc is
  port (clk, rstn : in std_ulogic; gpio : out std_ulogic_vector(31 downto 0));
end entity;
architecture rtl of soc is
begin
  u : entity neorv32.neorv32_top
    generic map (CLOCK_FREQUENCY => 12000000, IMEM_EN => true,
      IMEM_SIZE => 8192, DMEM_EN => true, DMEM_SIZE => 8192,
      IO_GPIO_NUM => 4, BOOT_MODE_SELECT => 0)
    port map (clk_i => clk, rstn_i => rstn, gpio_o => gpio);
end architecture;
`

// TestShare: in NEORV32 the numbers of the instances of each module and
// of its own logic add up to those of the mapped top.
func TestShare(t *testing.T) {
	if testing.Short() {
		t.Skip("maps a processor")
	}
	a := New(Options{ToolVersion: "test"})
	p := neorv(t)
	p["soc.vhd"] = []byte(soc)
	h, _ := run(a.Hardware(snapshotOf(t, p, nil)))
	var d *rtl.Design
	for _, x := range h.Tops {
		if x.Name == "work.soc" {
			d = x.Design
		}
	}
	if d == nil {
		t.Fatal("no soc")
	}
	out, r, err := techmap.Map(d, techmap.Options{})
	if err != nil {
		t.Fatal(err)
	}
	of := share(d, out.Module(out.Top))
	top := of[d.Top]
	if len(top) != 1 || top[0][eLUTs] != r.LUTs || top[0][eFFs] != r.FFs ||
		top[0][eCarries] != r.Carries || top[0][eRAMs] != r.BRAMs {
		t.Fatalf("top %v, want %+v", top, r.Cells)
	}
	parts := 0
	for name, as := range of {
		if strings.Contains(name, "neorv32_cpu(") {
			parts++
			if len(as) != 1 || as[0][eLUTs] < 500 ||
				as[0][eLUTs] >= r.LUTs || as[0][eFFs] < 300 {
				t.Errorf("%s: %v of %v", name, as, top)
			}
		}
	}
	if parts != 1 || len(of) < 10 {
		t.Errorf("%d modules, %d CPUs", len(of), parts)
	}
}
