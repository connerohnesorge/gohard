package impl

import (
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/parts"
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
