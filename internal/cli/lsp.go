package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/connerohnesorge/gohard/v2/internal/diag"
	"github.com/connerohnesorge/gohard/v2/internal/env"
	"github.com/connerohnesorge/gohard/v2/internal/ide"
	"github.com/connerohnesorge/gohard/v2/internal/jsonrpc2"
	"github.com/connerohnesorge/gohard/v2/internal/repro"
	"github.com/connerohnesorge/gohard/v2/internal/server"
	"github.com/connerohnesorge/gohard/v2/internal/span"
)

func init() { lookup("lsp").Run = runLSP }

// newAnalyzer returns the analyzer of the language server and of every
// `gohard lsp <action>`: the analysis bridge to sema (internal/ide,
// #25, #34), its pure jobs on the env job runner at -p N, wrapped by
// formatting (#32), and the same bridge as the simulator of the code
// lenses and commands (#35, #36) and as the synthesizer (#97). Each session gets a fresh analyzer,
// so its reuse of parse trees and results starts empty (replay runs
// twice).
//
// With useCache the analyses use the on-disk analysis cache of the
// session's project root (#37) and simulation runs read the project's
// files (#18); a replay does neither, since its root is the recorded
// one.
var newAnalyzer = func(inv *Invocation, useCache bool) (server.Analyzer,
	server.Simulator, server.Synthesizer,
) {
	o := ide.Options{ToolVersion: Version, Jobs: inv.Env.Jobs,
		Limit: inv.Jobs, Libraries: libsHost(inv)}
	if useCache {
		o.Cache = inv.cacheOpener()
		o.Files = inv.Env.FS
	}
	an := ide.New(o)
	return server.WithFormatting(an, Version), an, an
}

func serverOptions(inv *Invocation, useCache bool) server.Options {
	an, sim, hw := newAnalyzer(inv, useCache)
	b := inv.build()
	return server.Options{
		Analyzer:    an,
		Simulator:   sim,
		Synthesizer: hw,
		Version:     Version,
		Commit:      b.Commit,
		Go:          b.Go,
	}
}

// runLSP is `gohard lsp` (#25, #26): with no arguments the stdio
// server (optionally recording every session with --record DIR),
// `gohard lsp replay FILE`, or one action `gohard lsp ACTION --at
// PATH:LINE:COL`.
func runLSP(inv *Invocation) Result {
	if len(inv.Args) == 0 {
		return serveLSP(inv)
	}
	if inv.Args[0] == "replay" {
		return replayLSP(inv)
	}
	return lspAction(inv)
}

// serveLSP runs the stdio server. It streams: the server writes to
// stdout as it goes, so the Result carries only the exit code.
func serveLSP(inv *Invocation) Result {
	var rec *recording
	if inv.IsSet("record") {
		rec = &recording{inv: inv, dir: inv.String("record")}
	}
	var record func(server.Arrival) error
	if rec != nil {
		record = rec.record
	}
	code := server.Serve(inv.Ctx, inv.Env, serverOptions(inv, true), inv.Jobs,
		record)
	if rec != nil {
		if rec.close(); rec.err != nil {
			inv.Logf("--record: %s", rec.err)
		}
	}
	return Result{Exit: code}
}

// recording writes one session to DIR/<n>.jsonl (#29): the header,
// then one line per client input as it arrives (server.Arrival.Line),
// which keeps bodies that are not JSON, the core step each input
// reached it at, and every gohard.yaml the server read, so the session
// replays byte for byte. The header hashes the project of the session
// folder (server.SessionFolder): the one the first initialize request
// names or, when it names none, the folder of the first file opened.
// The lines up to the message that settles it wait in memory until it
// arrives or the session ends; each body is scanned once, as it
// arrives (server.FolderScan).
type recording struct {
	inv     *Invocation
	dir     string
	w       io.WriteCloser
	r       *repro.Recorder
	err     error
	pending [][]byte          // lines before the header is written
	folder  server.FolderScan // of their bodies
}

