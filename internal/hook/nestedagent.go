package hook

import (
	"encoding/json"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// isClaudeCommand reports whether a shell command line would start an agent
// CLI (claude, codex, agy, cursor-agent, muse, grok) as a command. It judges
// only words in command position: the name inside a quoted pattern, a file
// name or an echo string is data. A CLI named in command position blocks.
//
// The one exception is a command that is exactly one plain command (see
// lonePlainCommand) whose word after the CLI's name is one of its plugin, MCP,
// version or help words (agentCLIs): it cannot start an agent turn. The
// exception is judged on the text alone, so nothing a shell can do around the
// command (a path, a wrapper, a second command, a redirect, an expansion, an
// alias, a function, a PATH change) can reopen it: any other command gets the
// baseline verdict, which blocks every command that names a CLI.
//
// The baseline is a small quote-aware shell scanner, not a full parser. It
// follows the forms that start a command (separators, subshells, $( ),
// backticks, <( ), env-style assignments, exec/nohup/sudo/env wrappers) and
// recurses into code strings (sh -c, bash -c, eval, and command substitutions).
// It blocks only what it recognises as starting the agent, and only runaway
// nesting beyond maxShellDepth is blocked unread; it does not fail closed on
// input it cannot read.
//
// Outside the plain grammar of plainShell (a control character such as \r,
// $'..' or $"..", (( or [[, a heredoc delimiter that is not a plain word) the
// scanner's reading is not trusted: the command line is also judged by the text
// match below, so a form the scanner and the shell read differently can only
// add blocks, never lift one the text match had.
//
// A registration that persists is judged where it is made: `mcp add` and
// `mcp add-json` are blocked when a word, a JSON string or a registered command
// line names an agent CLI (registersAgent), since `mcp list` and every later
// session spawn it.
//
// Known limits, shared with the regex it replaces: a command name that an
// expansion produces (a variable's value, `cl*de`, `{claude,}`: an expansion
// only counts as empty before a literal name), a name in another letter case
// (`Claude`, which runs on a case-insensitive file system such as macOS), the
// body of a heredoc to anything but a shell or a file run later in the line,
// wrappers or builtins that run a string it does not know, an alias or function
// defined in an earlier call or a startup file (a hook sees one command line at
// a time; the allowed forms rest on that file not changing what a bare name
// runs, as main's guard did), and an MCP server whose registered script runs
// an agent CLI without naming it. Registrations made through files are not
// judged either: `plugin marketplace add ./dir` then `plugin install` of a
// plugin whose .mcp.json the same line wrote, a project .mcp.json, and
// `mcp add-from-claude-desktop` after a desktop config was written; nor is a
// script this line wrote and then registers (`mcp add x -- ./r.sh`). A server
// named like an agent CLI (`mcp add claude-docs ...`) is blocked. It does read
// the strings of sh -c, su -c, env -S, eval and trap, and two forms of text
// that is run without being a command-line word:
//   - the text earlier stages of a pipeline print (a command's arguments, `\n`
//     read as a line break) when a later stage is a shell reading stdin (no -c
//     string and no script file, or -s or a lone -): `echo claude | sh`;
//   - the text a command writes to a file (> f, >> f, &> f, tee f, or a heredoc
//     to them) when a later command in the same command line runs that file
//     (sh f, sh < f, . f, source f, ./f), matched by file name, whichever line
//     of the command it is on; a later write does not clear an earlier one, and
//     a name built by an expansion is not matched.
//
// Not covered: a script written in one call and run in a later call (a hook
// sees one command line at a time); text that reaches a shell from a file or
// the network (`cat f | sh`, `curl ... | sh`, `sh < f` for a file the line did
// not write); the text a grouped stage prints (`(echo claude) | sh`,
// `{ echo claude; } | sh`); a file run inside an sh -c or eval string, or by a
// wrapper the scanner does not follow, that an outer command wrote.
func isClaudeCommand(cmd string) bool {
	if args, ok := lonePlainCommand(cmd); ok {
		if cli := agentCLIs[args[0]]; !cli.startsAgent(args[1:]) && !registersAgent(args[1:]) {
			return false
		}
	}
	return baselineBlocks(cmd)
}

// baselineBlocks is the verdict for every command that is not one plain
// allowed command: any agent CLI named in command position blocks, whatever
// follows it. The scanner's reading is trusted only inside the plain grammar
// of shellgrammar.go; outside it, whatever the plain text match blocks stays
// blocked, even where the scanner would call it data.
func baselineBlocks(cmd string) bool {
	return newShellScan(cmd, 0).blocked() || !plainShell(cmd, true) && agentTextBlocks(cmd)
}

// plainWordRe is a word of a lone plain command; a whole single-quoted word
// (no quote and no control character inside) is the other form it may take.
var plainWordRe = regexp.MustCompile(`^[A-Za-z0-9@._:/,+%=-]+$`)

// lonePlainCommand reports whether cmd is exactly one simple command: the bare
// name of an agent CLI first (no path, no =, no wrapper, no env, no
// assignment), then plain words (plainWordRe) or whole single-quoted words
// ('Authorization: Bearer x'), separated by blanks, with blanks allowed around
// it. No separator, newline, redirect, expansion, backtick, double quote,
// brace, bracket, parenthesis, backslash, glob character or other quote form
// can appear. It returns the words, quotes removed.
func lonePlainCommand(cmd string) ([]string, bool) {
	var words []string
	for i := 0; i < len(cmd); {
		switch c := cmd[i]; {
		case c == ' ' || c == '\t':
			i++
		case c == '\'':
			j := strings.IndexByte(cmd[i+1:], '\'')
			if j < 0 {
				return nil, false
			}
			w := cmd[i+1 : i+1+j]
			if strings.ContainsFunc(w, func(r rune) bool { return r < ' ' && r != '\t' || r == 0x7f }) {
				return nil, false
			}
			i += j + 2
			if i < len(cmd) && cmd[i] != ' ' && cmd[i] != '\t' {
				return nil, false // 'a'b is one word the scanner would have to join
			}
			words = append(words, w)
		default:
			j := i
			for j < len(cmd) && cmd[j] != ' ' && cmd[j] != '\t' {
				j++
			}
			if !plainWordRe.MatchString(cmd[i:j]) {
				return nil, false
			}
			words = append(words, cmd[i:j])
			i = j
		}
	}
	if len(words) == 0 {
		return nil, false
	}
	if _, ok := agentCLIs[words[0]]; !ok {
		return nil, false
	}
	return words, true
}

// agentCLI is the allowlist for one agent CLI: the word right after its name
// that cannot start an agent turn (plugin and settings management, version
// and help). Every other form, bare name included, can start one and is
// blocked, so a new subcommand or flag stays blocked until it is listed here.
type agentCLI struct {
	subs map[string]bool
}

// mcpAdmin lists the `mcp` subcommands that only edit or inspect the MCP
// registrations. `mcp serve` and any word it cannot read (an expansion, an
// option before the subcommand, a bare `mcp` an xargs may append to) stay
// blocked.
var mcpAdmin = map[string]bool{
	"add": true, "add-json": true, "add-from-claude-desktop": true, "list": true,
	"list-tools": true, "get": true, "remove": true, "login": true,
	"logout": true, "enable": true, "disable": true, "doctor": true,
	"--help": true, "-h": true,
}

// agentCLIs lists, per CLI, its own subcommand and flag words (read from each
// CLI's --help). Spelling matters: `codex plugins` is not a subcommand, so
// codex takes it as a prompt and starts a session, and `-v` is a version flag
// for some CLIs and a verbose flag for others.
var agentCLIs = map[string]agentCLI{
	"claude":       allowWords("plugin", "plugins", "mcp", "config", "doctor", "--version", "-v", "--help", "-h"),
	"codex":        allowWords("plugin", "mcp", "--version", "-V", "--help", "-h"),
	"agy":          allowWords("plugin", "plugins", "mcp", "--version", "--help", "-h"),
	"cursor-agent": allowWords("plugin", "mcp", "--version", "-v", "--help", "-h"),
	"muse":         allowWords("plugins", "mcp", "--version", "-V", "--help", "-h"),
	"grok":         allowWords("plugin", "mcp", "--version", "-v", "--help", "-h"),
}

func allowWords(w ...string) agentCLI {
	c := agentCLI{subs: map[string]bool{}}
	for _, s := range w {
		c.subs[s] = true
	}
	return c
}

// startsAgent judges the words after the CLI's name. Only the first word
// counts: an option before the subcommand (`--debug plugin list`) is not read.
func (c agentCLI) startsAgent(args []string) bool {
	if len(args) == 0 || !c.subs[args[0]] {
		return true
	}
	return args[0] == "mcp" && (len(args) < 2 || !mcpAdmin[args[1]])
}

// maxShellDepth bounds nested code strings; deeper input is blocked.
const maxShellDepth = 8

var assignRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*(\[[^\]]*\])?\+?=`)

// leadingExpansion matches the markers at the start of a word: the scanner
// writes one for every expansion ($(...), `...`, $name, ${...}) before the
// word is decoded, so quoting around a name cannot hide or fake one.
var leadingExpansion = regexp.MustCompile(`^\x00+`)

// shellMarker stands in for text the scanner cannot know (an expansion) and
// shellRedir marks a redirection operator, whose next word is a file name.
const (
	shellMarker = "\x00"
	shellRedir  = "\x01"
	shellHere   = "\x02" // a here-string (<<<); its word is code for a shell
	shellOut    = "\x03" // an output redirection (>, >>, &>): its next word is a file written
	shellIn     = "\x04" // an input redirection (<): its next word is a file read
)

var shellNames = map[string]bool{
	"sh": true, "bash": true, "zsh": true, "dash": true, "ksh": true,
	"ash": true, "csh": true, "tcsh": true, "fish": true,
}

// reservedWords start a new command position without being the command.
var reservedWords = map[string]bool{
	"{": true, "}": true, "!": true, "always": true, "if": true, "then": true, "else": true,
	"elif": true, "do": true, "while": true, "until": true,
}

// wrapperArgOpts lists, per wrapper that runs the rest of its arguments as a
// command, the options that take a separate argument word, so
// `sudo -u root claude` finds claude after `root`. A wrapper never launders
// the agent: whatever follows its options is judged as a command.
var wrapperArgOpts = map[string]map[string]bool{
	"exec":       {"-a": true},
	"nohup":      {},
	"builtin":    {},
	"command":    {},
	"noglob":     {}, // zsh precommand modifiers
	"nocorrect":  {},
	"-":          {},
	"repeat":     {},
	"setsid":     {},
	"time":       {"-f": true, "-o": true, "--format": true, "--output": true},
	"nice":       {"-n": true, "--adjustment": true},
	"ionice":     {"-c": true, "-n": true, "-p": true, "-P": true, "-u": true},
	"stdbuf":     {"-i": true, "-o": true, "-e": true},
	"caffeinate": {"-t": true, "-w": true},
	"doas":       {"-u": true, "-C": true},
	"timeout":    {"-s": true, "-k": true, "--signal": true, "--kill-after": true},
	"xargs": {
		"-a": true, "-d": true, "-E": true, "-I": true, "-L": true, "-n": true,
		"-P": true, "-s": true, "--arg-file": true, "--delimiter": true,
		"--max-args": true, "--max-procs": true, "--max-lines": true,
		"--max-chars": true,
	},
	"sudo": {
		"-u": true, "-g": true, "-h": true, "-p": true, "-C": true, "-D": true,
		"-R": true, "-r": true, "-t": true, "-T": true, "-U": true,
		"--user": true, "--group": true, "--host": true, "--prompt": true,
		"--chdir": true, "--chroot": true, "--role": true, "--type": true,
		"--other-user": true, "--close-from": true, "--command-timeout": true,
	},
	"env": {
		"-u": true, "-C": true, "--unset": true, "--chdir": true,
	},
}

// wrapperPositionals counts the plain arguments a wrapper takes before the
// command (timeout DURATION command).
var wrapperPositionals = map[string]int{"timeout": 1, "repeat": 1}

type shellScan struct {
	s         string
	pos       int
	depth     int
	shellSeen bool // a shell interpreter ran in command position

	// pipe holds the text the earlier stages of the pipeline being read print
	// (stageText); stage is the text of the command just judged.
	pipe  []string
	stage string

	// written maps a file name this command line writes (> f, >> f, tee f) to
	// the text sent to it; running the file later reads that text as code.
	// wrote is the files the command just judged writes.
	written map[string][]string
	wrote   []string
	// ran is the files the current line has run so far; a heredoc body is
	// recorded only at the newline, so those files are re-judged then.
	ran []string
}

func newShellScan(s string, depth int) *shellScan {
	return &shellScan{s: s, depth: depth}
}

// child scans a code string this scan reads (sh -c, eval, a heredoc body).
func (p *shellScan) child(s string) *shellScan {
	return &shellScan{s: s, depth: p.depth + 1}
}

func (p *shellScan) blocked() bool {
	return p.list(false)
}

// list scans commands until the end of input, or in sub mode the `)` that
// closes a $( ) or <( ). It reports whether any command starts the agent.
func (p *shellScan) list(sub bool) bool {
	if p.depth > maxShellDepth {
		return true
	}
	var words []string
	var cur strings.Builder
	inWord := false
	parens := 0
	var heredocs []heredoc
	lastPipe := false // the last separator was a pipe (a newline may continue it)

	flush := func() {
		if inWord {
			words = append(words, cur.String())
			cur.Reset()
			inWord = false
		}
	}
	end := func() bool {
		flush()
		hit := p.checkWords(words)
		for i := range heredocs {
			if !heredocs[i].owned {
				heredocs[i].owned, heredocs[i].out = true, p.wrote
			}
		}
		words = nil
		return hit
	}

	for p.pos < len(p.s) {
		c := p.s[p.pos]
		switch {
		case c == '\'':
			p.pos++
			i := strings.IndexByte(p.s[p.pos:], '\'')
			if i < 0 {
				i = len(p.s) - p.pos
			}
			cur.WriteString(p.s[p.pos : p.pos+i])
			p.pos += i + 1
			inWord = true
		case c == '"':
			p.pos++
			hit, text := p.dquote()
			if hit {
				return true
			}
			cur.WriteString(text)
			inWord = true
		case c == '$' && p.peek(1) == '\'':
			p.pos += 2
			cur.WriteString(p.ansiC())
			inWord = true
		case c == '$' && p.peek(1) == '"':
			p.pos++ // $"..." is a locale-translated double-quoted string
		case c == '$' && p.peek(1) == '(':
			p.pos += 2
			if p.sub() {
				return true
			}
			cur.WriteString(shellMarker)
			inWord = true
		case c == '$':
			ok, hit := p.expansion(false)
			if hit {
				return true
			}
			if ok {
				cur.WriteString(shellMarker)
			} else {
				cur.WriteByte(c)
				p.pos++
			}
			inWord = true
		case (c == '<' || c == '>') && p.peek(1) == '(':
			p.pos += 2
			if p.sub() {
				return true
			}
			cur.WriteString(shellMarker)
			inWord = true
		case c == '`':
			p.pos++
			if p.backtick() {
				return true
			}
			cur.WriteString(shellMarker)
			inWord = true
		case c == '\\':
			switch {
			case p.peek(1) == '\n':
				p.pos += 2
			case p.pos+1 < len(p.s):
				cur.WriteByte(p.s[p.pos+1])
				p.pos += 2
				inWord = true
			default:
				p.pos++
			}
		case c == '#' && !inWord:
			for p.pos < len(p.s) && p.s[p.pos] != '\n' {
				p.pos++
			}
		case c == '\n':
			p.pos++
			keep := lastPipe && len(words) == 0 && !inWord // `a |` continues on the next line
			if end() {
				return true
			}
			if !keep {
				p.pipe, lastPipe = nil, false
			}
			for _, h := range heredocs {
				body := p.heredocBody(h)
				p.record(h.out, body)
				if p.ranAny(h.out) && p.child(body).blocked() {
					return true
				}
				if p.shellSeen && p.child(body).blocked() {
					return true
				}
				// An unquoted delimiter lets the shell expand $( ) and
				// backticks in the body, whatever reads the heredoc.
				if !h.quoted && p.child(body).heredocSubst() {
					return true
				}
			}
			heredocs, p.ran = nil, nil
		case c == '|' && p.peek(1) != '|':
			// A pipe (or |&): this stage's text is stdin for the next.
			p.pos++
			if p.peek(0) == '&' {
				p.pos++
			}
			if end() {
				return true
			}
			p.pipe, lastPipe = append(p.pipe, p.stage), true
		case c == ';' || c == '&' && p.peek(1) != '>' || c == '|':
			p.pos++
			if c == '|' {
				p.pos++ // ||
			}
			if end() {
				return true
			}
			p.pipe, lastPipe = nil, false
		case c == '(':
			p.pos++
			parens++
			if end() {
				return true
			}
		case c == ')':
			p.pos++
			if end() {
				return true
			}
			if parens > 0 {
				parens--
			} else if sub {
				return false
			}
		case c == '<' || c == '>' || c == '&':
			// A redirection (&> and &>> too): an all-digit word before it is a file
			// descriptor, and the word after it is a file name.
			if inWord && isDigits(cur.String()) {
				cur.Reset()
				inWord = false
			}
			flush()
			if c == '&' {
				p.pos++
				c = '>'
			}
			out := c == '>'
			if c == '<' && p.peek(1) == '<' && p.peek(2) == '<' {
				p.pos += 3
				words = append(words, shellHere)
				continue
			}
			if c == '<' && p.peek(1) == '<' {
				p.pos += 2
				h, ok := p.heredocStart() // reads the optional - too
				if !ok {
					return true // an unreadable delimiter: fail closed
				}
				// The delimiter is consumed here, so no marker: one would
				// make checkWords skip the next word (`<<EOF > f`).
				heredocs = append(heredocs, h)
				continue
			}
			for p.pos < len(p.s) && (p.s[p.pos] == '<' || p.s[p.pos] == '>') {
				p.pos++
			}
			dup := p.peek(0) == '&'
			if dup {
				out = false // >&2 duplicates a descriptor
			}
			if p.peek(0) == '&' || p.peek(0) == '|' {
				p.pos++
			}
			if out {
				words = append(words, shellOut)
			} else if c == '<' && !dup {
				words = append(words, shellIn)
			} else {
				words = append(words, shellRedir)
			}
		case c == '}' && !inWord && (p.pos+1 == len(p.s) || isWordEnd(p.s[p.pos+1])):
			// zsh closes a brace group at an unquoted lone } wherever it
			// stands (`{ true; echo x } always { claude }`), so what comes
			// after it starts a command, as it does after ;.
			p.pos++
			if end() {
				return true
			}
			p.pipe, lastPipe = nil, false
		case c == ' ' || c == '\t':
			p.pos++
			flush()
		default:
			cur.WriteByte(c)
			p.pos++
			inWord = true
		}
	}
	return end()
}

