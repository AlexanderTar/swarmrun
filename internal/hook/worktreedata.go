package hook

import (
	"regexp"
	"strings"
)

// maskData returns cmd with the text proven to be data replaced by '_' (same
// length, so offsets stay valid). The worktree guard's regex then runs on the
// result: a match that needed data text to exist is gone, and one that stands
// on real command text is untouched. Data is:
//   - a `#` comment, unless the line already has a ( ) or a pipe;
//   - every literal argument of echo, printf, grep, rg and cat, and a heredoc
//     body fed to one of them;
//   - the value of git commit -m/--message, which may be the usual
//     "$(cat <<'EOF' ... EOF)" wrapper.
//
// Arguments count only when nothing can carry them anywhere: no pipe, no
// output redirect (but /dev/null and fd duplication), no ( ) group or
// function definition anywhere in the line, no $_, and none of printf -v,
// rg --pre, alias, function or trap. A word with an expansion ($x, $( ),
// backticks, <( ), a backslash or an unclosed quote is never data. Anything
// outside plainDataLine, or that the scanner cannot read, returns cmd
// unchanged, so the guard blocks it.
func maskData(cmd string) string {
	if !plainDataLine(cmd) {
		return cmd
	}
	d := &dataScan{s: cmd}
	if !d.run() {
		return cmd
	}
	spans := d.comments
	if !d.unsafe && !strings.Contains(cmd, "$_") && !strings.Contains(cmd, "${_") {
		spans = append(spans, d.data...)
	}
	b := []byte(cmd)
	for _, sp := range spans {
		for i := sp.s; i < sp.e; i++ {
			b[i] = '_'
		}
	}
	return string(b)
}

type span struct{ s, e int }

type dataWord struct {
	span
	lit bool // its text is what it says: no expansion, escape or substitution
	msg bool // exactly "$(cat <<'EOF' ... EOF)": a commit message, not code
}

type dataHeredoc struct {
	delim         string
	quoted, tabs  bool
	owned, isData bool
}

type dataScan struct {
	s        string
	pos      int
	cur      []dataWord
	here     []dataHeredoc
	data     []span
	comments []span
	unsafe   bool
}

func (d *dataScan) raw(w dataWord) string { return d.s[w.s:w.e] }

func (d *dataScan) peek(n int) byte {
	if d.pos+n < len(d.s) {
		return d.s[d.pos+n]
	}
	return 0
}

// run scans the whole command line and reports whether it could read it.
func (d *dataScan) run() bool {
	for d.pos < len(d.s) {
		switch c := d.s[d.pos]; {
		case c == ' ' || c == '\t':
			d.pos++
		case c == '\n':
			d.pos++
			d.finish()
			d.consumeHeredocs()
		case c == '\\' && d.peek(1) == '\n':
			d.pos += 2
		case c == '#':
			// Inside (( )) a # is arithmetic text and a $( ) in it still runs,
			// so after any ( ) or pipe it is not proven to be a comment.
			if d.unsafe {
				d.pos++
				continue
			}
			end := strings.IndexByte(d.s[d.pos:], '\n')
			if end < 0 {
				end = len(d.s) - d.pos
			}
			d.comments = append(d.comments, span{d.pos, d.pos + end})
			d.pos += end
		case c == ';' || c == '&' && d.peek(1) != '>':
			d.pos++
			d.finish()
		case c == '|' || c == '(' || c == ')':
			d.unsafe = true
			d.pos++
			d.finish()
		case c == '<' && d.peek(1) != '(' || c == '>' && d.peek(1) != '(' || c == '&':
			if !d.redirect() {
				return false
			}
		default:
			w, ok := d.word()
			if !ok || w.e == w.s { // an empty word would never advance
				return false
			}
			d.cur = append(d.cur, w)
		}
	}
	d.finish()
	return true
}

// word reads one shell word at d.pos.
func (d *dataScan) word() (dataWord, bool) {
	w := dataWord{span: span{s: d.pos}, lit: true}
loop:
	for d.pos < len(d.s) {
		c := d.s[d.pos]
		switch {
		case isWordEnd(c) && (c != '<' && c != '>' || d.peek(1) != '('):
			break loop
		case c == '<' || c == '>': // <( ) or >( )
			w.lit = false
			end, ok := d.skipSubst(d.pos + 2)
			if !ok {
				return w, false
			}
			d.pos = end
		case c == '\'':
			end := strings.IndexByte(d.s[d.pos+1:], '\'')
			if end < 0 {
				return w, false
			}
			d.pos += end + 2
		case c == '"':
			end, plain, ok := d.skipDquote(d.pos + 1)
			if !ok {
				return w, false
			}
			w.lit = w.lit && plain
			d.pos = end
		case c == '\\':
			w.lit = false
			d.pos += 2
		case c == '`':
			w.lit = false
			end, ok := skipBacktick(d.s, d.pos+1)
			if !ok {
				return w, false
			}
			d.pos = end
		case c == '$':
			w.lit = false
			end, ok := d.skipDollar(d.pos, false)
			if !ok {
				return w, false
			}
			d.pos = end
		default:
			d.pos++
		}
	}
	d.pos = min(d.pos, len(d.s))
	w.e = d.pos
	if !w.lit && d.s[w.s] == '"' {
		// The word is one quoted string that ends with it: a commit message
		// wrapper is judged on its text.
		if end, _, ok := d.skipDquote(w.s + 1); ok && end == w.e && isHeredocMessage(d.s[w.s:w.e]) {
			w.msg = true
		}
	}
	return w, true
}

