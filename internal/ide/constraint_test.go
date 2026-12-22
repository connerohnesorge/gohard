package ide

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/diag"
	"github.com/connerohnesorge/gohard/v2/internal/server"
)

func constraintProject() project {
	return project{
		"gohard.yaml": []byte(`targets:
  ice:
    top: blinky
    board: icebreaker
    constraints: [pins/ice.pcf, pins/ice.sdc]
  ecp:
    top: blinky
    part: LFE5U-25F-6BG381C
    constraints: [pins/ulx3s.lpf, pins/none.lpf, ../out.lpf]
`),
		"blinky.vhd": []byte(`library ieee;
use ieee.std_logic_1164.all;

entity blinky is
  port (
    -- The board clock.
    clk : in std_logic;
    btn : in std_logic;
    led : out std_logic_vector(0 to 1)
  );
end entity;

architecture rtl of blinky is
begin
  process (clk) is
  begin
    if rising_edge(clk) then
      led <= btn & '1';
    end if;
  end process;
end architecture;
`),
		"pins/ice.pcf": []byte("set_io clk 35\nset_io btn 10\n" +
			"set_io led[0] 11\nset_io led[1] 37\nset_io ledd[1] 38\n"),
		"pins/ice.sdc": []byte(
			"create_clock -period 40 [get_ports clk]\n"),
		"pins/ulx3s.lpf": []byte(`LOCATE COMP "clk" SITE "G2";
LOCATE COMP "btn" SITE "D6";
LOCATE COMP "LED[0]" SITE "B2";
LOCATE COMP "led[1]" SITE "C2";
IOBUF PORT "led[1]" IO_TYPE=LVCMOS33 DRIVE=8;
`),
	}
}

// find is the query at the nth occurrence of text in file.
func find(t *testing.T, an *Analysis, file, text string, n int,
) server.Query {
	t.Helper()
	d, ok := an.Snap.Document(uri(file))
	if !ok {
		t.Fatalf("no document %s", file)
	}
	off, s := 0, string(d.Text())
	for ; ; n-- {
		i := strings.Index(s[off:], text)
		if i < 0 {
			t.Fatalf("%s has no %q", file, text)
		}
		off += i
		if n == 0 {
			return server.Query{Snap: an.Snap, URI: uri(file),
				Offset: off}
		}
		off++
	}
}

func locs(an *Analysis, ls []server.Location) string {
	var out []string
	for _, l := range ls {
		d, _ := an.Snap.Document(l.URI)
		line, col := d.Index().LineCol(l.Span.Start)
		out = append(out, fmt.Sprintf("%s:%d:%d %s", d.Rel, line, col,
			d.Text()[l.Span.Start:l.Span.End]))
	}
	return strings.Join(out, "\n")
}

func TestConstraintDiagnostics(t *testing.T) {
	an := analyze(t, snapshotOf(t, constraintProject(), nil))
	var got []string
	for _, fd := range an.Diagnostics {
		for _, d := range fd.Diagnostics {
			got = append(got, fmt.Sprintf("%s %s:%d:%d %s",
				strings.TrimPrefix(fd.URI, "file:///work/"), d.Path,
				d.Line, d.Col, d.Code))
		}
	}
	want := []string{
		"gohard.yaml gohard.yaml:9:35 constraint/unreadable",
		"pins/ice.pcf pins/ice.pcf:5:8 constraint/unknown-port",
		"pins/ulx3s.lpf pins/ulx3s.lpf:3:14 constraint/port-case",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"),
			strings.Join(want, "\n"))
	}
	// An open buffer wins over the file, and an edit of a constraint
	// file alone is a new analysis.
	a := New(Options{ToolVersion: "test"})
	run(a.Analysis(an.Snap))
	an2, _ := run(a.Analysis(snapshotOf(t, constraintProject(),
		map[string]string{"pins/ice.pcf": "set_io clk 999\n"})))
	for _, fd := range an2.Diagnostics {
		if fd.URI == uri("pins/ice.pcf") && (len(fd.Diagnostics) != 1 ||
			fd.Diagnostics[0].Code != diag.ConstraintUnknownPin) {
			t.Errorf("open buffer: %+v", fd.Diagnostics)
		}
	}
}