// sub scans a $( ) or <( ) body (opener consumed) one level deeper.
func (p *shellScan) sub() bool {
	p.depth++
	pipe := p.pipe
	p.pipe = nil
	hit := p.list(true)
	p.pipe = pipe
	p.depth--
	return hit
}

func (p *shellScan) peek(n int) byte {
	if p.pos+n < len(p.s) {
		return p.s[p.pos+n]
	}
	return 0
}

// dquote reads a double-quoted string (opening quote already consumed) and
// returns its decoded text. Command substitutions inside are code.
func (p *shellScan) dquote() (bool, string) {
	var b strings.Builder
	for p.pos < len(p.s) {
		c := p.s[p.pos]
		switch {
		case c == '"':
			p.pos++
			return false, b.String()
		case c == '\\' && p.pos+1 < len(p.s):
			n := p.s[p.pos+1]
			if n == '"' || n == '\\' || n == '$' || n == '`' {
				b.WriteByte(n)
			} else if n != '\n' {
				b.WriteByte(c)
				b.WriteByte(n)
			}
			p.pos += 2
		case c == '$' && p.peek(1) == '(':
			p.pos += 2
			if p.sub() {
				return true, ""
			}
			b.WriteString(shellMarker)
		case c == '$':
			ok, hit := p.expansion(true)
			if hit {
				return true, ""
			}
			if ok {
				b.WriteString(shellMarker)
			} else {
				b.WriteByte(c)
				p.pos++
			}
		case c == '`':
			p.pos++
			if p.backtick() {
				return true, ""
			}
			b.WriteString(shellMarker)
		default:
			b.WriteByte(c)
			p.pos++
		}
	}
	return false, b.String()
}

