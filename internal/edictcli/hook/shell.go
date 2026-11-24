package hook

import "strings"

// This file is a small, conservative shell lexer. It is not a shell: it
// does not expand variables, globs or aliases. It finds the simple commands
// a shell line would run (split at && || ; | & newlines and parentheses),
// removes quotes the way a shell would, and collects the bodies of command
// substitutions, process substitutions and here-documents so they can be
// inspected as scripts of their own.

type tokenKind int

const (
	tokenWord tokenKind = iota
	tokenOp
)

type token struct {
	kind tokenKind
	val  string
	// body is the here-document text for a << or <<- operator token.
	body string
}

// heredoc is a here-document whose body is read after the next newline.
type heredoc struct {
	tok        int // index of the << or <<- operator token
	delim      string
	stripTabs  bool
	quotedDelm bool
}

type lexer struct {
	src     string
	pos     int
	toks    []token
	subs    []string // command and process substitution bodies
	pending []heredoc
}

// operators lists every operator the lexer recognises, longest first so
// the first prefix match is the longest one.
var operators = []string{
	";;&", "&>>", "<<<", "<<-",
	"&&", "||", ";;", ";&", "|&", "&>", "<<", ">>", ">&", "<&", ">|", "<>",
	";", "&", "|", "(", ")", "<", ">", "\n",
}

// redirectOps are the operators whose next word is a redirection target,
// not a command argument.
var redirectOps = map[string]bool{
	"<": true, ">": true, ">>": true, ">&": true, "<&": true, "&>": true,
	"&>>": true, ">|": true, "<>": true, "<<<": true, "<<": true, "<<-": true,
}

func isOpByte(c byte) bool {
	switch c {
	case ';', '&', '|', '(', ')', '<', '>', '\n':
		return true
	}
	return false
}

// lex splits src into tokens and returns them with every substitution body
// found along the way.
func lex(src string) ([]token, []string) {
	l := &lexer{src: src}
	for l.pos < len(l.src) {
		c := l.src[l.pos]
		switch {
		case c == ' ' || c == '\t' || c == '\r':
			l.pos++
		case c == '\\' && l.peek(1) == '\n':
			l.pos += 2
		case c == '#':
			// A comment runs to the end of the line; the newline itself is
			// kept so here-documents and command splitting still see it.
			for l.pos < len(l.src) && l.src[l.pos] != '\n' {
				l.pos++
			}
		case (c == '<' || c == '>') && l.peek(1) == '(':
			l.lexWord()
		case isOpByte(c):
			l.lexOp()
		default:
			l.lexWord()
		}
	}
	return l.toks, l.subs
}

func (l *lexer) peek(n int) byte {
	if l.pos+n < len(l.src) {
		return l.src[l.pos+n]
	}
	return 0
}

func (l *lexer) lexOp() {
	for _, op := range operators {
		if strings.HasPrefix(l.src[l.pos:], op) {
			l.pos += len(op)
			l.toks = append(l.toks, token{kind: tokenOp, val: op})
			switch op {
			case "\n":
				l.readHeredocBodies()
			case "<<", "<<-":
				l.lexHeredocDelim(len(l.toks)-1, op == "<<-")
			}
			return
		}
	}
	// Unreachable: isOpByte only admits bytes that start an operator.
	l.pos++
}

