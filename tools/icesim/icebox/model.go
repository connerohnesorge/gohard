// Package icebox turns an iCE40 bitstream back into a Verilog model that
// Icarus Verilog can simulate, and runs the model against recorded
// vectors. It is the developer-only check of #94 and #107 that a
// bitstream does what GoHard's simulator says the design does.
//
// icebox_vlog (Project IceStorm) does most of the work. Model repairs
// what it leaves out:
//
//   - It declares a registered output twice, as a port and again as a
//     reg, and a port such as a[0] a second time as a wire, which no
//     simulator accepts.
//   - Its registers take an asynchronous set or reset at the edge only,
//     so one that is active from power-up on would do nothing. Model
//     looks at the level once at the start.
//   - It does not model the DSP blocks of the UP5K: it names their
//     inputs, leaves their outputs undriven and does not print the
//     configuration. Model adds an SB_MAC16 for each used block, wired
//     and configured from the bitstream and the chip database.
//
// Block RAMs need no repair: icebox_vlog prints their mode and their
// full initial contents. What stays unmodelled (SPRAM, PLLs, the hard
// IP) is an error, never a silent X: Model refuses a netlist that reads
// a wire nothing drives.
package icebox

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Input is what a model is made from.
type Input struct {
	// Verilog is the output of icebox_vlog -S -p PCF -d PACKAGE ASC,
	// comments included.
	Verilog []byte
	// Config is the text bitstream (.asc) of iceunpack.
	Config []byte
	// ChipDB is IceStorm's chipdb-<device>.txt.
	ChipDB []byte
	// Pins maps a package pin to the port the PCF file puts there.
	Pins    map[string]string
	Package string
}

// Model returns the simulatable Verilog of in.
func Model(in Input) ([]byte, error) {
	v, err := fixRegs(in.Verilog)
	if err != nil {
		return nil, err
	}
	db, err := parseChipDB(in.ChipDB, in.Package)
	if err != nil {
		return nil, err
	}
	macs, err := db.macs(in, v)
	if err != nil {
		return nil, err
	}
	end := bytes.LastIndex(v, []byte("endmodule"))
	if end < 0 {
		return nil, errors.New("the Verilog has no endmodule")
	}
	v = slices.Concat(v[:end], []byte(macs), asyncStart(v), v[end:])
	if bytes.Contains(v, []byte("SB_PLL40")) {
		return nil, errors.New("the bitstream uses a PLL, which has no " +
			"simulation model")
	}
	if open := undriven(v); len(open) > 0 {
		return nil, fmt.Errorf("nothing drives %s: the bitstream uses "+
			"a block that is not modelled (SPRAM, an oscillator or "+
			"hard IP)", strings.Join(open, ", "))
	}
	return v, nil
}

var regDecl = regexp.MustCompile(`(?m)^reg (.*?) *;$`)

// fixRegs gives each port one declaration: "output q" in the port list
// and "reg q = 0;" become "output reg q" and "initial q = 0;", and the
// "wire" of a port goes.
func fixRegs(v []byte) ([]byte, error) {
	start := bytes.Index(v, []byte("\nmodule "))
	if start < 0 {
		return nil, errors.New("the Verilog has no module")
	}
	size := bytes.Index(v[start:], []byte(");"))
	if size < 0 {
		return nil, errors.New("the port list does not end")
	}
	head, body := string(v[start:start+size]), v[start+size:]
	body = regDecl.ReplaceAllFunc(body, func(line []byte) []byte {
		decls := string(regDecl.FindSubmatch(line)[1])
		var out []string
		for d := range strings.SplitSeq(decls, ", ") {
			name, _, _ := strings.Cut(d, " ")
			// Every name in the port list is followed by a space, a
			// comma or its end.
			port := regexp.MustCompile(`(output )(` +
				regexp.QuoteMeta(name) + `)( ?,| *$)`)
			if port.MatchString(head) {
				head = port.ReplaceAllString(head, "${1}reg $2$3")
				out = append(out, "initial "+d+";")
			} else {
				out = append(out, "reg "+d+";")
			}
		}
		return []byte(strings.Join(out, "\n"))
	})
	// A port whose name has an index is declared a second time as well.
	body = wireDecl.ReplaceAllFunc(body, func(line []byte) []byte {
		name := string(wireDecl.FindSubmatch(line)[1])
		if strings.Contains(head, "put "+name+" ") {
			return nil
		}
		return line
	})
	return slices.Concat(v[:start], []byte(head), body), nil
}

