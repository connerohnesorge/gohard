package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestUnboundedProofs: the recorded proofs are of these designs, and a
// fault that a proof did not find is a problem.
func TestUnboundedProofs(t *testing.T) {
	x, _ := sliceDesign(t, "soc")
	b, err := os.ReadFile(filepath.Join(x.root, rtlOracleDir,
		"unbounded.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if p := checkUnbounded(x, b); len(p) > 0 {
		t.Fatal(p)
	}
	for _, c := range [][2]string{
		{"FAIL", "PASS"}, {"PASS", "FAIL"}, {"bram", "x"},
	} {
		if p := checkUnbounded(x, []byte(change(t, string(b), c[0],
			c[1]))); len(p) != 1 {
			t.Errorf("%v: %v", c, p)
		}
	}
}

// TestCutBlocks: what the proof of the system takes for granted about
// its block RAMs is compared, each piece of it.
func TestCutBlocks(t *testing.T) {
	x, _ := sliceDesign(t, "soc")
	ps, err := systemProofs(x)
	if err != nil {
		t.Fatal(err)
	}
	if len(ps) == 0 {
		t.Skip("testdata/neorv32 is not checked out")
	}
	var list []byte
	for _, f := range ps[2].files {
		if f.name == "good.json" {
			list = f.data
		}
	}
	out, blocks, err := cutBlocks(list)
	if err != nil || strings.Contains(string(out), `"type":"SB_RAM40_4K"`) ||
		!strings.Contains(string(out), `"regfile_3_RDATA":`) {
		t.Fatal(len(out), err)
	}
	// A memory with the contents that the blocks must have.
	rom := make([]byte, 0, 8192)
	for a := 255; a >= 0; a-- {
		for _, b := range []string{"imem_1", "imem_0"} {
			w := blocks[b].Parameters["INIT_"+
				string("0123456789ABCDEF"[a/16])].(string)
			rom = append(rom, w[240-a%16*16:][:16]...)
		}
	}
	memories := func() map[string]yosysCell {
		m := map[string]yosysCell{}
		for _, c := range systemMemories {
			m[c.name] = yosysCell{Parameters: map[string]any{
				"INIT": "x", "WIDTH": "1", "RD_CLK_ENABLE": "1",
				"RD_CLK_POLARITY": "1", "RD_TRANSPARENCY_MASK": "0",
				"RD_COLLISION_X_MASK": "0", "WR_CLK_ENABLE": "1",
				"WR_CLK_POLARITY": "1"}}
		}
		m["imem"].Parameters["INIT"] = string(rom)
		return m
	}
	if err := sameContents(memories(), blocks); err != nil {
		t.Fatal(err)
	}
	if err := sameMemories(memories(), memories()); err != nil {
		t.Fatal(err)
	}
	wrong := func(what, want string, err error) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", what, err)
		}
	}
	m := memories()
	rom[40] ^= 1
	m["imem"].Parameters["INIT"] = string(rom)
	wrong("one bit of the ROM", "of imem differs at",
		sameContents(m, blocks))
	wrong("one bit of the ROM", "imem: INIT is",
		sameMemories(memories(), func() map[string]yosysCell {
			m := memories()
			m["imem"].Parameters["INIT"] = "0"
			return m
		}()))
	rom[40] ^= 1
	m = memories()
	m["dmem1"].Parameters["INIT"] = "x0"
	wrong("a RAM with contents", "dmem1 has contents",
		sameContents(m, blocks))
	wrong("a RAM with contents", "dmem1: INIT is",
		sameMemories(memories(), m))
	m["dmem1"].Parameters["WIDTH"] = "10"
	wrong("another shape", "dmem1: ", sameMemories(m, memories()))
	m = memories()
	m["dmem1"].Parameters["RD_TRANSPARENCY_MASK"] = "1"
	wrong("a read that sees the write", "dmem1: RD_TRANSPARENCY_MASK",
		sameContents(m, blocks))
	m = memories()
	m["dmem1"].Parameters["WR_CLK_POLARITY"] = "0"
	wrong("a write at the falling edge", "dmem1: WR_CLK_POLARITY",
		sameContents(m, blocks))
	delete(m, "regfile")
	wrong("no memory", "no memory regfile", sameMemories(m, memories()))
	blocks["dmem2_1"].Parameters["READ_MODE"] = "0"
	wrong("another mode", "block 1 of dmem2: READ_MODE",
		sameContents(memories(), blocks))

	edit := func(f func(cells map[string]any, id string)) error {
		var file map[string]any
		if err := json.Unmarshal(list, &file); err != nil {
			t.Fatal(err)
		}
		for _, mod := range file["modules"].(map[string]any) {
			cells, _ := mod.(map[string]any)["cells"].(map[string]any)
			for _, id := range sortedKeys(cells) {
				if strings.Contains(id, "regfile$block") {
					f(cells, id)
					break
				}
			}
		}
		b, err := json.Marshal(file)
		if err != nil {
			t.Fatal(err)
		}
		_, _, err = cutBlocks(b)
		return err
	}
	wrong("another clock", "has another clock", edit(
		func(cells map[string]any, id string) {
			pins := cells[id].(map[string]any)["connections"]
			pins.(map[string]any)["WCLK"] = []any{99}
		}))
	wrong("no write clock", "has another clock", edit(
		func(cells map[string]any, id string) {
			pins := cells[id].(map[string]any)["connections"]
			pins.(map[string]any)["WCLK"] = []any{"0"}
		}))
	wrong("no block", "the netlist has the blocks", edit(
		func(cells map[string]any, id string) { delete(cells, id) }))
	c := yosysCell{Connections: map[string][]any{"RD_ARST": {"0"},
		"RD_SRST": {"0"}}}
	for _, p := range memoryPins {
		c.Connections[p] = make([]any, systemMemories[2].pinWidth(p))
	}
	if err := systemMemories[2].onlyPins(c); err != nil {
		t.Error(err)
	}
	c.Connections["RD_SRST"][0] = 5
	wrong("a read port with a reset", "dmem0: RD_SRST is in use",
		systemMemories[2].onlyPins(c))
	c.Connections["RD_SRST"][0] = "0"
	c.Connections["RD_EN"] = []any{5, 6}
	wrong("two read ports", "dmem0: RD_EN has 2 bits",
		systemMemories[2].onlyPins(c))
	ports := map[string]yosysPort{}
	for _, p := range systemPorts {
		dir := "input"
		if p.out {
			dir = "output"
		}
		ports[p.name] = yosysPort{dir, make([]any, p.width)}
	}
	if err := checkPorts(ports); err != nil {
		t.Error(err)
	}
	ports["spare"] = yosysPort{"output", make([]any, 1)}
	wrong("one port more", "the system has the ports", checkPorts(ports))
	delete(ports, "spare")
	ports["gpio_out"] = yosysPort{"output", make([]any, 3)}
	wrong("a narrow port", "port gpio_out is an output of 3 bits",
		checkPorts(ports))
	delete(ports, "gpio_out")
	wrong("no port", "port gpio_out is an  of 0 bits", checkPorts(ports))
	_, _, err = cutMemories([]byte(`{"modules": {}}`))
	wrong("no memories", "the system has the memories", err)
	_, _, err = cutBlocks([]byte("{"))
	wrong("no JSON", "unexpected end", err)
}

// TestHighZ: a netlist with a z is no input for the proofs.
func TestHighZ(t *testing.T) {
	for _, c := range []struct {
		name, text string
		z          bool
	}{
		{"gohard.il", "connect \\A 4'01zx", true},
		{"gohard.il", "connect \\A 4'01xx\nwire \\z", false},
		{"good.json", `{"I0": [ "z" ]}`, true},
		{"good.json", `{"I0": [ "x" ]}`, false},
		{"top.v", "4'bz", false},
	} {
		p := unboundedProof{equivRun{files: []namedFile{{c.name,
			[]byte(c.text)}}}, func(string, *toolset) (string, error) {
			return "PASS", nil
		}}
		if v, err := p.prove(nil); (err != nil) != c.z ||
			(v == "PASS") == c.z {
			t.Errorf("%s %s: %q %v", c.name, c.text, v, err)
		}
	}
}
