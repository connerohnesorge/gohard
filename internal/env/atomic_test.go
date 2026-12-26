package env_test

import (
	"io/fs"
	"testing"
	"testing/fstest"

	"github.com/connerohnesorge/gohard/v3/internal/env"
)

// deviceFS has one file of the given mode; any call but Stat and
// WriteFile panics.
type deviceFS struct {
	env.FS
	mode  fs.FileMode
	wrote string
}

func (d *deviceFS) Stat(name string) (fs.FileInfo, error) {
	return fs.Stat(fstest.MapFS{name: {Mode: d.mode}}, name)
}

func (d *deviceFS) WriteFile(_ string, data []byte, _ fs.FileMode) error {
	d.wrote += string(data)
	return nil
}

// A device or pipe is written to, never replaced by a plain file.
func TestWriteAtomicDevice(t *testing.T) {
	for _, c := range []struct {
		name string
		mode fs.FileMode
	}{
		{"null", fs.ModeDevice | fs.ModeCharDevice},
		{"pipe", fs.ModeNamedPipe},
		// What a redirected standard output links to.
		{"/dev/stdout", 0},
	} {
		d := &deviceFS{mode: c.mode | 0o666}
		if err := env.WriteAtomic(d, c.name, []byte("x"),
			0); err != nil || d.wrote != "x" {
			t.Errorf("%s: wrote %q, %v", c.name, d.wrote, err)
		}
	}
}
