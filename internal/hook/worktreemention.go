package hook

import (
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"mvdan.cc/sh/v3/syntax"
)

// maxMentionLen bounds the time spent parsing: the hook client gives up after
// 1.5 s, and the call it asked about then runs.
const maxMentionLen = 32 << 10

var (
	// plainWord is an unquoted word every shell reads as itself: no glob, brace,
	// tilde, history, escape or non-ASCII blank. zsh expands a leading =.
	plainWord = regexp.MustCompile(`^[\w./,:@%+-][\w./,:@%+=-]*$`)
	// plainComment also holds nothing that would act if # started no comment,
	// as in an interactive zsh.
	plainComment = regexp.MustCompile(`^[\w ./,:@%+=#-]*$`)
	hereDelim    = regexp.MustCompile(`^\w+$`)
	// searchOption is what grep and rg may be given. grep can be ugrep, which
	// runs --filter, --pager and --view commands; rg runs --pre, --hostname-bin
	// and, for -z, a decompressor.
	searchOption = regexp.MustCompile(`^(-[ABCEFHILNRSUceghilmnoqrstuvwx0-9]+|` +
		`--(include|exclude|exclude-dir|glob|type|color)=.*|` +
		`--(color|hidden|no-heading|no-ignore|fixed-strings|line-number|ignore-case|files-with-matches|count))$`)
	catOption = regexp.MustCompile(`^-[benstuv]*$`)
)

// onlyMentions reports whether running cmd can do nothing but print, search or
// commit text: every command in it is echo, printf, grep, rg, cat or git commit
// with a message, called with literal words. The guard asks it only after the
// text match, so false means "blocked", and anything unknown is false.
//
// Both grammars must agree, because the agent's shell is bash or zsh. A name
// redefined before this command line (an alias or function in the user's
// profile, a script on PATH) is out of reach here.
func onlyMentions(cmd string) (ok bool) {
	// A parser panic would fail the hook, and a failed hook lets the call run.
	defer func() {
		if recover() != nil {
			ok = false
		}
	}()
	if len(cmd) > maxMentionLen || !utf8.ValidString(cmd) ||
		strings.ContainsFunc(cmd, func(r rune) bool { return r < ' ' && r != '\n' || r == 0x7f }) ||
		strings.Contains(cmd, "\\\n") ||
		// History expansion, should the shell be interactive.
		strings.Contains(cmd, "!") || strings.Contains("\n"+cmd, "\n^") {
		return false
	}
	var words [2][]string
	for i, lang := range []syntax.LangVariant{syntax.LangBash, syntax.LangZsh} {
		file, err := syntax.NewParser(syntax.Variant(lang), syntax.KeepComments(true)).Parse(strings.NewReader(cmd), "")
		if err != nil || !plainComments(file.Last) {
			return false
		}
		m := mentions{src: cmd}
		for _, s := range file.Stmts {
			if !m.stmt(s) {
				return false
			}
		}
		words[i] = m.words
	}
	return slices.Equal(words[0], words[1])
}

// mentions checks one parse of src and collects the words it read.
type mentions struct {
	src   string
	words []string
}

func plainComments(cs []syntax.Comment) bool {
	return !slices.ContainsFunc(cs, func(c syntax.Comment) bool { return !plainComment.MatchString(c.Text) })
}

func (m *mentions) stmt(s *syntax.Stmt) bool {
	if s.Negated || s.Background || s.Coprocess || s.Disown || !plainComments(s.Comments) {
		return false
	}
	switch c := s.Cmd.(type) {
	case *syntax.BinaryCmd:
		return len(s.Redirs) == 0 && c.Op != syntax.PipeAll && m.stmt(c.X) && m.stmt(c.Y)
	case *syntax.CallExpr:
		if len(c.Assigns) > 0 || len(c.Args) == 0 {
			return false
		}
		args := make([]string, len(c.Args))
		for i, w := range c.Args {
			var ok bool
			if args[i], ok = literal(w); !ok {
				return false
			}
		}
		// The name, and git's subcommand, must be bare words.
		name := c.Args[0].Lit()
		if name == "git" && (len(args) < 2 || c.Args[1].Lit() != "commit") || !harmlessCall(name, args[1:]) {
			return false
		}
		m.words = append(append(m.words, args...), "\n")
		return m.redirects(s.Redirs, name)
	}
	return false
}

