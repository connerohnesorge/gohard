package target

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v3/internal/config"
	"github.com/connerohnesorge/gohard/v3/internal/constraint"
	"github.com/connerohnesorge/gohard/v3/internal/parts"
)

var update = flag.Bool("update", false, "write testdata/boards")

// blinky returns a design with the first clock and the outputs of a
// board that take one pin each, and its constraint file.
func blinky(b parts.Board, f constraint.Format) (vhdl, pins string) {
	var clk parts.Resource
	var out []parts.Resource
	for _, r := range b.Resources {
		switch {
		case r.ClockHz > 0 && clk.Name == "" && len(r.Pins) == 1:
			clk = r
		case r.ClockHz == 0 && r.Dir == "o" && len(r.Pins) == 1 &&
			len(out) < 4 && strings.Contains(r.Name, "led") &&
			!slices.ContainsFunc(out, func(o parts.Resource) bool {
				return o.Pins[0] == r.Pins[0]
			}):
			out = append(out, r)
		}
	}
	rs := out
	if clk.Name != "" {
		rs = append([]parts.Resource{clk}, out...)
	}
	var s strings.Builder
	name := func(i int) string {
		if i == 0 && clk.Name != "" {
			return "clk"
		}
		if clk.Name != "" {
			i--
		}
		return fmt.Sprintf("led[%d]", i)
	}
	for i, r := range rs {
		var attrs []string
		for _, a := range r.Attrs {
			attrs = append(attrs, a.Name+"="+a.Value)
		}
		as := strings.Join(attrs, " ")
		switch f {
		case constraint.PCF:
			fmt.Fprintf(&s, "set_io %s %s\n", name(i), r.Pins[0])
		case constraint.LPF:
			fmt.Fprintf(&s, "LOCATE COMP \"%s\" SITE \"%s\";\n",
				name(i), r.Pins[0])
			if as != "" {
				fmt.Fprintf(&s, "IOBUF PORT \"%s\" %s;\n", name(i), as)
			}
		case constraint.CST:
			fmt.Fprintf(&s, "IO_LOC \"%s\" %s;\n", name(i), r.Pins[0])
			if as != "" {
				fmt.Fprintf(&s, "IO_PORT \"%s\" %s;\n", name(i), as)
			}
		}
	}
	mhz := float64(clk.ClockHz) / 1e6
	switch {
	case clk.Name != "" && f == constraint.PCF:
		fmt.Fprintf(&s, "set_frequency clk %g\n", mhz)
	case clk.Name != "" && f == constraint.LPF:
		fmt.Fprintf(&s, "FREQUENCY PORT \"clk\" %g MHZ;\n", mhz)
	}
	var ports []string
	if clk.Name != "" {
		ports = append(ports, "clk : in std_logic")
	}
	if len(out) > 0 {
		ports = append(ports, fmt.Sprintf("led : out std_logic_vector"+
			"(%d downto 0)", max(len(out)-1, 1)))
	}
	if len(out) < 2 {
		s.Reset() // an LED vector of one bit has another name
	}
	return libs + "entity top is port (" + strings.Join(ports, "; ") +
		"); end;\n", s.String()
}

// TestBoards checks a constraint file for the clock and LEDs of every
// board of a first-class family (#83). `go test -update` writes the
// files from the board data.
func TestBoards(t *testing.T) {
	n := 0
	for _, b := range parts.Boards() {
		cfg := config.Target{Name: b.Name, Board: b.Name, Top: "top"}
		part, _, err := Resolve(cfg)
		if err != nil {
			t.Errorf("%s: %v", b.Name, err)
			continue
		}
		f := constraint.Native(part.Family)
		vhdl, pins := blinky(b, f)
		if pins == "" {
			continue
		}
		file := filepath.Join("testdata", "boards", b.Name+
			strings.ToLower("."+f.String()))
		if *update {
			if err := os.WriteFile(file, []byte(pins),
				0o644); err != nil {
				t.Fatal(err)
			}
		}
		n++
		cfg.Constraints = []config.Folder{{Path: filepath.ToSlash(
			file)}}
		l := &Loader{Read: func(string) ([]byte, error) {
			return os.ReadFile(file)
		}}
		tg, ds := l.Load(cfg)
		if len(tg.Files) == 1 && tg.Files[0].Text != pins {
			t.Errorf("%s is not up to date; run with -update", file)
		}
		ds = append(ds, tg.Bind(analyze(t, vhdl))...)
		for _, d := range append(ds, tg.Check()...) {
			t.Errorf("%s:%d: %s %s", d.Path, d.Line, d.Code, d.Message)
		}
	}
	if n < 10 {
		t.Errorf("only %d boards", n)
	}
}
