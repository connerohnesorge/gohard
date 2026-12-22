package main

import (
	"strings"
	"testing"
)

const sample = `CELL InMux
IOPATH  I  O  1:2:3.4  1:2:3.6

CELL Other
IOPATH  I  O  1:2:99  1:2:99

CELL SB_RAM40_4K
SETUP  negedge:WDATA[0]  posedge:WCLK  1:2:10
SETUP  posedge:WDATA[1]  posedge:WCLK  1:2:20
HOLD   posedge:WDATA[1]  posedge:WCLK  1:2:30
`

func TestTable(t *testing.T) {
	b, err := table([][]byte{[]byte(sample), []byte(sample)})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for line := range strings.Lines(string(b)) {
		if !strings.HasPrefix(line, "#") {
			got = append(got, strings.TrimSpace(line))
		}
	}
	want := []string{
		"up5k InMux iopath I O 4",
		"up5k SB_RAM40_4K setup WDATA posedge:WCLK 20",
		"hx1k InMux iopath I O 4",
		"hx1k SB_RAM40_4K setup WDATA posedge:WCLK 20",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("got\n%s", strings.Join(got, "\n"))
	}
}

func TestBadInput(t *testing.T) {
	for _, s := range []string{
		"", "CELL InMux\nIOPATH I O 1:2\n", "CELL InMux\nIOPATH I O a:b:c\n",
		"CELL SB_RAM40_4K\nSETUP nothing posedge:WCLK 1:2:3\n",
	} {
		if _, err := parse([]byte(s)); err == nil {
			t.Errorf("%q: no error", s)
		}
	}
}
