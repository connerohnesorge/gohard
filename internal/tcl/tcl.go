// Package tcl splits Tcl source into commands and words for the files
// GoHard reads but never runs: ModelSim .do scripts, Quartus .qsf files
// and OSVVM .pro scripts (internal/importer), and SDC, XDC and PDC
// constraints (internal/constraint).
//
// It follows the Tcl word rules (commands end at a newline or ';', '#'
// starts a comment where a command could start, words are bare,
// "quoted" or {braced}, a backslash-newline is a space) but evaluates
// nothing: a word that would be substituted ($var or [command]) is only
// marked, and the reader decides what to do with it.
package tcl

import "bytes"

// Word is one Tcl word of a command.
type Word struct {
	Text string
	Off  int // byte offset of the word's first character
	// End is the byte offset just past the word as written: past the
	// closing quote of a "quoted" word, past the closing brace of a
	// {braced} one (characters right after that brace, which Text
	// includes, are not).
	End int
	// Subst reports a $ or [ substitution Tcl would perform, so Text
	// is not the value Tcl would see.
	Subst bool
}

// Command is one Tcl command: its words, at least one.
type Command struct {
	Words []Word
	Off   int // byte offset of the first word
}

// SyntaxError is an unterminated brace, quote or bracket.
type SyntaxError struct {
	Off    int // the opening character
	Reason string
}

// Split splits src into commands. It stops at the first syntax
// error, returning the commands before it.
func Split(src []byte) ([]Command, *SyntaxError) {
	return SplitRange(src, 0, len(src))
}

// SplitRange splits src[from:to] into commands, as Split does;
// offsets are offsets in src. The .pro reader splits the body of a
// {braced} if branch with it.
func SplitRange(src []byte, from, to int) ([]Command, *SyntaxError) {
	s := &scanner{src: src[:to], pos: from}
	var out []Command
	for {
		c, ok := s.command()
		if s.err != nil {
			return out, s.err
		}
		if len(c.Words) > 0 {
			out = append(out, c)
		}
		if !ok {
			return out, nil
		}
	}
}

type scanner struct {
	src []byte
	pos int
	err *SyntaxError
}

func (s *scanner) peek() byte {
	if s.pos < len(s.src) {
		return s.src[s.pos]
	}
	return 0
}

func (s *scanner) atEOF() bool { return s.pos >= len(s.src) }

// isSpace reports a word separator inside a command.
func isSpace(c byte) bool { return c == ' ' || c == '\t' || c == '\f' }

// isEnd reports a command terminator.
func isEnd(c byte) bool { return c == '\n' || c == '\r' || c == ';' }

// continuation returns the length of the backslash-newline at s.pos
// with the spaces and tabs that start the next line, which Tcl replaces
// by one space; 0 when s.pos holds none. ModelSim reads scripts with
// -translation auto, so the newline is LF, CRLF or a lone CR.
func (s *scanner) continuation() int {
	i := s.pos + 1
	if s.peek() != '\\' || i >= len(s.src) {
		return 0
	}
	switch {
	case s.src[i] == '\r' && i+1 < len(s.src) && s.src[i+1] == '\n':
		i += 2
	case s.src[i] == '\n' || s.src[i] == '\r':
		i++
	default:
		return 0
	}
	for i < len(s.src) && (s.src[i] == ' ' || s.src[i] == '\t') {
		i++
	}
	return i - s.pos
}

// skipSpace skips separators and backslash-newlines inside a command.
func (s *scanner) skipSpace() {
	for !s.atEOF() {
		if n := s.continuation(); n > 0 {
			s.pos += n
			continue
		}
		if !isSpace(s.peek()) {
			return
		}
		s.pos++
	}
}

// command reads one command; ok is false at the end of the input.
func (s *scanner) command() (Command, bool) {
	// Skip blank lines and separators before the command.
	for !s.atEOF() && (isSpace(s.peek()) || isEnd(s.peek())) {
		s.pos++
	}
	if s.atEOF() {
		return Command{}, false
	}
	if s.peek() == '#' {
		s.comment()
		return Command{}, !s.atEOF()
	}
	c := Command{Off: s.pos}
	for {
		s.skipSpace()
		if s.atEOF() {
			return c, false
		}
		if isEnd(s.peek()) {
			s.pos++
			return c, true
		}
		w, ok := s.word()
		if !ok {
			return c, false
		}
		c.Words = append(c.Words, w)
	}
}

// comment skips to the end of the line; a backslash-newline continues
// the comment, as in Tcl.
func (s *scanner) comment() {
	for !s.atEOF() {
		c := s.peek()
		if c == '\\' {
			s.pos += max(s.continuation(), 2)
			continue
		}
		if c == '\n' || c == '\r' {
			return
		}
		s.pos++
	}
	s.pos = min(s.pos, len(s.src))
}

