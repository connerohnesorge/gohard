package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/connerohnesorge/gohard/v2/internal/env/realenv"
	"github.com/connerohnesorge/gohard/v2/internal/impl"
)

// TestImplReports: the record says which sources are newer than the
// reports, replaces the one of older reports, and never one of a build.
func TestImplReports(t *testing.T) {
	dir := t.TempDir()
	old := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	for from, to := range map[string]string{
		"fpga/slow/slow.vhd":           "slow.vhd",
		"fpga/slow/mixer.vhd":          "mixer.vhd",
		"reports/quartus/slow.sta.rpt": "slow.sta.rpt",
	} {
		b, err := os.ReadFile(filepath.Join("../../testdata", from))
		if err != nil {
			t.Fatal(err)
		}
		name := filepath.Join(dir, to)
		if err := os.WriteFile(name, b, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(name, old, old); err != nil {
			t.Fatal(err)
		}
	}
	run := func() (int, string) {
		var out bytes.Buffer
		e := realenv.New(realenv.Options{Dir: dir,
			Stdout: &out, Stderr: &out})
		code := Run(context.Background(), e, []string{"impl",
			"--reports", "slow.sta.rpt"})
		return code, out.String()
	}
	file := filepath.Join(dir, ".gohard/impl/quartus/record.json")
	inputs := func() map[string]bool {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		r, err := impl.Unmarshal(b)
		if err != nil {
			t.Fatal(err)
		}
		known := map[string]bool{}
		for _, in := range r.Inputs {
			known[in.Path+" "+in.Role] = in.SHA256 != ""
		}
		return known
	}
	if code, out := run(); code != 1 ||
		strings.Contains(out, "written after") {
		t.Fatalf("exit %d: %s", code, out)
	}
	if k := inputs(); len(k) != 3 || !k["mixer.vhd vhdl"] ||
		!k["slow.vhd vhdl"] || !k["slow.sta.rpt report"] {
		t.Errorf("inputs %v", k)
	}
	now := old.Add(time.Hour)
	if err := os.Chtimes(filepath.Join(dir, "mixer.vhd"), now,
		now); err != nil {
		t.Fatal(err)
	}
	if code, out := run(); code != 1 || !strings.Contains(out,
		"mixer.vhd was written after the reports") {
		t.Errorf("exit %d: %s", code, out)
	}
	if k := inputs(); k["mixer.vhd vhdl"] || !k["slow.vhd vhdl"] {
		t.Errorf("inputs %v", k)
	}
	build := []byte(`{"schema": 1, "frontend": "ghdl"}`)
	if err := os.WriteFile(file, build, 0o644); err != nil {
		t.Fatal(err)
	}
	if code, out := run(); code != 2 || !strings.Contains(out,
		"has a build of gohard impl") {
		t.Errorf("exit %d: %s", code, out)
	}
	if b, _ := os.ReadFile(file); !bytes.Equal(b, build) {
		t.Error("the record of a build was replaced")
	}
}