func isWordEnd(c byte) bool {
	return strings.IndexByte(" \t\n;&|()<>", c) >= 0
}

// skipDquote reads a double-quoted string after its opening quote. plain
// reports that it holds no expansion or escape.
func (d *dataScan) skipDquote(p int) (end int, plain, ok bool) {
	plain = true
	for p < len(d.s) {
		switch c := d.s[p]; {
		case c == '"':
			return p + 1, plain, true
		case c == '\\':
			plain = false
			p += 2
		case c == '`':
			plain = false
			if p, ok = skipBacktick(d.s, p+1); !ok {
				return 0, false, false
			}
		case c == '$':
			plain = false
			if p, ok = d.skipDollar(p, true); !ok {
				return 0, false, false
			}
		default:
			p++
		}
	}
	return 0, false, false
}

func skipBacktick(s string, p int) (int, bool) {
	for p < len(s) {
		switch s[p] {
		case '`':
			return p + 1, true
		case '#': // a comment in it may hold the closing backtick
			return 0, false
		case '\\':
			p++
		}
		p++
	}
	return 0, false
}

// skipDollar reads the expansion that starts at the $ at p. Inside double
// quotes a $ before a quote is a plain $.
func (d *dataScan) skipDollar(p int, inDquote bool) (int, bool) {
	var n byte
	if p+1 < len(d.s) {
		n = d.s[p+1]
	}
	switch {
	case n == '(':
		return d.skipSubst(p + 2)
	case n == '{':
		return d.skipBrace(p + 2)
	case n == '\'' && !inDquote: // $'...': C-style escapes, so \' does not end it
		for q := p + 2; q < len(d.s); q++ {
			switch d.s[q] {
			case '\\':
				q++
			case '\'':
				return q + 1, true
			}
		}
		return 0, false
	case n == '"' && !inDquote:
		end, _, ok := d.skipDquote(p + 2)
		return end, ok
	case isNameChar(n):
		q := p + 1
		for q < len(d.s) && isNameChar(d.s[q]) {
			q++
		}
		return q, true
	case n != 0 && strings.IndexByte("@*#?!$-", n) >= 0:
		return p + 2, true
	}
	return p + 1, true
}

func isNameChar(c byte) bool {
	return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
}

// skipBrace reads a ${...} body after its opener.
func (d *dataScan) skipBrace(p int) (int, bool) {
	for p < len(d.s) {
		switch d.s[p] {
		case '}':
			return p + 1, true
		case '\\':
			p += 2
		case '\'':
			end := strings.IndexByte(d.s[p+1:], '\'')
			if end < 0 {
				return 0, false
			}
			p += end + 2
		case '"':
			end, _, ok := d.skipDquote(p + 1)
			if !ok {
				return 0, false
			}
			p = end
		case '$':
			end, ok := d.skipDollar(p, false)
			if !ok {
				return 0, false
			}
			p = end
		default:
			p++
		}
	}
	return 0, false
}

