package env_test

import (
	"io/fs"
	"testing"
	"testing/fstest"

	"github.com/connerohnesorge/gohard/v2/internal/env"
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
	for _, m := range []fs.FileMode{fs.ModeDevice | fs.ModeCharDevice,
		fs.ModeNamedPipe} {
		d := &deviceFS{mode: m | 0o666}
		if err := env.WriteAtomic(d, "null", []byte("x"),
			0); err != nil || d.wrote != "x" {
			t.Errorf("%v: wrote %q, %v", m, d.wrote, err)
		}
	}
}
