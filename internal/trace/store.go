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

	"github.com/connerohnesorge/gohard/v3/internal/env"
)

// ObjectsDir is the folder of chunks next to the trace files that name
// them: .gohard/traces/objects/<sha256>. A chunk is stored once however
// many traces hold it.
const ObjectsDir = "objects"

// partExt marks a run in progress: while <trace>.part exists, no other
// run removes chunks. Every run that starts adds partLine to it, so a
// run can tell whether another of the same trace file started later. That
// one adds leftLine in place of its own line if it is dropped and leaves
// its chunks.
const (
	partExt  = ".part"
	partLine = "run\n"
	leftLine = "left\n"
)

// lockName is the file in ObjectsDir that every run shares a lock on while
// it stores chunks. A run that gets it alone is the only one, so the marks
// that it finds are those of killed runs.
const lockName = ".lock"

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
	s := store{fsys: fsys, clean: fsys, name: name}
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
	w := &FileWriter{s: store{fsys: fsys, clean: fsys, name: name}}
	o.Put = func(c Chunk, data []byte) error {
		return w.s.put(c.Hash, data)
	}
	w.StreamWriter = NewStreamWriter(o)
	return w
}

// CleanOn sets the file system Abort works on, for a run whose own one
// fails every call once it is cancelled: the same one without that. Call
// it before the run starts.
func (w *FileWriter) CleanOn(fsys env.FS) { w.s.clean = fsys }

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

// Abort drops the run: it removes the chunks w stored, unless another
// trace or run may use them. After a Commit it does nothing.
func (w *FileWriter) Abort() { w.s.abort() }

// store writes the files of one trace.
type store struct {
	fsys env.FS
	// clean is fsys, but works after the run was cancelled: what must
	// not stop half way and what tidies up goes through it.
	clean   env.FS
	name    string
	created []string // hashes of the chunks this run stored
	// mark is what this run wrote to <name>.part, "" before; shared
	// reports that the file was there before and held old: another run
	// of the trace file is in progress, or one was killed.
	mark, old string
	shared    bool
	lock      io.Closer // nil if there is none
	// left: a dropped run left chunks.
	left bool
}

func objectName(trace, hash string) string {
	return filepath.Join(filepath.Dir(trace), ObjectsDir, hash)
}

func (s *store) put(hash string, data []byte) error {
	name := objectName(s.name, hash)
	if s.mark == "" {
		if err := s.fsys.MkdirAll(filepath.Dir(name), 0o755); err != nil {
			return err
		}
		s.enter()
		old, err := s.fsys.ReadFile(s.name + partExt)
		s.shared = !errors.Is(err, fs.ErrNotExist)
		mark := string(old) + partLine
		if err := s.fsys.WriteFile(s.name+partExt, []byte(mark),
			0o644); err != nil {
			return err
		}
		s.mark, s.old = mark, string(old)
	}
	// A chunk that is there but damaged is written again.
	fi, err := s.fsys.Stat(name)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err == nil && fi.Size() == int64(len(data)) {
		if old, err := s.fsys.ReadFile(name); err == nil &&
			bytes.Equal(old, data) {
			return nil
		}
	}
	if err := env.WriteAtomic(s.clean, name, data, 0); err != nil {
		return err
	}
	s.created = append(s.created, hash)
	return nil
}

func (s *store) commit(data []byte) error {
	old, _ := s.fsys.ReadFile(s.name)
	if s.mark == "" {
		// A run without chunks still ends a killed one of its name.
		if _, err := s.fsys.Stat(s.name + partExt); err == nil {
			s.enter()
		}
	}
	err := s.complete(data)
	if err == nil {
		err = WriteFile(s.clean, s.name, data)
	}
	if err != nil {
		s.abort()
		return err
	}
	s.created = nil
	s.done()
	unused, _ := manifestHashes(old)
	s.prune(unused)
	s.leave(s.left)
	return nil
}

// enter removes what killed runs left, if no other run goes on, and says
// that this one does. Without locks the marks alone say so.
func (s *store) enter() {
	l, ok := s.clean.(env.Locker)
	if !ok || s.lock != nil {
		return
	}
	s.alone(l, false)
	if x, err := l.Lock(objectName(s.name, lockName), true); err == nil {
		s.lock = x
	}
}

// alone sweeps if no run goes on.
func (s *store) alone(l env.Locker, all bool) {
	x, err := l.Lock(objectName(s.name, lockName), false)
	if err != nil {
		return
	}
	s.sweep(all)
	_ = x.Close()
}

// leave says that this run is over. With all, the last of several runs
// removes what the others had to leave.
func (s *store) leave(all bool) {
	if s.lock == nil {
		return
	}
	_ = s.lock.Close()
	s.lock = nil
	if l, ok := s.clean.(env.Locker); ok && all {
		s.alone(l, true)
	}
}

