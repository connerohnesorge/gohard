package ide

import (
	"bytes"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v3/internal/diag"
	"github.com/connerohnesorge/gohard/v3/internal/rtl"
	"github.com/connerohnesorge/gohard/v3/internal/sema"
	"github.com/connerohnesorge/gohard/v3/internal/server"
)

func synthExample(t *testing.T, name string) []byte {
	t.Helper()
	text, err := os.ReadFile("../../testdata/synth/" + name + "/top.vhd")
	if err != nil {
		t.Fatal(err)
	}
	return text
}

// TestHardwareViews asks for every view at every byte of the examples:
// no crash, state machines that hold together, and an architecture lens
// that counts every register and latch of a design of one module.
func TestHardwareViews(t *testing.T) {
	t.Parallel()
	ps := synthProjects(t)
	delete(ps, "neorv32")
	delete(ps, "many")
	hovers, lenses, machines := 0, 0, 0
	for _, name := range slices.Sorted(maps.Keys(ps)) {
		snap := snapshotOf(t, ps[name], nil)
		a := New(Options{ToolVersion: "test"})
		h, _ := run(a.Hardware(snap))
		text := ps[name]["top.vhd"]
		q := server.Query{Snap: snap, Hardware: snap, URI: uri("top.vhd")}
		var was *sema.Decl
		field := ""
		for q.Offset = range text {
			hovers += len(h.hover(h.Analysis, q))
			// The machines at a byte depend on the object there.
			o, f := h.object(q)
			if o == was && f == field && text[q.Offset] != '\n' {
				continue
			}
			was, field = o, f
			for _, m := range h.machines(q) {
				machines++
				checkMachine(t, name, m)
			}
		}
		ls := h.lenses(h.Analysis, q.URI, nil)
		if len(h.Tops) != 1 || h.Tops[0].Design == nil ||
			len(h.Tops[0].Design.Modules) != 1 {
			continue
		}
		regs, bits := 0, 0
		m := h.Tops[0].Design.Modules[0]
		for i := range m.Cells {
			if c := &m.Cells[i]; c.Kind == rtl.Dff {
				regs++
				bits += m.Net(c.Y).Width
			}
		}
		if regs == 0 {
			continue
		}
		lenses++
		want := fmt.Sprintf("%d registers (%d bits)", regs, bits)
		if regs == 1 {
			want = fmt.Sprintf("1 register (%d bit", bits)
		}
		if !slices.ContainsFunc(ls, func(l server.Lens) bool {
			return strings.HasPrefix(l.Title, want)
		}) {
			t.Errorf("%s: lenses %+v, want %q", name, ls, want)
		}
	}
	t.Logf("%d hovers, %d architectures, %d machines", hovers, lenses,
		machines)
	if hovers < 1000 || lenses < 10 || machines < 20 {
		t.Error("the examples show too little")
	}
}

func checkMachine(t *testing.T, name string, m server.StateMachine) {
	t.Helper()
	in := func(i int) bool { return i >= 0 && i < len(m.States) }
	if m.Reset != -1 && !in(m.Reset) {
		t.Errorf("%s: %s resets to state %d", name, m.Name, m.Reset)
	}
	for _, x := range m.Transitions {
		if !in(x.From) || !in(x.To) {
			t.Fatalf("%s: %s: transition %+v", name, m.Name, x)
		}
		if m.States[x.From].DeadEnd && x.To != x.From {
			t.Errorf("%s: %s leaves its dead end", name, m.Name)
		}
		if m.States[x.To].Unreachable && !m.States[x.From].Unreachable {
			t.Errorf("%s: %s reaches %s", name, m.Name,
				m.States[x.To].Name)
		}
	}
}

// TestHardwareStale: after an edit the views show the last hardware and
// say so; an edited unit has no hover, since its names may have changed.
func TestHardwareStale(t *testing.T) {
	text := synthExample(t, "fsm-ok")
	a := New(Options{ToolVersion: "test"})
	saved := snapshotOf(t, project{"top.vhd": text}, nil)
	run(a.Hardware(saved))
	at := bytes.Index(text, []byte("case ctrl.state is"))
	if at < 0 {
		t.Fatal("no case of ctrl.state")
	}
	for _, c := range []struct {
		name  string
		text  []byte
		shift int
		want  string
	}{
		{"same", text, 0, "**Hardware**: register, 2 bits"},
		{"moved", append([]byte("-- a\n"), text...), 5,
			"**Hardware** (when last saved): register, 2 bits"},
		{"edited", bytes.Replace(text, []byte("\nbegin\n"),
			[]byte("\nbegin\n-- a\n"), 1), 5, ""},
	} {
		now := snapshotOf(t, project{"top.vhd": c.text}, nil)
		got, _ := run(a.HardwareHover(server.Query{Snap: now,
			URI: uri("top.vhd"), Offset: at + c.shift + 10}, saved))
		if s := strings.Join(got, ""); !strings.HasPrefix(s, c.want) ||
			c.want == "" && s != "" {
			t.Errorf("%s: hover %q, want %q", c.name, s, c.want)
		}
		ls, _ := run(a.HardwareLenses(now, saved, uri("top.vhd")))
		if len(ls) == 0 {
			t.Fatalf("%s: no lens", c.name)
		}
		for _, l := range ls {
			if strings.HasSuffix(l.Title, "(when last saved)") ==
				(c.name == "same") {
				t.Errorf("%s: lens %q", c.name, l.Title)
			}
		}
	}
}