func (r *recording) record(a server.Arrival) error {
	if r.err != nil {
		return r.err
	}
	line := a.Line()
	if line == nil {
		return nil
	}
	if r.r != nil {
		r.err = r.r.Record(line)
		return r.err
	}
	r.pending = append(r.pending, line)
	if r.folder.Add(a.Body) ||
		a.Body == nil && a.Rejected == nil {
		r.err = r.flush()
	}
	return r.err
}

// flush writes the header and the pending lines.
func (r *recording) flush() error {
	if err := r.open(); err != nil {
		return err
	}
	for _, l := range r.pending {
		if err := r.r.Record(l); err != nil {
			return err
		}
	}
	r.pending = nil
	return nil
}

func (r *recording) open() error {
	fsys := r.inv.Env.FS
	wd, err := fsys.Getwd()
	if err != nil {
		return err
	}
	folder := r.folder.Folder(wd)
	h, err := server.SessionHeader(r.inv.Env, folder, Version)
	if err != nil {
		return err
	}
	b := r.inv.build()
	h.Commit, h.Go = b.Commit, b.Go
	if err := fsys.MkdirAll(r.dir, 0o755); err != nil {
		return err
	}
	n, err := repro.NextSession(fsys, r.dir)
	if err != nil {
		return err
	}
	w, err := fsys.Create(repro.SessionName(r.dir, n))
	if err != nil {
		return err
	}
	r.w = w
	r.r, err = repro.NewRecorder(w, h)
	return err
}

func (r *recording) close() {
	if r.r == nil && len(r.pending) > 0 && r.err == nil {
		r.err = r.flush()
	}
	if r.w != nil {
		if err := r.w.Close(); err != nil && r.err == nil {
			r.err = err
		}
	}
}

// replayLSP is `gohard lsp replay FILE`: it replays the session twice
// against the simulated Env and prints the server output; the two runs
// must agree byte for byte (lsp/replay-mismatch otherwise).
func replayLSP(inv *Invocation) Result {
	if len(inv.Args) != 2 {
		return inv.usage("gohard lsp replay needs one session file")
	}
	file := inv.Args[1]
	sess, err := repro.ReadSession(inv.Env.FS, file)
	if err != nil {
		return inv.Fail(repro.Invalid(filepath.ToSlash(file),
			errors.New(errReason(err))))
	}
	name := filepath.ToSlash(file)
	if an, _ := server.SessionAnalyzer(sess); an != "" {
		inv.Logf("note: %s names the test analyzer %s; replaying "+
			"with the built-in analyzer", name, strconv.Quote(an))
	}
	var runs [2]server.Replayed
	for i := range runs {
		runs[i], err = server.Replay(sess, inv.Env.FS,
			serverOptions(inv, false), name)
		if err != nil {
			return inv.Fail(repro.Invalid(name,
				errors.New(errReason(err))))
		}
	}
	r := inv.NewReport()
	r.Diagnostics = runs[0].Diagnostics
	if hasTool(r.Diagnostics) {
		return Result{Report: r}
	}
	for _, d := range r.Diagnostics {
		inv.Logf("%s[%s]: %s", d.Severity, d.Code, d.Message)
	}
	if n := server.Mismatch(runs[0], runs[1]); n > 0 {
		r.Diagnostics = append(r.Diagnostics, diag.New(
			diag.LSPReplayMismatch, strconv.Itoa(n)).At(name, 0, 0))
		return Result{Report: r}
	}
	return Result{Stdout: runs[0].Output}
}

