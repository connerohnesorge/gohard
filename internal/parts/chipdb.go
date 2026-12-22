package parts

import (
	"bytes"
	"errors"
	"maps"
	"slices"
	"strings"

	"github.com/connerohnesorge/gohard/v2/internal/xz"
)

// ChipDB is what GoHard reads from the chip database of an installed
// Project Apicula (apycula/GW1N-9C.msgpack.xz, #83): the part numbers
// of a Gowin die and the pins of its packages.
type ChipDB struct {
	parts map[string][2]string          // part: package, device
	pins  map[string]map[string][]dbPin // device: package
	bank  map[string]int                // IOB name: bank
}

type dbPin struct {
	name, iob string
	funcs     []string
}

// ErrChipDB is a file that is not an Apicula chip database.
var ErrChipDB = errors.New("not an Apicula chip database " +
	"(*.msgpack.xz)")

// maxChipDB bounds the decompressed size of a chip database; the
// largest (GW5AST-138C) is 24 MB.
const maxChipDB = 128 << 20

// ReadChipDB reads an Apicula chip database, compressed or not. It
// reads only the package and pin tables; any malformed input is
// ErrChipDB.
func ReadChipDB(src []byte) (*ChipDB, error) {
	if bytes.HasPrefix(src, []byte("\xfd7zXZ")) {
		out, err := xz.Decode(src, maxChipDB)
		if err != nil {
			return nil, errors.Join(ErrChipDB, err)
		}
		src = out
	}
	r := &msgpack{src: src}
	db := &ChipDB{parts: map[string][2]string{},
		pins: map[string]map[string][]dbPin{}, bank: map[string]int{}}
	r.each(func(key string) {
		switch key {
		case "packages":
			r.each(func(part string) {
				v := r.strings()
				if len(v) >= 2 {
					db.parts[strings.ToUpper(part)] = [2]string{v[0],
						v[1]}
				}
			})
		case "pinout":
			r.each(func(dev string) {
				db.pins[dev] = map[string][]dbPin{}
				r.each(func(pkg string) {
					r.each(func(pin string) {
						p := dbPin{name: pin}
						if n := r.array(); n == 2 {
							p.iob = r.str()
							p.funcs = r.strings()
						} else {
							r.bad = true
						}
						db.pins[dev][pkg] = append(db.pins[dev][pkg],
							p)
					})
				})
			})
		case "pin_bank":
			r.each(func(iob string) { db.bank[iob] = r.integer() })
		default:
			r.skip(0)
		}
	})
	if r.bad || len(db.parts) == 0 || len(db.pins) == 0 {
		return nil, ErrChipDB
	}
	return db, nil
}

// pinsOf returns the pin table of the part, or nil.
func (db *ChipDB) pinsOf(p Part) *table {
	name := strings.ToUpper(p.Name)
	e, ok := db.parts[name]
	if !ok {
		// Without its speed grade a part number is still one package.
		for _, k := range db.Parts() {
			if p.Speed == "" && strings.HasPrefix(k, name) {
				rest := k[len(name):]
				if speedRE.MatchString(rest) {
					e, ok = db.parts[k], true
					break
				}
			}
		}
	}
	if !ok {
		return nil
	}
	pins := db.pins[e[1]][e[0]]
	if len(pins) == 0 {
		return nil
	}
	out := make([]Pin, 0, len(pins))
	for _, d := range pins {
		b, ok := db.bank[d.iob]
		if !ok {
			b = -1
		}
		clock := slices.ContainsFunc(d.funcs, func(f string) bool {
			return strings.HasPrefix(f, "GCLK")
		})
		out = append(out, Pin{Name: d.name, Bank: b, Clock: clock,
			Functions: append([]string{d.iob}, d.funcs...)})
	}
	slices.SortStableFunc(out, func(a, b Pin) int {
		return ComparePins(a.Name, b.Name)
	})
	t := newTable(out, Resources{})
	t.sites = slices.Sorted(maps.Keys(db.bank))
	return t
}

// Parts returns the part numbers of the die, sorted.
func (db *ChipDB) Parts() []string {
	return slices.Sorted(maps.Keys(db.parts))
}

// msgpack reads a MessagePack value stream. After the first malformed
// byte bad is set and every read returns a zero value.
type msgpack struct {
	src []byte
	pos int
	bad bool
}

// head reads the next type byte and its length or integer argument.
func (m *msgpack) head() (kind byte, n int) {
	b := m.take(1)
	if m.bad {
		return 0, 0
	}
	c := b[0]
	size := func(k byte, width int) (byte, int) {
		v := 0
		for _, x := range m.take(width) {
			v = v<<8 | int(x)
		}
		return k, v
	}
	switch {
	case c < 0x80:
		return 'i', int(c)
	case c < 0x90:
		return 'm', int(c & 15)
	case c < 0xa0:
		return 'a', int(c & 15)
	case c < 0xc0:
		return 's', int(c & 31)
	case c == 0xc0, c == 0xc2, c == 0xc3:
		return 'n', 0
	case c >= 0xc4 && c <= 0xc6:
		return size('b', 1<<(c-0xc4))
	case c == 0xca, c == 0xcb:
		m.take(4 << (c - 0xca))
		return 'n', 0
	case c >= 0xcc && c <= 0xcf:
		return size('i', 1<<(c-0xcc))
	case c >= 0xd0 && c <= 0xd3:
		width := 1 << (c - 0xd0)
		k, v := size('i', width)
		return k, v << (64 - 8*width) >> (64 - 8*width)
	case c >= 0xd9 && c <= 0xdb:
		return size('s', 1<<(c-0xd9))
	case c == 0xdc, c == 0xdd:
		return size('a', 2<<(c-0xdc))
	case c == 0xde, c == 0xdf:
		return size('m', 2<<(c-0xde))
	case c >= 0xe0:
		return 'i', int(c) - 256
	}
	m.bad = true // extension types, which Apicula does not write
	return 0, 0
}

func (m *msgpack) take(n int) []byte {
	if m.bad || n < 0 || n > len(m.src)-m.pos {
		m.bad = true
		return nil
	}
	b := m.src[m.pos : m.pos+n]
	m.pos += n
	return b
}

// want reads a head of the given kind.
func (m *msgpack) want(kind byte) int {
	k, n := m.head()
	if k != kind || n < 0 && kind != 'i' {
		m.bad = true
		return 0
	}
	return n
}

func (m *msgpack) str() string  { return string(m.take(m.want('s'))) }
func (m *msgpack) integer() int { return m.want('i') }
func (m *msgpack) array() int   { return m.want('a') }

// strings reads an array of strings.
func (m *msgpack) strings() []string {
	var out []string
	for range m.array() {
		if m.bad {
			return nil
		}
		out = append(out, m.str())
	}
	return out
}

// each reads a map with string keys, calling f to read each value.
func (m *msgpack) each(f func(key string)) {
	for range m.want('m') {
		if m.bad {
			return
		}
		f(m.str())
	}
}

// skip skips one value.
func (m *msgpack) skip(depth int) {
	if depth > 64 {
		m.bad = true
		return
	}
	k, n := m.head()
	switch k {
	case 's', 'b':
		m.take(n)
	case 'm':
		n *= 2
		fallthrough
	case 'a':
		for range n {
			if m.bad {
				return
			}
			m.skip(depth + 1)
		}
	}
}
