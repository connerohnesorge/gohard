package export_test

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/rtl"
	"github.com/connerohnesorge/gohard/v2/internal/rtl/cycle"
	"github.com/connerohnesorge/gohard/v2/internal/rtl/export"
	"github.com/connerohnesorge/gohard/v2/internal/rtl/rtltest"
	"github.com/connerohnesorge/gohard/v2/internal/span"
)

// texts gives every file of a random design a text that its origins
// point into.
func texts(span.FileID) *span.Index {
	return span.NewIndex([]byte("a\nbc\ndé"))
}

// strip removes what a netlist does not hold: the type table, aliases,
// notes, file hashes.
func strip(d *rtl.Design) *rtl.Design {
	out := *d
	out.Types, out.Files, out.Modules = nil, nil, nil
	for _, f := range d.Files {
		out.Files = append(out.Files, rtl.File{Path: f.Path})
	}
	for _, m := range d.Modules {
		n := *m
		n.Aliases, n.Notes = nil, nil
		n.Nets = append([]rtl.Net(nil), m.Nets...)
		for i := range n.Nets {
			n.Nets[i].Type = ""
		}
		out.Modules = append(out.Modules, &n)
	}
	return &out
}

func random(t testing.TB, seed uint64, c rtltest.Config) *rtl.Design {
	t.Helper()
	d := rtltest.Random(seed, c)
	if err := rtl.Validate(d); err != nil {
		t.Fatalf("seed %d: %v", seed, err)
	}
	rtltest.Tame(d)
	return d
}

// TestRTLILRoundTrip: reading the RTLIL back gives the normalized
// design, for random designs with everything in them.
func TestRTLILRoundTrip(t *testing.T) {
	opts := export.Options{Texts: texts, Root: "tb.dut"}
	for seed := range uint64(300) {
		d := random(t, seed, rtltest.All)
		norm, err := export.Normalize(d)
		if err != nil {
			t.Fatal(err)
		}
		if err := rtl.Validate(norm); err != nil {
			t.Fatalf("seed %d: Normalize: %v", seed, err)
		}
		again, err := export.Normalize(norm)
		if err != nil || !bytes.Equal(rtl.Encode(again),
			rtl.Encode(norm)) {
			t.Fatalf("seed %d: Normalize is not idempotent", seed)
		}
		text, err := export.RTLIL(d, opts)
		if err != nil {
			t.Fatal(err)
		}
		n, err := export.ReadRTLIL(text)
		if err != nil {
			t.Fatalf("seed %d: %v\n%s", seed, err, text)
		}
		if !bytes.Equal(n.RTLIL(), text) {
			t.Fatalf("seed %d: the text changes", seed)
		}
		back, err := n.Design("", export.ReadOptions{
			Files: strip(d).Files, Texts: texts, Root: "tb.dut",
		})
		if err != nil {
			t.Fatalf("seed %d: %v\n%s", seed, err, text)
		}
		got, want := rtl.Encode(back), rtl.Encode(strip(norm))
		if !bytes.Equal(got, want) {
			t.Fatalf("seed %d: %s", seed, firstDiff(got, want))
		}
	}
}

func firstDiff(got, want []byte) string {
	g, w := strings.Split(string(got), "\n"), strings.Split(string(want), "\n")
	for i := range g {
		if i >= len(w) || g[i] != w[i] {
			x := "nothing"
			if i < len(w) {
				x = w[i]
			}
			return fmt.Sprintf("line %d\ngot  %s\nwant %s", i+1, g[i], x)
		}
	}
	return "too short"
}

// noLoops is everything but combinational cycles, in which a rewritten
// design may be less certain, and tribufs.
var noLoops = rtltest.Config{
	Hier: true, Mems: true, Latches: true,
}

// checkRefines checks a conversion on random designs. Only where
// tribufs are merged may it lose a value: a pmux with an unknown select
// is x even if all enabled drivers agree.
func checkRefines(t *testing.T, conv func(*rtl.Design) *rtl.Design) {
	t.Helper()
	compared, lost := 0, 0
	for seed := range uint64(200) {
		c := noLoops
		c.Tri, c.Defined = seed%2 == 1, seed%4 < 2
		c.Clocks = seed%3 == 0
		d := random(t, seed, c)
		back := conv(d)
		n, unknown, err := rtltest.Refines(d, back, seed, 40)
		if errors.Is(err, cycle.ErrUnsettled) {
			continue
		}
		if err != nil {
			t.Errorf("seed %d: %v", seed, err)
		}
		if unknown > 0 && !c.Tri {
			t.Errorf("seed %d: %d of %d bits unknown", seed, unknown, n)
		}
		compared, lost = compared+n, lost+unknown
	}
	if compared < 20000 || lost > compared/20 {
		t.Errorf("%d bits compared, %d of them unknown", compared, lost)
	}
}

func fatal(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// TestNormalizeRefines: normalizing does not change what a design does.
func TestNormalizeRefines(t *testing.T) {
	checkRefines(t, func(d *rtl.Design) *rtl.Design {
		d, err := export.Normalize(d)
		fatal(t, err)
		return d
	})
}

// TestJSONRefines: the design read back from the JSON netlist behaves
// like the original.
func TestJSONRefines(t *testing.T) {
	checkRefines(t, func(d *rtl.Design) *rtl.Design {
		text, err := export.JSON(d, export.Options{Texts: texts})
		fatal(t, err)
		n, err := export.ReadJSON(text)
		fatal(t, err)
		d, err = n.Design("", export.ReadOptions{})
		fatal(t, err)
		return d
	})
}

// TestBLIFRefines: the same for BLIF. It cannot say the power-up value
// of a register with an asynchronous reset, so those lose theirs first.
func TestBLIFRefines(t *testing.T) {
	refused := 0
	checkRefines(t, func(d *rtl.Design) *rtl.Design {
		for _, m := range d.Modules {
			for i := range m.Cells {
				r := m.Cells[i].Reg
				if r != nil && (r.Reset == rtl.ResetAsync ||
					r.Reset == rtl.ResetLoad) {
					r.Init, r.InitFrom = "", rtl.InitNone
				}
			}
		}
		text, err := export.BLIF(d, export.Options{Texts: texts})
		if err != nil && strings.Contains(err.Error(),
			"different clocks") {
			refused++
			return d
		}
		fatal(t, err)
		n, err := export.ReadBLIF(text)
		if err != nil {
			t.Fatalf("%v\n%s", err, text)
		}
		back, err := n.Design(export.TopID(d), export.ReadOptions{})
		fatal(t, err)
		return back
	})
	if refused > 70 {
		t.Errorf("%d designs refused", refused)
	}
}