// skipSubst reads a $( ), <( ) or >( ) body after its opener, to the matching
// close, reading the heredocs inside it so a ) or quote in a body does not end
// it early.
func (d *dataScan) skipSubst(p int) (int, bool) {
	depth := 1
	var pending []dataHeredoc
	for p < len(d.s) {
		switch c := d.s[p]; {
		case c == '\'':
			end := strings.IndexByte(d.s[p+1:], '\'')
			if end < 0 {
				return 0, false
			}
			p += end + 2
		case c == '"':
			end, _, ok := d.skipDquote(p + 1)
			if !ok {
				return 0, false
			}
			p = end
		case c == '\\':
			p += 2
		case c == '`':
			end, ok := skipBacktick(d.s, p+1)
			if !ok {
				return 0, false
			}
			p = end
		case c == '$':
			end, ok := d.skipDollar(p, false)
			if !ok {
				return 0, false
			}
			p = end
		case c == '(':
			depth++
			p++
		case c == ')':
			depth--
			p++
			if depth == 0 {
				return p, true
			}
		case c == '<' && strings.HasPrefix(d.s[p:], "<<") && !strings.HasPrefix(d.s[p:], "<<<"):
			h, end, ok := hereDelim(d.s, p+2)
			if !ok {
				return 0, false
			}
			pending = append(pending, h)
			p = end
		case c == '\n':
			p++
			for _, h := range pending {
				_, p = hereBody(d.s, p, h)
			}
			pending = nil
		case c == '#':
			// The scanner does not read comments, so a ) or heredoc marker in
			// one would desync it from the shell. Unreadable stays blocked.
			return 0, false
		case c == 'c' && atWordStart(d.s, p) && strings.HasPrefix(d.s[p:], "case") && (p+4 == len(d.s) || isWordEnd(d.s[p+4])):
			// A case pattern's ) would close the substitution early.
			return 0, false
		default:
			p++
		}
	}
	return 0, false
}

// atWordStart reports whether p begins a shell word: at the start of the input,
// or after blanks, a newline, or one of ; & | ( ).
func atWordStart(s string, p int) bool {
	return p == 0 || strings.IndexByte(" \t\n;&|()", s[p-1]) >= 0
}

// hereDelim reads the delimiter word after <<, quotes removed. It reads a whole
// shell word, so a quoted or escaped blank stays in the delimiter; ok is false
// when a quote or escape is not closed, and the caller then treats the line as
// unreadable.
func hereDelim(s string, p int) (h dataHeredoc, end int, ok bool) {
	if p < len(s) && s[p] == '-' {
		h.tabs = true
		p++
	}
	for p < len(s) && (s[p] == ' ' || s[p] == '\t') {
		p++
	}
	var b strings.Builder
	for p < len(s) && !isWordEnd(s[p]) {
		switch c := s[p]; c {
		case '\'':
			h.quoted = true
			i := strings.IndexByte(s[p+1:], '\'')
			if i < 0 {
				return h, len(s), false
			}
			b.WriteString(s[p+1 : p+1+i])
			p += i + 2
		case '"':
			h.quoted = true
			p++
			for {
				if p >= len(s) {
					return h, len(s), false
				}
				c := s[p]
				if c == '"' {
					p++
					break
				}
				if c == '\\' && p+1 < len(s) && strings.IndexByte("\"\\$`", s[p+1]) >= 0 {
					p++
					c = s[p]
				}
				b.WriteByte(c)
				p++
			}
		case '\\':
			h.quoted = true
			if p+1 >= len(s) || s[p+1] == '\n' {
				return h, len(s), false
			}
			b.WriteByte(s[p+1])
			p += 2
		case '$':
			// $'..' and $".." drop the $ and the quotes; the blank or escape
			// they hide is not read here, so the line is unreadable.
			if p+1 < len(s) && (s[p+1] == '\'' || s[p+1] == '"') {
				return h, len(s), false
			}
			b.WriteByte(c)
			p++
		default:
			b.WriteByte(c)
			p++
		}
	}
	h.delim = b.String()
	return h, p, true
}

// hereBody returns the body that starts at p (up to its delimiter line) and
// the position after the delimiter line.
func hereBody(s string, p int, h dataHeredoc) (body span, next int) {
	start := p
	for p < len(s) {
		nl := strings.IndexByte(s[p:], '\n')
		line, next := s[p:], len(s)
		if nl >= 0 {
			line, next = s[p:p+nl], p+nl+1
		}
		if h.tabs {
			line = strings.TrimLeft(line, "\t")
		}
		if line == h.delim {
			return span{start, p}, next
		}
		p = next
	}
	return span{start, len(s)}, len(s)
}

// consumeHeredocs reads the bodies of the heredocs started on the line that
// just ended. A body of a data command is data when nothing in it expands.
func (d *dataScan) consumeHeredocs() {
	for _, h := range d.here {
		body, next := hereBody(d.s, d.pos, h)
		d.pos = next
		text := d.s[body.s:body.e]
		if h.isData && (h.quoted || !strings.ContainsAny(text, "$`\\")) {
			d.data = append(d.data, body)
		}
	}
	d.here = nil
}

var heredocMessageHead = regexp.MustCompile(`^"\$\(\s*cat\s+<<(-?)\s*'([A-Za-z0-9_]+)'[ \t]*\n`)