var asyncReg = regexp.MustCompile(`(?m)always @\((?:pos|neg)edge \S+, ` +
	`posedge ([^)]+)\) if \([^)]+\) (.+?) <= (1'b[01]); else`)

// asyncStart gives each register with an asynchronous set or reset that
// is active at time 0 its value then.
func asyncStart(v []byte) []byte {
	var out []byte
	for _, m := range asyncReg.FindAllSubmatch(v, -1) {
		out = fmt.Appendf(out, "initial #0 if (%s === 1'b1) %s <= %s;\n",
			m[1], m[2], m[3])
	}
	return out
}

// seg is a wire segment of the chip: a tile and a name in it.
type seg struct {
	x, y int
	name string
}

// chipDB is the part of a chip database the DSP blocks need.
type chipDB struct {
	// macs maps the ports and parameters of each MAC16 block to
	// segments and configuration bits.
	blocks []map[string]seg
	// bits maps a tile type and bit name to its row and column.
	bits map[string][2]int
	// pins maps an I/O segment to the package pin.
	pins map[seg]string
}

var bitPos = regexp.MustCompile(`^B(\d+)\[(\d+)\]$`)

func parseChipDB(data []byte, pkg string) (*chipDB, error) {
	db := &chipDB{bits: map[string][2]int{}, pins: map[seg]string{}}
	section, tile := "", ""
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) == 0 {
			continue
		}
		if f[0][0] == '.' {
			section = f[0]
			tile = strings.TrimSuffix(section, "_bits")
			switch {
			case section == ".extra_cell" && f[len(f)-1] == "MAC16":
				db.blocks = append(db.blocks, map[string]seg{})
			case section == ".extra_cell",
				section == ".pins" && (len(f) != 2 || f[1] != pkg):
				section = ""
			}
			continue
		}
		switch {
		case section == ".extra_cell" && len(f) == 4:
			x, err1 := strconv.Atoi(f[1])
			y, err2 := strconv.Atoi(f[2])
			if err1 != nil || err2 != nil {
				return nil, fmt.Errorf("chip database: %q", sc.Text())
			}
			db.blocks[len(db.blocks)-1][f[0]] = seg{x, y, f[3]}
		case section == ".pins" && len(f) == 4:
			x, _ := strconv.Atoi(f[1])
			y, _ := strconv.Atoi(f[2])
			db.pins[seg{x, y, "io_" + f[3] + "/PAD"}] = f[0]
		case strings.HasPrefix(tile, ".dsp") && len(f) == 2:
			if m := bitPos.FindStringSubmatch(f[1]); m != nil {
				row, _ := strconv.Atoi(m[1])
				col, _ := strconv.Atoi(m[2])
				db.bits[tile+" "+f[0]] = [2]int{row, col}
			}
		}
	}
	return db, sc.Err()
}

// tileConfig is one tile of a text bitstream.
type tileConfig struct {
	kind string // ".dsp0_tile"
	rows []string
}

func parseConfig(asc []byte) map[[2]int]tileConfig {
	out := map[[2]int]tileConfig{}
	var at [2]int
	in := false
	for line := range strings.Lines(string(asc)) {
		f := strings.Fields(line)
		switch {
		case len(f) == 0:
			in = false
		case strings.HasSuffix(f[0], "_tile") && len(f) == 3:
			x, _ := strconv.Atoi(f[1])
			y, _ := strconv.Atoi(f[2])
			at, in = [2]int{x, y}, true
			out[at] = tileConfig{kind: f[0]}
		case f[0][0] == '.':
			in = false
		case in:
			t := out[at]
			t.rows = append(t.rows, f[0])
			out[at] = t
		}
	}
	return out
}

var (
	wireLine = regexp.MustCompile(`^(?:wire|reg|initial) (\S+)`)
	segLine  = regexp.MustCompile(`^// \((\d+), (\d+), '([^']+)'\)$`)
	dspInput = regexp.MustCompile(`(?m) assign dsp\d_(\d+)_(\d+)_` +
		`(clk|sr|in_\d_\d) = ([^;]+);$`)
	lutInput = regexp.MustCompile(`^lutff_(\d)/in_(\d)$`)
)

