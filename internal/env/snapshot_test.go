package env_test

import (
	"errors"
	"io"
	"io/fs"
	"path/filepath"
	"testing"

	"github.com/connerohnesorge/gohard/v3/internal/env"
	"github.com/connerohnesorge/gohard/v3/internal/env/simenv"
)

// TestSnapshot: what was read, listed or found missing once reads the
// same after the files changed; what was not is read as it is.
func TestSnapshot(t *testing.T) {
	root := filepath.FromSlash(simenv.DefaultDir)
	base := simenv.New(simenv.Options{Dir: root,
		Files: map[string][]byte{"a": []byte("one"),
			"b": []byte("one")}}).FS
	s := env.NewSnapshot(base)
	if env.NewSnapshot(s) != s || env.NewSnapshot(nil) != nil {
		t.Fatal("a snapshot of a snapshot, or of nothing, is itself")
	}
	at := func(n string) string { return filepath.Join(root, n) }
	b, err := s.ReadFile(at("a"))
	if err != nil {
		t.Fatal(err)
	}
	b[0] = 'X' // the caller's own copy
	if _, err := s.ReadFile(at("c")); !errors.Is(err,
		fs.ErrNotExist) {
		t.Fatal(err)
	}
	if fi, err := s.Stat(at("a")); err != nil || fi.Size() != 3 {
		t.Fatal(fi, err)
	}
	es, err := s.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"a", "b", "c"} {
		if err := base.WriteFile(at(n), []byte("three"),
			0o644); err != nil {
			t.Fatal(err)
		}
	}
	r, err := s.Open(at("a"))
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := io.ReadAll(r); string(b) != "one" {
		t.Errorf("a reads %q again", b)
	}
	if fi, err := s.Stat(at("a")); err != nil || fi.Size() != 3 {
		t.Error(fi, err)
	}
	if _, err := s.ReadFile(at("c")); !errors.Is(err,
		fs.ErrNotExist) {
		t.Error("the missing file is there:", err)
	}
	if again, _ := s.ReadDir(root); len(again) != len(es) {
		t.Error("the listing changed")
	}
	if b, _ := s.ReadFile(at("b")); string(b) != "three" {
		t.Errorf("b, not read before, reads %q", b)
	}
}
