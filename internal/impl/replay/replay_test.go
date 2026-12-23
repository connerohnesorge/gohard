package replay

import (
	"bytes"
	"context"
	"testing"

	"github.com/connerohnesorge/gohard/v3/internal/env"
	"github.com/connerohnesorge/gohard/v3/internal/env/simenv"
)

func TestRecordAndReplay(t *testing.T) {
	bin := []byte{0xff, 0, 1}
	tools := simenv.New(simenv.Options{Dir: "/w"}).Env()
	tools.Executor = simenv.NewExecutor([]string{"/bin"},
		map[string]simenv.Program{"/bin/pack": func(_ context.Context,
			c env.Command,
		) (env.Result, error) {
			if c.Dir == "" {
				return env.Result{Stdout: []byte("v1")}, nil
			}
			if err := tools.FS.WriteFile(c.Dir+"/out/a.bin", bin,
				0o644); err != nil {
				return env.Result{}, err
			}
			return env.Result{ExitCode: 3, Stderr: []byte("time 5")},
				nil
		}})
	if err := tools.FS.MkdirAll("/w/out", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := tools.FS.WriteFile("/w/out/old", nil, 0o644); err != nil {
		t.Fatal(err)
	}
	r := &Recorder{Executor: tools.Executor, FS: tools.FS, Out: "out",
		CleanOutput: func(b []byte) []byte {
			return bytes.ReplaceAll(b, []byte("5"), []byte("*"))
		}}
	p, err := r.LookPath("pack")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	cmds := []env.Command{{Path: p, Args: []string{"-V"}},
		{Path: p, Args: []string{"x"}, Dir: "/w"}}
	for _, c := range cmds {
		if _, err := r.Run(ctx, c); err != nil {
			t.Fatal(err)
		}
	}
	enc, err := r.Recording().Encode()
	if err != nil {
		t.Fatal(err)
	}
	if again, _ := r.Recording().Encode(); !bytes.Equal(enc, again) {
		t.Error("Encode is not deterministic")
	}
	rec, err := Decode(enc)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(rec.Runs[1].Files); n != 1 {
		t.Errorf("%d files recorded, want the one written", n)
	}

	e := simenv.New(simenv.Options{Dir: "/other"}).Env()
	if err := e.FS.MkdirAll("/other/out", 0o755); err != nil {
		t.Fatal(err)
	}
	x := rec.Executor(e.FS)
	if q, err := x.LookPath("pack"); err != nil || q != p {
		t.Fatalf("LookPath = %s, %v", q, err)
	}
	if res, err := x.Run(ctx, cmds[0]); err != nil ||
		string(res.Stdout) != "v1" {
		t.Errorf("version run: %+v, %v", res, err)
	}
	cmds[1].Dir = "/other"
	res, err := x.Run(ctx, cmds[1])
	if err != nil || res.ExitCode != 3 ||
		string(res.Stderr) != "time *" {
		t.Errorf("run: %+v, %v", res, err)
	}
	if b, _ := e.FS.ReadFile("/other/out/a.bin"); !bytes.Equal(b, bin) {
		t.Errorf("replayed file %v", b)
	}
	if _, err := x.Run(ctx, env.Command{Path: p,
		Args: []string{"y"}}); err == nil {
		t.Error("a run that was not recorded succeeded")
	}
	for _, bad := range [][]byte{nil, []byte("x"), enc[:len(enc)/2]} {
		if _, err := Decode(bad); err == nil {
			t.Errorf("Decode accepted %d bytes", len(bad))
		}
	}
}
