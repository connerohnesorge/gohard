package synth

import (
	"bytes"
	"testing"
)

func TestStrip(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"a", "a"}, {"", ""},
		{"a -- pragma translate_off\nb\n-- pragma translate_on\nc",
			"a -- pragma translate_off\n \n-- pragma translate_on\nc"},
		{"-- RTL_SYNTHESIS OFF\nb; \"--\n-- rtl_synthesis on\nc",
			"-- RTL_SYNTHESIS OFF\n      \n-- rtl_synthesis on\nc"},
		{"--synopsys synthesis off\r\nb", "--synopsys synthesis off\r\n "},
		{"-- synthesis translate_off\nb\n-- synthesis translate_off\nc\n" +
			"-- synthesis translate_on d\ne",
			"-- synthesis translate_off\n \n" +
				"                          \n \n" +
				"-- synthesis translate_on d\ne"},
		// Not a switch: in a string or block comment, or other words.
		{"\"-- pragma translate_off\"\nb", "\"-- pragma translate_off\"\nb"},
		{"/* -- pragma translate_off */\nb",
			"/* -- pragma translate_off */\nb"},
		{"'\"' -- pragma translate_off\nb", "'\"' -- pragma translate_off\n "},
		{"-- rtl synthesis off\nb", "-- rtl synthesis off\nb"},
		{"-- turn synthesis off\nb", "-- turn synthesis off\nb"},
		{"-- pragma translate_on\nb", "-- pragma translate_on\nb"},
		{"-- pragma translate\nb", "-- pragma translate\nb"},
	} {
		if got := string(Strip([]byte(c.in))); got != c.want {
			t.Errorf("%q:\n got %q\nwant %q", c.in, got, c.want)
		}
	}
}

func FuzzStrip(f *testing.F) {
	f.Add([]byte("a -- pragma translate_off\nb\n-- pragma translate_on\n"))
	f.Fuzz(func(t *testing.T, in []byte) {
		out := Strip(in)
		if len(out) != len(in) {
			t.Fatal("the positions changed")
		}
		for i := range out {
			if out[i] != in[i] && (out[i] != ' ' || in[i] == '\n') {
				t.Fatalf("byte %d changed", i)
			}
		}
		if !bytes.Equal(Strip(out), out) {
			t.Fatal("not idempotent")
		}
	})
}