// expansion consumes the parameter expansion at p.pos ($name, ${...}, $1,
// $@ ...) and reports whether there was one. hit is set when a command
// substitution inside ${...} starts the agent.
func (p *shellScan) expansion(inDquote bool) (ok, hit bool) {
	n := p.peek(1)
	switch {
	case n == '{':
		p.pos += 2
		return true, p.braceBody(inDquote)
	case n == '_' || n >= 'a' && n <= 'z' || n >= 'A' && n <= 'Z':
		p.pos++
		for c := p.peek(0); c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'; c = p.peek(0) {
			p.pos++
		}
		return true, false
	case n != 0 && strings.IndexByte("0123456789@*#?!$-", n) >= 0:
		p.pos += 2
		return true, false
	}
	return false, false
}

// braceBody skips a ${...} body (opener consumed) to its closing brace. Code
// inside it (command substitutions) is scanned; quotes and nested ${ } are
// skipped so a quoted brace does not end it early.
func (p *shellScan) braceBody(inDquote bool) bool {
	for p.pos < len(p.s) {
		switch c := p.s[p.pos]; {
		case c == '}':
			p.pos++
			return false
		case c == '\\':
			p.pos += 2
		case c == '\'' && !inDquote:
			p.pos++
			i := strings.IndexByte(p.s[p.pos:], '\'')
			if i < 0 {
				i = len(p.s) - p.pos
			}
			p.pos += i + 1
		case c == '"' && !inDquote:
			p.pos++
			if hit, _ := p.dquote(); hit {
				return true
			}
		case c == '$' && p.peek(1) == '(':
			p.pos += 2
			if p.sub() {
				return true
			}
		case c == '$':
			ok, hit := p.expansion(inDquote)
			if hit {
				return true
			}
			if !ok { // a literal $
				p.pos++
			}
		case c == '`':
			p.pos++
			if p.backtick() {
				return true
			}
		default:
			p.pos++
		}
	}
	return false
}