// word reads one word at s.pos.
func (s *scanner) word() (Word, bool) {
	switch s.peek() {
	case '{':
		return s.braced()
	case '"':
		return s.quoted()
	}
	return s.bare()
}

// braced reads a {word}: the text between the matching braces,
// literal except that a backslash-newline becomes a space.
func (s *scanner) braced() (Word, bool) {
	start := s.pos
	s.pos++
	depth := 1
	var b []byte
	for !s.atEOF() {
		c := s.peek()
		switch c {
		case '\\':
			if n := s.continuation(); n > 0 {
				s.pos += n
				b = append(b, ' ')
				continue
			}
			if s.pos+1 < len(s.src) {
				b = append(b, c, s.src[s.pos+1])
				s.pos += 2
				continue
			}
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				s.pos++
				end := s.pos
				// Tcl refuses characters right after the closing
				// brace; GoHard reads them as part of the word.
				for !s.atEOF() && !isSpace(s.peek()) &&
					!isEnd(s.peek()) {
					b = append(b, s.peek())
					s.pos++
				}
				return Word{Text: string(b), Off: start, End: end},
					true
			}
		}
		b = append(b, c)
		s.pos++
	}
	s.err = &SyntaxError{Off: start, Reason: "unterminated {"}
	return Word{}, false
}

// quoted reads a "word" with backslash sequences; $ and [ mark a
// substitution.
func (s *scanner) quoted() (Word, bool) {
	w := Word{Off: s.pos}
	s.pos++
	var b []byte
	for !s.atEOF() {
		c := s.peek()
		switch c {
		case '"':
			s.pos++
			w.Text, w.End = string(b), s.pos
			return w, true
		case '\\':
			b = s.escape(b)
			continue
		case '$':
			w.Subst = true
		case '[':
			w.Subst = true
			if !s.bracket(&b) {
				return Word{}, false
			}
			continue
		}
		b = append(b, c)
		s.pos++
	}
	s.err = &SyntaxError{Off: w.Off, Reason: "unterminated \""}
	return Word{}, false
}

// bare reads a word up to a separator or terminator.
func (s *scanner) bare() (Word, bool) {
	w := Word{Off: s.pos}
	var b []byte
	for !s.atEOF() {
		c := s.peek()
		if isSpace(c) || isEnd(c) {
			break
		}
		switch c {
		case '\\':
			if s.continuation() > 0 {
				w.Text, w.End = string(b), s.pos
				return w, true // a backslash-newline ends the word
			}
			b = s.escape(b)
			continue
		case '$':
			w.Subst = true
		case '[':
			w.Subst = true
			if !s.bracket(&b) {
				return Word{}, false
			}
			continue
		}
		b = append(b, c)
		s.pos++
	}
	w.Text, w.End = string(b), s.pos
	return w, true
}

// bracket copies a [command substitution] with its nested brackets,
// braces and quotes, which may hold spaces and newlines.
func (s *scanner) bracket(b *[]byte) bool {
	start := s.pos
	depth := 0
	for !s.atEOF() {
		c := s.peek()
		*b = append(*b, c)
		s.pos++
		switch c {
		case '\\':
			if !s.atEOF() {
				*b = append(*b, s.peek())
				s.pos++
			}
		case '[':
			depth++
		case ']':
			depth--
			if depth == 0 {
				return true
			}
		}
	}
	s.err = &SyntaxError{Off: start, Reason: "unterminated ["}
	return false
}

// escape appends the value of the backslash sequence at s.pos.
func (s *scanner) escape(b []byte) []byte {
	if n := s.continuation(); n > 0 {
		s.pos += n
		return append(b, ' ')
	}
	s.pos++
	if s.atEOF() {
		return append(b, '\\')
	}
	c := s.peek()
	s.pos++
	switch c {
	case 'n':
		return append(b, '\n')
	case 't':
		return append(b, '\t')
	}
	return append(b, c)
}

// List splits src into the elements of a Tcl list: words separated by
// white space, {braced} or "quoted" when they hold some. A list that
// holds ';', '$' or '[' is not read (ok is false).
func List(src []byte) (out []Word, ok bool) {
	if bytes.ContainsAny(src, ";$[") {
		return nil, false
	}
	s := &scanner{src: src}
	for {
		for !s.atEOF() {
			if n := s.continuation(); n > 0 {
				s.pos += n
				continue
			}
			if !isSpace(s.peek()) && !isEnd(s.peek()) {
				break
			}
			s.pos++
		}
		if s.atEOF() {
			return out, true
		}
		w, ok := s.word()
		if !ok {
			return nil, false
		}
		out = append(out, w)
	}
}
