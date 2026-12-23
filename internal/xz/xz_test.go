package xz

import (
	"bytes"
	"encoding/base64"
	"errors"
	"strings"
	"testing"
)

// samples are one text compressed by liblzma 5 (Python's lzma module)
// with each check type and with other literal and position bits.
var samples = map[string]string{
	"crc64": "" +
		"/Td6WFoAAATm1rRGAgAhARYAAAB0L+Wj4AVzAR1dADKbiu815Lpsds4n0cOuGvnJ" +
		"K5KjmB6XOoHbnk19i0ZQS6pcCE8HJBgFFAplYHZddZMsQIqW2HCcP0ZcP9UPushF" +
		"/ovFkJAYp9oLdCKs7XSTAce1hppPfhuibyweRj23Mkg9jqkMB18/xqJ+efqRYg9h" +
		"VGSL5DE7M+xo4YngDc5m9BjWUwHJcaJqXQokcxB0uZ6B27f+yeZs3eE45dsEIt2/" +
		"Km4pVF6/mLMiq7PtkC0E9xG6wvHXObglylChQjRKm+vqSLcRItZJS7bwCfNzojN1" +
		"1O0vEq3+JirdqKnvl0kMc+9uXhKI9B9wIK8g9CIQO+9pGlyiB9MTj8SdOEMKNoYZ" +
		"xI2TMF6+ZOCp66nb/76HVS6q57i2pgOXPL0eSgAAAADAz2yYchjDxAABuQL0CgAA" +
		"JsHDgLHEZ/sCAAAAAARZWg==",
	"sha256": "" +
		"/Td6WFoAAArh+wyhAgAhARYAAAB0L+Wj4AVzAR1dADKbiu815Lpsds4n0cOuGvnJ" +
		"K5KjmB6XOoHbnk19i0ZQS6pcCE8HJBgFFAplYHZddZMsQIqW2HCcP0ZcP9UPushF" +
		"/ovFkJAYp9oLdCKs7XSTAce1hppPfhuibyweRj23Mkg9jqkMB18/xqJ+efqRYg9h" +
		"VGSL5DE7M+xo4YngDc5m9BjWUwHJcaJqXQokcxB0uZ6B27f+yeZs3eE45dsEIt2/" +
		"Km4pVF6/mLMiq7PtkC0E9xG6wvHXObglylChQjRKm+vqSLcRItZJS7bwCfNzojN1" +
		"1O0vEq3+JirdqKnvl0kMc+9uXhKI9B9wIK8g9CIQO+9pGlyiB9MTj8SdOEMKNoYZ" +
		"xI2TMF6+ZOCp66nb/76HVS6q57i2pgOXPL0eSgAAAAAl1gbRii4s/LGLu+ItoIUh" +
		"0V+iI7EymJ8nFle6q+6DZAAB0QL0CgAAEUxkZLbp3xwCAAAAAApZWg==",
	"crc32": "" +
		"/Td6WFoAAAFpIt42AgAhARYAAAB0L+Wj4AVzAR1dADKbiu815Lpsds4n0cOuGvnJ" +
		"K5KjmB6XOoHbnk19i0ZQS6pcCE8HJBgFFAplYHZddZMsQIqW2HCcP0ZcP9UPushF" +
		"/ovFkJAYp9oLdCKs7XSTAce1hppPfhuibyweRj23Mkg9jqkMB18/xqJ+efqRYg9h" +
		"VGSL5DE7M+xo4YngDc5m9BjWUwHJcaJqXQokcxB0uZ6B27f+yeZs3eE45dsEIt2/" +
		"Km4pVF6/mLMiq7PtkC0E9xG6wvHXObglylChQjRKm+vqSLcRItZJS7bwCfNzojN1" +
		"1O0vEq3+JirdqKnvl0kMc+9uXhKI9B9wIK8g9CIQO+9pGlyiB9MTj8SdOEMKNoYZ" +
		"xI2TMF6+ZOCp66nb/76HVS6q57i2pgOXPL0eSgAAAABA5T/YAAG1AvQKAABdAQH3" +
		"PjANiwIAAAAAAVla",
	"none": "" +
		"/Td6WFoAAAD/EtlBAgAhARYAAAB0L+Wj4AVzAR1dADKbiu815Lpsds4n0cOuGvnJ" +
		"K5KjmB6XOoHbnk19i0ZQS6pcCE8HJBgFFAplYHZddZMsQIqW2HCcP0ZcP9UPushF" +
		"/ovFkJAYp9oLdCKs7XSTAce1hppPfhuibyweRj23Mkg9jqkMB18/xqJ+efqRYg9h" +
		"VGSL5DE7M+xo4YngDc5m9BjWUwHJcaJqXQokcxB0uZ6B27f+yeZs3eE45dsEIt2/" +
		"Km4pVF6/mLMiq7PtkC0E9xG6wvHXObglylChQjRKm+vqSLcRItZJS7bwCfNzojN1" +
		"1O0vEq3+JirdqKnvl0kMc+9uXhKI9B9wIK8g9CIQO+9pGlyiB9MTj8SdOEMKNoYZ" +
		"xI2TMF6+ZOCp66nb/76HVS6q57i2pgOXPL0eSgAAAAAAAbEC9AoAAEtDkGyoAAr8" +
		"AgAAAAAAWVo=",
	"lp": "" +
		"/Td6WFoAAATm1rRGAgAhARYAAAB0L+Wj4AVzATwSADKcZ+dbJa1cnMt9P3uXtW3+" +
		"vCteXJpaScL6CALZir08LQZvx3H32NErLRY/t/2NHlAnQlUUgYxxySD0/5KwnWYu" +
		"fjVGYEy4uw8GcNVkNN0w4eeRzWqJpH8xTG4CXr+Zgalc6aROpthgkL/T/CrTeBUW" +
		"URmpmS9QAEHYcCIZUranUxYqJ2Aajmp4/i77WZaivaBbTL+WBlrbRN7InuvblKO5" +
		"XN9+f/4j6I6KUUV0jjmhUmvgZdRJvAAgkjHnv7UR6J8yyVlNqYMqESity+HGvfqb" +
		"I6KV3dodd1O/c4iH7ujRqkuUjhsBco7wTyCZRg9o3Ibnj8+IAfcEuLyl5+nWhsyI" +
		"lOfuN5wYrSKBplyQ/Ty96Co8YZpYoX4FEDJ3oib3ZkYFNwUuECwS/e3ZW9snAFfN" +
		"2Bjxbe007EQs9YIAwM9smHIYw8QAAdgC9AoAANkda0OxxGf7AgAAAAAEWVo=",
}

