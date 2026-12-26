package icebox

import (
	"context"
	"fmt"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/connerohnesorge/gohard/v3/internal/env"
)

// A Fault is one change of a text bitstream that makes another circuit
// of it. A comparison that does not notice faults proves nothing.
type Fault struct {
	// Name says what is changed: "lut 3 5 2" (tile and logic cell),
	// "ram 19 3" or "dsp 0 5 CBIT_3".
	Name string
	flip []flip
}

// flip is a range of digits in a line of the bitstream.
type flip struct{ line, from, to int }

// Apply returns the bitstream with the fault.
func (f Fault) Apply(asc []byte) []byte {
	lines := strings.SplitAfter(string(asc), "\n")
	for _, x := range f.flip {
		b := []byte(lines[x.line])
		for i := x.from; i < x.to; i++ {
			v, _ := strconv.ParseUint(string(b[i:i+1]), 16, 4)
			if x.to-x.from == 64 { // a digit of a memory is four bits
				b[i] = "fedcba9876543210"[v]
			} else {
				b[i] = "10"[v&1]
			}
		}
		lines[x.line] = string(b)
	}
	return []byte(strings.Join(lines, ""))
}

// lutLine and ramLine are how icebox_vlog writes a LUT and a block RAM.
var (
	lutLine = regexp.MustCompile(
		`(?m)^assign (\S+) *= /\* (LUT +\d+ +\d+ +\d+) \*/`)
	inline  = regexp.MustCompile(`/\*.*?\*/`)
	ramLine = regexp.MustCompile(`(?m)^// (RAM TILE \d+ \d+)$`)
)

// inModel lists the block RAMs of a model, "RAM TILE 6 1", and the LUTs
// that something depends on, "LUT 3 5 2".
func inModel(model []byte) map[string]bool {
	from := map[string][]string{} // assigned net: what it is made of
	var work []string
	for line := range strings.Lines(string(model)) {
		if strings.HasPrefix(line, "//") ||
			strings.HasPrefix(line, "wire ") {
			continue
		}
		line = inline.ReplaceAllString(line, "")
		words := strings.FieldsFunc(line, func(r rune) bool {
			return strings.ContainsRune(" \t\n;,()?:!", r)
		})
		if len(words) > 2 && words[0] == "assign" {
			from[words[1]] = append(from[words[1]], words[2:]...)
		} else {
			work = append(work, words...)
		}
	}
	live := map[string]bool{}
	for len(work) > 0 {
		w := work[len(work)-1]
		work = work[:len(work)-1]
		if !live[w] {
			live[w] = true
			work = append(work, from[w]...)
		}
	}
	used := map[string]bool{}
	for _, m := range ramLine.FindAllSubmatch(model, -1) {
		used[string(m[1])] = true
	}
	for _, m := range lutLine.FindAllSubmatch(model, -1) {
		if live[string(m[1])] {
			used[strings.Join(strings.Fields(string(m[2])), " ")] = true
		}
	}
	return used
}

// The table of LUT i of a logic tile is in columns lutFrom to lutTo of
// the rows 2i and 2i+1; the columns after it configure the carry and the
// register.
const lutFrom, lutTo = 36, 44

// Faults lists the faults of a bitstream: each LUT with its table
// inverted, each block RAM with its contents inverted, and each
// configuration bit of a DSP block that is set, cleared. A LUT or a RAM
// counts only if it is in the model that icebox_vlog makes: nextpnr
// also places LUTs for constants that nothing reads.
func Faults(asc, chipdb, model []byte) ([]Fault, error) {
	used := inModel(model)
	db, err := parseChipDB(chipdb, "")
	if err != nil {
		return nil, err
	}
	names := map[string]map[[2]int]string{} // tile: row, column: bit
	for _, n := range slices.Sorted(maps.Keys(db.bits)) {
		tile, bit, _ := strings.Cut(n, " IpConfig.")
		if bit == "" {
			continue
		}
		if names[tile] == nil {
			names[tile] = map[[2]int]string{}
		}
		names[tile][db.bits[n]] = bit
	}
	var luts, others []Fault
	lines := strings.Split(string(asc), "\n")
	for i, head := range lines {
		f := strings.Fields(head)
		if len(f) != 3 || head[0] != '.' {
			continue
		}
		end := i + 1
		for end < len(lines) && lines[end] != "" && lines[end][0] != '.' {
			end++
		}
		rows := lines[i+1 : end]
		at := f[1] + " " + f[2]
		switch {
		case f[0] == ".logic_tile":
			for k := 0; 2*k+1 < len(rows); k++ {
				a, b := rows[2*k], rows[2*k+1]
				if len(a) < lutTo || len(b) < lutTo {
					return nil, fmt.Errorf("tile %s: short row", at)
				}
				if !used[fmt.Sprintf("LUT %s %d", at, k)] {
					continue
				}
				luts = append(luts, Fault{Name: fmt.Sprintf("lut %s %d",
					at, k), flip: []flip{
					{i + 1 + 2*k, lutFrom, lutTo},
					{i + 2 + 2*k, lutFrom, lutTo},
				}})
			}
		case f[0] == ".ram_data" && used["RAM TILE "+at]:
			x := Fault{Name: "ram " + at}
			for k, r := range rows {
				if len(r) != 64 {
					return nil, fmt.Errorf("RAM %s: bad row", at)
				}
				x.flip = append(x.flip, flip{i + 1 + k, 0, 64})
			}
			others = append(others, x)
		case names[f[0]] != nil:
			for _, p := range slices.SortedFunc(maps.Keys(names[f[0]]),
				func(a, b [2]int) int { return slices.Compare(a[:], b[:]) },
			) {
				if p[0] < len(rows) && p[1] < len(rows[p[0]]) &&
					rows[p[0]][p[1]] == '1' {
					others = append(others, Fault{Name: "dsp " + at +
						" " + names[f[0]][p],
						flip: []flip{{i + 1 + p[0], p[1], p[1] + 1}}})
				}
			}
		}
	}
	return append(luts, others...), nil
}

// Injected is the outcome of RunFaults.
type Injected struct {
	// All is how many faults were tried; Missed are those that no
	// compared output showed.
	All    int
	Missed []string
}

// RunFaults runs j with up to n faults, spread evenly over all of the
// bitstream, one at a time.
func RunFaults(ctx context.Context, e env.Env, j Job, n int) (Injected,
	error,
) {
	var out Injected
	db, err := share(e, "icebox_vlog", "icebox/chipdb-"+j.Device+".txt")
	if err != nil {
		return out, err
	}
	var plain []byte
	j.Change = func(asc []byte) []byte {
		plain = asc
		return asc
	}
	if _, err := Run(ctx, e, j); err != nil {
		return out, err
	}
	model, err := e.FS.ReadFile(filepath.Join(j.Dir, "model.v"))
	if err != nil {
		return out, err
	}
	all, err := Faults(plain, db, model)
	if err != nil {
		return out, err
	}
	n = min(n, len(all))
	for i := range n {
		f := all[i*len(all)/n]
		j.Change = f.Apply
		res, err := Run(ctx, e, j)
		if err != nil {
			return out, fmt.Errorf("%s: %w", f.Name, err)
		}
		out.All++
		if res.Mismatches == 0 {
			out.Missed = append(out.Missed, f.Name)
		}
	}
	return out, nil
}
