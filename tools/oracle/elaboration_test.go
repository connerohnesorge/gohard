package main

import (
	"bytes"
	"testing"
)

// TestCheckElaboration: a recording that disagrees with GoHard, one of
// another text and one without a design are problems.
func TestCheckElaboration(t *testing.T) {
	x, err := loadCtx(repoRoot(t))
	if err != nil {
		t.Fatal(err)
	}
	b, err := readRepo(x.root, elaborationDir+"/golden.txt")
	if err != nil {
		t.Fatal(err)
	}
	if ps := checkElaboration(x, b); len(ps) > 0 {
		t.Error(ps)
	}
	for _, c := range [][2]string{
		{"ghdl=ok", "ghdl=rejects:1"},
		{"nvc=rejects:7", "nvc=ok"},
		{"two-instances.vhd 6", "two-instances.vhd 7"},
		{"resolved.vhd", "other.vhd"},
	} {
		bad := bytes.Replace(b, []byte(c[0]), []byte(c[1]), 1)
		if ps := checkElaboration(x, bad); len(ps) == 0 {
			t.Errorf("%s for %s passes", c[1], c[0])
		}
	}
}
