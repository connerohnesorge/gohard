package env

import (
	"io/fs"
	"path/filepath"
	"strings"
)

// WriteAtomic replaces the file name with data: it writes a temporary
// file in the same folder and renames it over name, so a crash, a full
// disk or an error leaves the old file whole and a reader never sees half
// a file. The new file has the permission bits mode, or the 0644 of
// WriteTemp when mode is 0. A symbolic link is replaced, not followed.
// The folder must exist. A device or a pipe (/dev/null, /dev/stdout) is
// written to: a rename would put a plain file in its place, also when
// /dev/stdout is redirected and so links to a plain file.
func WriteAtomic(
	fsys FS, name string, data []byte, mode fs.FileMode,
) error {
	const special = fs.ModeDevice | fs.ModeNamedPipe | fs.ModeSocket
	st, err := fsys.Stat(name)
	if err == nil && st.Mode()&special != 0 ||
		strings.HasPrefix(name, "/dev/") {
		return fsys.WriteFile(name, data, 0o644)
	}
	tmp, err := fsys.WriteTemp(filepath.Dir(name),
		"."+filepath.Base(name)+".", data)
	if err != nil {
		return err
	}
	if mode != 0 {
		err = fsys.Chmod(tmp, mode)
	}
	if err == nil {
		err = fsys.Rename(tmp, name)
	}
	if err != nil {
		_ = fsys.Remove(tmp)
	}
	return err
}
