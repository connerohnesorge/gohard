package parts

import (
	"bytes"
	"errors"
	"flag"
	"os"
	"slices"
	"strings"
	"testing"
)

func TestResolve(t *testing.T) {
	for _, c := range []struct {
		name, die string
		family    Family
		args      string
		pins      int
	}{
		{"iCE40UP5K-SG48", "", ICE40, "--up5k --package sg48", 39},
		{"up5k-sg48", "", ICE40, "--up5k --package sg48", 39},
		{"ICE40UP5K-SG48ITR", "", ICE40, "--up5k --package sg48", 39},
		{"iCE40HX1K-TQ144", "", ICE40, "--hx1k --package tq144", 96},
		{" ice40-up5k-sg48", "", ICE40, "--up5k --package sg48", 39},
		{"ice40-u4k-sg48", "", ICE40, "--u4k --package sg48", 39},
		{"ice40-hx4k-tq144:4k", "", ICE40, "--hx4k --package tq144",
			107},
		{"iCE40HX4K-TQ144", "", ICE40, "--hx4k --package tq144", 107},
		{"iCE40HX8K-CT256", "", ICE40, "--hx8k --package ct256", 206},
		{"iCE40LP1K-SWG16TR", "", ICE40, "--lp1k --package swg16tr",
			10},
		{"iCE40LP1K-CM36A", "", ICE40, "--lp1k --package cm36", 25},
		{"iCE5LP4K-SG48", "", ICE40, "--u4k --package sg48", 39},
		{"LFE5U-25F-6BG381C", "", ECP5,
			"--25k --package CABGA381 --speed 6", 197},
		{"lfe5um5g-85f-8bg756i", "", ECP5,
			"--um5g-85k --package CABGA756 --speed 8", 365},
		{"LFE5U-12F-CABGA256", "", ECP5,
			"--12k --package CABGA256 --speed 6", 197},
		{"LFE5UM5G-45F-CABGA554", "", ECP5,
			"--um5g-45k --package CABGA554 --speed 8", 245},
		{"GW1NR-LV9QN88PC6/I5", "GW1NR-9C", Gowin,
			"--device GW1NR-LV9QN88PC6/I5 --vopt family=GW1N-9C", 0},
		{"GW1N-LV1QN48C6/I5", "", Gowin,
			"--device GW1N-LV1QN48C6/I5 --vopt family=GW1N-1", 0},
		{"GW1NSR-LV4CQN48PC7/I6", "", Gowin,
			"--device GW1NSR-LV4CQN48PC7/I6 --vopt family=GW1NS-4", 0},
		{"GW1NZ-ZV1FN32FI2", "", Gowin,
			"--device GW1NZ-ZV1FN32FI2 --vopt family=GW1NZ-1", 0},
		{"GW5A-LV25MG121NES", "", Gowin,
			"--device GW5A-LV25MG121NES --vopt family=GW5A-25A", 0},
		{"GW5AST-LV138FPG676AC1/I0", "", Gowin, "--device " +
			"GW5AST-LV138FPG676AC1/I0 --vopt family=GW5AST-138C", 0},
		{"5CSEBA6U23I7", "", Other, "", 0},
		{"xc7a35ticsg324-1L", "", Other, "", 0},
		{"", "", Other, "", 0},
	} {
		p, err := Resolve(c.name, c.die)
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		if got := strings.Join(p.NextpnrArgs(), " "); p.Family !=
			c.family || got != c.args || len(p.Pins()) != c.pins {
			t.Errorf("%s: %v %q %d pins, want %v %q %d", c.name,
				p.Family, got, len(p.Pins()), c.family, c.args, c.pins)
		}
		if (p.Tool() == "") != (c.family == Other) {
			t.Errorf("%s: tool %q", c.name, p.Tool())
		}
	}
}

