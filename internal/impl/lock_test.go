package impl

import (
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v3/internal/parts"
)

// TestLockData: the programs get the place of every cell, the wires of
// every routed net with a driver, and the carry chains.
func TestLockData(t *testing.T) {
	for _, b := range builds(t) {
		var m map[string][]string
		switch {
		case strings.HasSuffix(b, "ecp5"):
			m = links[parts.ECP5]
		case strings.HasSuffix(b, "gowin"):
			continue
		default:
			m = links[parts.ICE40]
		}
		placed := recorded(t, b, "placed.json")
		data, err := lockData(placed, m)
		if err != nil {
			t.Fatal(b, err)
		}
		n, err := parseNetlist(placed)
		if err != nil {
			t.Fatal(err)
		}
		cells := map[string]string{}
		chain, nets, sinks := 0, 0, 0
		for line := range strings.Lines(string(data)) {
			f := strings.Split(strings.TrimSuffix(line, "\n"), "\t")
			switch {
			case f[0] == "c" && len(f) == 4:
				cells[f[1]] = f[3]
				if n.top.Cells[f[1]].Type != f[2] {
					t.Errorf("%s: %q", b, line)
				}
			case f[0] == "l" && len(f) == 5:
				chain++
				if cells[f[1]] == "" || cells[f[3]] == "" {
					t.Errorf("%s: %q", b, line)
				}
			case f[0] == "n" && len(f) == 6:
				nets++
				s := strings.Split(f[4], " ")
				sinks += len(s) / 2
				if cells[f[2]] == "" || len(s)%2 != 0 ||
					len(strings.Split(f[5], ";"))%3 != 0 {
					t.Errorf("%s: %q", b, line)
				}
			default:
				t.Fatalf("%s: %q", b, line)
			}
		}
		if len(cells) != len(n.top.Cells) || nets == 0 || sinks < nets {
			t.Errorf("%s: %d of %d cells, %d nets, %d sinks", b,
				len(cells), len(n.top.Cells), nets, sinks)
		}
		carry := 0
		for _, c := range n.top.Cells {
			for _, p := range []string{"CIN", "FCI"} {
				for _, x := range c.Connections[p] {
					if n.driver[x] != "" {
						carry++
					}
				}
			}
		}
		if chain < carry || strings.Contains(b, "slow") && carry == 0 {
			t.Errorf("%s: %d links for %d carries", b, chain, carry)
		}
	}
	if _, err := lockData([]byte("{"), nil); err == nil {
		t.Error("a broken netlist was read")
	}
	// Names the format has no room for are left out.
	data, err := lockData([]byte(`{"modules":{"t":{"ports":{"q":{}},`+
		`"cells":{"a b":{"type":"L","attributes":{"NEXTPNR_BEL":"X"}},`+
		`"c":{"type":"L","attributes":{"NEXTPNR_BEL":"Y"}},"d":{}}}}}`),
		nil)
	if err != nil || string(data) != "c\tc\tL\tY\n" {
		t.Errorf("%q, %v", data, err)
	}
}

// FuzzLockData: whatever the placed netlist, there is an error or lines
// of the right number of fields.
func FuzzLockData(f *testing.F) {
	f.Add([]byte(`{"modules":{"t":{"cells":{"a":{"type":"L",` +
		`"attributes":{"NEXTPNR_BEL":"X"},"port_directions":` +
		`{"COUT":"output"},"connections":{"COUT":[2]}},"b":{"type":` +
		`"L","attributes":{"NEXTPNR_BEL":"Y"},"connections":{"CIN":` +
		`[2]}}},"netnames":{"n":{"bits":[2],"attributes":{"ROUTING"` +
		`:"w;;1"}}}}}}`))
	fields := map[string]int{"c": 4, "l": 5, "n": 6}
	f.Fuzz(func(t *testing.T, placed []byte) {
		if n, err := parseNetlist(placed); err == nil {
			_ = n.misrouted()
		}
		data, err := lockData(placed, links[parts.ICE40])
		if err != nil {
			return
		}
		for line := range strings.Lines(string(data)) {
			x := strings.Split(strings.TrimSuffix(line, "\n"), "\t")
			if fields[x[0]] != len(x) {
				t.Fatalf("%q", line)
			}
		}
	})
}

// TestMisrouted: a wire that was bound where it no longer can be is
// found in the placed netlist; the routes of nextpnr itself are right.
func TestMisrouted(t *testing.T) {
	for _, b := range builds(t) {
		n, err := parseNetlist(recorded(t, b, "placed.json"))
		if err != nil {
			t.Fatal(b, err)
		}
		if s := n.misrouted(); s != "" {
			t.Errorf("%s: %s", b, s)
		}
	}
	const (
		ice   = "X6/Y20/6.20.lutff_6:in_"
		icel  = ".->.6.20.lutff_6:"
		ecp   = "X67/Y2/0_0_"
		carry = `"CARRY_ENABLE":"00000000000000000000000000000001"`
	)
	for _, c := range []struct{ bel, param, pip, want string }{
		{"X6/Y20/lc6", "", ice + "3_lut" + icel + "out",
			"net n goes through the used LUT X6/Y20/lc6"},
		{"X6/Y20/lc5", "", ice + "3_lut" + icel + "out", ""},
		{"X6/Y20/lc6", carry, ice + "0" + icel + "in_1_lut",
			"net n is at another input of X6/Y20/lc6"},
		{"X6/Y20/lc6", carry, ice + "2" + icel + "in_1_lut", ""},
		{"X6/Y20/lc6", "", ice + "0" + icel + "in_1_lut", ""},
		{"X67/Y2/SLICEB.K1", `"MODE":"CCU2"`, ecp + "A3->0_0_C3_SLICE",
			"net n is at another input of X67/Y2/SLICEB.K1"},
		{"X67/Y2/SLICEB.K1", `"MODE":"CCU2"`, ecp + "A3->0_0_B3_SLICE",
			""},
		{"X67/Y2/SLICEB.K1", `"MODE":"DPRAM"`, ecp + "A3->0_0_B3_SLICE",
			"net n is at another input of X67/Y2/SLICEB.K1"},
		{"X67/Y2/SLICEB.K1", "", ecp + "A3->0_0_D3_SLICE", ""},
	} {
		n, err := parseNetlist(
			[]byte(`{"modules":{"t":{"ports":{"q":{}},"cells":{"c":{` +
				`"type":"L","parameters":{` + c.param + `},"attributes":{` +
				`"NEXTPNR_BEL":"` + c.bel + `"}}},"netnames":{"n":{"bits":[2],` +
				`"attributes":{"ROUTING":"w;` + c.pip + `;1"}}}}}}`),
		)
		if err != nil {
			t.Fatal(err)
		}
		if got := n.misrouted(); got != c.want {
			t.Errorf("%s with %s: got %q, want %q", c.pip, c.bel, got,
				c.want)
		}
	}
}
