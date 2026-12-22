package server_test

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/cli"
	"github.com/connerohnesorge/gohard/v2/internal/env/simenv"
	"github.com/connerohnesorge/gohard/v2/internal/ide"
	"github.com/connerohnesorge/gohard/v2/internal/jsonrpc2"
	"github.com/connerohnesorge/gohard/v2/internal/repro"
	"github.com/connerohnesorge/gohard/v2/internal/server"
)

// TestServeRecordsDiskChanges: a session in which a file changes on
// disk (reported by workspace/didChangeWatchedFiles) replays byte for
// byte (#29): the reread is in the recording, so the replay needs
// neither the file as it was at the start nor as it was left.
func TestServeRecordsDiskChanges(t *testing.T) {
	t.Run("vhdl", func(t *testing.T) {
		testDiskChange(t, map[string][]byte{
			"/work/a.vhd": []byte("package p is\nend package;\n"),
			"/work/b.vhd": []byte("use work.p.all;\nentity b is end;\n" +
				"architecture a of b is\n  constant C : integer := K;\n" +
				"begin\nend;\n")},
			"/work/a.vhd", []byte("package p is\n  constant K : integer "+
				":= 1;\nend package;\n"), "/work/b.vhd",
			"sema/undefined")
	})
	// A constraint file a target names (#82).
	t.Run("constraint", func(t *testing.T) {
		testDiskChange(t, map[string][]byte{
			"/work/gohard.yaml": []byte("targets:\n  t: {top: b, part: " +
				"iCE40UP5K-SG48, constraints: [pins/b.pcf]}\n"),
			"/work/pins/b.pcf": []byte("set_io x 11\n"),
			"/work/b.vhd":      []byte("entity b is port (y : in bit); end;\n"),
		}, "/work/pins/b.pcf", []byte("set_io y 11\n"), "/work/b.vhd",
			"constraint/unconstrained-port")
	})
	// The record of a new build (#87).
	t.Run("implementation", func(t *testing.T) {
		record := func(slack string) []byte {
			return []byte(`{"schema":1,"target":"t","inputs":[],` +
				`"clocks":[{"net":"c"}],"critical_paths":[{"clock":"c",` +
				`"slack_ns":` + slack + `,"hops":[{"spans":[{"path":` +
				`"b.vhd","line":1,"column":8}]}]}]}`)
		}
		testDiskChange(t, map[string][]byte{
			"/work/b.vhd":                      []byte("entity b is end;\n"),
			"/work/.gohard/impl/t/record.json": record("-1"),
		}, "/work/.gohard/impl/t/record.json", record("1"),
			"/work/b.vhd", "impl/timing-failed")
	})
}

// testDiskChange runs a session over files in which path becomes
// fixed, which clears the one diagnostic code of the file cleared.
func testDiskChange(t *testing.T, files map[string][]byte, path string,
	fixed []byte, cleared, code string,
) {
	t.Helper()

	msgs := []string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":` +
			`{"rootUri":"file:///work","capabilities":{}}}`,
		`{"jsonrpc":"2.0","method":"initialized","params":{}}`,
		`{"jsonrpc":"2.0","method":"workspace/didChangeWatchedFiles",` +
			`"params":{"changes":[{"uri":"file://` + path + `",` +
			`"type":2}]}}`,
		`{"jsonrpc":"2.0","id":2,"method":"shutdown"}`,
		`{"jsonrpc":"2.0","method":"exit"}`,
	}
	parts := make([][]byte, 3)
	for i, m := range msgs {
		k := []int{0, 0, 1, 2, 2}[i]
		parts[k] = jsonrpc2.AppendFrame(parts[k], []byte(m))
	}
	sim := simenv.New(simenv.Options{Dir: workDir, Files: files})
	e := sim.Env()
	h, err := server.SessionHeader(e, workDir, cli.Version)
	if err != nil {
		t.Fatal(err)
	}
	opts := server.Options{Version: cli.Version,
		Analyzer: ide.New(ide.Options{ToolVersion: cli.Version,
			Jobs: e.Jobs, Limit: 1})}
	gates := []chan struct{}{make(chan struct{}), make(chan struct{})}
	out := &gatedWriter{gates: gates, trigger: []byte(
		`"uri":"file://` + cleared + `","diagnostics"`)}
	e.Transport.Stdin = &stagedReader{parts: parts, gates: gates,
		before: map[int]func(){1: func() {
			if err := sim.FS.WriteFile(path, fixed, 0o644); err != nil {
				panic(err)
			}
		}}}
	e.Transport.Stdout = out
	var lines []json.RawMessage
	exit := server.Serve(context.Background(), e, opts, 1,
		func(a server.Arrival) error {
			if l := a.Line(); l != nil {
				lines = append(lines, l)
			}
			return nil
		})
	live := out.buf.Bytes()
	if exit != 0 {
		t.Fatalf("exit %d", exit)
	}
	if n := bytes.Count(live, []byte(code)); n != 1 {
		t.Fatalf("live: %d %s, want 1 (before the "+
			"change only):\n%s", n, code, live)
	}
	if !bytes.Contains(live, []byte(`"uri":"file://`+cleared+`",`+
		`"diagnostics":[]`)) {
		t.Fatalf("live: the reread did not clear %s:\n%s", cleared, live)
	}
	sess := repro.Session{Header: h, Messages: lines}
	replay := func(s repro.Session) server.Replayed {
		t.Helper()
		got, err := server.Replay(s, simenv.New(simenv.Options{
			Dir: "/elsewhere", Files: files}).Env().FS, opts, "live")
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	got := replay(sess)
	if len(got.Diagnostics) > 0 {
		t.Fatal(got.Diagnostics)
	}
	if !bytes.Equal(live, got.Output) {
		t.Fatalf("live output differs from its replay:\n%s\n---\n%s",
			live, got.Output)
	}
	var stripped []json.RawMessage
	for _, l := range lines {
		if !bytes.HasPrefix(l, []byte(`{"$gohard":"workspace"`)) {
			stripped = append(stripped, l)
		}
	}
	if len(stripped) == len(lines) {
		t.Fatal("no workspace reread was recorded")
	}
	sess.Messages = stripped
	if got := replay(sess); bytes.Equal(live, got.Output) {
		t.Fatal("a replay without the recorded reread matched")
	}
}