// literal returns the value of a word made only of plain unquoted text, '..'
// and ".." without expansions or escapes.
func literal(w *syntax.Word) (string, bool) {
	var b strings.Builder
	for i, part := range w.Parts {
		switch p := part.(type) {
		case *syntax.Lit:
			// After a quoted part a leading = is no longer leading.
			if !plainWord.MatchString(p.Value) && (i == 0 || !plainWord.MatchString("x"+p.Value)) {
				return "", false
			}
			b.WriteString(p.Value)
		case *syntax.SglQuoted:
			if p.Dollar {
				return "", false
			}
			b.WriteString(p.Value)
		case *syntax.DblQuoted:
			if p.Dollar {
				return "", false
			}
			for _, q := range p.Parts {
				lit, ok := q.(*syntax.Lit)
				if !ok || strings.ContainsAny(lit.Value, "\\$`") {
					return "", false
				}
				b.WriteString(lit.Value)
			}
		default:
			return "", false
		}
	}
	return b.String(), true
}

// harmlessCall reports whether name, called with the literal args, only prints,
// searches or commits. Options are judged wherever they stand, even after --,
// because -- can be the value of the option before it.
func harmlessCall(name string, args []string) bool {
	onlyOptions := func(allowed *regexp.Regexp) bool {
		return !slices.ContainsFunc(args, func(a string) bool {
			return strings.HasPrefix(a, "-") && !allowed.MatchString(a)
		})
	}
	switch name {
	case "echo":
		return true
	case "printf":
		// -v assigns a variable. So does %n, and zsh evaluates the arguments of
		// %n and of a * width as arithmetic, which runs an a[$(cmd)] subscript.
		// zsh also decodes escapes before it reads directives (\u0025n is %n), so
		// the format may hold only %%, %s, \n and \t, and no other % or backslash.
		if len(args) == 0 || strings.HasPrefix(args[0], "-") {
			return false
		}
		return !strings.ContainsAny(strings.NewReplacer("%%", "", "%s", "", `\n`, "", `\t`, "").Replace(args[0]), `%\`)
	case "grep", "rg":
		return onlyOptions(searchOption)
	case "cat":
		return onlyOptions(catOption)
	case "git":
		return messageCommit(args[1:])
	}
	return false
}

// messageCommit reports whether args give git commit its message and nothing
// else but --all and --quiet, so that it opens no editor or pager.
func messageCommit(args []string) bool {
	message := false
	for i := 0; i < len(args); i++ {
		switch a := args[i]; a {
		case "-a", "--all", "-q", "--quiet":
		case "-m", "-am", "--message", "-F", "--file":
			i++ // the next word is the value, whatever it looks like
			if i == len(args) {
				return false
			}
			message = true
		default:
			if !strings.HasPrefix(a, "--message=") && !strings.HasPrefix(a, "--file=") {
				return false
			}
			message = true
		}
	}
	return message
}

// redirects allows output to /dev/null, and one heredoc into cat or git commit.
func (m *mentions) redirects(rs []*syntax.Redirect, name string) bool {
	heredoc := false
	for _, r := range rs {
		if r.N != nil && r.N.Value != "1" && r.N.Value != "2" {
			return false
		}
		switch r.Op {
		case syntax.RdrOut, syntax.AppOut, syntax.RdrAll:
			if r.Word.Lit() != "/dev/null" {
				return false
			}
		case syntax.Hdoc:
			if heredoc || r.N != nil || name != "cat" && name != "git" || !m.heredoc(r) {
				return false
			}
			heredoc = true
		default:
			return false
		}
	}
	return true
}

// heredoc checks the body the parser found against the source itself: it starts
// on the line after <<, and ends at the first line that is the delimiter.
func (m *mentions) heredoc(r *syntax.Redirect) bool {
	delim, ok := literal(r.Word)
	if !ok || !hereDelim.MatchString(delim) || r.Hdoc == nil || len(r.Hdoc.Parts) != 1 {
		return false
	}
	body, ok := r.Hdoc.Parts[0].(*syntax.Lit)
	if !ok || r.Word.Lit() != "" && strings.ContainsAny(body.Value, "\\$`") {
		return false
	}
	_, rest, _ := strings.Cut(m.src[r.OpPos.Offset():], "\n")
	text, _, found := strings.Cut("\n"+rest+"\n", "\n"+delim+"\n")
	m.words = append(m.words, body.Value)
	return found && text+"\n" == "\n"+body.Value
}