// lexHeredocDelim reads the delimiter word after << and registers the
// here-document so its body is consumed at the next newline.
func (l *lexer) lexHeredocDelim(opTok int, stripTabs bool) {
	for l.pos < len(l.src) && (l.src[l.pos] == ' ' || l.src[l.pos] == '\t') {
		l.pos++
	}
	if l.pos >= len(l.src) || isOpByte(l.src[l.pos]) {
		return
	}
	start, before := l.pos, len(l.toks)
	l.lexWord()
	raw := l.src[start:l.pos]
	// lexWord drops a digit-only word directly before < or > as a file
	// descriptor number, but after << that word is the delimiter (cat <<1>x).
	// Fall back to the raw text so the operator token is never mistaken for
	// the delimiter, which would swallow the rest of the script as a body.
	delim := raw
	if len(l.toks) > before {
		delim = l.toks[len(l.toks)-1].val
	}
	l.pending = append(l.pending, heredoc{
		tok:        opTok,
		delim:      delim,
		stripTabs:  stripTabs,
		quotedDelm: strings.ContainsAny(raw, `'"\`),
	})
}

// readHeredocBodies consumes the bodies of every pending here-document,
// in order, starting at the current position (just after a newline).
func (l *lexer) readHeredocBodies() {
	for _, h := range l.pending {
		var body strings.Builder
		for l.pos < len(l.src) {
			end := strings.IndexByte(l.src[l.pos:], '\n')
			var line string
			if end < 0 {
				line = l.src[l.pos:]
				l.pos = len(l.src)
			} else {
				line = l.src[l.pos : l.pos+end]
				l.pos += end + 1
			}
			check := line
			if h.stripTabs {
				check = strings.TrimLeft(line, "\t")
			}
			if check == h.delim {
				break
			}
			body.WriteString(line)
			body.WriteByte('\n')
		}
		l.toks[h.tok].body = body.String()
		if !h.quotedDelm {
			// An unquoted delimiter means the body is expanded, so any
			// $(...) or backticks in it run.
			l.subs = append(l.subs, substitutionsIn(body.String())...)
		}
	}
	l.pending = nil
}

// substitutionsIn returns the command substitution bodies in text that is
// expanded like a double-quoted string (a here-document body).
func substitutionsIn(text string) []string {
	s := &lexer{src: text}
	for s.pos < len(s.src) {
		switch {
		case s.src[s.pos] == '\\':
			s.pos += 2
		case s.src[s.pos] == '$' && s.peek(1) == '(':
			s.pos++
			s.readSubst()
		case s.src[s.pos] == '`':
			s.readBacktick()
		default:
			s.pos++
		}
	}
	return s.subs
}

// lexWord reads one word, removing quotes and collecting substitutions.
// A word made only of digits directly before < or > is a file descriptor
// number (2>&1) and is dropped.
func (l *lexer) lexWord() {
	var b strings.Builder
	quoted := false
	for l.pos < len(l.src) {
		c := l.src[l.pos]
		switch {
		case c == ' ' || c == '\t' || c == '\r':
			l.emitWord(b.String(), quoted, 0)
			return
		case (c == '<' || c == '>') && l.peek(1) == '(':
			l.pos++
			l.readSubst()
			b.WriteString("$(...)")
		case isOpByte(c):
			l.emitWord(b.String(), quoted, c)
			return
		case c == '\\':
			if l.peek(1) != '\n' && l.pos+1 < len(l.src) {
				b.WriteByte(l.src[l.pos+1])
			}
			l.pos += 2
			quoted = true
		case c == '\'':
			quoted = true
			l.pos++
			end := strings.IndexByte(l.src[l.pos:], '\'')
			if end < 0 {
				b.WriteString(l.src[l.pos:])
				l.pos = len(l.src)
			} else {
				b.WriteString(l.src[l.pos : l.pos+end])
				l.pos += end + 1
			}
		case c == '"':
			quoted = true
			l.pos++
			l.readDouble(&b)
		case c == '$' && l.peek(1) == '(':
			l.pos++
			l.readSubst()
			b.WriteString("$(...)")
		case c == '$' && l.peek(1) == '\'':
			quoted = true
			l.pos += 2
			l.readANSIC(&b)
		case c == '`':
			l.readBacktick()
			b.WriteString("$(...)")
		default:
			b.WriteByte(c)
			l.pos++
		}
	}
	l.emitWord(b.String(), quoted, 0)
}

func (l *lexer) emitWord(w string, quoted bool, next byte) {
	if !quoted && (next == '<' || next == '>') && w != "" && strings.Trim(w, "0123456789") == "" {
		return
	}
	if w == "" && !quoted {
		return
	}
	l.toks = append(l.toks, token{kind: tokenWord, val: w})
}

// readDouble reads the inside of a double-quoted string; l.pos is just
// past the opening quote.
func (l *lexer) readDouble(b *strings.Builder) {
	for l.pos < len(l.src) {
		c := l.src[l.pos]
		switch {
		case c == '"':
			l.pos++
			return
		case c == '\\' && l.pos+1 < len(l.src):
			n := l.src[l.pos+1]
			switch n {
			case '$', '`', '"', '\\':
				b.WriteByte(n)
			case '\n':
			default:
				b.WriteByte('\\')
				b.WriteByte(n)
			}
			l.pos += 2
		case c == '$' && l.peek(1) == '(':
			l.pos++
			l.readSubst()
			b.WriteString("$(...)")
		case c == '`':
			l.readBacktick()
			b.WriteString("$(...)")
		default:
			b.WriteByte(c)
			l.pos++
		}
	}
}

// readANSIC reads a $'...' string; l.pos is just past the opening quote.
func (l *lexer) readANSIC(b *strings.Builder) {
	for l.pos < len(l.src) {
		c := l.src[l.pos]
		switch {
		case c == '\'':
			l.pos++
			return
		case c == '\\' && l.pos+1 < len(l.src):
			switch n := l.src[l.pos+1]; n {
			case 'n':
				b.WriteByte('\n')
			case 't':
				b.WriteByte('\t')
			default:
				b.WriteByte(n)
			}
			l.pos += 2
		default:
			b.WriteByte(c)
			l.pos++
		}
	}
}

// readSubst reads a parenthesised substitution body; l.pos is at the
// opening parenthesis. The body is recorded in l.subs.
func (l *lexer) readSubst() {
	open := l.pos
	l.pos++
	depth := 1
	for l.pos < len(l.src) {
		c := l.src[l.pos]
		switch c {
		case '\\':
			l.pos += 2
			continue
		case '\'':
			end := strings.IndexByte(l.src[l.pos+1:], '\'')
			if end < 0 {
				l.pos = len(l.src)
				continue
			}
			l.pos += end + 2
			continue
		case '"':
			l.pos++
			for l.pos < len(l.src) && l.src[l.pos] != '"' {
				if l.src[l.pos] == '\\' {
					l.pos++
				}
				l.pos++
			}
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				l.subs = append(l.subs, l.src[open+1:l.pos])
				l.pos++
				return
			}
		}
		l.pos++
	}
	// Unterminated: inspect whatever follows, so an unclosed $( cannot
	// hide a command.
	if open+1 <= len(l.src) {
		l.subs = append(l.subs, l.src[open+1:])
	}
	l.pos = len(l.src)
}

