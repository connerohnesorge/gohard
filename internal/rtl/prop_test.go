package rtl_test

import (
	"bytes"
	"testing"

	"github.com/connerohnesorge/gohard/v3/internal/env"
	"github.com/connerohnesorge/gohard/v3/internal/rtl"
	"github.com/connerohnesorge/gohard/v3/internal/rtl/rtltest"
	"github.com/connerohnesorge/gohard/v3/internal/span"
)

const seeds = 400

// TestRandomRoundTrip: random designs are valid, and Decode inverts
// Encode byte for byte.
func TestRandomRoundTrip(t *testing.T) {
	for seed := range uint64(seeds) {
		d := rtltest.Random(seed, rtltest.All)
		if err := rtl.Validate(d); err != nil {
			t.Fatalf("seed %d: %v", seed, err)
		}
		text := rtl.Encode(d)
		back, err := rtl.Decode(text)
		if err != nil {
			t.Fatalf("seed %d: %v\n%s", seed, err, text)
		}
		if err := rtl.Validate(back); err != nil {
			t.Fatalf("seed %d: decoded: %v", seed, err)
		}
		if again := rtl.Encode(back); !bytes.Equal(text, again) {
			t.Fatalf("seed %d: the text changed", seed)
		}
	}
}

// shuffle renumbers the files, types, modules, nets and cells of d.
func shuffle(d *rtl.Design, seed uint64) *rtl.Design {
	step := uint64(0)
	perm := func(n int) []int { step++; return env.Shuffle(seed, step, n) }
	d, err := rtl.Decode(rtl.Encode(d)) // a deep copy
	if err != nil {
		panic(err)
	}
	out := &rtl.Design{Top: d.Top}
	files := map[span.FileID]span.FileID{}
	for i, f := range perm(len(d.Files)) {
		out.Files = append(out.Files, d.Files[f])
		files[span.FileID(f+1)] = span.FileID(i + 1)
	}
	srcs := func(s []rtl.Span) {
		for i := range s {
			s[i].File = files[s[i].File]
		}
	}
	for _, i := range perm(len(d.Types)) {
		out.Types = append(out.Types, d.Types[i])
	}
	for _, i := range perm(len(d.Modules)) {
		m := d.Modules[i]
		srcs(m.Srcs)
		nets := make([]rtl.NetID, len(m.Nets))
		order := perm(len(m.Nets) - 1)
		for i, o := range order {
			nets[o+1] = rtl.NetID(i + 1)
		}
		sig := func(_ string, s *rtl.Sig) {
			for i := range *s {
				(*s)[i].Net = nets[(*s)[i].Net]
			}
		}
		n := *m
		n.Nets = make([]rtl.Net, 1)
		for _, o := range order {
			x := m.Nets[o+1]
			sig("", &x.Assign)
			srcs(x.Srcs)
			n.Nets = append(n.Nets, x)
		}
		for i := range n.Ports {
			n.Ports[i].Net = nets[n.Ports[i].Net]
		}
		for i := range n.Aliases {
			sig("", &n.Aliases[i].Sig)
		}
		n.Cells = make([]rtl.Cell, 1)
		for _, o := range perm(len(m.Cells) - 1) {
			c := m.Cells[o+1]
			srcs(c.Srcs)
			c.Inputs(sig)
			c.Buses(sig)
			c.Y = nets[c.Y]
			if c.Mem != nil {
				for i := range c.Mem.Reads {
					r := &c.Mem.Reads[i]
					r.Data = nets[r.Data]
				}
			}
			if c.Inst != nil {
				for i := range c.Inst.Conns {
					if x := &c.Inst.Conns[i]; x.Dir == rtl.Out {
						sig("", &x.Sig)
					}
				}
			}
			n.Cells = append(n.Cells, c)
		}
		out.Modules = append(out.Modules, &n)
	}
	return out
}

// TestTextIgnoresBuildOrder: the text depends on names only, not on the
// order things were added in (P1).
func TestTextIgnoresBuildOrder(t *testing.T) {
	for seed := range uint64(seeds) {
		d := rtltest.Random(seed, rtltest.All)
		if got, want := rtl.Encode(shuffle(d, seed+1)),
			rtl.Encode(d); !bytes.Equal(got, want) {
			t.Fatalf("seed %d: got\n%s\nwant\n%s", seed, got, want)
		}
	}
}

