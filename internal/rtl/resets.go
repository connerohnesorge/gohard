package rtl

import "strings"

// NamesReset reports whether a name says that a signal is a reset: it
// has rst or reset in it. The words that end in rst are no resets.
func NamesReset(name string) bool {
	n := strings.ToLower(name)
	if strings.Contains(n, "reset") {
		return true
	}
	for {
		before, after, ok := strings.Cut(n, "rst")
		if !ok {
			return false
		}
		word := false
		for _, w := range []string{"fi", "bu", "wo", "thi"} {
			word = word || strings.HasSuffix(before, w)
		}
		if !word {
			return true
		}
		n = after
	}
}