func TestConstraintHover(t *testing.T) {
	a := New(Options{ToolVersion: "test"})
	// Targets are in the order of their names: ecp, ice.
	an := analyze(t, snapshotOf(t, constraintProject(), nil))
	for _, c := range []struct {
		file, text string
		n          int
		want       []string // substrings
	}{
		{"pins/ice.pcf", "led[0]", 0, []string{"`led[0]` is `led(1)`",
			"STD_LOGIC_VECTOR"}},
		{"pins/ice.pcf", "clk", 0, []string{"The board clock."}},
		{"pins/ice.pcf", "35", 0, []string{
			"pin `35` of iCE40UP5K-SG48, given to `clk`", "can drive a global clock",
			"on icebreaker: clk12_0"}},
		{"pins/ulx3s.lpf", "LED[0]", 0, []string{"led"}},
		{"pins/ice.sdc", "clk", 0, []string{"The board clock."}},
		{"pins/ice.pcf", "ledd", 0, nil},
		{"pins/ice.pcf", "set_io", 0, nil},
		{"blinky.vhd", "led", 0, []string{
			"- pins/ice.pcf:3: `led[0]` at pin 11 (led_0, led_r_0)",
			"Constraints:\n- pins/ulx3s.lpf:3: `LED[0]` at pin B2\n",
			"- pins/ulx3s.lpf:4: `led[1]` at pin C2\n" +
				"- pins/ulx3s.lpf:5: `led[1]` " +
				"IO_TYPE=LVCMOS33 DRIVE=8"}},
		{"blinky.vhd", "clk", 1, []string{
			"- pins/ice.sdc:1: `clk` at 25 MHz"}},
	} {
		h, _ := run(a.Hover(find(t, an, c.file, c.text, c.n)))
		if (h == nil) != (c.want == nil) {
			t.Errorf("%s %s: %v", c.file, c.text, h)
			continue
		}
		for _, w := range c.want {
			if !strings.Contains(h.Markdown, w) {
				t.Errorf("%s %s: no %q in\n%s", c.file, c.text, w,
					h.Markdown)
			}
		}
	}
	// A name that no constraint can mean keeps its hover.
	h, _ := run(a.Hover(find(t, an, "blinky.vhd", "rtl", 0)))
	if h == nil || strings.Contains(h.Markdown, "Constraints") {
		t.Errorf("rtl: %v", h)
	}
}

func TestConstraintNavigation(t *testing.T) {
	a := New(Options{ToolVersion: "test"})
	an := analyze(t, snapshotOf(t, constraintProject(), nil))
	for _, c := range []struct {
		file, text string
		n          int
		want       string
	}{
		{"pins/ice.pcf", "led[1]", 0, "blinky.vhd:9:5 led"},
		{"pins/ulx3s.lpf", "LED[0]", 0, "blinky.vhd:9:5 led"},
		{"pins/ice.sdc", "clk", 0, "blinky.vhd:7:5 clk"},
		{"pins/ice.pcf", "35", 0, ""},
		// The declaration leads to its constraints, a use to the
		// declaration.
		{"blinky.vhd", "btn", 0, "pins/ulx3s.lpf:2:14 btn\n" +
			"pins/ice.pcf:2:8 btn"},
		{"blinky.vhd", "btn", 1, "blinky.vhd:8:5 btn"},
	} {
		ls, _ := run(a.Definition(find(t, an, c.file, c.text, c.n)))
		if got := locs(an, ls); got != c.want {
			t.Errorf("%s %s: got\n%s\nwant\n%s", c.file, c.text, got,
				c.want)
		}
	}
	want := "blinky.vhd:9:5 led\nblinky.vhd:18:7 led\n" +
		"pins/ulx3s.lpf:3:14 LED[0]\npins/ulx3s.lpf:4:14 led[1]\n" +
		"pins/ulx3s.lpf:5:13 led[1]\n" +
		"pins/ice.pcf:3:8 led[0]\npins/ice.pcf:4:8 led[1]"
	for _, file := range []string{"blinky.vhd", "pins/ice.pcf"} {
		ls, _ := run(a.References(find(t, an, file, "led", 0), true))
		if got := locs(an, ls); got != want {
			t.Errorf("references from %s: got\n%s\nwant\n%s", file, got,
				want)
		}
	}
}