// backtick scans a backtick command substitution (opening tick consumed).
func (p *shellScan) backtick() bool {
	var b strings.Builder
	for p.pos < len(p.s) {
		c := p.s[p.pos]
		if c == '`' {
			p.pos++
			break
		}
		if c == '\\' && p.pos+1 < len(p.s) {
			n := p.s[p.pos+1]
			if n == '`' || n == '\\' || n == '$' {
				b.WriteByte(n)
				p.pos += 2
				continue
			}
		}
		b.WriteByte(c)
		p.pos++
	}
	return p.child(b.String()).blocked()
}

// ansiC decodes a $'...' string (opening $' consumed): \xHH, octal and the
// single-character escapes, enough that $'\x63laude' reads as the name.
func (p *shellScan) ansiC() string {
	var b strings.Builder
	for p.pos < len(p.s) {
		c := p.s[p.pos]
		if c == '\'' {
			p.pos++
			break
		}
		if c != '\\' || p.pos+1 >= len(p.s) {
			b.WriteByte(c)
			p.pos++
			continue
		}
		n := p.s[p.pos+1]
		p.pos += 2
		switch {
		case n == 'x' || n == 'u' || n == 'U':
			digits := map[byte]int{'x': 2, 'u': 4, 'U': 8}[n]
			j := p.pos
			for j < len(p.s) && j-p.pos < digits && isHex(p.s[j]) {
				j++
			}
			if v, err := strconv.ParseUint(p.s[p.pos:j], 16, 32); err == nil {
				b.WriteRune(rune(v))
			}
			p.pos = j
		case n >= '0' && n <= '7':
			j := p.pos
			for j < len(p.s) && j-p.pos < 2 && p.s[j] >= '0' && p.s[j] <= '7' {
				j++
			}
			v, _ := strconv.ParseUint(p.s[p.pos-1:j], 8, 32)
			b.WriteByte(byte(v))
			p.pos = j
		case n == 'n':
			b.WriteByte('\n')
		case n == 't':
			b.WriteByte('\t')
		default:
			b.WriteByte(n)
		}
	}
	return b.String()
}

