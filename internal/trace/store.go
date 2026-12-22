package trace

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"

	"github.com/connerohnesorge/gohard/v2/internal/env"
)

// ObjectsDir is the folder of chunks next to the trace files that name
// them: .gohard/traces/objects/<sha256>. A chunk is stored once however
// many traces hold it.
const ObjectsDir = "objects"

// partExt marks a run in progress: while <trace>.part exists, no other
// run removes chunks.
const partExt = ".part"

// Object is a stored chunk.
type Object struct {
	Hash string
	Data []byte
}

// Files are the files of one trace: the trace file and the chunks a
// manifest names.
type Files struct {
	Data    []byte
	Objects []Object
}

// Pack returns the files a StreamWriter with the default options writes
// for the valid trace t.
func Pack(t *Trace) (Files, error) {
	var f Files
	w := NewStreamWriter(StreamOptions{
		Put: func(c Chunk, data []byte) error {
			f.Objects = append(f.Objects, Object{c.Hash, data})
			return nil
		}})
	err := w.write(t)
	if err == nil {
		f.Data, err = w.File()
	}
	return f, err
}

// WriteFiles stores f as the trace file name (an OS path).
func WriteFiles(fsys env.FS, name string, f Files) error {
	s := store{fsys: fsys, name: name}
	for _, o := range f.Objects {
		if err := s.put(o.Hash, o.Data); err != nil {
			s.abort()
			return err
		}
	}
	return s.commit(f.Data)
}

// FileWriter is the StreamWriter of a trace file. After End, Commit
// writes the file; until then the old one stays.
type FileWriter struct {
	*StreamWriter
	s store
}

// NewFileWriter returns a FileWriter of the trace file name (an OS
// path). Its chunks go to ObjectsDir next to it as they close; o.Put is
// not used.
func NewFileWriter(fsys env.FS, name string, o StreamOptions) *FileWriter {
	w := &FileWriter{s: store{fsys: fsys, name: name}}
	o.Put = func(c Chunk, data []byte) error {
		return w.s.put(c.Hash, data)
	}
	w.StreamWriter = NewStreamWriter(o)
	return w
}

// Reader reads the run back after End, before or after Commit.
func (w *FileWriter) Reader() (*Reader, error) {
	data, err := w.File()
	if err != nil {
		return nil, err
	}
	return NewReader(data, getObject(w.s.fsys, w.s.name))
}

// Commit writes the trace file through a temporary file and a rename,
// and removes the chunks that only the file it replaces named.
func (w *FileWriter) Commit() error {
	data, err := w.File()
	if err != nil {
		w.Abort()
		return err
	}
	return w.s.commit(data)
}

// Abort drops the run: it removes the chunks w stored.
func (w *FileWriter) Abort() { w.s.abort() }

// store writes the files of one trace.
type store struct {
	fsys    env.FS
	name    string
	created []string // hashes of the chunks this run stored
	part    bool
}

func objectName(trace, hash string) string {
	return filepath.Join(filepath.Dir(trace), ObjectsDir, hash)
}

func (s *store) put(hash string, data []byte) error {
	name := objectName(s.name, hash)
	if !s.part {
		if err := s.fsys.MkdirAll(filepath.Dir(name), 0o755); err != nil {
			return err
		}
		if err := s.fsys.WriteFile(s.name+partExt, nil,
			0o644); err != nil {
			return err
		}
		s.part = true
	}
	// A chunk that is there but damaged is written again.
	if fi, err := s.fsys.Stat(name); err == nil &&
		fi.Size() == int64(len(data)) {
		if old, err := s.fsys.ReadFile(name); err == nil &&
			bytes.Equal(old, data) {
			return nil
		}
	}
	if err := env.WriteAtomic(s.fsys, name, data, 0); err != nil {
		return err
	}
	s.created = append(s.created, hash)
	return nil
}

func (s *store) commit(data []byte) error {
	old, _ := s.fsys.ReadFile(s.name)
	err := s.complete(data)
	if err == nil {
		err = WriteFile(s.fsys, s.name, data)
	}
	if err != nil {
		s.abort()
		return err
	}
	s.done()
	s.created = nil
	unused, _ := manifestHashes(old)
	s.prune(unused)
	return nil
}