// lspAction is `gohard lsp ACTION --at PATH:LINE:COL [ARG...]` (#26).
// It runs the action through server.RunAction, the server's own code
// path, and prints the LSP result as JSON on stdout. Positions in the
// output are LSP positions (zero-based) in UTF-8 code units. A rename
// writes its edits unless --dry-run; `codeaction ... TITLE` writes the
// edits of the action titled TITLE, creating the files it creates, and
// prints that action (#57).
func lspAction(inv *Invocation) Result {
	name := inv.Args[0]
	if name == "sim" {
		return runLSPSim(inv)
	}
	a, ok := server.LookupAction(name)
	if !ok {
		var names []string
		for _, a := range server.Actions() {
			names = append(names, a.Name)
		}
		names = append(names, "replay")
		slices.Sort(names)
		return inv.usage("unknown action gohard lsp " +
			strconv.Quote(name) + "; expected " +
			strings.Join(names, ", "))
	}
	if !inv.IsSet("at") {
		return inv.usage("gohard lsp " + name + " needs --at " +
			"PATH:LINE:COL")
	}
	file, line, col, ok := parseAt(inv.String("at"))
	if !ok {
		return inv.usage("--at must be PATH:LINE:COL with a line and " +
			"column of at least 1, not " +
			strconv.Quote(inv.String("at")))
	}
	l := inv.LoadConfig()
	if !l.Valid() {
		r := inv.NewReport()
		r.Diagnostics, r.Source = l.Diagnostics, sources(l, nil)
		return Result{Report: r}
	}
	fsys := inv.Env.FS
	wd, err := fsys.Getwd()
	if err != nil {
		return inv.Fail(diag.New(diag.CLIMissingPath, "."))
	}
	path := env.Abs(wd, file)
	text, err := fsys.ReadFile(path)
	if err != nil {
		return inv.Fail(diag.New(diag.CLIMissingPath,
			filepath.ToSlash(file)))
	}
	x := span.NewIndex(text)
	off, _ := x.OffsetOf(line, col)
	p := x.Position(off, span.UTF8)
	resp, err := server.RunAction(inv.Env, serverOptions(inv, true),
		inv.Jobs, wd, a, path, text,
		server.Position{Line: p.Line, Character: p.Col}, inv.Args[1:],
		server.ActionClient{
			NoResourceOperations: inv.Bool("no-resource-operations")})
	switch {
	case errors.Is(err, server.ErrNotProvided):
		return inv.Fail(diag.New(diag.CLINotImplemented, "lsp "+name))
	case err != nil:
		return inv.usage(err.Error())
	case resp.Error != nil &&
		resp.Error.Code == jsonrpc2.CodeRequestFailed:
		// A refused request (a rename of a bundled name, an invalid
		// new name) is a usage error, as the editor shows it.
		return inv.usage("gohard lsp " + name + ": " + resp.Error.Message)
	case resp.Error != nil:
		panic("gohard lsp " + name + ": " + resp.Error.Message)
	}
	// A rename is applied unless --dry-run; a code action when its
	// title is given (#57).
	result, edit := resp.Result, resp.Result
	apply := name == "rename" && !inv.Bool("dry-run")
	if name == "codeaction" && len(inv.Args) == 2 {
		var ok bool
		result, edit, ok = pickAction(resp.Result, inv.Args[1])
		if !ok {
			return inv.usage("gohard lsp codeaction: no action with " +
				"edits is titled " + strconv.Quote(inv.Args[1]))
		}
		apply = true
	}
	if apply {
		if err := applyEdits(fsys, edit); err != nil {
			return inv.Fail(diag.New(diag.CLIOutputFailed, file,
				errReason(err)))
		}
	}
	return Result{Stdout: append(compactJSON(result), '\n')}
}

// pickAction returns the code action titled title that has edits, and
// its WorkspaceEdit, from the actions of a codeAction response.
func pickAction(result json.RawMessage, title string,
) (action, edit json.RawMessage, ok bool) {
	var as []json.RawMessage
	_ = json.Unmarshal(result, &as)
	for _, a := range as {
		var v struct {
			Title string          `json:"title"`
			Edit  json.RawMessage `json:"edit"`
		}
		if json.Unmarshal(a, &v) == nil && v.Title == title &&
			v.Edit != nil {
			return a, v.Edit, true
		}
	}
	return nil, nil, false
}

