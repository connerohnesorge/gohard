package env

import (
	"bytes"
	"io"
	"io/fs"
	"slices"
)

// Snapshot is an FS whose reads (ReadFile, Open, Stat, Lstat, Readlink
// and ReadDir) answer the second time what they answered the first,
// whatever happened to the file since. The debugger replays parts of a
// run (#74): a design's input edited while it is debugged must read as
// it did when the run read it. Writes go to the FS below and do not
// change what was read. It is not safe for concurrent use.
type Snapshot struct {
	FS
	read map[string]answer[[]byte]
	stat map[string]answer[fs.FileInfo]
	lst  map[string]answer[fs.FileInfo]
	link map[string]answer[string]
	dir  map[string]answer[[]fs.DirEntry]
}

type answer[T any] struct {
	v   T
	err error
}

// NewSnapshot returns a Snapshot of base that has read nothing yet;
// base itself when it is one or nil.
func NewSnapshot(base FS) FS {
	if _, ok := base.(*Snapshot); ok || base == nil {
		return base
	}
	return &Snapshot{FS: base, read: map[string]answer[[]byte]{},
		stat: map[string]answer[fs.FileInfo]{},
		lst:  map[string]answer[fs.FileInfo]{},
		link: map[string]answer[string]{},
		dir:  map[string]answer[[]fs.DirEntry]{}}
}

func once[T any](m map[string]answer[T], name string,
	f func(string) (T, error),
) (T, error) {
	a, ok := m[name]
	if !ok {
		a.v, a.err = f(name)
		m[name] = a
	}
	return a.v, a.err
}

// ReadFile implements FS.
func (s *Snapshot) ReadFile(name string) ([]byte, error) {
	b, err := once(s.read, name, s.FS.ReadFile)
	return bytes.Clone(b), err
}

// Open implements FS.
func (s *Snapshot) Open(name string) (io.ReadCloser, error) {
	b, err := s.ReadFile(name)
	if err != nil {
		return nil, err
	}
	return io.NopCloser(bytes.NewReader(b)), nil
}

// Stat implements FS.
func (s *Snapshot) Stat(name string) (fs.FileInfo, error) {
	return once(s.stat, name, s.FS.Stat)
}

// Lstat implements FS.
func (s *Snapshot) Lstat(name string) (fs.FileInfo, error) {
	return once(s.lst, name, s.FS.Lstat)
}

// Readlink implements FS.
func (s *Snapshot) Readlink(name string) (string, error) {
	return once(s.link, name, s.FS.Readlink)
}

// ReadDir implements FS.
func (s *Snapshot) ReadDir(name string) ([]fs.DirEntry, error) {
	es, err := once(s.dir, name, s.FS.ReadDir)
	return slices.Clone(es), err
}

var _ FS = (*Snapshot)(nil)