// complete checks that every chunk data names is stored: another run of
// the same trace file that ends first removes the mark of both, and
// with it what keeps the chunks of this one.
func (s *store) complete(data []byte) error {
	hashes, err := manifestHashes(data)
	if err != nil {
		return err
	}
	for _, h := range hashes {
		if _, err := s.fsys.Stat(objectName(s.name, h)); err != nil {
			return fmt.Errorf("chunk %s/%s, which another run may "+
				"have removed: %v", ObjectsDir, h, err)
		}
	}
	return nil
}

func (s *store) abort() {
	s.done()
	s.prune(s.created)
	s.created = nil
}

func (s *store) done() {
	if s.part {
		_ = s.fsys.Remove(s.name + partExt)
		s.part = false
	}
}

// manifestHashes returns the chunks a trace file names, none for text.
func manifestHashes(data []byte) ([]string, error) {
	if !IsManifest(data) {
		return nil, nil
	}
	_, chunks, _, err := parseManifest(data)
	if err != nil {
		return nil, err
	}
	out := make([]string, len(chunks))
	for i := range chunks {
		out[i] = chunks[i].Hash
	}
	return out, nil
}

// prune removes the chunks hashes that no trace file in the folder
// names. It removes nothing while another run is in progress, whose
// file does not name its chunks yet, or when it cannot tell what a trace
// file names: one it cannot read, damaged or of a later version. An
// unremoved chunk costs space only, so errors are dropped.
func (s *store) prune(hashes []string) {
	if len(hashes) == 0 {
		return
	}
	dir := filepath.Dir(s.name)
	es, err := s.fsys.ReadDir(dir)
	if err != nil {
		return
	}
	used := map[string]bool{}
	for _, e := range es {
		if strings.HasSuffix(e.Name(), partExt) {
			return
		}
		if !strings.HasSuffix(e.Name(), Ext) {
			continue
		}
		data, err := s.manifest(filepath.Join(dir, e.Name()))
		if err != nil {
			return
		}
		named, err := manifestHashes(data)
		if err != nil {
			return
		}
		for _, h := range named {
			used[h] = true
		}
	}
	for _, h := range slices.Compact(slices.Sorted(
		slices.Values(hashes))) {
		if !used[h] {
			_ = s.fsys.Remove(objectName(s.name, h))
		}
	}
}

// manifest returns the content of the trace file name if it is a
// manifest, nil if it is text; it does not read all of a long text trace.
func (s *store) manifest(name string) ([]byte, error) {
	f, err := s.fsys.Open(name)
	if err != nil {
		return nil, err
	}
	head := make([]byte, len(MagicChunked)+1)
	n, err := io.ReadFull(f, head)
	cerr := f.Close()
	if err != nil && !errors.Is(err, io.EOF) &&
		!errors.Is(err, io.ErrUnexpectedEOF) {
		return nil, err
	}
	if cerr != nil {
		return nil, cerr
	}
	head = head[:n]
	switch {
	case IsManifest(head):
		return s.fsys.ReadFile(name)
	case bytes.HasPrefix(head, []byte("gohard-trace ")) &&
		!bytes.HasPrefix(head, []byte(Magic+"\n")) &&
		!bytes.HasPrefix(head, []byte(Magic2+"\n")):
		return nil, fmt.Errorf("%s: unknown trace format", name)
	}
	return nil, nil
}

// Open returns a Reader of the trace file name (an OS path), whatever
// its form.
func Open(fsys env.FS, name string) (*Reader, error) {
	data, err := fsys.ReadFile(name)
	if err != nil {
		return nil, err
	}
	return NewReader(data, getObject(fsys, name))
}

func getObject(fsys env.FS, name string) func(string) ([]byte, error) {
	return func(hash string) ([]byte, error) {
		b, err := fsys.ReadFile(objectName(name, hash))
		if errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("%s/%s is missing: copy the %s "+
				"folder with the trace, or run the simulation again",
				ObjectsDir, hash, ObjectsDir)
		}
		return b, err
	}
}
