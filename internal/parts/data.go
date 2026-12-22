package parts

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
)

//go:embed data
var dataFS embed.FS

// Table is one package's pins as a data file holds them: the form
// tools/genparts builds and Encode writes.
type Table struct {
	// Packages are the device:package names the table is for, sorted.
	Packages []string
	Pins     []Pin
}

// Device is the totals of one device or die of a data file.
type Device struct {
	Name string
	Resources
}

// table is a decoded table with its lookup index.
type table struct {
	pins   []Pin
	byName map[string]int
	res    Resources
	// sites are the pads of a Gowin die by position, sorted.
	sites []string
}

func newTable(pins []Pin, res Resources) *table {
	t := &table{pins: pins, byName: make(map[string]int, len(pins)),
		res: res}
	for i, p := range pins {
		t.byName[p.Name] = i
	}
	return t
}

// Encode writes a data file: the header as comment lines, one line per
// device, then each table as a "package" line followed by one line per
// pin (name, bank or "-", "g" or "-" for a global clock input, then
// the functions). Tables with the same pins must be merged by the
// caller. The result depends only on the arguments.
func Encode(header []string, devs []Device, tables []Table) []byte {
	var b bytes.Buffer
	for _, h := range header {
		b.WriteString(strings.TrimRight("# "+h, " ") + "\n")
	}
	for _, d := range devs {
		fmt.Fprintf(&b, "device %s %d %d\n", d.Name, d.LUTs, d.BRAMs)
	}
	for _, t := range tables {
		b.WriteString("package " + strings.Join(t.Packages, " ") + "\n")
		for _, p := range t.Pins {
			bank, clock := "-", "-"
			if p.Bank >= 0 {
				bank = strconv.Itoa(p.Bank)
			}
			if p.Clock {
				clock = "g"
			}
			b.WriteString(strings.Join(append([]string{p.Name, bank,
				clock}, p.Functions...), " ") + "\n")
		}
	}
	return b.Bytes()
}

// Decode reads a data file Encode wrote.
func Decode(src []byte) (header []string, devs []Device,
	tables []Table, err error,
) {
	for i, line := range strings.Split(strings.TrimSuffix(string(src),
		"\n"), "\n") {
		bad := func() error {
			return fmt.Errorf("line %d: malformed: %q", i+1, line)
		}
		if h, ok := strings.CutPrefix(line, "#"); ok {
			header = append(header, strings.TrimPrefix(h, " "))
			continue
		}
		f := strings.Fields(line)
		switch {
		case len(f) == 4 && f[0] == "device":
			l, e1 := strconv.Atoi(f[2])
			r, e2 := strconv.Atoi(f[3])
			if e1 != nil || e2 != nil {
				return nil, nil, nil, bad()
			}
			devs = append(devs, Device{f[1], Resources{l, r}})
		case len(f) > 1 && f[0] == "package":
			tables = append(tables, Table{Packages: f[1:]})
		case len(f) >= 3 && len(tables) > 0:
			p := Pin{Name: f[0], Bank: -1, Clock: f[2] == "g"}
			if f[1] != "-" {
				if p.Bank, err = strconv.Atoi(f[1]); err != nil {
					return nil, nil, nil, bad()
				}
			}
			if len(f) > 3 {
				p.Functions = f[3:]
			}
			t := &tables[len(tables)-1]
			t.Pins = append(t.Pins, p)
		default:
			return nil, nil, nil, bad()
		}
	}
	return header, devs, tables, nil
}

// Files are the generated pin tables.
var Files = []string{"ice40.txt", "ecp5.txt"}

// Data returns the committed data file name (from Files, or
// "boards.txt" or "SHA256SUMS").
func Data(name string) []byte {
	b, _ := dataFS.ReadFile("data/" + name)
	return b
}

// Verify checks the data files against data/SHA256SUMS and returns the
// names that differ.
func Verify() []string {
	var bad []string
	seen := 0
	for line := range strings.Lines(string(Data("SHA256SUMS"))) {
		sum, name, _ := strings.Cut(strings.TrimSpace(line), "  ")
		got := sha256.Sum256(Data(name))
		if hex.EncodeToString(got[:]) != sum {
			bad = append(bad, name)
		}
		seen++
	}
	if seen != len(Files)+1 {
		bad = append(bad, "SHA256SUMS")
	}
	return bad
}

// loaded decodes the pin tables on first use, keyed device:package.
var loaded = sync.OnceValue(func() map[string]*table {
	out := map[string]*table{}
	for _, name := range Files {
		_, devs, tables, err := Decode(Data(name))
		if err != nil {
			continue // Verify and the tests report a damaged file
		}
		for _, t := range tables {
			for _, key := range t.Packages {
				dev, _, _ := strings.Cut(key, ":")
				var res Resources
				for _, d := range devs {
					if d.Name == dev {
						res = d.Resources
					}
				}
				out[key] = newTable(t.Pins, res)
			}
		}
	}
	return out
})

func lookup(device, pkg string) *table {
	return loaded()[device+":"+pkg]
}

// packages lists the packages of a device, sorted.
func packages(device string) []string {
	var out []string
	for key := range loaded() {
		if p, ok := strings.CutPrefix(key, device+":"); ok {
			out = append(out, p)
		}
	}
	slices.Sort(out)
	return out
}