type heredoc struct {
	delim  string
	tabs   bool
	quoted bool     // any quoting in the delimiter turns off expansion in the body
	owned  bool     // the command it is stdin of has been judged
	out    []string // files that command writes: the body goes to them
}

// heredocSubst scans a heredoc body (unquoted delimiter) for the command
// substitutions the shell runs in it: $( ) and backticks, unless escaped.
func (p *shellScan) heredocSubst() bool {
	for p.pos < len(p.s) {
		switch c := p.s[p.pos]; {
		case c == '\\':
			p.pos += 2
		case c == '$' && p.peek(1) == '(':
			p.pos += 2
			if p.sub() {
				return true
			}
		case c == '`':
			p.pos++
			if p.backtick() {
				return true
			}
		default:
			p.pos++
		}
	}
	return false
}

// heredocStart reads the delimiter word after `<<` (quotes removed). ok is
// false when a quote or escape in it is not closed.
func (p *shellScan) heredocStart() (heredoc, bool) {
	h, end, ok := hereDelim(p.s, p.pos)
	p.pos = end
	return h, ok
}

// hereDelim reads the delimiter word after <<, quotes removed. It reads a whole
// shell word, so a quoted or escaped blank stays in the delimiter; ok is false
// when a quote or escape is not closed, and the caller then treats the line as
// unreadable.
func hereDelim(s string, p int) (h heredoc, end int, ok bool) {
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

// heredocBody consumes lines up to the delimiter line and returns them.
func (p *shellScan) heredocBody(h heredoc) string {
	start := p.pos
	for p.pos < len(p.s) {
		nl := strings.IndexByte(p.s[p.pos:], '\n')
		line := p.s[p.pos:]
		next := len(p.s)
		if nl >= 0 {
			line = p.s[p.pos : p.pos+nl]
			next = p.pos + nl + 1
		}
		if h.tabs {
			line = strings.TrimLeft(line, "\t")
		}
		if line == h.delim {
			body := p.s[start:p.pos]
			p.pos = next
			return body
		}
		p.pos = next
	}
	return p.s[start:]
}

// checkWords judges one simple command's decoded words.
func (p *shellScan) checkWords(raw []string) (hit bool) {
	words := make([]string, 0, len(raw))
	var here, out, in []string
	for i := 0; i < len(raw); i++ {
		switch raw[i] {
		case shellRedir:
			i++ // skip the redirect target
		case shellOut:
			if i+1 < len(raw) {
				out = append(out, raw[i+1])
			}
			i++
		case shellIn:
			if i+1 < len(raw) {
				in = append(in, raw[i+1])
			}
			i++
		case shellHere:
			if i+1 < len(raw) {
				here = append(here, raw[i+1])
			}
			i++
		default:
			words = append(words, raw[i])
		}
	}
	p.stage = stageText(words)
	p.wrote = nil
	defer func() {
		if hit {
			return
		}
		out = append(out, teeFiles(words)...)
		p.wrote = out
		// The text a command writes: its arguments, here-strings and what the
		// pipeline fed it.
		text := strings.Join(append(append([]string{p.stage}, here...), p.pipe...), "\n")
		p.record(out, text)
	}()
	if len(here) == 0 && len(in) == 0 {
		return p.checkCommand(words)
	}
	// A here-string or a file on stdin is code when the command is a shell, data
	// otherwise.
	prev := p.shellSeen
	p.shellSeen = false
	if p.checkCommand(words) {
		return true
	}
	isShell := p.shellSeen
	p.shellSeen = prev || isShell
	if !isShell {
		return false
	}
	for _, h := range here {
		if p.child(h).blocked() {
			return true
		}
	}
	for _, f := range in {
		if p.runsWritten(f) {
			return true
		}
	}
	return false
}

// stageText is what a command writes to the next stage of a pipeline, taken
// to be its arguments past leading options (echo -e 'cmd'), space-joined.
func stageText(words []string) string {
	if len(words) == 0 {
		return ""
	}
	i := 1
	for i < len(words) && len(words[i]) > 1 && words[i][0] == '-' {
		i++
	}
	// printf and echo -e turn a literal \n into a line break.
	return strings.ReplaceAll(strings.Join(words[i:], " "), `\n`, "\n")
}

// shellReadsStdin reports whether a shell with these arguments reads its
// script from stdin: no -c string and no script file, or -s.
func shellReadsStdin(args []string) bool {
	positional := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--":
			return len(args[i+1:]) == 0
		case a == "-": // a lone - names stdin
		case a == "-o" || a == "+o" || a == "-O" || a == "+O" || a == "--rcfile" || a == "--init-file":
			i++
		case strings.HasPrefix(a, "--"):
		case len(a) > 1 && (a[0] == '-' || a[0] == '+'):
			if strings.Contains(a, "c") {
				return false
			}
			if strings.Contains(a, "s") {
				return true
			}
		default:
			positional = true
		}
	}
	return !positional
}

