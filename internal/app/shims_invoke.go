package app

import (
	"regexp"
	"strings"
)

// invocation is what a person's alias or function does with the provider name.
type invocation int

const (
	// invocationNone: the definition never names the provider.
	invocationNone invocation = iota
	// invocationName: a command in the definition runs the bare name with the
	// terminal on all three streams, which is when obey's shim wraps it.
	invocationName
	// invocationUnknown: the definition names the provider, but not as a command
	// Festival recognises (an argument, a quoted string, a comment, a pipeline,
	// a redirection, a substitution, or a construct the scan does not read).
	invocationUnknown
)

var shellReserved = map[string]bool{
	"{": true, "}": true, "!": true, "if": true, "then": true, "else": true, "elif": true,
	"fi": true, "do": true, "done": true, "while": true, "until": true, "esac": true,
	"begin": true, "end": true, "and": true, "or": true, "not": true,
}

var shellAssignment = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*\+?=`)

// definitionInvocation reads a printed definition (bash and zsh `typeset -f`
// or `alias`, fish `functions`) without running it. It answers invocationName
// only on a positive match, so anything it cannot read is invocationUnknown.
func definitionInvocation(definition, name string) invocation {
	body, fish, ok := invocationBody(definition, name)
	if !mentionsName(body, name) {
		return invocationNone
	}
	if !ok {
		return invocationUnknown
	}
	cmds, ok := scanCommands(body, fish)
	if !ok {
		return invocationUnknown
	}
	for _, c := range cmds {
		if c.runs(name) {
			return invocationName
		}
	}
	return invocationUnknown
}

// invocationBody drops the part of a definition that names the definition
// itself: fish's header line (and the comment above it), a bash or zsh
// function header, or `alias name=` with the alias value unquoted.
func invocationBody(definition, name string) (body string, fish, ok bool) {
	q := regexp.QuoteMeta(name)
	if loc := regexp.MustCompile(`(?m)^[ \t]*function[ \t]+` + q + `([ \t][^\n]*)?$`).FindStringIndex(definition); loc != nil {
		return definition[loc[1]:], true, true
	}
	if loc := regexp.MustCompile(`^\s*(function\s+)?` + q + `\s*\(\)`).FindStringIndex(definition); loc != nil {
		return definition[loc[1]:], false, true
	}
	if loc := regexp.MustCompile(`^\s*(alias\s+)?` + q + `=`).FindStringIndex(definition); loc != nil {
		value := strings.TrimRight(definition[loc[1]:], " \t\n")
		cmds, ok := scanCommands(value, false)
		if !ok || len(cmds) != 1 || len(cmds[0].words) != 1 {
			return value, false, false
		}
		return cmds[0].words[0].text, false, true
	}
	return definition, false, true
}

func mentionsName(body, name string) bool {
	return regexp.MustCompile("(^|[\\s;&|({'\"`\\\\!])" + regexp.QuoteMeta(name) + "($|[\\s;&|)'\"`])").MatchString(body)
}

type shWord struct {
	text string
	// plain: no quoting, escapes or expansions, so it can be a reserved word
	// or an assignment.
	plain bool
	// dynamic: holds an expansion, so its value is not in the text.
	dynamic bool
	// group: the word is one parenthesised group, `(...)`.
	group bool
}

type shCommand struct {
	words      []shWord
	redirected bool
	piped      bool
	background bool
	pattern    bool
}

// runs reports whether this command runs the bare name with the shell's
// terminal on stdin, stdout and stderr.
func (c shCommand) runs(name string) bool {
	if c.redirected || c.piped || c.background || c.pattern {
		return false
	}
	w := c.words
	if len(w) > 1 && w[0].group {
		w = w[1:]
	}
	i := 0
	for i < len(w) && w[i].plain && shellReserved[w[i].text] {
		i++
	}
	for i < len(w) {
		word := w[i]
		if word.dynamic {
			return false
		}
		if word.plain && shellAssignment.MatchString(word.text) {
			if strings.HasPrefix(word.text, "PATH=") || strings.HasPrefix(word.text, "PATH+=") {
				return false
			}
			i++
			continue
		}
		switch word.text {
		case "command", "exec", "noglob", "nocorrect", "env":
			i++
			if i < len(w) && strings.HasPrefix(w[i].text, "-") {
				return false
			}
			continue
		}
		return word.text == name
	}
	return false
}