func TestResolveErrors(t *testing.T) {
	for _, c := range []struct {
		name, die string
		err       error
		choice    string
	}{
		{"iCE40UP5K-TQ144", "", ErrPackage, "sg48"},
		{"iCE40HX4K-CT256", "", ErrPackage, "tq144"},
		{"iCE40HX8K-TQ144:4K", "", ErrPackage, "ct256"},
		{"iCE40HX9K-CT256", "", ErrDevice, "iCE40HX8K"},
		{"iCE40UP5K", "", ErrDevice, "iCE40UP5K"},
		{"LFE5U-25F-6BG756C", "", ErrPackage, "CABGA381"},
		{"LFE5U-25F", "", ErrDevice, "LFE5U-25F"},
		{"LFE5U-99F-6BG381C", "", ErrDevice, "LFE5U-85F"},
		{"GW1NR-LV9QN88PC6/I5", "", ErrFamily, "GW1N-9C"},
		{"GW1NR-LV9QN88PC6/I5", "GW2A-18", ErrFamily, "GW1N-9"},
		{"GW2A-LV18PG256C8/I7", "", ErrFamily, "GW2A-18C"},
		{"GW1N-LV2QN48C6/I5", "", ErrDevice, "GW1N-1"},
		{"GW1N-what", "", ErrDevice, "GW1N-1"},
	} {
		_, err := Resolve(c.name, c.die)
		var pe *PartError
		if !errors.Is(err, c.err) || !errors.As(err, &pe) ||
			!slices.Contains(pe.Choices, c.choice) {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}

func TestPins(t *testing.T) {
	p, err := Resolve("LFE5U-25F-6BG381C", "")
	if err != nil {
		t.Fatal(err)
	}
	pin, ok := p.Pin("G2") // the clock of the ULX3S
	if !ok || pin.Bank != 6 || !pin.Clock {
		t.Errorf("G2: %+v, %v", pin, ok)
	}
	if _, ok := p.Pin("g2"); ok {
		t.Error("pin names compare exactly")
	}
	if _, ok := p.Pin("A1"); ok {
		t.Error("A1 is not a user pin")
	}
	if r, ok := p.Resources(); !ok || r != (Resources{24288, 56}) {
		t.Errorf("resources: %+v", r) // as nextpnr-ecp5 reports them
	}
	up, _ := Resolve("up5k-sg48", "")
	if pin, _ := up.Pin("35"); !pin.Clock || pin.Bank != -1 {
		t.Errorf("up5k 35: %+v", pin)
	}
	if r, _ := up.Resources(); r != (Resources{5280, 30}) {
		t.Errorf("up5k resources: %+v", r)
	}
	if !slices.IsSortedFunc(p.Pins(), func(a, b Pin) int {
		return ComparePins(a.Name, b.Name)
	}) {
		t.Error("the pins are not in natural order")
	}
}

// TestData checks the hashes of the committed tables, and that each is
// what Encode writes, so a change of the format or a manual edit
// shows without the source databases.
func TestData(t *testing.T) {
	if bad := Verify(); len(bad) > 0 {
		t.Errorf("SHA256SUMS does not match %v; run go run "+
			"./tools/genparts", bad)
	}
	for _, name := range Files {
		h, d, ts, err := Decode(Data(name))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if !bytes.Equal(Encode(h, d, ts), Data(name)) {
			t.Errorf("%s does not round-trip", name)
		}
		if !strings.Contains(strings.Join(h, "\n"),
			"SPDX-License-Identifier: ") {
			t.Errorf("%s names no licence", name)
		}
	}
	if _, bad := decodeBoards(string(Data("boards.txt"))); len(bad) >
		0 {
		t.Errorf("boards.txt: malformed lines %v", bad)
	}
	for _, src := range []string{"device a b c\n", "A1 0 -\n",
		"package x:y\nA1 z -\n", "what\n"} {
		if _, _, _, err := Decode([]byte(src)); err == nil {
			t.Errorf("%q: no error", src)
		}
	}
}

// notUserIO are the board pins that are no user I/O of the package, so
// no constraint file can use them: the configuration clock MCLK (which
// a design drives through the USRMCLK primitive), the SerDes pins, and
// P5 of the OrangeCrab's CSFBGA285, which the Trellis database lacks.
var notUserIO = map[string][]string{
	"butterstick":         {"U3"},
	"orangecrab_r0_2_25f": {"P5", "U16"},
	"orangecrab_r0_2_85f": {"P5", "U16"},
	"versa_ecp5_5g": {"U3", "W13", "W14", "W17", "W18", "Y14", "Y15",
		"Y16", "Y17"},
}

// TestBoards: every board's part resolves and every pin it names is a
// pin of the package, when the package is known.
func TestBoards(t *testing.T) {
	n := map[Family]int{}
	for _, b := range Boards() {
		p, err := Resolve(b.Part, b.Die)
		if err != nil {
			t.Errorf("%s: %v", b.Name, err)
			continue
		}
		n[p.Family]++
		if len(b.Resources) == 0 {
			t.Errorf("%s has no resources", b.Name)
		}
		if !p.HasPins() {
			continue
		}
		for _, r := range b.Resources {
			for _, pin := range r.Pins {
				if _, ok := p.Pin(pin); ok ==
					slices.Contains(notUserIO[b.Name], pin) {
					t.Errorf("%s: %s: %s: pin %s: %v", b.Name,
						r.Name, b.Part, pin, ok)
				}
			}
		}
	}
	if n[ICE40] < 3 || n[ECP5] < 3 || n[Gowin] < 3 ||
		len(Boards()) < 10 {
		t.Errorf("boards per family: %v", n)
	}
	b, ok := LookupBoard("ICEbreaker")
	if !ok {
		t.Fatal("no icebreaker")
	}
	if rs := b.Pin("35"); len(rs) != 1 || rs[0].Name != "clk12_0" ||
		rs[0].ClockHz != 12_000_000 {
		t.Errorf("icebreaker 35: %+v", rs)
	}
	if _, ok := LookupBoard("nope"); ok {
		t.Error("found a board called nope")
	}
}

// smallDB is a hand-written chip database in the shape Apicula
// writes: a key GoHard skips, two part numbers and one package.
func smallDB() []byte {
	var b bytes.Buffer
	s := func(v string) {
		if len(v) < 32 {
			b.WriteByte(0xa0 | byte(len(v)))
		} else {
			b.Write([]byte{0xd9, byte(len(v))})
		}
		b.WriteString(v)
	}
	b.WriteByte(0x84)
	s("grid")
	b.Write([]byte{0x92, 0xff, 0x81, 0xcd, 1, 2, 0xcb, 0, 0, 0, 0, 0,
		0, 0, 0}) // [-1, {258: 0.0}]
	s("packages")
	b.WriteByte(0x82)
	for _, speed := range []string{"C6/I5", "C5/I4"} {
		s("GW1N-LV1QN48" + speed)
		b.WriteByte(0x93)
		s("QFN48")
		s("GW1N-1")
		s(speed)
	}
	s("pinout")
	b.WriteByte(0x81)
	s("GW1N-1")
	b.WriteByte(0x81)
	s("QFN48")
	b.WriteByte(0x82)
	s("10")
	b.WriteByte(0x92)
	s("IOB4A")
	b.WriteByte(0x90)
	s("9")
	b.WriteByte(0x92)
	s("IOL9A")
	b.WriteByte(0x91)
	s("GCLKT_7")
	s("pin_bank")
	b.WriteByte(0x83)
	s("IOB4A")
	b.WriteByte(2)
	s("IOL9A")
	b.WriteByte(3)
	s("IOR1A")
	b.WriteByte(1)
	return b.Bytes()
}

func TestChipDB(t *testing.T) {
	db, err := ReadChipDB(smallDB())
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"GW1N-LV1QN48C6/I5",
		"gw1n-lv1qn48"} {
		p, err := Resolve(name, "")
		if err != nil {
			t.Fatal(err)
		}
		p, ok := p.WithPins(db)
		if !ok || len(p.Pins()) != 2 {
			t.Fatalf("%s: %v, %d pins", name, ok, len(p.Pins()))
		}
		if pin, ok := p.Pin("9"); !ok || pin.Bank != 3 || !pin.Clock ||
			!slices.Equal(pin.Functions, []string{"IOL9A",
				"GCLKT_7"}) || p.Pins()[0].Name != "9" {
			t.Errorf("pin 9: %+v", pin)
		}
		// Pads are also named by position, on a pin or not.
		if pin, ok := p.Pin("IOB4A"); !ok || pin.Name != "10" {
			t.Errorf("IOB4A: %+v", pin)
		}
		if _, ok := p.Pin("IOR1A"); !ok {
			t.Error("IOR1A is a pad of the die")
		}
		if _, ok := p.Pin("IOR9A"); ok {
			t.Error("IOR9A is no pad")
		}
	}
	other, _ := Resolve("GW1NZ-LV1QN48C6/I5", "")
	if _, ok := other.WithPins(db); ok {
		t.Error("a part that is not in the database got pins")
	}
	full := smallDB()
	for n := range full {
		if _, err := ReadChipDB(full[:n]); !errors.Is(err,
			ErrChipDB) {
			t.Fatalf("cut to %d bytes: %v", n, err)
		}
	}
	if _, err := ReadChipDB([]byte("\xfd7zXZ\x00junk")); !errors.Is(
		err, ErrChipDB) {
		t.Errorf("a broken .xz: %v", err)
	}
}

var chipdb = flag.String("chipdb", "", "an installed Apicula chip "+
	"database to read in TestInstalledChipDB (developer-only)")

// TestInstalledChipDB reads a real database when -chipdb names one;
// GoHard commits none (#83).
func TestInstalledChipDB(t *testing.T) {
	if *chipdb == "" {
		t.Skip("no -chipdb")
	}
	src, err := os.ReadFile(*chipdb)
	if err != nil {
		t.Fatal(err)
	}
	db, err := ReadChipDB(src)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range db.Parts() {
		die := ""
		for _, d := range db.parts[name] {
			die = d
		}
		p, err := Resolve(name, die)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if p, ok := p.WithPins(db); !ok || len(p.Pins()) < 10 {
			t.Errorf("%s: %d pins", name, len(p.Pins()))
		}
	}
	for _, b := range Boards() {
		p, err := Resolve(b.Part, b.Die)
		if p, ok := p.WithPins(db); err == nil && ok {
			t.Logf("checking %s", b.Name)
			for _, r := range b.Resources {
				for _, pin := range r.Pins {
					if _, ok := p.Pin(pin); !ok {
						t.Errorf("%s: %s: no pin %s", b.Name, r.Name,
							pin)
					}
				}
			}
		}
	}
}

func FuzzResolve(f *testing.F) {
	for _, s := range []string{"iCE40UP5K-SG48", "LFE5U-25F-6BG381C",
		"GW1NR-LV9QN88PC6/I5", "GW2A-", "ICE5", "LFE5"} {
		f.Add(s, "GW1N-9C")
	}
	f.Fuzz(func(t *testing.T, name, die string) {
		p, err := Resolve(name, die)
		if err == nil && (p.Tool() == "") != (p.NextpnrArgs() == nil) {
			t.Errorf("%q: %+v", name, p)
		}
	})
}

func FuzzChipDB(f *testing.F) {
	f.Add(smallDB())
	f.Fuzz(func(t *testing.T, src []byte) {
		if db, err := ReadChipDB(src); err == nil {
			for _, n := range db.Parts() {
				p := Part{Name: n, Family: Gowin}
				p.WithPins(db)
			}
		}
	})
}