// readBacktick reads a `...` substitution; l.pos is at the opening
// backtick. The body is recorded in l.subs.
func (l *lexer) readBacktick() {
	l.pos++
	var b strings.Builder
	for l.pos < len(l.src) {
		c := l.src[l.pos]
		if c == '\\' && l.pos+1 < len(l.src) {
			n := l.src[l.pos+1]
			if n != '`' && n != '\\' && n != '$' {
				b.WriteByte('\\')
			}
			b.WriteByte(n)
			l.pos += 2
			continue
		}
		if c == '`' {
			l.pos++
			l.subs = append(l.subs, b.String())
			return
		}
		b.WriteByte(c)
		l.pos++
	}
	l.subs = append(l.subs, b.String())
}

// simpleCommand is one command a shell would run: its words with
// redirections removed, the text fed to its stdin by here-documents or
// here-strings, and the command piped into it, if any.
type simpleCommand struct {
	words     []string
	stdinText []string
	pipedFrom *simpleCommand
}

// commands groups tokens into simple commands.
func commands(toks []token) []*simpleCommand {
	var out []*simpleCommand
	cur := &simpleCommand{}
	var redirect string
	flush := func(pipe bool) {
		var next *simpleCommand
		if pipe {
			next = &simpleCommand{pipedFrom: cur}
		} else {
			next = &simpleCommand{}
		}
		if len(cur.words) > 0 || len(cur.stdinText) > 0 {
			out = append(out, cur)
		} else if pipe {
			next.pipedFrom = nil
		}
		cur = next
	}
	for _, t := range toks {
		if t.kind == tokenWord {
			if redirect != "" {
				if redirect == "<<<" {
					cur.stdinText = append(cur.stdinText, t.val)
				}
				redirect = ""
				continue
			}
			cur.words = append(cur.words, t.val)
			continue
		}
		redirect = ""
		switch {
		case redirectOps[t.val]:
			redirect = t.val
			if t.val == "<<" || t.val == "<<-" {
				cur.stdinText = append(cur.stdinText, t.body)
			}
		case t.val == "|" || t.val == "|&":
			flush(true)
		default:
			flush(false)
		}
	}
	flush(false)
	return out
}
