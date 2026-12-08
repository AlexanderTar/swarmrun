package hook

import (
	"regexp"
	"strings"
)

// Both guards read shell text with a scanner of their own, and a scanner that
// reads a form differently from the shell can be talked into treating real
// code as data. So a scanner's reading is trusted only for a command line that
// fits a small grammar defined here by what it leaves out; a line outside it
// gets the plain text match its guard always had, which no reading can loosen.
//
// plainShell is the part both guards need: no control character that the
// shell takes as part of a word, no $'..' or $".." (their quote removal
// changes what a word is), no (( or [[ (arithmetic text, where # and ) are not
// what they look like), and every heredoc delimiter a plain word.
func plainShell(cmd string, tabs bool) bool {
	for i := 0; i < len(cmd); i++ {
		c := cmd[i]
		if c == 0x7f || c < 0x20 && c != '\n' && !(c == '\t' && (tabs || leadingTab(cmd, i))) {
			return false
		}
	}
	for _, bad := range []string{"$'", "$\"", "((", "[["} {
		if strings.Contains(cmd, bad) {
			return false
		}
	}
	return plainHeredocs(cmd)
}

// leadingTab reports whether the tab at i is only preceded by tabs on its line:
// the indent that <<- strips, which is a blank like a space.
func leadingTab(s string, i int) bool {
	for i > 0 && s[i-1] == '\t' {
		i--
	}
	return i == 0 || s[i-1] == '\n'
}

// plainHeredocDelim matches what follows << : an optional -, blanks, and a
// delimiter that is a plain word, one with a leading backslash (<<\\EOF) or in one pair of quotes, then
// a character that ends the word.
var plainHeredocDelim = regexp.MustCompile(`^-?[ \t]*(?:[A-Za-z0-9_]+|\\[A-Za-z0-9_]+|'[A-Za-z0-9_]+'|"[A-Za-z0-9_]+")(?:[ \t\n;&|<>()` + "`" + `]|$)`)

// plainHeredocs reports whether every << in cmd starts a heredoc whose
// delimiter is a plain word (a here-string <<< takes any word). Anything else,
// a delimiter with a blank, an escape, an expansion or a quote in its middle,
// reads differently in each shell and is outside the grammar.
func plainHeredocs(cmd string) bool {
	for i := 0; ; {
		j := strings.Index(cmd[i:], "<<")
		if j < 0 {
			return true
		}
		i += j + 2
		if i < len(cmd) && cmd[i] == '<' {
			i++
			continue
		}
		if !plainHeredocDelim.MatchString(cmd[i:]) {
			return false
		}
	}
}

// codeChangingWords are words that let one line redefine what a later word
// means (a function, an alias, a different grep on PATH) or hand text to a
// shell. A line holding one, anywhere, even inside quotes, is outside the
// grammar the worktree guard masks data in.
var codeChangingWords = regexp.MustCompile(`(?:^|[^A-Za-z0-9_./$-])(?:eval|source|alias|function|hash|enable|trap|coproc|xargs|env|case|sh|bash|zsh|dash|ksh|ash|fish|csh|tcsh)(?:$|[^A-Za-z0-9_./-])|(?:^|[\s;&|(){}])\.(?:\s|$)|PATH\+?=|\$_|\$\{_`)

// plainDataLine is the grammar the worktree guard clears data in: plainShell
// with no tab inside a line, no backslash (it escapes, continues lines, and
// makes quoted text read differently), and none of codeChangingWords.
func plainDataLine(cmd string) bool {
	return plainShell(cmd, false) && !strings.Contains(cmd, `\`) && !codeChangingWords.MatchString(cmd)
}