// segments maps the segments in icebox_vlog's comments to net names.
// Each net is a block of comments below its declaration; the block of a
// port has none and is known by its pad.
func (db *chipDB) segments(in Input, v []byte) map[seg]string {
	out := map[seg]string{}
	var block []seg
	name := ""
	flush := func() {
		for _, s := range block {
			if pin, ok := db.pins[s]; ok && name == "" {
				name = in.Pins[pin]
				if strings.ContainsAny(name, "[]") {
					name = `\` + name
				}
			}
		}
		for _, s := range block {
			out[s] = name
		}
		block, name = nil, ""
	}
	for line := range strings.Lines(string(v)) {
		line = strings.TrimSpace(line)
		if m := segLine.FindStringSubmatch(line); m != nil {
			x, _ := strconv.Atoi(m[1])
			y, _ := strconv.Atoi(m[2])
			block = append(block, seg{x, y, m[3]})
			continue
		}
		flush()
		if m := wireLine.FindStringSubmatch(line); m != nil {
			name = strings.TrimSuffix(m[1], ";")
		}
	}
	flush()
	return out
}

// macPorts are the ports of SB_MAC16 that are vectors, with their width.
var macPorts = map[string]int{"A": 16, "B": 16, "C": 16, "D": 16}

// macs is the Verilog of the DSP blocks the design uses: those with an
// output that some net carries.
func (db *chipDB) macs(in Input, v []byte) (string, error) {
	if len(db.blocks) == 0 {
		return "", nil
	}
	config := parseConfig(in.Config)
	segs := db.segments(in, v)
	inputs := map[seg]string{}
	for _, m := range dspInput.FindAllSubmatch(v, -1) {
		x, _ := strconv.Atoi(string(m[1]))
		y, _ := strconv.Atoi(string(m[2]))
		n := string(m[3])
		switch {
		case n == "clk":
			n = "lutff_global/clk"
		case n == "sr":
			n = "lutff_global/s_r"
		default:
			n = "lutff_" + n[3:4] + "/in_" + n[5:]
		}
		inputs[seg{x, y, n}] = strings.TrimSpace(string(m[4]))
	}
	var b strings.Builder
	for i, blk := range db.blocks {
		used := false
		var outs []string
		for n := 31; n >= 0; n-- {
			net := segs[blk[fmt.Sprintf("O_%d", n)]]
			if net == "" {
				net = fmt.Sprintf("mac%d_open_%d", i, n)
			} else {
				used = true
			}
			outs = append(outs, net+" ")
		}
		if !used {
			continue
		}
		if err := db.mac(&b, i, blk, config, inputs, segs,
			outs); err != nil {
			return "", err
		}
	}
	return b.String(), nil
}

func (db *chipDB) mac(b *strings.Builder, i int, blk map[string]seg,
	config map[[2]int]tileConfig, inputs, segs map[seg]string,
	outs []string,
) error {
	bit := func(x, y int, name string) (string, error) {
		t := config[[2]int{x, y}]
		at, ok := db.bits[t.kind+" "+name]
		if !ok || at[0] >= len(t.rows) || at[1] >= len(t.rows[at[0]]) {
			return "", fmt.Errorf("DSP tile %d %d has no bit %s", x, y,
				name)
		}
		return t.rows[at[0]][at[1] : at[1]+1], nil
	}
	params := map[string]string{}
	for _, n := range slices.Sorted(maps.Keys(blk)) {
		s := blk[n]
		if !strings.HasPrefix(s.name, "CBIT_") {
			continue
		}
		c, err := bit(s.x, s.y, "IpConfig."+s.name)
		if err != nil {
			return err
		}
		// Bit 1 of a two-bit parameter sorts after bit 0.
		base := strings.TrimSuffix(strings.TrimSuffix(n, "_0"), "_1")
		params[base] = c + params[base]
	}
	clk := blk["CLK"]
	neg, err := bit(clk.x, clk.y, "NegClk")
	if err != nil {
		return err
	}
	params["NEG_TRIGGER"] = neg
	if params["BOTADDSUB_CARRYSELECT"] == "10" ||
		params["BOTADDSUB_LOWERINPUT"] == "11" {
		return fmt.Errorf("DSP block %d is cascaded with another one, "+
			"which is not modelled", i)
	}
	fmt.Fprintf(b, "SB_MAC16 #(")
	sep := "\n"
	for _, n := range slices.Sorted(maps.Keys(params)) {
		fmt.Fprintf(b, "%s  .%s(%d'b%s)", sep, n, len(params[n]),
			params[n])
		sep = ",\n"
	}
	fmt.Fprintf(b, "\n) mac_%d_%d (\n", clk.x, blk["D_0"].y)
	net := func(port string) string {
		s := blk[port]
		if s.name == "lutff_global/cen" {
			// icebox_vlog prints no enable; an unrouted one is on.
			if n := segs[s]; n != "" {
				return n + " "
			}
			return "1'b1"
		}
		if n, ok := inputs[s]; ok {
			return n + " "
		}
		// icebox_vlog leaves out a tile without any routed input.
		return "1'b0"
	}
	for _, n := range slices.Sorted(maps.Keys(blk)) {
		if strings.HasPrefix(blk[n].name, "CBIT_") || n == "CO" ||
			strings.Contains(n, "_") {
			continue
		}
		fmt.Fprintf(b, "  .%s(%s),\n", n, net(n))
	}
	for _, n := range slices.Sorted(maps.Keys(macPorts)) {
		var bits []string
		for k := macPorts[n] - 1; k >= 0; k-- {
			bits = append(bits, net(fmt.Sprintf("%s_%d", n, k)))
		}
		fmt.Fprintf(b, "  .%s({%s}),\n", n, strings.Join(bits, ", "))
	}
	// CO reaches the fabric as an ordinary cell output, whose segment
	// -S hides; a design that reads it is refused as undriven.
	fmt.Fprintf(b, "  .O({%s})\n);\n\n", strings.Join(outs, ", "))
	return nil
}

var (
	comment    = regexp.MustCompile(`(?s)/\*.*?\*/|//[^\n]*`)
	wireDecl   = regexp.MustCompile(`(?m)^wire (\S+?) ?;$`)
	drivenLeft = regexp.MustCompile(`(?m)(?:^ *assign |\) |else |` +
		`^ *)(\\\S+|[A-Za-z_]\w*) *<?= `)
	drivenPort = regexp.MustCompile(`\.(?:RDATA|O)\(\{([^}]*)\}\)`)
	token      = regexp.MustCompile(`\\\S+|[A-Za-z_]\w*`)
)

// undriven lists the wires that are read but have no driver, in name
// order.
func undriven(v []byte) []string {
	text := comment.ReplaceAllString(string(v), "")
	driven := map[string]bool{}
	for _, m := range drivenLeft.FindAllStringSubmatch(text, -1) {
		driven[m[1]] = true
	}
	for _, m := range drivenPort.FindAllStringSubmatch(text, -1) {
		for _, n := range token.FindAllString(m[1], -1) {
			driven[n] = true
		}
	}
	uses := map[string]int{}
	for _, n := range token.FindAllString(text, -1) {
		uses[n]++
	}
	var out []string
	for _, m := range wireDecl.FindAllStringSubmatch(text, -1) {
		if !driven[m[1]] && uses[m[1]] > 1 {
			out = append(out, m[1])
		}
	}
	slices.Sort(out)
	return out
}

// Pins reads the set_io lines of a PCF file: package pin to port.
func Pins(pcf []byte) map[string]string {
	out := map[string]string{}
	for line := range strings.Lines(string(pcf)) {
		line, _, _ = strings.Cut(line, "#")
		f := strings.Fields(line)
		if len(f) == 0 || f[0] != "set_io" {
			continue
		}
		var args []string
		for i := 1; i < len(f); i++ {
			switch {
			case f[i] == "-pullup" || f[i] == "-pullup_resistor":
				i++ // the option's value
			case f[i][0] == '-':
			default:
				args = append(args, f[i])
			}
		}
		if len(args) >= 2 {
			out[args[1]] = args[0]
		}
	}
	return out
}

// Database is the IceStorm chip database of a nextpnr device.
func Database(device string) (string, error) {
	switch strings.TrimLeft(device, "hlxpu") {
	case "384":
		return "384", nil
	case "1k":
		return "1k", nil
	case "4k", "8k":
		if device[0] == 'u' {
			return "u4k", nil
		}
		return "8k", nil
	case "3k", "5k":
		return "5k", nil
	}
	return "", fmt.Errorf("no chip database for %q", device)
}
