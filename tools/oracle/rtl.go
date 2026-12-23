package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/connerohnesorge/gohard/v3/internal/rtl"
	"github.com/connerohnesorge/gohard/v3/internal/rtl/export"
)

// The rtl section (#92): exported netlists behave like the design. The
// reference is GoHard's cycle evaluator (internal/rtl/cycle). Yosys
// reads each of RTLIL, JSON and BLIF and simulates it with its own sim
// command; and Icarus Verilog runs what Yosys writes as Verilog, with
// every cell an instance of a module of Yosys's simlib.v, which is a
// second and independent definition of the cells.
//
// The rule is the agreement law (docs/semantics.md, Q6): where the
// reference is 0, 1 or z the tool gives the same or x, and x is
// counted. Only the last route can show a z. Any other value is a
// mismatch and is never recorded.
//
// A recording has a line per case with the hash of the exported files
// and of the inputs and outputs. CI computes the hash again without any
// tool, so a changed export or evaluator needs a new recording.

const (
	rtlOracleDir = "testdata/rtl/oracle"
	rtlHeader    = "# Recorded by go run ./tools/oracle --update rtl\n"
)

var rtlRoutes = []string{"rtlil", "json", "blif", "verilog"}

var rtlSection = &section{
	name: "rtl",
	targets: func(x *ctx) ([]target, error) {
		if !hasRTL(x) {
			return nil, nil
		}
		var ts []target
		for _, g := range rtlGroups {
			ts = append(ts, target{
				Ref: entryRef{List: "rtl", Name: g.name},
				Dir: rtlOracleDir, Files: []string{g.name + ".txt"},
			})
		}
		for _, r := range rtlRuns {
			ts = append(ts, target{
				Ref: entryRef{List: "rtl", Name: r.name},
				Dir: rtlOracleDir, Files: []string{r.name + ".txt"},
			})
		}
		return ts, nil
	},
	record: func(x *ctx, tl *toolset, t target) ([]goldenFile, error) {
		for _, r := range rtlRuns {
			if r.name == t.Ref.Name {
				b, err := r.record(x, tl)
				return []goldenFile{{Name: t.Files[0], Data: b}}, err
			}
		}
		return recordRTL(x, tl, t)
	},
	check: func(x *ctx, t target, golden []goldenFile) []string {
		for _, r := range rtlRuns {
			if r.name == t.Ref.Name {
				return r.check(x, golden[0].Data)
			}
		}
		return checkRTL(rtlCases(t.Ref.Name), golden[0].Data)
	},
}

// rtlRuns are the targets that are not groups of small designs.
var rtlRuns = []struct {
	name   string
	record func(x *ctx, tl *toolset) ([]byte, error)
	check  func(x *ctx, data []byte) []string
}{
	{"equiv", recordEquiv, checkEquiv},
	{"ice40", recordICE40, checkICE40},
	{"cells", recordCells, checkCells},
	{"techmap", recordTechmap, checkTechmap},
	{"slice", recordSliceProofs, checkSliceProofs},
	{"unbounded", recordUnbounded, checkUnbounded},
	{"mutants", recordMutants, checkMutants},
}

// hasRTL is false in the repositories of the oracle's own tests.
func hasRTL(x *ctx) bool {
	_, err := os.Stat(filepath.Join(x.root, "internal", "rtl", "export"))
	return err == nil
}

func rtlCases(group string) []rtlCase {
	for _, g := range rtlGroups {
		if g.name == group {
			return g.cases()
		}
	}
	return nil
}

// rtlFiles is one case, ready for the tools: a text for each route,
// "" where the case has none, and what the reference does.
type rtlFiles struct {
	text [4][]byte
	run  *rtlRun
	// The verilog route has its own design and inputs (splitClocks).
	flat    *rtl.Design
	flatRun *rtlRun
}

func rtlExport(c rtlCase) (*rtlFiles, error) {
	f := &rtlFiles{}
	var err error
	if f.run, err = runRTL(c, c.d, c.noBLIF != ""); err != nil {
		return nil, err
	}
	o := export.Options{}
	if f.text[0], err = export.RTLIL(c.d, o); err != nil {
		return nil, err
	}
	if f.text[1], err = export.JSON(c.d, o); err != nil {
		return nil, err
	}
	if c.noBLIF == "" {
		if f.text[2], err = export.BLIF(c.d, o); err != nil {
			return nil, err
		}
	}
	if c.noVerilog == "" {
		if f.flat, err = splitClocks(c.d); err != nil {
			return nil, err
		}
		if f.flat, err = export.Normalize(f.flat); err != nil {
			return nil, err
		}
		if f.flatRun, err = runRTL(c, f.flat, false); err != nil {
			return nil, err
		}
		if f.text[3], err = export.RTLIL(f.flat, o); err != nil {
			return nil, err
		}
	}
	return f, nil
}

