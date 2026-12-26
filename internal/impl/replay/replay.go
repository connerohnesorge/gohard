// Package replay records the program runs of an implementation flow
// (internal/impl) and plays them back without the programs, so the flow
// is tested in CI, which has no FPGA tools (#84). tools/oracle makes
// the recordings with the tools of the `.#fpga` shell; only tests use
// this package.
package replay

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"path"
	"path/filepath"
	"slices"
	"unicode/utf8"

	"github.com/connerohnesorge/gohard/v3/internal/env"
	"github.com/connerohnesorge/gohard/v3/internal/env/simenv"
)

// Recording is what the programs did, in the order they ran.
type Recording struct {
	Runs []Run `json:"runs"`
}

// Run is one program run.
type Run struct {
	// Path is the program after following symbolic links; the flow
	// takes the version of some programs from it.
	Path   string   `json:"path"`
	Args   []string `json:"args"`
	Exit   int      `json:"exit,omitempty"`
	Stdout text     `json:"stdout,omitempty"`
	Stderr text     `json:"stderr,omitempty"`
	// Files are the files the program wrote, by slash path relative to
	// the folder it ran in.
	Files map[string]text `json:"files,omitempty"`
}

// text is a byte string, kept as a JSON string when it is UTF-8 (it
// compresses better) and as an array with one base64 string otherwise.
type text []byte

func (t text) MarshalJSON() ([]byte, error) {
	if utf8.Valid(t) {
		return json.Marshal(string(t))
	}
	return json.Marshal([][]byte{t})
}

func (t *text) UnmarshalJSON(b []byte) error {
	if len(b) > 0 && b[0] == '[' {
		var bin [][]byte
		if err := json.Unmarshal(b, &bin); err != nil {
			return err
		}
		if len(bin) != 1 {
			return errors.New("replay: want one binary string")
		}
		*t = bin[0]
		return nil
	}
	var s string
	err := json.Unmarshal(b, &s)
	*t = text(s)
	return err
}

// Recorder is an Executor that records the runs of another one.
type Recorder struct {
	env.Executor
	FS env.FS
	// Out is the slash path of the folder the programs write to,
	// relative to the folder they run in.
	Out string
	// CleanFile and CleanOutput, when set, rewrite recorded text files
	// and program output, to take out what depends on the machine.
	CleanFile, CleanOutput func([]byte) []byte

	rec Recording
}

// Run implements env.Executor.
func (r *Recorder) Run(ctx context.Context, c env.Command) (env.Result,
	error,
) {
	var before map[string][]byte
	if c.Dir != "" {
		before = r.files(c.Dir)
	}
	res, err := r.Executor.Run(ctx, c)
	if err != nil {
		return res, err
	}
	run := Run{Path: r.resolve(c.Path), Args: c.Args,
		Exit: res.ExitCode, Stdout: clean(r.CleanOutput, res.Stdout),
		Stderr: clean(r.CleanOutput, res.Stderr)}
	if c.Dir != "" {
		run.Files = map[string]text{}
		after := r.files(c.Dir)
		for _, name := range slices.Sorted(maps.Keys(after)) {
			data := after[name]
			if old, ok := before[name]; !ok || !bytes.Equal(old, data) {
				run.Files[name] = clean(r.CleanFile, data)
			}
		}
	}
	r.rec.Runs = append(r.rec.Runs, run)
	return res, nil
}

func clean(f func([]byte) []byte, b []byte) text {
	if f != nil && utf8.Valid(b) {
		b = f(b)
	}
	return text(b)
}

func (r *Recorder) resolve(file string) string {
	for range 40 {
		to, err := r.FS.Readlink(file)
		if err != nil {
			break
		}
		file = env.Abs(filepath.Dir(file), to)
	}
	return file
}

func (r *Recorder) files(dir string) map[string][]byte {
	out := map[string][]byte{}
	abs := env.Abs(dir, filepath.FromSlash(r.Out))
	entries, err := r.FS.ReadDir(abs)
	if err != nil {
		return out
	}
	for _, e := range entries {
		data, err := r.FS.ReadFile(filepath.Join(abs, e.Name()))
		if err == nil {
			out[path.Join(r.Out, e.Name())] = data
		}
	}
	return out
}

// Recording returns what ran so far.
func (r *Recorder) Recording() Recording { return r.rec }

// Encode is the compressed form of rec; equal recordings give equal
// bytes.
func (rec Recording) Encode() ([]byte, error) {
	data, err := json.Marshal(rec)
	if err != nil {
		return nil, err
	}
	var b bytes.Buffer
	z, err := gzip.NewWriterLevel(&b, gzip.BestCompression)
	if err != nil {
		return nil, err
	}
	if _, err := z.Write(data); err != nil {
		return nil, err
	}
	if err := z.Close(); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// Decode reads an encoded recording.
func Decode(data []byte) (Recording, error) {
	var rec Recording
	z, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return rec, err
	}
	raw, err := io.ReadAll(z)
	if err != nil {
		return rec, err
	}
	err = json.Unmarshal(raw, &rec)
	return rec, err
}

// Executor plays rec back: its PATH holds the recorded programs, and a
// run with the recorded arguments writes the recorded files through
// fsys and gives the recorded output. Any other run is an error.
func (rec Recording) Executor(fsys env.FS) env.Executor {
	programs := map[string]simenv.Program{}
	dirs := map[string]bool{}
	for _, run := range rec.Runs {
		dirs[path.Dir(run.Path)] = true
		programs[run.Path] = func(_ context.Context, c env.Command) (
			env.Result, error,
		) {
			return rec.play(fsys, c)
		}
	}
	return simenv.NewExecutor(slices.Sorted(maps.Keys(dirs)), programs)
}

func (rec Recording) play(fsys env.FS, c env.Command) (env.Result,
	error,
) {
	for _, run := range rec.Runs {
		if run.Path != c.Path || !slices.Equal(run.Args, c.Args) {
			continue
		}
		for _, name := range slices.Sorted(maps.Keys(run.Files)) {
			file := env.Abs(c.Dir, filepath.FromSlash(name))
			err := env.WriteAtomic(fsys, file, run.Files[name], 0o644)
			if err != nil {
				return env.Result{}, err
			}
		}
		return env.Result{ExitCode: run.Exit, Stdout: run.Stdout,
			Stderr: run.Stderr}, nil
	}
	return env.Result{}, fmt.Errorf("%s %q is not in the recording",
		path.Base(c.Path), c.Args)
}