// shScanner splits POSIX shell or fish text into simple commands. It never
// guesses: an unclosed quote, substitution or here-document ends the scan
// with ok false.
type shScanner struct {
	src    string
	fish   bool
	i      int
	cmds   []shCommand
	cur    shCommand
	word   strings.Builder
	w      shWord
	inWord bool
	pipeIn bool
	failed bool
}

func scanCommands(src string, fish bool) ([]shCommand, bool) {
	s := &shScanner{src: src, fish: fish}
	s.scan()
	if s.failed {
		return nil, false
	}
	return s.cmds, true
}

func (s *shScanner) startWord() {
	if !s.inWord {
		s.inWord, s.w = true, shWord{plain: true}
		s.word.Reset()
	}
}

func (s *shScanner) endWord() {
	if s.inWord {
		s.w.text = s.word.String()
		s.cur.words = append(s.cur.words, s.w)
		s.inWord = false
	}
}

func (s *shScanner) endCommand() {
	s.endWord()
	if len(s.cur.words) > 0 || s.cur.redirected {
		if s.pipeIn {
			s.cur.piped = true
		}
		s.cmds = append(s.cmds, s.cur)
	}
	s.cur, s.pipeIn = shCommand{}, false
}

func (s *shScanner) peek(off int) byte {
	if s.i+off < len(s.src) {
		return s.src[s.i+off]
	}
	return 0
}

func (s *shScanner) scan() {
	for s.i < len(s.src) && !s.failed {
		c := s.src[s.i]
		switch {
		case c == ' ' || c == '\t' || c == '\r':
			s.endWord()
		case c == '\n':
			s.endCommand()
		case c == '#' && !s.inWord:
			for s.i < len(s.src) && s.src[s.i] != '\n' {
				s.i++
			}
			continue
		case c == '\\':
			if s.peek(1) == '\n' {
				s.i += 2
				continue
			}
			s.startWord()
			s.w.plain = false
			if s.i+1 < len(s.src) {
				s.word.WriteByte(s.src[s.i+1])
			}
			s.i++
		case c == '\'':
			s.startWord()
			s.w.plain = false
			s.singleQuoted()
		case c == '"':
			s.startWord()
			s.w.plain = false
			s.doubleQuoted()
		case c == '$' && s.peek(1) == '\'' && !s.fish:
			s.startWord()
			s.w.plain = false
			s.i++
			s.ansiQuoted()
		case c == '$' || c == '`':
			s.startWord()
			s.w.plain, s.w.dynamic = false, true
			s.expansion()
		case c == '(':
			group := !s.inWord
			s.startWord()
			s.w.plain, s.w.dynamic = false, true
			s.expansion()
			if group && s.isWordEnd(s.i+1) {
				s.w.group = true
			}
		case c == ')':
			s.cur.pattern = true
			s.endCommand()
		case c == ';':
			s.endCommand()
			for s.peek(1) == ';' || s.peek(1) == '&' || s.peek(1) == '|' {
				s.i++
			}
		case c == '&' && s.peek(1) == '&':
			s.endCommand()
			s.i++
		case c == '&' && s.peek(1) == '>':
			s.redirect()
		case c == '&':
			s.cur.background = true
			s.endCommand()
		case c == '|' && s.peek(1) == '|':
			s.endCommand()
			s.i++
		case c == '|':
			s.cur.piped = true
			s.endCommand()
			s.pipeIn = true
			if s.peek(1) == '&' {
				s.i++
			}
		case c == '<' || c == '>':
			s.redirect()
		default:
			s.startWord()
			s.word.WriteByte(c)
		}
		s.i++
	}
	s.endCommand()
}

func (s *shScanner) isWordEnd(at int) bool {
	return at >= len(s.src) || strings.IndexByte(" \t\r\n;&|)", s.src[at]) >= 0
}

func (s *shScanner) singleQuoted() {
	for s.i++; s.i < len(s.src); s.i++ {
		c := s.src[s.i]
		if s.fish && c == '\\' && (s.peek(1) == '\'' || s.peek(1) == '\\') {
			s.i++
			s.word.WriteByte(s.src[s.i])
			continue
		}
		if c == '\'' {
			return
		}
		s.word.WriteByte(c)
	}
	s.failed = true
}

