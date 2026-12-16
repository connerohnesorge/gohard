package realenv

import (
	"os"
	"runtime"
	"testing"
)

// TestStdinPipeReady: Ready reports bytes waiting in a stdin pipe (#125).
func TestStdinPipeReady(t *testing.T) {
	if runtime.GOOS == "windows" {
		// PeekNamedPipe waits behind a pending ReadFile on the same
		// synchronous pipe, so Windows reports nothing waiting.
		t.Skip("no bytes-waiting check on Windows")
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	in := readyFile{r}
	if in.Ready() {
		t.Fatal("empty pipe is ready")
	}
	if _, err := w.Write([]byte("x")); err != nil {
		t.Fatal(err)
	}
	if !in.Ready() {
		t.Fatal("pipe with a byte waiting is not ready")
	}
}