func applyEdits(an *Analysis, r server.Renamed) map[string]string {
	out := map[string]string{}
	for _, fe := range r.Edits {
		d, _ := an.Snap.Document(fe.URI)
		s, at, b := string(d.Text()), 0, ""
		for _, e := range fe.Edits {
			b += s[at:e.Span.Start] + e.NewText
			at = e.Span.End
		}
		out[d.Rel] = b + s[at:]
	}
	return out
}

func TestConstraintRename(t *testing.T) {
	a := New(Options{ToolVersion: "test"})
	p := constraintProject()
	an := analyze(t, snapshotOf(t, p, nil))
	for _, file := range []string{"blinky.vhd", "pins/ice.pcf",
		"pins/ulx3s.lpf"} {
		name := "led"
		if file == "pins/ulx3s.lpf" {
			name = "LED"
		}
		q := find(t, an, file, name, 0)
		if sp, _ := run(a.PrepareRename(q)); sp == nil ||
			sp.End-sp.Start != 3 {
			t.Errorf("%s: PrepareRename %v", file, sp)
		}
		r, _ := run(a.Rename(q, "Lamp"))
		got := applyEdits(an, r)
		if r.Refused != "" || len(got) != 3 {
			t.Fatalf("%s: %+v", file, r)
		}
		want := strings.ReplaceAll(string(p["pins/ice.pcf"]), "led[",
			"Lamp[")
		if got["pins/ice.pcf"] != want {
			t.Errorf("%s: got\n%s\nwant\n%s", file, got["pins/ice.pcf"],
				want)
		}
		// The wrong letter case is gone too: nothing but the misspelled
		// ledd is wrong afterwards.
		q2 := constraintProject()
		for k, v := range got {
			q2[k] = []byte(v)
		}
		for _, fd := range analyze(t, snapshotOf(t, q2,
			nil)).Diagnostics {
			for _, d := range fd.Diagnostics {
				if d.Code != diag.ConstraintUnreadable &&
					d.Code != diag.ConstraintUnknownPort {
					t.Errorf("after rename: %s", d.Message)
				}
			}
		}
	}
	// An extended identifier loses its backslashes when the tools do so,
	// and a name no file can hold is refused.
	r, _ := run(a.Rename(find(t, an, "blinky.vhd", "btn", 0), `\Bt\`))
	if got := applyEdits(an, r)["pins/ice.pcf"]; !strings.Contains(got,
		"set_io Bt 10\n") {
		t.Errorf("extended: %s %s", r.Refused, got)
	}
	for _, c := range [][2]string{{"btn", `\a b\`}, {"btn", `\a#b\`},
		{"clk", `\a//b\`}, {"clk", `\a-b\`},
		{"btn", "led"}, {"btn", "1x"}} {
		r, _ := run(a.Rename(find(t, an, "pins/ice.pcf", c[0], 0), c[1]))
		if r.Refused == "" || len(r.Edits) > 0 {
			t.Errorf("%s to %s: %+v", c[0], c[1], r)
		}
	}
	for _, text := range []string{"ledd", "35", "set_io"} {
		q := find(t, an, "pins/ice.pcf", text, 0)
		if sp, _ := run(a.PrepareRename(q)); sp != nil {
			t.Errorf("%s: PrepareRename %v", text, sp)
		}
		if r, _ := run(a.Rename(q, "x")); r.Refused == "" {
			t.Errorf("%s: renamed", text)
		}
	}
}

func TestConstraintCompletion(t *testing.T) {
	a := New(Options{ToolVersion: "test"})
	for _, c := range []struct {
		file, text string
		want       []string // label: detail
	}{
		{"pins/ice.pcf", "set_io clk 35\nset_io l", []string{
			"led[0]: out led(1)", "led[1]: out led(0)"}},
		{"pins/ice.pcf", "set_io clk 35\nset_io c", []string{
			"clk: in clk, at pin 35"}},
		{"pins/ice.pcf", "set_io clk 35\nset_io btn 35", []string{
			"35: clk12_0, "}},
		{"pins/ulx3s.lpf", `IOBUF PORT "led[0]" IO`, []string{
			"IO_TYPE: "}},
		{"pins/ulx3s.lpf", `IOBUF PORT "led[0]" DRIVE=1`, []string{
			"12: ", "16: "}},
		{"pins/ice.sdc", "create_clock [get_ports c", []string{
			"clk: in clk"}},
		{"pins/ice.pcf", "set", nil},
	} {
		an := analyze(t, snapshotOf(t, constraintProject(),
			map[string]string{c.file: c.text}))
		items, _ := run(a.Completion(server.Query{Snap: an.Snap,
			URI: uri(c.file), Offset: len(c.text)}))
		ok := len(items) == len(c.want)
		var got []string
		for i, it := range items {
			got = append(got, it.Label+": "+it.Detail)
			ok = ok && (got[i] == c.want[i] || c.file == "pins/ice.pcf" &&
				strings.HasPrefix(got[i], c.want[i]))
		}
		if !ok {
			t.Errorf("%s: got %q, want %q", c.text, got, c.want)
		}
	}
}

func TestConstraintFixes(t *testing.T) {
	a := New(Options{ToolVersion: "test"})
	an := analyze(t, snapshotOf(t, constraintProject(), nil))
	for _, c := range [][3]string{
		{"pins/ice.pcf", "ledd[1]", "Change ledd[1] to led[1]"},
		{"pins/ulx3s.lpf", "LED[0]", "Change LED[0] to led[0]"},
		{"pins/ice.pcf", "clk", ""},
	} {
		q := find(t, an, c[0], c[1], 0)
		as, _ := run(a.CodeActions(q, server.Span{Start: q.Offset,
			End: q.Offset}, false))
		got := ""
		if len(as) > 0 {
			got = as[0].Title
		}
		if got != c[2] || len(as) > 1 {
			t.Errorf("%s: %+v", c[1], as)
		}
	}
}

// TestConstraintOutside: the server does not read a constraint file
// outside the root, so it cannot say which ports have no pin.
func TestConstraintOutside(t *testing.T) {
	p := constraintProject()
	p["gohard.yaml"] = []byte("targets:\n  ice: {top: blinky, board: " +
		"icebreaker, constraints: [pins/ice.pcf, ../more.pcf]}\n")
	p["pins/ice.pcf"] = []byte("set_io clk 35\nset_io btm 10\n")
	var got []string
	for _, fd := range analyze(t, snapshotOf(t, p, nil)).Diagnostics {
		for _, d := range fd.Diagnostics {
			got = append(got, d.Path+" "+string(d.Code))
		}
	}
	if want := []string{"pins/ice.pcf constraint/unknown-port"}; !slices.
		Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

// TestConstraintVendorIndex: a .qsf names a bit by its VHDL index, a
// .pcf by its position, and the editor follows each.
func TestConstraintVendorIndex(t *testing.T) {
	a := New(Options{ToolVersion: "test"})
	p := constraintProject()
	p["gohard.yaml"] = []byte("targets:\n  q: {top: blinky, part: " +
		"5CSEBA6U23I7, constraints: [a.qsf]}\n")
	p["a.qsf"] = []byte("set_location_assignment PIN_1 -to led[0]\n" +
		"set_location_assignment PIN_2 -to \n")
	an := analyze(t, snapshotOf(t, p, nil))
	h, _ := run(a.Hover(find(t, an, "a.qsf", "led", 0)))
	if h == nil || !strings.HasPrefix(h.Markdown,
		"`led[0]` is `led(0)`") {
		t.Errorf("hover: %+v", h)
	}
	q := find(t, an, "a.qsf", "-to ", 1)
	q.Offset += len("-to ")
	items, _ := run(a.Completion(q))
	found := false
	for _, it := range items {
		if it.Label == "led[0]" {
			found = strings.Contains(it.Detail, "led(0)") &&
				strings.Contains(it.Detail, "at pin 1")
		}
	}
	if !found {
		t.Errorf("completion: %+v", items)
	}
}