// TestTextIgnoresAddOrder: aliases and notes of equal names, too, have
// one text.
func TestTextIgnoresAddOrder(t *testing.T) {
	var text [2][]byte
	for i := range text {
		m := rtl.NewModule("m")
		b := rtl.NewBuilder(nil, m)
		a := b.Port("a", rtl.In, 2)
		for j := range 2 {
			bit := j ^ i
			m.Aliases = append(m.Aliases, rtl.Alias{
				Path: "old", Sig: m.Sig(a).Slice(bit, 1),
			})
			n := rtl.Note{Kind: "ram", Subject: "a"}
			n.SetAttr("port", string(rune('0'+bit)))
			m.Notes = append(m.Notes, n)
		}
		d := &rtl.Design{Top: "m", Modules: []*rtl.Module{m}}
		if err := rtl.Validate(d); err != nil {
			t.Fatal(err)
		}
		text[i] = rtl.Encode(d)
	}
	if !bytes.Equal(text[0], text[1]) {
		t.Errorf("got\n%s\nand\n%s", text[0], text[1])
	}
}

// TestFlatten: the flat design is valid, has no instances left and does
// not share state with its source.
func TestFlatten(t *testing.T) {
	for seed := range uint64(seeds) {
		d := rtltest.Random(seed, rtltest.All)
		before := rtl.Encode(d)
		f, err := rtl.Flatten(d, d.Top, 1<<20)
		if err != nil {
			t.Fatalf("seed %d: %v", seed, err)
		}
		if err := rtl.Validate(f); err != nil {
			t.Fatalf("seed %d: %v", seed, err)
		}
		if len(f.Modules) != 1 {
			t.Fatalf("seed %d: %d modules", seed, len(f.Modules))
		}
		m := f.Modules[0]
		for i := range m.Cells {
			if m.Cells[i].Kind == rtl.Inst {
				t.Fatalf("seed %d: an instance is left", seed)
			}
			m.Cells[i].Inputs(func(_ string, s *rtl.Sig) {
				(*s)[0].Net = 0
			})
		}
		if !bytes.Equal(before, rtl.Encode(d)) {
			t.Fatalf("seed %d: Flatten changed its input", seed)
		}
	}
}

func TestFlattenLimits(t *testing.T) {
	d := rtltest.Random(1, rtltest.All)
	if _, err := rtl.Flatten(d, d.Top, 50); err == nil {
		t.Error("no error over the limit")
	}
	if _, err := rtl.Flatten(d, "nowhere", 50); err == nil {
		t.Error("no error for a missing top")
	}
}

// FuzzDecode: no input makes the reader or the validator panic, and
// what is accepted is canonical.
func FuzzDecode(f *testing.F) {
	for _, x := range examples {
		f.Add(rtl.Encode(x.build(f)))
	}
	for seed := range uint64(6) {
		f.Add(rtl.Encode(rtltest.Random(seed, rtltest.All)))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		d, err := rtl.Decode(data)
		if err != nil {
			return
		}
		if !bytes.Equal(rtl.Encode(d), data) {
			t.Fatal("not canonical")
		}
		if rtl.Validate(d) != nil {
			return
		}
		g, err := rtl.Flatten(d, d.Top, 1<<12)
		if err != nil {
			return
		}
		if err := rtl.Validate(g); err != nil {
			t.Fatalf("flat: %v", err)
		}
		g.Modules[0].Loops()
	})
}

// FuzzSrc: spans at character boundaries survive the trip through a src
// attribute, with any file name.
func FuzzSrc(f *testing.F) {
	f.Add("rtl/top.vhd", "a\nbc\r\nd\xffé€\n", 0, 3, 2, 5)
	f.Add("a|b%7C:3.vhd", "x", 0, 1, 1, 1)
	f.Fuzz(func(t *testing.T, path, text string, a, b, c, d int) {
		if path == "" {
			return
		}
		x := span.NewIndex([]byte(text))
		texts := func(span.FileID) *span.Index { return x }
		des := &rtl.Design{Files: []rtl.File{{Path: path}}}
		// snap moves an offset to a position GoHard prints.
		snap := func(o int) int {
			o = max(0, min(o, len(text)))
			o, _ = x.OffsetOf(x.LineCol(o))
			return o
		}
		mk := func(a, b int) rtl.Span {
			a, b = snap(a), snap(b)
			return rtl.Span{File: 1, Start: min(a, b), End: max(a, b)}
		}
		want := []rtl.Span{mk(a, b), mk(c, d)}
		attr := des.Src(want, texts)
		got, foreign := des.ParseSrc(attr, texts)
		if len(foreign) > 0 || len(got) != 2 || got[0] != want[0] ||
			got[1] != want[1] {
			t.Fatalf("%q: got %v and %q, want %v", attr, got, foreign, want)
		}
		locs, rest := rtl.ParseSrc(attr)
		if len(rest) > 0 || rtl.FormatSrc(locs) != attr {
			t.Fatalf("%q: locations do not round-trip", attr)
		}
	})
}