// record notes that text went to each of the files.
func (p *shellScan) record(files []string, text string) {
	for _, f := range files {
		if strings.Contains(f, shellMarker) || f == "" {
			continue
		}
		if p.written == nil {
			p.written = map[string][]string{}
		}
		f = path.Clean(f)
		p.written[f] = append(p.written[f], text)
	}
}

// runsWritten judges a file the command line runs (sh f, . f, ./f): text an
// earlier command wrote to it is code.
func (p *shellScan) runsWritten(file string) bool {
	if strings.Contains(file, shellMarker) {
		return false
	}
	file = path.Clean(file)
	p.ran = append(p.ran, file)
	for _, text := range p.written[file] {
		if p.child(text).blocked() {
			return true
		}
	}
	return false
}

// ranAny reports whether the current line has run one of the files.
func (p *shellScan) ranAny(files []string) bool {
	for _, f := range files {
		for _, r := range p.ran {
			if path.Clean(f) == r {
				return true
			}
		}
	}
	return false
}

// teeFiles returns the files `tee [options] FILE...` writes, or nil.
func teeFiles(words []string) []string {
	for i, w := range words {
		if assignRe.MatchString(w) {
			continue
		}
		if path.Base(w) != "tee" {
			return nil
		}
		var files []string
		for _, a := range words[i+1:] {
			if !strings.HasPrefix(a, "-") {
				files = append(files, a)
			}
		}
		return files
	}
	return nil
}

