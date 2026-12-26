package env_test

import (
	"errors"
	"testing"

	"github.com/connerohnesorge/gohard/v3/internal/env"
)

func TestLoopback(t *testing.T) {
	for in, want := range map[string]string{
		"127.0.0.1:54321":       "127.0.0.1:54321",
		"localhost:1":           "127.0.0.1:1",
		"127.9.9.9:80":          "127.9.9.9:80",
		"[::1]:80":              "[::1]:80",
		"[::ffff:127.0.0.1]:80": "[::ffff:127.0.0.1]:80",
	} {
		if got, err := env.Loopback(in); got != want || err != nil {
			t.Errorf("Loopback(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"192.168.0.1:80", "0.0.0.0:80",
		"[::]:80", "8.8.8.8:53", "[::ffff:8.8.8.8]:53"} {
		if _, err := env.Loopback(in); !errors.Is(err,
			env.ErrNotLoopback) {
			t.Errorf("Loopback(%q): %v, want ErrNotLoopback", in, err)
		}
	}
	for _, in := range []string{"", "127.0.0.1", "127.0.0.1:0", ":80",
		"127.0.0.1:99999", "localhost", "localhost.evil.com:80",
		"example.com:80", "127.1:80"} {
		if got, err := env.Loopback(in); err == nil {
			t.Errorf("Loopback(%q) = %q, want an error", in, got)
		}
	}
}