// delta is a stream with a filter GoHard does not read.
var delta = "" +
	"/Td6WFoAAATm1rRGAgEDAQAhARZ5IMTu4AVzAEddADKCPM8nUATkTJLBzgMINrXr" +
	"4XRZvNLlhZDPjFfv2nWttzILcb42f/1XinS4BbWIzCMir1d9wp7dCwm1fnHA8Cl3" +
	"Zr4RmysAAADAz2yYchjDxAABY/QKAAAA0L88n7HEZ/sCAAAAAARZWg=="

func sample(t testing.TB, s string) []byte {
	t.Helper()

	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func want() []byte {
	b := []byte(strings.Repeat("entity top is port (clk : in "+
		"std_logic); end entity top;\n", 20))
	for i := range 256 {
		b = append(b, byte(i))
	}
	return b
}

func TestDecode(t *testing.T) {
	for name, s := range samples {
		got, err := Decode(sample(t, s), 1<<20)
		if err != nil || !bytes.Equal(got, want()) {
			t.Errorf("%s: %d bytes, %v", name, len(got), err)
		}
	}
	// Two streams with padding between them are one file.
	a := sample(t, samples["crc64"])
	two := append(append(bytes.Clone(a), 0, 0, 0, 0), a...)
	got, err := Decode(two, 1<<20)
	if err != nil || len(got) != 2*len(want()) {
		t.Errorf("two streams: %d bytes, %v", len(got), err)
	}
}

func TestDecodeErrors(t *testing.T) {
	a := sample(t, samples["crc64"])
	if _, err := Decode(a, len(want())-1); !errors.Is(err,
		ErrTooLarge) {
		t.Errorf("over the limit: %v", err)
	}
	if _, err := Decode(sample(t, delta), 1<<20); !errors.Is(err,
		ErrUnsupported) {
		t.Errorf("delta filter: %v", err)
	}
	for n := range a {
		if _, err := Decode(a[:n], 1<<20); err == nil {
			t.Errorf("cut to %d bytes: no error", n)
		}
	}
	for i := range a {
		bad := bytes.Clone(a)
		bad[i] ^= 0x10
		if out, err := Decode(bad, 1<<20); err == nil &&
			!bytes.Equal(out, want()) {
			t.Errorf("byte %d changed: wrong output, no error", i)
		}
	}
}

// FuzzDecode: Decode never panics and never passes its limit.
func FuzzDecode(f *testing.F) {
	for _, s := range samples {
		f.Add(sample(f, s))
	}
	f.Fuzz(func(t *testing.T, src []byte) {
		out, err := Decode(src, 1<<16)
		if err == nil && len(out) > 1<<16 {
			t.Fatalf("%d bytes", len(out))
		}
	})
}