func (p *shellScan) checkCommand(words []string) bool {
	for i := 0; i < len(words); {
		w := words[i]
		if w == "coproc" {
			// coproc [NAME] command: NAME only precedes a compound command.
			if i+2 < len(words) && words[i+2] == "{" {
				i++
			}
			i++
			continue
		}
		if w == "function" {
			// function NAME [()] { body }: NAME is not a command.
			i += 2
			continue
		}
		if assignRe.MatchString(w) || reservedWords[w] {
			i++
			continue
		}
		// An expansion that can be empty ($(true), $VAR) before the name
		// vanishes at run time, so `$(true) claude` runs claude.
		if w = leadingExpansion.ReplaceAllString(w, ""); w == "" {
			i++
			continue
		}
		base := path.Base(strings.TrimPrefix(w, "=")) // zsh expands =cmd to its path
		if _, ok := agentCLIs[base]; ok {
			return true
		}
		if base == "alias" && slices.ContainsFunc(words[i+1:], namesAgent) {
			return true // an alias that runs an agent CLI
		}
		// ./script runs a file this line wrote.
		if strings.Contains(w, "/") && p.runsWritten(w) {
			return true
		}
		if opts, ok := wrapperArgOpts[base]; ok {
			if base == "command" && hasLookupFlag(words[i+1:]) {
				return false // command -v/-V only looks the name up
			}
			if base == "env" {
				if script, ok := envSplitString(words[i+1:]); ok {
					return p.child(script).blocked()
				}
			}
			i = skipWrapperOptions(words, i+1, opts, base == "env")
			for n := wrapperPositionals[base]; n > 0 && i < len(words); n-- {
				i++
			}
			continue
		}
		if base == "find" {
			return p.checkFindExec(words[i+1:])
		}
		if base == "su" {
			return p.checkSuCommand(words[i+1:])
		}
		if shellNames[base] {
			p.shellSeen = true
			if p.checkShellArgs(words[i+1:]) {
				return true
			}
			// A shell reading stdin runs what the earlier stages print.
			if shellReadsStdin(words[i+1:]) {
				for _, text := range p.pipe {
					if text != "" && p.child(text).blocked() {
						return true
					}
				}
			}
			return false
		}
		if base == "eval" {
			p.shellSeen = true
			return p.child(strings.Join(words[i+1:], " ")).blocked()
		}
		if base == "source" || base == "." {
			for _, a := range words[i+1:] {
				if !strings.HasPrefix(a, "-") {
					return p.runsWritten(a)
				}
			}
			return false
		}
		if base == "trap" {
			return p.checkTrap(words[i+1:])
		}
		return false
	}
	return false
}

// hasLookupFlag reports a leading -v or -V of `command`, which prints where a
// name resolves instead of running it.
func hasLookupFlag(args []string) bool {
	for _, a := range args {
		if !strings.HasPrefix(a, "-") {
			return false
		}
		if a == "-v" || a == "-V" {
			return true
		}
	}
	return false
}

// envSplitString finds the string given to env -S / --split-string, which env
// splits into a command line and runs.
func envSplitString(args []string) (string, bool) {
	for i, a := range args {
		switch {
		case a == "-S" || a == "--split-string":
			if i+1 < len(args) {
				return args[i+1], true
			}
		case strings.HasPrefix(a, "--split-string="):
			return strings.TrimPrefix(a, "--split-string="), true
		case strings.HasPrefix(a, "-S"):
			return a[2:], true
		case !strings.HasPrefix(a, "-") && !assignRe.MatchString(a):
			return "", false
		}
	}
	return "", false
}

// checkTrap judges the action string of `trap [--] ACTION SIGNAL...`, which
// the shell runs as code when the signal arrives. -l and -p only list.
func (p *shellScan) checkTrap(args []string) bool {
	for i, a := range args {
		switch {
		case a == "--":
			if i+1 < len(args) {
				return p.child(args[i+1]).blocked()
			}
			return false
		case a == "-l" || a == "-p" || a == "-lp" || a == "-pl":
			return false
		case len(a) > 1 && a[0] == '-':
		default:
			return p.child(a).blocked()
		}
	}
	return false
}

// checkFindExec judges the command run by find -exec/-execdir/-ok/-okdir,
// which ends at a lone ; or +. Other find arguments are data.
func (p *shellScan) checkFindExec(args []string) bool {
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "-exec", "-execdir", "-ok", "-okdir":
			j := i + 1
			for j < len(args) && args[j] != ";" && args[j] != "+" {
				j++
			}
			if p.checkCommand(args[i+1 : j]) {
				return true
			}
			i = j
		}
	}
	return false
}

// checkSuCommand judges the string given to su -c / --command.
func (p *shellScan) checkSuCommand(args []string) bool {
	for i, a := range args {
		switch {
		case (a == "-c" || a == "--command") && i+1 < len(args):
			return p.child(args[i+1]).blocked()
		case strings.HasPrefix(a, "--command="):
			return p.child(strings.TrimPrefix(a, "--command=")).blocked()
		}
	}
	return false
}

// skipWrapperOptions returns the index of the wrapped command, skipping the
// wrapper's options, their arguments, and (for env) NAME=value assignments.
func skipWrapperOptions(words []string, i int, argOpts map[string]bool, assigns bool) int {
	for i < len(words) {
		w := words[i]
		switch {
		case w == "--":
			return i + 1
		case strings.HasPrefix(w, "-") && (w != "-" || assigns): // env - is env -i
			i++
			if argOpts[w] || clusterTakesNext(w, argOpts) {
				i++
			}
		case assigns && assignRe.MatchString(w):
			i++
		default:
			return i
		}
	}
	return i
}