func (s *shScanner) ansiQuoted() {
	for s.i++; s.i < len(s.src); s.i++ {
		c := s.src[s.i]
		if c == '\\' {
			s.i++
			continue
		}
		if c == '\'' {
			return
		}
		s.word.WriteByte(c)
	}
	s.failed = true
}

func (s *shScanner) doubleQuoted() {
	for s.i++; s.i < len(s.src); s.i++ {
		c := s.src[s.i]
		switch {
		case c == '\\':
			s.i++
			if s.i < len(s.src) {
				s.word.WriteByte(s.src[s.i])
			}
		case c == '"':
			return
		case c == '$' || c == '`':
			s.w.dynamic = true
			s.expansion()
			if s.failed {
				return
			}
		default:
			s.word.WriteByte(c)
		}
	}
	s.failed = true
}

// expansion consumes one $..., ${...}, $(...), $((...)), `...` or fish (...)
// starting at s.i, leaving s.i on its last byte. Its text is kept as written,
// and the word is dynamic.
func (s *shScanner) expansion() {
	start, c := s.i, s.src[s.i]
	defer func() {
		if !s.failed {
			s.word.WriteString(s.src[start : s.i+1])
		}
	}()
	switch {
	case c == '`':
		for s.i++; s.i < len(s.src); s.i++ {
			if s.src[s.i] == '\\' {
				s.i++
				continue
			}
			if s.src[s.i] == '`' {
				return
			}
		}
		s.failed = true
	case c == '(':
		s.skipGroup('(', ')')
	case s.peek(1) == '(':
		s.i++
		s.skipGroup('(', ')')
	case s.peek(1) == '{':
		s.i++
		s.skipGroup('{', '}')
	case s.i+1 < len(s.src) && strings.IndexByte("@*#?$!-", s.src[s.i+1]) >= 0:
		s.i++
	default:
		for s.i+1 < len(s.src) && isNameByte(s.src[s.i+1]) {
			s.i++
		}
	}
}

func isNameByte(c byte) bool {
	return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
}

// skipGroup moves s.i from an opening byte to its matching close, honouring
// quotes and nesting, or fails the scan.
func (s *shScanner) skipGroup(open, close byte) {
	depth := 0
	for ; s.i < len(s.src); s.i++ {
		switch c := s.src[s.i]; {
		case c == '\\':
			s.i++
		case c == '\'':
			for s.i++; s.i < len(s.src) && s.src[s.i] != '\''; s.i++ {
			}
		case c == '"':
			for s.i++; s.i < len(s.src) && s.src[s.i] != '"'; s.i++ {
				if s.src[s.i] == '\\' {
					s.i++
				}
			}
		case c == open:
			depth++
		case c == close:
			depth--
			if depth == 0 {
				return
			}
		}
	}
	s.failed = true
}

// redirect marks the command redirected. A here-document ends the scan: its
// body lines would otherwise read as commands. A process substitution is a
// dynamic word.
func (s *shScanner) redirect() {
	if strings.HasPrefix(s.src[s.i:], "<<") && !strings.HasPrefix(s.src[s.i:], "<<<") {
		s.failed = true
		return
	}
	if (s.src[s.i] == '<' || s.src[s.i] == '>') && s.peek(1) == '(' {
		s.startWord()
		s.w.plain, s.w.dynamic = false, true
		s.word.WriteByte(s.src[s.i])
		s.i++
		s.expansion()
		return
	}
	if s.inWord && strings.Trim(s.word.String(), "0123456789") == "" {
		s.inWord = false
	}
	s.endWord()
	s.cur.redirected = true
	for s.i+1 < len(s.src) && strings.IndexByte("<>&|-", s.src[s.i+1]) >= 0 {
		s.i++
	}
}

// firstCommandWord names what a definition that never runs the bare name runs
// instead, for the message; it is never run.
func firstCommandWord(definition, name string) string {
	body, fish, ok := invocationBody(definition, name)
	cmds, scanned := scanCommands(body, fish)
	if !ok || !scanned {
		return ""
	}
	for _, c := range cmds {
		w := c.words
		if len(w) > 1 && w[0].group {
			w = w[1:]
		}
		for _, word := range w {
			if word.plain && (shellReserved[word.text] || shellAssignment.MatchString(word.text)) {
				continue
			}
			if word.text != "" {
				return word.text
			}
		}
	}
	return ""
}
