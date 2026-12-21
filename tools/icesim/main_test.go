package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestUsage: every way of having no answer is exit 2 with a reason.
func TestUsage(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "x.bin")
	bad := filepath.Join(dir, "bad.vec")
	for _, f := range []string{bin, bad} {
		if err := os.WriteFile(f, []byte("x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		want string
		args []string
	}{
		{"usage:", nil},
		{"usage:", []string{bin}},
		{"nope", []string{"-top", "t", "-part", "nope", bin}},
		{"no chip database", []string{"-top", "t", "-part",
			"LFE5U-25F-6BG256C", bin}},
		{"no such file", []string{"-top", "t", "-part", "up5k-sg48",
			filepath.Join(dir, "none")}},
		{"no such file", []string{"-top", "t", "-part", "up5k-sg48",
			"-pcf", bin, "-vectors", filepath.Join(dir, "none"), bin}},
		{"line 1", []string{"-top", "t", "-part", "up5k-sg48", "-pcf",
			bin, "-vectors", bad, bin}},
		{"not defined", []string{"-x"}},
	} {
		var out, errs bytes.Buffer
		if code := run(c.args, &out, &errs); code != 2 ||
			!strings.Contains(errs.String(), c.want) ||
			out.Len() > 0 {
			t.Errorf("%v: exit %d, %q", c.args, code, errs.String())
		}
	}
}