// parseAt splits PATH:LINE:COL from the right, so a path may hold ':'.
func parseAt(s string) (path string, line, col int, ok bool) {
	rest, c, ok1 := cutLast(s)
	path, l, ok2 := cutLast(rest)
	line, err1 := strconv.Atoi(l)
	col, err2 := strconv.Atoi(c)
	if !ok1 || !ok2 || err1 != nil || err2 != nil || path == "" ||
		line < 1 || col < 1 {
		return "", 0, 0, false
	}
	return path, line, col, true
}

func cutLast(s string) (string, string, bool) {
	before, after, ok := strings.CutLast(s, ":")
	if !ok {
		return "", "", false
	}
	return before, after, true
}

func compactJSON(b []byte) []byte {
	var out bytes.Buffer
	if json.Compact(&out, b) != nil || out.Len() == 0 {
		return []byte("null")
	}
	return out.Bytes()
}

// textEdit is an LSP TextEdit in UTF-8 positions.
type textEdit struct {
	Range   server.Range `json:"range"`
	NewText string       `json:"newText"`
}

// applyEdits writes a WorkspaceEdit (UTF-8 positions) to the files,
// each through a temp file and a rename: the changes of a rename
// ({"changes":{uri:[...]}}), or the documentChanges of a code action,
// whose CreateFile operations create files that must not exist yet
// (#57).
func applyEdits(fsys env.FS, result json.RawMessage) error {
	var we struct {
		Changes         map[string][]textEdit `json:"changes"`
		DocumentChanges []struct {
			Kind         string `json:"kind"`
			URI          string `json:"uri"`
			TextDocument struct {
				URI string `json:"uri"`
			} `json:"textDocument"`
			Edits []textEdit `json:"edits"`
		} `json:"documentChanges"`
	}
	if err := json.Unmarshal(result, &we); err != nil {
		return err
	}
	for _, uri := range slices.Sorted(maps.Keys(we.Changes)) {
		if err := applyFileEdits(fsys, uri, we.Changes[uri],
			false); err != nil {
			return err
		}
	}
	created := map[string]bool{}
	for _, c := range we.DocumentChanges {
		switch {
		case c.Kind == "create":
			created[c.URI] = true
		case c.Kind == "":
			uri := c.TextDocument.URI
			if err := applyFileEdits(fsys, uri, c.Edits,
				created[uri]); err != nil {
				return err
			}
			created[uri] = false
		default:
			return errors.New("unexpected resource operation " + c.Kind)
		}
	}
	return nil
}

// applyFileEdits applies edits to the file uri; with create the file
// starts empty and must not exist.
func applyFileEdits(fsys env.FS, uri string, edits []textEdit,
	create bool,
) error {
	path, ok := server.URIToPath(uri)
	if !ok {
		return nil
	}
	var text []byte
	if create {
		if _, err := fsys.Lstat(path); err == nil {
			return fs.ErrExist
		}
	} else {
		var err error
		if text, err = fsys.ReadFile(path); err != nil {
			return err
		}
	}
	x := span.NewIndex(text)
	type sp struct {
		a, b int
		s    string
	}
	var ss []sp
	for _, e := range edits {
		a, _ := x.Offset(span.Position{Line: e.Range.Start.Line,
			Col: e.Range.Start.Character}, span.UTF8)
		b, _ := x.Offset(span.Position{Line: e.Range.End.Line,
			Col: e.Range.End.Character}, span.UTF8)
		ss = append(ss, sp{a, max(a, b), e.NewText})
	}
	slices.SortStableFunc(ss, func(p, q sp) int { return q.a - p.a })
	for _, e := range ss {
		text = slices.Concat(text[:e.a], []byte(e.s), text[e.b:])
	}
	return env.WriteAtomic(fsys, path, text, 0)
}