// hash covers everything the tools saw and had to answer.
func (f *rtlFiles) hash() string {
	h := sha256.New()
	put := func(b []byte) {
		fmt.Fprintf(h, "%d\n", len(b))
		h.Write(b)
	}
	for _, t := range f.text {
		put(t)
	}
	for _, r := range []*rtlRun{f.run, f.flatRun} {
		if r == nil {
			continue
		}
		var b bytes.Buffer
		for i := range r.ins {
			fmt.Fprintln(&b, r.ins[i], r.res[i])
		}
		put(b.Bytes())
	}
	return hex.EncodeToString(h.Sum(nil))
}

// rtlCount is the result of one route: the bits the reference defines,
// and how many of them the tool gave as x.
type rtlCount struct{ bits, unknown int }

func (c rtlCount) String() string {
	return fmt.Sprintf("%d/%d", c.bits, c.unknown)
}

func parseRTLCount(s string) (c rtlCount, err error) {
	a, b, ok := strings.Cut(s, "/")
	if !ok {
		return c, errors.New("bad count")
	}
	c.bits, err = strconv.Atoi(a)
	if err == nil {
		c.unknown, err = strconv.Atoi(b)
	}
	return c, err
}

// compareRTL applies the agreement law to the outputs of a tool. Without
// z it leaves out what the reference has at z: sim has no tribufs.
func compareRTL(r *rtlRun, got [][]rtl.Const, z bool) (c rtlCount, err error) {
	if len(got) != len(r.res) {
		return c, fmt.Errorf("%d steps, want %d", len(got), len(r.res))
	}
	for i, step := range r.res {
		for k, want := range step {
			have := got[i][k]
			if len(have) != len(want) {
				return c, fmt.Errorf("step %d: %s is %q", i,
					r.out[k].Name, have)
			}
			for b := range want.Width() {
				w, h := want.Bit(b), have.Bit(b)
				if w == rtl.X || w == rtl.Z && !z {
					continue
				}
				c.bits++
				if h == rtl.X {
					c.unknown++
				} else if h != w {
					return c, fmt.Errorf("step %d: %s is %s, want %s", i,
						r.out[k].Name, have, want)
				}
			}
		}
	}
	return c, nil
}

// checkRTL checks a recording without any tool.
func checkRTL(cases []rtlCase, data []byte) []string {
	var probs []string
	bad := func(format string, a ...any) {
		probs = append(probs, fmt.Sprintf(format, a...)+": "+rerun+" rtl")
	}
	lines := recordedLines(data)
	if len(lines) != len(cases) {
		bad("%d cases recorded, want %d", len(lines), len(cases))
		return probs
	}
	for i, c := range cases {
		f := strings.Fields(lines[i])
		if len(f) != 2+len(rtlRoutes) || f[0] != c.name {
			bad("%s: no line", c.name)
			continue
		}
		x, err := rtlExport(c)
		if err != nil {
			bad("%s: %v", c.name, err)
			continue
		}
		if f[1] != x.hash() {
			bad("%s: the export or the evaluator changed", c.name)
		}
		for k, r := range rtlRoutes {
			if x.text[k] == nil {
				if f[2+k] != "-" {
					bad("%s: %s is not a route of this case", c.name, r)
				}
				continue
			}
			n, err := parseRTLCount(f[2+k])
			if err == nil && n.bits <= n.unknown &&
				!strings.HasPrefix(c.name, "random") {
				err = errors.New("nothing was compared")
			}
			// An x where the reference has a value may hide a mistake.
			// Only these may have one: registers whose power-up value
			// BLIF cannot say, and buses with several drivers.
			if err == nil && n.unknown > 0 && r != "blif" &&
				!strings.HasPrefix(c.name, "random") &&
				!strings.HasPrefix(c.name, "drivers") {
				err = errors.New("the tool did not know a bit")
			}
			if err != nil {
				bad("%s: %s: %v", c.name, r, err)
			}
		}
	}
	return probs
}