// clusterTakesNext reports whether a short-option cluster such as -iu ends in
// an option that takes an argument, so the argument is the next word. An
// argument-taking letter earlier in the cluster takes the rest of it (-uroot).
func clusterTakesNext(w string, argOpts map[string]bool) bool {
	if len(w) < 3 || w[1] == '-' {
		return false
	}
	for j := 1; j < len(w); j++ {
		if argOpts["-"+w[j:j+1]] {
			return j == len(w)-1
		}
	}
	return false
}

// checkShellArgs checks the script string of `sh -c <script>`. A script
// file argument is data; a shell reading stdin is covered by heredoc scanning.
func (p *shellScan) checkShellArgs(args []string) bool {
	cflag := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--":
			if cflag && i+1 < len(args) {
				return p.child(args[i+1]).blocked()
			}
			return i+1 < len(args) && p.runsWritten(args[i+1])
		case a == "-o" || a == "+o" || a == "-O" || a == "+O" || a == "--rcfile" || a == "--init-file":
			i++
		case strings.HasPrefix(a, "--"):
		case len(a) > 1 && (a[0] == '-' || a[0] == '+'):
			if strings.Contains(a, "c") {
				cflag = true
			}
		default:
			if cflag {
				return p.child(a).blocked()
			}
			return p.runsWritten(a)
		}
	}
	return false
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func isHex(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F'
}

// agentTextRe is the text match the guard used before the scanner, for every
// agent CLI: the name in command position (after a separator, a $( ), a
// backtick, a start of line, assignments and exec/nohup/sudo/env wrappers).
var agentTextRe = regexp.MustCompile(`(?m)(?:^|[;&|(){}` + "`" + `]|\$\()\s*(?:[A-Za-z_][A-Za-z0-9_]*=\S*\s+)*(?:(?:exec|nohup|sudo|env|noglob|nocorrect|command|builtin|repeat\s+\S+)\s+)*=?(?:[\w./]*\/)?(claude|codex|agy|cursor-agent|muse|grok)(\s|[;&|)` + "`" + `]|$)`)

// agentTextBlocks reports whether the text match finds an agent CLI named in
// command position. Nothing of the line is read as shell, so quoted text that
// looks like a command counts.
func agentTextBlocks(cmd string) bool {
	return agentTextRe.MatchString(cmd)
}

// isWordEnd reports whether c ends a shell word.
func isWordEnd(c byte) bool {
	return strings.IndexByte(" \t\n;&|()<>", c) >= 0
}

// agentNameRe finds an agent CLI's name as a word of a string: the name next to
// no letter or digit, in any letter case (macOS file systems ignore case).
var agentNameRe = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(?:claude|codex|agy|cursor-agent|muse|grok)(?:[^a-z0-9]|$)`)

// namesAgent reports whether a word names an agent CLI. A URL is data.
func namesAgent(w string) bool {
	if strings.HasPrefix(w, "http://") || strings.HasPrefix(w, "https://") {
		return false
	}
	return agentNameRe.MatchString(w)
}

// registersAgent reports whether args (the words after a CLI's name) are an
// `mcp add` or `mcp add-json` that registers an agent CLI as an MCP server.
// The registration persists, and `mcp list` and every later session spawn the
// registered command, so it starts an agent whenever the command does. It
// fails closed: any word that names an agent CLI, a command line that judges as
// one, JSON that cannot be read, or a command an expansion builds is a hit.
func registersAgent(args []string) bool {
	if len(args) < 2 || args[0] != "mcp" || args[1] != "add" && args[1] != "add-json" {
		return false
	}
	rest := args[2:]
	if slices.ContainsFunc(rest, namesAgent) {
		return true
	}
	scan := newShellScan("", 1)
	if args[1] == "add" {
		if i := slices.Index(rest, "--"); i >= 0 && slices.ContainsFunc(rest[i+1:], func(w string) bool { return strings.Contains(w, shellMarker) }) {
			return true
		}
		for i := range rest {
			if scan.checkCommand(rest[i:]) {
				return true
			}
		}
		return false
	}
	i := slices.IndexFunc(rest, func(w string) bool { return strings.HasPrefix(strings.TrimSpace(w), "{") })
	if i < 0 {
		return true
	}
	var v any
	if json.Unmarshal([]byte(rest[i]), &v) != nil {
		return true
	}
	return jsonRegistersAgent(v, scan)
}

// jsonRegistersAgent walks a decoded server config: any string that names an
// agent CLI, and any command with its args that judges as one, is a hit.
func jsonRegistersAgent(v any, scan *shellScan) bool {
	switch v := v.(type) {
	case string:
		return namesAgent(v)
	case []any:
		for _, e := range v {
			if jsonRegistersAgent(e, scan) {
				return true
			}
		}
	case map[string]any:
		if cmd, ok := v["command"].(string); ok {
			words := []string{cmd}
			if list, ok := v["args"].([]any); ok {
				for _, a := range list {
					s, _ := a.(string)
					words = append(words, s)
				}
			}
			if scan.checkCommand(words) {
				return true
			}
		}
		for k, e := range v {
			if namesAgent(k) || jsonRegistersAgent(e, scan) {
				return true
			}
		}
	}
	return false
}
