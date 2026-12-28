package realenv_test

import (
	"bufio"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/connerohnesorge/gohard/v3/internal/env"
	"github.com/connerohnesorge/gohard/v3/internal/env/realenv"
)

// TestLock: runs share a lock, one that wants it alone does not get it
// meanwhile, and the lock of a killed process is gone.
func TestLock(t *testing.T) {
	const holder = "GOHARD_TEST_LOCK"
	l, ok := realenv.New(realenv.Options{}).FS.(env.Locker)
	if !ok {
		t.Fatal("no locks")
	}
	if name := os.Getenv(holder); name != "" {
		if _, err := l.Lock(name, true); err != nil {
			t.Fatal(err)
		}
		_, _ = os.Stdout.WriteString("locked\n")
		_, _ = io.ReadAll(os.Stdin) // until it is killed
		return
	}
	name := filepath.Join(t.TempDir(), "lock")
	lock := func(shared bool) io.Closer {
		t.Helper()
		x, err := l.Lock(name, shared)
		if errors.Is(err, errors.ErrUnsupported) {
			t.Skip(err)
		}
		if err != nil {
			t.Fatal(err)
		}
		return x
	}
	locked := func() {
		t.Helper()
		if _, err := l.Lock(name, false); !errors.Is(err,
			env.ErrLocked) {
			t.Fatalf("locked: %v", err)
		}
	}
	if err := lock(false).Close(); err != nil {
		t.Fatal(err)
	}
	a, b := lock(true), lock(true)
	locked()
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	locked()
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "-test.run=^TestLock$")
	cmd.Env = append(os.Environ(), holder+"="+name)
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if s, err := bufio.NewReader(out).ReadString('\n'); s != "locked\n" {
		t.Errorf("%q, %v", s, err)
	}
	locked()
	if err := cmd.Process.Kill(); err != nil {
		t.Error(err)
	}
	_ = cmd.Wait()
	_ = in.Close()
	if err := lock(false).Close(); err != nil {
		t.Fatal(err)
	}
}