// isHeredocMessage reports whether the word is exactly "$(cat <<'EOF' ... EOF)":
// text a quoted heredoc delimiter keeps literal, so it never runs.
func isHeredocMessage(word string) bool {
	m := heredocMessageHead.FindStringSubmatch(word)
	if m == nil || !strings.HasSuffix(word, `)"`) {
		return false
	}
	rest := word[len(m[0]) : len(word)-2]
	for rest != "" {
		line, after, _ := strings.Cut(rest, "\n")
		if m[1] == "-" {
			line = strings.TrimLeft(line, "\t")
		}
		if line == m[2] {
			return strings.TrimSpace(after) == ""
		}
		rest = after
	}
	return false
}

// redirect reads a redirection operator and its target word. Input is
// harmless; output anywhere but /dev/null or a descriptor can carry data to a
// shell, so it marks the line unsafe.
func (d *dataScan) redirect() bool {
	if n := len(d.cur); n > 0 && d.cur[n-1].e == d.pos && isDigits(d.raw(d.cur[n-1])) {
		d.cur = d.cur[:n-1] // a file descriptor: 2>&1
	}
	amp := d.s[d.pos] == '&' // &> and &>>
	if amp {
		d.pos++
	}
	op := d.s[d.pos]
	d.pos++
	out, dup := amp || op == '>', false
	switch {
	case op == '<' && d.peek(0) == '<' && d.peek(1) == '<': // here-string
		d.pos += 2
	case op == '<' && d.peek(0) == '<': // heredoc
		h, end, ok := hereDelim(d.s, d.pos+1)
		if !ok {
			return false
		}
		d.pos = end
		d.here = append(d.here, h)
		return true
	case op == '<' && d.peek(0) == '>': // <> opens for writing too
		d.pos++
		out = true
	case !amp && d.peek(0) == '&':
		d.pos++
		dup = true
	case op == '>' && (d.peek(0) == '>' || d.peek(0) == '|'):
		d.pos++
	}
	for d.pos < len(d.s) && (d.s[d.pos] == ' ' || d.s[d.pos] == '\t') {
		d.pos++
	}
	w, ok := d.word()
	if !ok || w.e == w.s {
		return false
	}
	target := d.raw(w)
	if out && target != "/dev/null" && !(dup && (isDigits(target) || target == "-")) {
		d.unsafe = true
	}
	return true
}

var shortMessageFlags = regexp.MustCompile(`^-[A-Za-z]*m$`)

// finish judges the simple command just read.
func (d *dataScan) finish() {
	words := d.cur
	d.cur = nil
	data := false
	if len(words) > 0 {
		args := words[1:]
		switch name := d.raw(words[0]); name {
		case "echo", "printf", "grep", "rg", "cat":
			data = d.dataArgs(name, args)
			if data {
				for _, w := range args {
					if w.lit {
						d.data = append(d.data, w.span)
					}
				}
			}
		case "git":
			d.commitMessages(args)
		case "alias", "function", "trap", "coproc", "hash", "enable":
			d.unsafe = true
		}
	}
	for _, w := range words {
		if r := d.raw(w); strings.HasPrefix(r, "PATH=") || strings.HasPrefix(r, "PATH+=") {
			d.unsafe = true // grep or cat may now be another program
		}
	}
	for i := range d.here {
		if !d.here[i].owned {
			d.here[i].owned, d.here[i].isData = true, data
		}
	}
}

// dataArgs reports whether the arguments of this printing command are only
// printed or searched for: printf -v stores them in a variable and rg --pre
// runs one as a command.
func (d *dataScan) dataArgs(name string, args []dataWord) bool {
	for _, a := range args {
		r := d.raw(a)
		if name == "printf" && strings.HasPrefix(r, "-v") ||
			name == "rg" && (strings.HasPrefix(r, "--pre") || strings.HasPrefix(r, "--hostname-bin")) {
			return false
		}
	}
	return true
}

// commitMessages masks the message values of `git [-C dir] commit ...`.
func (d *dataScan) commitMessages(args []dataWord) {
	i := 0
	for i+1 < len(args) && d.raw(args[i]) == "-C" {
		i += 2
	}
	if i >= len(args) || d.raw(args[i]) != "commit" {
		return
	}
	rest := args[i+1:]
	for j := 0; j < len(rest); j++ {
		r := d.raw(rest[j])
		switch {
		case r == "--message" || shortMessageFlags.MatchString(r):
			if j+1 < len(rest) && (rest[j+1].lit || rest[j+1].msg) {
				d.data = append(d.data, rest[j+1].span)
			}
			j++
		case strings.HasPrefix(r, "--message=") && rest[j].lit:
			d.data = append(d.data, span{rest[j].s + len("--message="), rest[j].e})
		case strings.HasPrefix(r, "-m") && len(r) > 2 && rest[j].lit:
			d.data = append(d.data, span{rest[j].s + 2, rest[j].e})
		}
	}
}
