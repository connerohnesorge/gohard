package synth_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/connerohnesorge/gohard/v2/internal/elab/hier"
	"github.com/connerohnesorge/gohard/v2/internal/rtl"
)

func TestScratch(t *testing.T) {
	path := os.Getenv("SYNTH_FILE")
	if path == "" {
		t.Skip()
	}
	var p project
	lib := os.Getenv("SYNTH_LIB")
	p.read(t, lib, strings.Fields(path)...)
	p.dir = filepath.Join("../..", filepath.Dir(p.files[0].Path))
	for _, g := range strings.Fields(os.Getenv("SYNTH_GENERICS")) {
		n, v, _ := strings.Cut(g, "=")
		p.generics = append(p.generics, hier.Override{Name: n, Value: v})
	}
	start := time.Now()
	d := p.lower(t, os.Getenv("SYNTH_TOP"))
	cells := 0
	for _, m := range d.Modules {
		cells += len(m.Cells)
	}
	t.Log(time.Since(start), len(d.Modules), "modules", cells, "cells")
	if os.Getenv("SYNTH_SHOW") != "" {
		t.Logf("\n%s", rtl.Encode(d))
	}
	for seed := range uint64(4) {
		a, err := agree(t, p, d, seed, 200, warmUp)
		if err != nil {
			t.Fatal(err)
		}
		t.Log(a.Counts, a.Err())
		if a.Err() != nil {
			t.Fail()
		}
	}
}