// sweep removes the marks of killed runs and all chunks that no trace file
// names; without a mark it does so only for all. It leaves both where it
// cannot tell what a trace file names. No other run may go on.
func (s *store) sweep(all bool) {
	dir := filepath.Dir(s.name)
	es, err := s.clean.ReadDir(dir)
	if err != nil {
		return
	}
	marked := func(e fs.DirEntry) bool {
		return strings.HasSuffix(e.Name(), Ext+partExt)
	}
	if !all && !slices.ContainsFunc(es, marked) {
		return
	}
	used, ok := s.used(es)
	if !ok {
		return
	}
	chunks, err := s.clean.ReadDir(filepath.Join(dir, ObjectsDir))
	if err != nil {
		return
	}
	for _, e := range chunks {
		// A chunk that was being written has a name of env.WriteAtomic.
		h, _, tmp := strings.Cut(strings.TrimPrefix(e.Name(), "."), ".")
		if !isHash(h) || !tmp && used[h] {
			continue
		}
		_ = s.clean.Remove(objectName(s.name, e.Name()))
	}
	for _, e := range es {
		if marked(e) {
			_ = s.clean.Remove(filepath.Join(dir, e.Name()))
		}
	}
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

// abort removes what the run stored. When the mark was there before,
// the run that made it may still be in progress and use these chunks:
// then all stays until a run finds that no other one goes on.
func (s *store) abort() {
	name := s.name + partExt
	last := s.last()
	switch b, err := s.clean.ReadFile(name); {
	case s.mark == "" || err != nil:
	case last && !s.shared:
		_ = s.clean.Remove(name)
	case last && s.lock == nil:
		_ = s.clean.WriteFile(name, []byte(s.old), 0o644)
	case last:
		_ = s.clean.WriteFile(name, []byte(s.old+leftLine), 0o644)
	case s.lock != nil:
		_ = s.clean.WriteFile(name, append(b, leftLine...), 0o644)
	}
	if !s.shared {
		s.prune(s.created)
	}
	s.created, s.mark = nil, ""
	s.leave(true)
}

// last reports whether the mark is there and no later run of the same
// trace file added to it.
func (s *store) last() bool {
	if s.mark == "" {
		return false
	}
	b, err := s.clean.ReadFile(s.name + partExt)
	mark := string(b)
	for strings.HasSuffix(mark, leftLine) {
		mark, s.left = strings.TrimSuffix(mark, leftLine), true
	}
	return err == nil && mark == s.mark
}

// done removes the mark, unless a later run of the same trace file added
// to it: that run removes it.
func (s *store) done() {
	if s.last() {
		_ = s.clean.Remove(s.name + partExt)
	}
	s.mark = ""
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
// unremoved chunk costs space only, so errors are dropped. It looks
// again before each chunk and stops when a run started or a trace file
// changed since.
func (s *store) prune(hashes []string) {
	if len(hashes) == 0 {
		return
	}
	dir := filepath.Dir(s.name)
	es, err := s.clean.ReadDir(dir)
	if err != nil {
		return
	}
	state, ok := traceState(es)
	if !ok {
		return
	}
	used, ok := s.used(es)
	if !ok {
		return
	}
	for _, h := range slices.Compact(slices.Sorted(
		slices.Values(hashes))) {
		if used[h] {
			continue
		}
		es, err := s.clean.ReadDir(dir)
		if err != nil {
			return
		}
		if now, ok := traceState(es); !ok || !slices.Equal(now, state) {
			return
		}
		_ = s.clean.Remove(objectName(s.name, h))
	}
}

// used returns the chunks that the trace files among the entries es of
// their folder name; ok is false when it cannot tell.
func (s *store) used(es []fs.DirEntry) (used map[string]bool, ok bool) {
	used = map[string]bool{}
	for _, e := range es {
		if !strings.HasSuffix(e.Name(), Ext) {
			continue
		}
		data, err := s.manifest(filepath.Join(filepath.Dir(s.name),
			e.Name()))
		if err != nil {
			return nil, false
		}
		named, err := manifestHashes(data)
		if err != nil {
			return nil, false
		}
		for _, h := range named {
			used[h] = true
		}
	}
	return used, true
}

// traceState is the names, sizes and times of the trace files among the
// entries es of their folder; ok is false when a run is in progress
// there.
func traceState(es []fs.DirEntry) (state []string, ok bool) {
	for _, e := range es {
		switch {
		case strings.HasSuffix(e.Name(), partExt):
			return nil, false
		case strings.HasSuffix(e.Name(), Ext):
			fi, err := e.Info()
			if err != nil {
				return nil, false
			}
			state = append(state, fmt.Sprintf("%s %d %d", e.Name(),
				fi.Size(), fi.ModTime().UnixNano()))
		}
	}
	return state, true
}

// manifest returns the content of the trace file name if it is a
// manifest, nil if it is text; it does not read all of a long text trace.
func (s *store) manifest(name string) ([]byte, error) {
	f, err := s.clean.Open(name)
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
		return s.clean.ReadFile(name)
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
