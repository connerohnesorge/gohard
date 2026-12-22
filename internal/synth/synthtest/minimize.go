package synthtest

import (
	"regexp"
	"slices"
	"strings"
)

// Minimize returns a shorter design than text that still fails. fails
// must be true for text; it is called at most budget times, with texts
// that may not be VHDL at all. The result depends on nothing else.
//
// It takes away whole blocks (a process, an if, a declaration of several
// lines), then what is around their contents, then single lines, and
// then makes expressions simpler, until nothing helps.
func Minimize(text string, budget int, fails func(string) bool) string {
	try := func(s string) bool {
		if budget <= 0 || len(s) >= len(text) {
			return false
		}
		budget--
		if !fails(s) {
			return false
		}
		text = s
		return true
	}
	for before := ""; before != text && budget > 0; {
		before = text
		for shrinkLines(text, try) {
		}
		for shrinkTokens(text, try) {
		}
	}
	return text
}

var (
	// opens is a line that starts a block which a line "end" ends.
	opens = regexp.MustCompile(`^\s*(\w+\s*:\s*)?` +
		`(process|if|case|for|function|entity|architecture|type \w+ is ` +
		`record|component|block)\b`)
	ends     = regexp.MustCompile(`^\s*end\b`)
	oneLiner = regexp.MustCompile(`^\s*\w+\s*:\s*entity\b|;\s*$`)
)

// blockEnd returns the line that ends the block line i starts, or -1.
func blockEnd(lines []string, i int) int {
	if !opens.MatchString(lines[i]) || oneLiner.MatchString(lines[i]) {
		return -1
	}
	depth := 0
	for j := i; j < len(lines); j++ {
		switch {
		case ends.MatchString(lines[j]):
			depth--
		case opens.MatchString(lines[j]) &&
			!oneLiner.MatchString(lines[j]):
			depth++
		}
		if depth == 0 {
			return j
		}
	}
	return -1
}

// shrinkLines takes lines away, from the last to the first: what uses a
// name comes after its declaration. It reports whether any went.
func shrinkLines(text string, try func(string) bool) bool {
	lines := strings.Split(text, "\n")
	without := func(from, to int) []string {
		return slices.Concat(lines[:from], lines[to:])
	}
	test := func(next []string) bool {
		if !try(strings.Join(next, "\n")) {
			return false
		}
		lines = next
		return true
	}
	cut := false
	for size := len(lines) / 2; size > 1; size /= 2 {
		for i := len(lines) - size; i >= 0; i -= size {
			i = min(i, len(lines)-size)
			if i >= 0 && test(without(i, i+size)) {
				cut = true
			}
		}
	}
	for i := range slices.Backward(lines) {
		if i >= len(lines) {
			continue
		}
		if j := blockEnd(lines, i); j > i {
			if test(without(i, j+1)) {
				cut = true
				continue
			}
			if test(slices.Concat(lines[:i], lines[i+1:j],
				lines[j+1:])) {
				cut = true
				continue
			}
		}
		// A statement or a port may go on over a few lines.
		for n := 1; n <= 5 && i+n <= len(lines); n++ {
			if test(without(i, i+n)) {
				cut = true
				break
			}
		}
	}
	return cut
}

// closing returns the index of the parenthesis that closes the one at i,
// or -1.
func closing(s string, i int) int {
	depth := 0
	for j := i; j < len(s); j++ {
		switch s[j] {
		case '(':
			depth++
		case ')':
			if depth--; depth == 0 {
				return j
			}
		case ';', '\n':
			return -1
		}
	}
	return -1
}

func isName(c byte) bool {
	return c == '_' || c == '.' || c == '\'' || c >= '0' && c <= '9' ||
		c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

var infix = regexp.MustCompile(` (\+|-|\*|/|and|or|xor|xnor|nand|mod|` +
	`rem|&|=|/=|<|<=|>|>=) |, | when | else `)

// shrinkTokens replaces a call or a parenthesis by one of its parts.
func shrinkTokens(text string, try func(string) bool) bool {
	cut := false
	for i := 0; i < len(text); i++ {
		if text[i] != '(' {
			continue
		}
		j := closing(text, i)
		if j < 0 {
			continue
		}
		from := i
		for from > 0 && isName(text[from-1]) {
			from--
		}
		in := text[i+1 : j]
		var parts []string
		at, depth := 0, 0
		cuts := infix.FindAllStringIndex(in, -1)
		for k := range len(in) {
			switch in[k] {
			case '(':
				depth++
			case ')':
				depth--
			}
			if depth == 0 && len(cuts) > 0 {
				for len(cuts) > 0 && cuts[0][0] < k {
					cuts = cuts[1:]
				}
				if len(cuts) > 0 && cuts[0][0] == k {
					parts = append(parts, in[at:k])
					at = cuts[0][1]
				}
			}
		}
		parts = append(parts, in[at:])
		for _, p := range parts {
			next := text[:from] + p + text[j+1:]
			if try(next) {
				text, cut = next, true
				i = max(from-1, 0)
				break
			}
		}
	}
	return cut
}