// TestHardwareShown: the hovers of an edited text show the hardware of
// the last save without making it again, also after a request that
// synthesized the edited text and for a save with an error.
func TestHardwareShown(t *testing.T) {
	text := synthExample(t, "fsm-ok")
	runs := 0
	a := New(Options{ToolVersion: "test", Probe: &sema.Probe{
		Phase: func(name string) {
			if name == "analyzed" || name == "synthesis" {
				runs++
			}
		}}})
	edit := func(s string) *server.Snapshot {
		return snapshotOf(t, project{"top.vhd": append([]byte(s),
			text...)}, nil)
	}
	for _, s := range []string{"", "error;\n"} {
		saved := edit(s)
		run(a.Synthesis(saved))
		for i := range 4 {
			now := edit(s + strings.Repeat("--\n", i+1))
			q := server.Query{Snap: now, URI: uri("top.vhd"), Offset: -1}
			run(a.StateMachines(q))
			q.Offset = bytes.Index(text, []byte("case ctrl.state is")) +
				10 + len(s) + 3*(i+1)
			was := runs
			ls, _ := run(a.HardwareHover(q, saved))
			run(a.HardwareLenses(now, saved, q.URI))
			if runs != was {
				t.Errorf("%q, edit %d: %d analyses or syntheses", s, i,
					runs-was)
			}
			if (len(ls) > 0) != (s == "") {
				t.Errorf("%q, edit %d: hover %q", s, i, ls)
			}
		}
	}
}

// TestLatchFixParts: no default for a signal of which something else
// drives a part.
func TestLatchFixParts(t *testing.T) {
	const design = `library ieee;
use ieee.std_logic_1164.all;
entity top is
  port (en : in std_ulogic; y : out std_ulogic_vector(3 downto 0));
end entity;
architecture rtl of top is
begin
  p : process (all) begin
    if en = '1' then
      TARGET;
    end if;
  end process;
  REST
end architecture;
`
	for _, c := range []struct {
		target, rest string
		fixes        int
	}{
		{`y <= x"1"`, "", 1},
		{`y(1 downto 0) <= "01"`, "", 1},
		{`y(1 downto 0) <= "01"`, "assert y(0) = '1';", 1},
		{`y(1 downto 0) <= "01"`, `y(3 downto 2) <= "10";`, 0},
	} {
		text := []byte(strings.NewReplacer("TARGET", c.target, "REST",
			c.rest).Replace(design))
		a := New(Options{ToolVersion: "test"})
		h, _ := run(a.Hardware(snapshotOf(t, project{"top.vhd": text},
			nil)))
		at := bytes.Index(text, []byte(c.target))
		if n := len(h.addDefault("top.vhd", uri("top.vhd"), text,
			at)); n != c.fixes {
			t.Errorf("%s, %s: %d fixes, want %d", c.target, c.rest, n,
				c.fixes)
		}
	}
}

// TestLatchFix: the default that the quick fix adds removes the latch,
// for each kind of object and type.
func TestLatchFix(t *testing.T) {
	const design = `library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;
entity top is
  port (en : in std_ulogic; y : out std_ulogic_vector(7 downto 0));
end entity;
architecture rtl of top is
  type state_t is (idle, busy);
  subtype small is integer range 3 to 9;
  signal x : TYPE;
begin
  p : process (all) begin
    if en = '1' then
      x <= VALUE;
    end if;
  end process;
  y <= x"01" when x = VALUE else x"00";
end architecture;
`
	for _, c := range []struct{ typ, value, zero string }{
		{"std_ulogic", "'1'", "'0'"},
		{"bit", "'1'", "'0'"},
		{"boolean", "true", "FALSE"},
		{"state_t", "busy", "idle"},
		{"small", "7", "3"},
		{"integer range -9 to 9", "7", "0"},
		{"unsigned(3 downto 0)", `"0110"`, "(others => '0')"},
	} {
		text := []byte(strings.NewReplacer("TYPE", c.typ, "VALUE",
			c.value).Replace(design))
		a := New(Options{ToolVersion: "test"})
		latch := func(text []byte) (*Hardware, []diag.Diagnostic) {
			h, _ := run(a.Hardware(snapshotOf(t,
				project{"top.vhd": text}, nil)))
			return h, slices.DeleteFunc(h.Check(),
				func(d diag.Diagnostic) bool {
					return d.Code != diag.SynthLatch
				})
		}
		h, ds := latch(text)
		if len(ds) != 1 {
			t.Fatalf("%s: %d latches: %v", c.typ, len(ds), h.Check())
		}
		at := bytes.Index(text, []byte("x <= "+c.value))
		fixes := h.addDefault("top.vhd", uri("top.vhd"), text, at)
		if len(fixes) != 1 {
			t.Fatalf("%s: %d fixes", c.typ, len(fixes))
		}
		e := fixes[0].Edits[0].Edits[0]
		if !strings.HasPrefix(e.NewText, "x <= "+c.zero+";") {
			t.Errorf("%s: %q", c.typ, e.NewText)
		}
		text = slices.Concat(text[:e.Span.Start], []byte(e.NewText),
			text[e.Span.End:])
		if h, ds := latch(text); len(ds) != 0 || h.Tops[0].Design == nil {
			t.Errorf("%s: after the fix: %v\n%s", c.typ, h.Check(), text)
		}
	}
}
