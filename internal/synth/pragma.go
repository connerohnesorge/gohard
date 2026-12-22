package synth

import (
	"bytes"
	"slices"
	"strings"
)

// Strip returns the source text without the regions that a comment
// switches off for synthesis: from "-- pragma translate_off" (or
// "synopsys" or "synthesis" for "pragma", "synthesis_off" for
// "translate_off", a space for the underscore) or "-- rtl_synthesis
// off" to the matching "on". The regions become spaces, so that every
// position stays the same. It returns text itself if there is none. An
// off without an on reaches to the end of the file.
func Strip(text []byte) []byte {
	out := text
	off := -1
	blank := func(from, to int) {
		if &out[0] == &text[0] {
			out = slices.Clone(text)
		}
		for i := from; i < to; i++ {
			if out[i] != '\n' && out[i] != '\r' {
				out[i] = ' '
			}
		}
	}
	for i := 0; i < len(text); {
		switch c := text[i]; {
		case c == '-' && bytes.HasPrefix(text[i:], []byte("--")):
			end := len(text)
			if n := bytes.IndexByte(text[i:], '\n'); n >= 0 {
				end = i + n
			}
			switch on, ok := pragma(string(text[i+2 : end])); {
			case ok && !on && off < 0:
				off = end
			case ok && on && off >= 0:
				blank(off, i)
				off = -1
			}
			i = end
		case off >= 0:
			i++ // the text need not even be VHDL
		case c == '/' && bytes.HasPrefix(text[i:], []byte("/*")):
			n := bytes.Index(text[i+2:], []byte("*/"))
			if n < 0 {
				return out
			}
			i += n + 4
		case c == '\'' && i+2 < len(text) && text[i+2] == '\'':
			i += 3
		case c == '"' || c == '\\':
			i++
			for i < len(text) && text[i] != c && text[i] != '\n' {
				i++
			}
			i++
		default:
			i++
		}
	}
	if off >= 0 {
		blank(off, len(text))
	}
	return out
}

// pragma reads the text of a comment as a switch.
func pragma(s string) (on, ok bool) {
	s = strings.ToLower(s)
	w := strings.FieldsFunc(s, func(r rune) bool {
		return r == ' ' || r == '\t' || r == '\r' || r == '_'
	})
	if len(w) < 3 {
		return false, false
	}
	switch w[0] {
	case "rtl":
		if !strings.Contains(s, "rtl_synthesis") ||
			w[1] != "synthesis" {
			return false, false
		}
	case "pragma", "synopsys", "synthesis":
		if w[1] != "synthesis" && w[1] != "translate" {
			return false, false
		}
	default:
		return false, false
	}
	return w[2] == "on", w[2] == "on" || w[2] == "off"
}
