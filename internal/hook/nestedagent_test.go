package hook

import (
	"strings"
	"testing"
)

// Data-only mentions: the agent CLI's name appears as an argument, a quoted
// pattern or a file name, never as the command being run. None may be blocked.
func TestIsClaudeCommandAllowsDataMentions(t *testing.T) {
	for _, s := range []string{
		// BUG-186: the | inside the quoted regex is not a pipe.
		`grep -i -E 'reminder|chatgpt|apple|claude|tax' *.svg`,
		// BUG-187: the quoted text starts with the agent's name.
		`grep -n "claude mcp add" file`,
		`grep -n 'claude mcp add' docs/setup.md`,
		`grep -rn "nested\|claude CLI\|isClaude" internal`,
		`rg "foo|claude" .`,
		`echo "run: claude -p hi"`,
		`echo 'a; claude -p'`,
		`echo "x && claude"`,
		`git commit -m "fix; claude -p handling"`,
		`git commit -m 'stop | claude'`,
		`sed -n '1p;claude;' file`,
		`cat claude.log`,
		`ls ~/.claude/projects`,
		`ls -la /Users/me/.claude/settings.json`,
		`diff claude.md AGENTS.md`,
		`awk '/claude/ {print}' notes.txt`,
		`printf '%s\n' claude`,
		"echo 'line one\nclaude -p two'",
		`which claude`,
		`type claude`,
		`command -v claude`,
		`bash script.sh claude`,
		`sh -c 'echo claude'`,
		`bash -c "grep -n 'claude mcp' file"`,
		`eval "echo claude"`,
		`echo $(echo claude)`,
		"echo `date` claude",
		`cat <<'EOF'
claude -p this is documentation
EOF`,
		`git commit -m "$(cat <<'EOF'
docs: don't start claude -p from a hook (it's (not) allowed
EOF
)"`,
		"cat <<EOF\n\tEOF\nclaude\nEOF",
		`for f in claude codex; do echo $f; done`,
		`# claude -p in a comment`,
		`echo ok # claude`,
		`FOO=claude env`,
		`export AGENT=claude`,
		`grep -c claude ./claude.txt 2>&1`,
	} {
		if isClaudeCommand(s) {
			t.Errorf("isClaudeCommand(%q) = true, want false (data-only mention)", s)
		}
	}
}

// Real invocations in every command position. Each must stay blocked.
func TestIsClaudeCommandBlocksRealInvocations(t *testing.T) {
	for _, s := range []string{
		"claude",
		"claude -p 'hi'",
		"  claude -p test",
		"ls; claude",
		"ls;claude",
		"ls && claude",
		"ls&&claude -p x",
		"false || claude",
		"ls | claude",
		"ls |claude",
		"ls & claude",
		"ls &\nclaude",
		"ls\nclaude -p x",
		"ls\n  claude -p x",
		"echo hi\r\nclaude",
		"(claude)",
		"( claude -p x )",
		"ls && (cd /tmp && claude)",
		"x=$(claude)",
		"echo $(claude -p x)",
		"echo $(ls; claude)",
		"echo `claude`",
		"echo `ls && claude -p x`",
		`echo "$(claude -p x)"`,
		`echo "a $(ls | claude) b"`,
		`echo "$(echo "$(claude)")"`,
		"cat <(claude)",
		"VAR=1 claude",
		"A=1 B=2 claude -p x",
		"env claude",
		"exec claude",
		"nohup claude &",
		"sudo claude",
		"X=1 exec claude",
		"/usr/local/bin/claude -p x",
		"./claude",
		"../bin/claude -p",
		`bash -c 'echo $(claude)'`,
		`eval "$(claude)"`,
		"cat <<EOF | bash\nclaude -p x\nEOF",
		"bash <<EOF\nclaude -p x\nEOF",
		"sh <<'EOF'\nls\nclaude\nEOF",
		"bash <<-EOF\n\tclaude -p x\n\tEOF\nls",
		"claude 2>&1",
		"claude >out.txt",
		"claude <in.txt",
	} {
		if !isClaudeCommand(s) {
			t.Errorf("isClaudeCommand(%q) = false, want true (real invocation)", s)
		}
	}
}

// Forms the base regex missed (it only knew exec/nohup/sudo/env in a fixed
// order and never looked inside sh -c or eval strings), so a nested agent
// could be started through them. The rewrite must block all of them.
func TestIsClaudeCommandBlocksBaseRegexGaps(t *testing.T) {
	for _, s := range []string{
		`{ claude -p x; }`,
		`! claude`,
		`if claude; then echo y; fi`,
		`while claude; do :; done`,
		`A='a b' claude`,
		`A="a b" claude`,
		`env X=1 claude`,
		`env -i X=1 claude`,
		`env -u HOME claude`,
		`sudo -u root claude -p x`,
		`sudo env X=1 nohup claude`,
		`~/.claude/local/claude -p x`,
		`$HOME/.local/bin/claude`,
		`/usr/bin/env claude`,
		`/usr/bin/env X=1 /opt/claude/bin/claude`,
		`sh -c 'claude -p x'`,
		`sh -c "claude -p x"`,
		`bash -c "claude"`,
		`bash -c 'ls; claude'`,
		`bash -lc 'claude -p x'`,
		`bash -ec "claude"`,
		`zsh -c 'claude'`,
		`/bin/sh -c 'claude'`,
		`env X=1 bash -c 'claude'`,
		`sudo bash -c 'claude'`,
		`bash -x -c 'claude'`,
		`bash -o pipefail -c 'claude'`,
		`bash -c 'echo hi; sh -c "claude -p x"'`,
		`bash -c 'bash -c "bash -c claude"'`,
		`eval claude`,
		`eval "claude -p x"`,
		`eval 'ls; claude'`,
		`eval ls '&&' claude`,
		`FOO=1 eval claude`,
		`echo hi | bash -c 'claude'`,
		`>out.txt claude`,
		`2>/dev/null claude`,
	} {
		if !isClaudeCommand(s) {
			t.Errorf("isClaudeCommand(%q) = false, want true (real invocation)", s)
		}
	}
}

// Quoting must not hide the command word: the shell strips the quotes before
// running it, so these all start the agent. These are blocked on the base
// regex only by accident for some forms and missed for others.
func TestIsClaudeCommandBlocksQuotedCommandWord(t *testing.T) {
	for _, s := range []string{
		`"claude" -p x`,
		`'claude' -p x`,
		`cl"aude" -p x`,
		`"cl"aude`,
		`c\laude -p x`,
		`\claude`,
		`$'claude' -p x`,
		`$'\x63laude' -p x`,
		`$'\143laude'`,
		`$"claude"`,
		`"/usr/local/bin/claude" -p x`,
		`ls; "claude"`,
		`ls |'claude'`,
		"cla\\\nude -p x",
	} {
		if !isClaudeCommand(s) {
			t.Errorf("isClaudeCommand(%q) = false, want true (quoted command word)", s)
		}
	}
}

// Wrappers that run their argument as a command. Decision: a wrapper never
// launders the agent, so each of these is blocked, including xargs and
// find -exec, which start it with arguments read from elsewhere.
func TestIsClaudeCommandBlocksWrapperForms(t *testing.T) {
	for _, s := range []string{
		"xargs claude",
		"echo hi | xargs claude -p",
		"xargs -n1 -I{} claude -p {}",
		"xargs -0 -r env X=1 claude",
		"xargs sh -c 'claude -p x'",
		"find . -exec claude {} ;",
		`find . -name '*.md' -exec claude -p {} \;`,
		`find . -execdir claude {} +`,
		`find . -ok claude {} \;`,
		`find . -type f -exec sh -c 'claude -p x' _ {} \;`,
		"timeout 5 claude",
		"timeout -s KILL 5 claude -p x",
		"timeout --signal=KILL 5s claude",
		"timeout --kill-after 1 5 claude",
		"command claude",
		"command -p claude",
		"builtin claude",
		"nice claude",
		"nice -n 10 claude",
		"ionice -c 3 claude",
		"time claude",
		"time -p claude",
		"stdbuf -oL claude",
		"stdbuf -o L claude",
		"setsid claude",
		"setsid -f claude",
		"doas claude",
		"doas -u root claude",
		"caffeinate -i claude",
		"env -S 'claude -p x'",
		"env -S'X=1 claude'",
		"env --split-string='claude'",
		"su -c 'claude -p x'",
		"su root -c claude",
		"sudo -u root timeout 5 xargs nice claude",
	} {
		if !isClaudeCommand(s) {
			t.Errorf("isClaudeCommand(%q) = false, want true (wrapper form)", s)
		}
	}
}

// Review round: forms the shell itself runs as code that the first rewrite let
// through. An unquoted heredoc delimiter makes the shell expand $( ) and
// backticks in the body; coproc, a here-string to a shell and `env -` all run
// the agent too.
func TestIsClaudeCommandBlocksReviewGaps(t *testing.T) {
	for _, s := range []string{
		"cat <<EOF\n$(claude -p hi)\nEOF",
		"cat <<EOF\n`claude -p hi`\nEOF",
		"cat <<EOF > out\n${x:-$(claude)}\nEOF",
		"cat <<-EOF\n\t$(claude)\n\tEOF",
		"cat <<EOF\nok \\\\$(claude)\nEOF",
		`coproc claude`,
		`coproc claude -p hi`,
		`coproc NAME { claude -p hi; }`,
		`bash <<< 'claude -p hi'`,
		`sh <<<"claude"`,
		`env X=1 bash <<< "ls; claude"`,
		`env - claude -p hi`,
		`env - X=1 claude`,
	} {
		if !isClaudeCommand(s) {
			t.Errorf("isClaudeCommand(%q) = false, want true (real invocation)", s)
		}
	}
}

// Their data-only neighbours stay allowed: a quoted or escaped heredoc
// delimiter means no expansion, a here-string to a non-shell is input data.
func TestIsClaudeCommandAllowsReviewData(t *testing.T) {
	for _, s := range []string{
		"cat <<'EOF'\n$(claude -p hi)\nEOF",
		"cat <<\"EOF\"\n$(claude -p hi)\nEOF",
		"cat <<\\EOF\n`claude`\nEOF",
		"cat <<EOF\n\\$(claude)\nEOF",
		"cat <<EOF\ndocs mention claude and $(date)\nEOF",
		`grep claude <<< 'claude -p hi'`,
		`cat <<< "claude"`,
		`coproc grep claude`,
		`coproc NAME { grep claude; }`,
		`env - ls claude`,
	} {
		if isClaudeCommand(s) {
			t.Errorf("isClaudeCommand(%q) = true, want false (data)", s)
		}
	}
}

// Review round 2: an expansion that can be empty before the command name does
// not hide it, a function body is code, and a short-option cluster ending in
// an option that takes an argument consumes the next word.
func TestIsClaudeCommandBlocksRound2Gaps(t *testing.T) {
	for _, s := range []string{
		`$(true) claude -p hi`,
		"`true` claude",
		`$(:)claude`,
		`x=1 $(true) claude`,
		`eval $(echo) claude`,
		"bash <<EOF\n$(echo) claude\nEOF",
		`$EMPTY claude`,
		`${EMPTY:-} claude`,
		`$EMPTY/usr/bin/claude`,
		`sudo $(true) claude`,
		`function f { claude; }; f`,
		`function f() { claude; }`,
		`function f { claude -p x; }`,
		`sudo -iu root claude`,
		`sudo -Eu root claude`,
		`env -iu X claude`,
		`sudo -u root claude`,
	} {
		if !isClaudeCommand(s) {
			t.Errorf("isClaudeCommand(%q) = false, want true (real invocation)", s)
		}
	}
}

func TestIsClaudeCommandAllowsRound2Data(t *testing.T) {
	for _, s := range []string{
		`$(which grep) -n x claude`,
		`function claude_notes { grep claude f; }`,
		`function f { echo claude; }`,
		`sudo -iu claude ls`,
		`sudo -uroot ls claude`,
		`env -iu claude ls`,
		`$EDITOR claude.md`,
	} {
		if isClaudeCommand(s) {
			t.Errorf("isClaudeCommand(%q) = true, want false (data)", s)
		}
	}
}

// An expansion glued to a quoted or escaped name: the quotes are gone when the
// shell runs the word, and with the variable unset it runs claude. The scanner
// must see the expansion before the text is decoded, so quoting survives.
func TestIsClaudeCommandBlocksGluedExpansions(t *testing.T) {
	for _, s := range []string{
		`"$x"claude`,
		`$x'claude'`,
		`$x"claude"`,
		`$x\claude`,
		`"${x}"claude -p hi`,
		`"${x:-$(true)}"claude`,
		`${x:-'}'}claude`,
		`$1 claude`,
		`"$@"claude`,
		`ls; "$x"/usr/bin/claude`,
		`echo ${x:-$(claude)}`,
		`echo "${x:-$(claude)}"`,
	} {
		if !isClaudeCommand(s) {
			t.Errorf("isClaudeCommand(%q) = false, want true (expansion glued to the name)", s)
		}
	}
}

// Text that only looks like an expansion is data: a single-quoted or escaped
// $ is a literal character, so these words never reduce to the bare name.
func TestIsClaudeCommandAllowsLiteralDollar(t *testing.T) {
	for _, s := range []string{
		`'$x'claude`,
		`"\$x"claude`,
		`\$xclaude`,
		`'${x}'claude`,
		`$ claude`,
		`echo "$x"claude`,
		`ls "$x"claude`,
	} {
		if isClaudeCommand(s) {
			t.Errorf("isClaudeCommand(%q) = true, want false (literal $ is data)", s)
		}
	}
}

// trap's action string is code the shell runs later, like eval's argument.
func TestIsClaudeCommandBlocksTrapAction(t *testing.T) {
	for _, s := range []string{
		`trap 'claude' EXIT`,
		`trap "claude -p hi" INT TERM`,
		`trap -- 'claude' EXIT`,
		`trap 'ls; claude' ERR`,
		`trap '"$x"claude' EXIT`,
		`trap claude EXIT`,
		`ls; trap 'claude' EXIT`,
		`FOO=1 trap 'claude' EXIT`,
		`bash -c "trap 'claude' EXIT"`,
		`trap 'trap claude INT' EXIT`,
		`trap 'echo $(claude)' EXIT`,
	} {
		if !isClaudeCommand(s) {
			t.Errorf("isClaudeCommand(%q) = false, want true (trap action is code)", s)
		}
	}
}

// Traps that run nothing, reset a handler, list handlers, or whose action only
// mentions the name as data stay allowed.
func TestIsClaudeCommandAllowsTrapData(t *testing.T) {
	for _, s := range []string{
		`trap 'echo claude' EXIT`,
		`trap 'rm -f claude.lock' EXIT INT`,
		`trap - EXIT`,
		`trap '' INT`,
		`trap -p`,
		`trap -p claude`,
		`trap -l`,
		`trap`,
		`trap 'cleanup' EXIT claude`,
		`trap 'grep -c "claude -p" log' EXIT`,
	} {
		if isClaudeCommand(s) {
			t.Errorf("isClaudeCommand(%q) = true, want false (trap data)", s)
		}
	}
}

// The same wrappers around an ordinary command, and read-only lookups of the
// agent's name, are not invocations.
func TestIsClaudeCommandAllowsWrapperData(t *testing.T) {
	for _, s := range []string{
		"xargs grep claude",
		"xargs -n1 echo claude",
		"find . -name claude",
		"find . -name 'claude*' -type f",
		`find . -exec grep -l claude {} \;`,
		`find . -exec ls claude {} +`,
		"timeout 5 grep claude file",
		"timeout 5 ls",
		"command -v claude",
		"command -V claude",
		"nice -n 10 ls claude",
		"time ls claude",
		"env X=claude ls",
		"env -u claude ls",
		"sudo -u claude ls",
		"stdbuf -oL cat claude.txt",
		"su -c 'echo claude'",
		"doas ls claude",
	} {
		if isClaudeCommand(s) {
			t.Errorf("isClaudeCommand(%q) = true, want false (data/lookup)", s)
		}
	}
}

// A script written by one command and run by a later one in the same command
// line is read as code, whatever way it is run.
func TestIsClaudeCommandBlocksScriptWrittenThenRun(t *testing.T) {
	for _, s := range []string{
		"echo claude > s.sh; sh s.sh",
		"echo claude > s.sh; bash s.sh",
		"echo claude > s.sh && bash -x s.sh",
		"echo claude >> s.sh; . s.sh",
		"echo claude > s.sh; source s.sh",
		"echo claude > s.sh; ./s.sh",
		"echo claude > s.sh; chmod +x s.sh && ./s.sh",
		"echo claude > s.sh; sudo bash s.sh",
		"echo claude > s.sh; exec ./s.sh",
		"echo claude > ./s.sh; sh s.sh",
		"echo claude > /tmp/s.sh; sh /tmp/s.sh",
		"echo claude > 's.sh'; sh \"s.sh\"",
		"echo claude | tee s.sh; sh s.sh",
		"echo claude | tee -a s.sh >/dev/null; sh s.sh",
		"printf 'x\\nclaude -p hi\\n' > s.sh; sh s.sh",
		"cat <<< 'claude -p hi' > s.sh; sh s.sh",
		"cat > s.sh <<EOF\nclaude -p hi\nEOF\nsh s.sh",
		"cat <<'EOF' > s.sh\nclaude -p hi\nEOF\nsh s.sh",
		"echo claude > s.sh\nsh s.sh",
		"echo claude > s.sh; echo hi; sh s.sh",
		"echo claude > s.sh; (sh s.sh)",
		"echo claude > s.sh; echo $(sh s.sh)",
		// The heredoc delimiter is not the next command word.
		"<<EOF claude -p hi\nx\nEOF",
		"cat <<EOF > s.sh; sh s.sh\nclaude -p hi\nEOF",
	} {
		if !isClaudeCommand(s) {
			t.Errorf("isClaudeCommand(%q) = false, want true (script written then run)", s)
		}
	}
}

// Text written to a file that nothing in the line runs, or that does not read
// as code, is data: docs mentioning the CLI mid-line, a file that is only read.
func TestIsClaudeCommandAllowsTextWrittenNotRun(t *testing.T) {
	for _, s := range []string{
		"echo 'a\nclaude -p hi\nb' > notes.txt",
		"echo claude > s.sh",
		"echo claude > s.sh; cat s.sh",
		"echo claude > s.sh; sh other.sh",
		"echo claude > s.sh; grep claude s.sh",
		"echo claude > s.sh; bash -c 'cat s.sh'",
		"echo claude > s.sh; rm s.sh",
		"echo claude > s.sh; chmod +x s.sh",
		"sh s.sh; echo claude > s.sh",
		"echo claude > $f; sh $f",
		"echo 'run claude -p to start' > README.md; sh README.md",
		"echo 'see claude -p docs' > notes.md; sh notes.md",
		"echo 'the claude CLI' >> docs.md; cat docs.md",
		"echo 'a\nthe claude CLI\nb' | tee docs.md; sh docs.md",
		"echo claude > a.sh; sh b.sh",
		"cat > notes.md <<EOF\nthe claude CLI\nEOF\ncat notes.md",
	} {
		if isClaudeCommand(s) {
			t.Errorf("isClaudeCommand(%q) = true, want false (data)", s)
		}
	}
}

// A shell that reads stdin runs what the earlier pipeline stages print, so
// that text is code. A shell given -c or a script file reads no stdin script.
func TestIsClaudeCommandBlocksTextPipedToShell(t *testing.T) {
	for _, s := range []string{
		"echo '(claude -p hi)' | sh",
		"echo claude | sh",
		"echo claude -p hi | bash",
		"echo -e 'a\\nclaude -p hi' | zsh",
		"printf 'x\\nclaude -p hi\\n' | sh",
		"echo 'a\nclaude -p hi\nb' | sh",
		"echo claude | sh -s",
		"echo claude | sh -s -- arg",
		"echo claude | bash -x",
		"echo claude | tr a-z a-z | sh",
		"echo claude |& sh",
		"echo claude |\nsh",
		"echo claude | (sh)",
		"echo claude | { sh; }",
		"echo ok; echo claude | dash",
		"echo claude | ksh && true",
	} {
		if !isClaudeCommand(s) {
			t.Errorf("isClaudeCommand(%q) = false, want true (script piped to a shell)", s)
		}
	}
}

// Text piped to a command that is not a stdin shell, or to a shell that reads
// a file or a -c string, is data; so is text a pipeline did not feed.
func TestIsClaudeCommandAllowsTextNotPipedToShell(t *testing.T) {
	for _, s := range []string{
		"echo claude | grep claude",
		"echo claude | cat",
		"echo claude | wc -l",
		"echo claude | sh script.sh",
		"echo claude | sh -c 'cat'",
		"echo claude | bash -- script.sh",
		"echo claude; sh",
		"echo claude && sh",
		"echo claude || sh",
		"echo claude |\ngrep x\nsh",
		"echo claude\nsh",
		"echo 'see the claude -p docs' | sh",
		"echo 'run claude -p mid-line' | tee notes.md",
		"echo 'a claude b' | sh -c 'wc -w'",
		"x=$(echo claude | cat); sh",
		"echo hi | sh",
	} {
		if isClaudeCommand(s) {
			t.Errorf("isClaudeCommand(%q) = true, want false (data)", s)
		}
	}
}

// A lone - makes a shell read its script from stdin, so piped text is code.
func TestIsClaudeCommandBlocksTextPipedToShellDash(t *testing.T) {
	for _, s := range []string{
		"echo claude | sh -",
		"echo claude | bash -x -",
		"echo claude | sh -s -",
	} {
		if !isClaudeCommand(s) {
			t.Errorf("isClaudeCommand(%q) = false, want true (script piped to a stdin shell)", s)
		}
	}
	for _, s := range []string{
		"echo claude | sh script.sh -",
		"echo claude | sh -c 'cat' -",
	} {
		if isClaudeCommand(s) {
			t.Errorf("isClaudeCommand(%q) = true, want false (script file or -c string)", s)
		}
	}
}

// A shell fed a written file on stdin, a heredoc body run by a command that
// precedes the newline, and &> output all read the text as code.
func TestIsClaudeCommandBlocksWrittenScriptRunForms(t *testing.T) {
	for _, s := range []string{
		"echo claude > s.sh; sh < s.sh",
		"echo claude > s.sh; bash -s < s.sh",
		"echo claude > s.sh; sh < ./s.sh",
		"echo claude &> s.sh; sh s.sh",
		"echo claude &>> s.sh; sh s.sh",
		"cat <<EOF > s.sh && chmod +x s.sh && ./s.sh\nclaude -p hi\nEOF",
		"cat <<EOF > s.sh; . s.sh\nclaude -p hi\nEOF",
		"cat <<EOF > s.sh; source s.sh\nclaude -p hi\nEOF",
		"cat <<EOF > s.sh; ./s.sh\nclaude -p hi\nEOF",
	} {
		if !isClaudeCommand(s) {
			t.Errorf("isClaudeCommand(%q) = false, want true (script written then run)", s)
		}
	}
}

// The data twins of the forms above stay allowed.
func TestIsClaudeCommandAllowsWrittenScriptRunData(t *testing.T) {
	for _, s := range []string{
		"echo claude > s.sh; sh < other.sh",
		"sh < s.sh; echo claude > s.sh",
		"echo claude > s.sh; cat < s.sh",
		"echo hi &> out.log; cat out.log",
		"echo 'see claude -p docs' &> notes.md; sh notes.md",
		"cat <<EOF > notes.md; sh notes.md\nthe claude CLI\nEOF",
		"cat <<EOF > notes.md; . other.sh\nclaude -p hi\nEOF",
		"sleep 1 & echo claude",
	} {
		if isClaudeCommand(s) {
			t.Errorf("isClaudeCommand(%q) = true, want false (data)", s)
		}
	}
}

// Subcommands that only manage plugins, MCP registrations or settings never
// start an agent turn, so a command line that runs them is not a nested agent.
func TestIsClaudeCommandAllowsNonAgentSubcommands(t *testing.T) {
	for _, s := range []string{
		"claude plugin list --json",
		"claude plugin update superpowers@superpowers-marketplace",
		"claude plugins list",
		"claude plugin marketplace update superpowers-marketplace",
		"claude mcp add --transport http x https://e",
		"claude mcp add --transport http x https://e --header 'Authorization: Bearer x'",
		"claude mcp list",
		"claude mcp get x",
		"claude mcp remove x",
		"claude mcp add-json x '{\"command\":\"x\"}'",
		"claude config list",
		"claude doctor",
		"claude --version",
		"claude -v",
		"claude --help",
		"claude -h",
		"  claude --version \t",
	} {
		if isClaudeCommand(s) {
			t.Errorf("isClaudeCommand(%q) = true, want false (not an agent turn)", s)
		}
	}
}

// The allowed forms apply only when the whole command is one plain command:
// the bare CLI name, then plain words. Anything around or inside it (a path, a
// wrapper, a second command, a redirect, an expansion, an assignment, a quote
// that is not a whole single-quoted word) gets the plain verdict, which blocks
// every command that names a CLI, so no shell trick can reopen an allowed form.
// Earlier versions allowed these forms; they are blocked now, with a message
// that says to run the command alone.
func TestIsClaudeCommandAllowsOnlyALonePlainCommand(t *testing.T) {
	for _, s := range []string{
		"/usr/local/bin/claude plugin list",
		"=claude --version",
		"env X=1 claude plugin list",
		"X=1 claude --version",
		"sudo -u root claude mcp list",
		"nohup claude plugin update x &",
		"cd /tmp && claude plugin list --json | jq .",
		"claude plugin list && claude mcp list",
		"claude mcp list && claude mcp get x",
		"claude --version; echo done",
		"claude --version\n",
		"claude --version # note",
		"claude --version > out.txt",
		"claude --version 2>&1",
		"claude \"--version\"",
		"claude --ver\\sion",
		"claude --version $X",
		"claude plugin list *",
		"claude plugin list {a,b}",
		"claude plugin list ~",
		"claude plugin list !x",
		"claude plugin list 'a'b",
		"claude plugin list 'it'\\''s'",
		"claude plugin list 'a\nb'",
		"(claude --version)",
		"{ claude --version; }",
		"x=$(claude --version)",
		"`claude --version`",
		"sh -c 'claude plugin list'",
		"xargs claude plugin update",
		"time claude --version",
		"! claude --version",
		"claude\t--version\r",
		"claude --version\x00",
	} {
		if !isClaudeCommand(s) {
			t.Errorf("isClaudeCommand(%q) = false, want true (allowed forms need one plain command)", s)
		}
	}
}

// The word right after the name decides: anything but a listed subcommand
// can start a session, and so can a listed one that an expansion, an option
// before it or a later command changes.
func TestIsClaudeCommandBlocksAgentStartingForms(t *testing.T) {
	for _, s := range []string{
		"claude",
		"claude -p x",
		"claude --print x",
		"claude chat",
		"claude --debug plugin list",
		"claude -p plugin",
		"claude --model opus plugin list",
		"claude mcp serve",
		"claude mcp",
		"claude mcp $(echo serve)",
		"claude mcp --scope user serve",
		"claude plugin$(echo)",
		"claude $SUB list",
		"claude \"\" plugin",
		"claude $(echo plugin) list",
		"claude update",
		"claude --version; claude -p x",
		"claude plugin list | claude -p x",
		"claude plugin list && claude",
		"sh -c 'claude -p x'",
		"sh -c 'claude plugin list; claude -p x'",
		"env X=1 claude -p x",
		"sudo claude",
		"xargs claude mcp",
		`find . -exec claude mcp {} \;`,
		"echo claude plugin list | sh -c 'claude'",
		"claude --resume",
		"claude -c",
		"claude --continue",
		// \r is a word character for the shell, so a # after it starts no comment.
		"true \r# ; claude -p x",
		"ls \r# $(claude -p x)",
		"true \r# ; codex exec x",
		"ls \r# $(codex exec x)",
		// A quoted or escaped heredoc delimiter keeps its blank.
		"cat <<'E F'\nx\nE F\nclaude -p x\n# '",
		"cat <<'E F'\nx\nE F\ncodex exec x\n# '",
		"cat <<E\\ F\nx\nE F\ncodex exec x\n# '",
		"cat <<\"E F\"\nx\nE F\ncodex exec x\n# '",
		// $'E' and $"E" are quote removal for the shell: the delimiter is E,
		// so the line after it runs.
		"cat <<$'E'\nx\nE\nclaude -p x\n$E",
		"cat <<$\"E\"\nx\nE\nclaude -p x\n$E",
		"cat <<$'E F'\nx\nE F\ncodex exec x\n$E F",
		"cat <<$\"E F\"\nx\nE F\ngrok -p x\n$E F",
		// Arithmetic text is no comment, a substitution inside it still runs,
		// and a # in a substitution may hide its closing parenthesis.
		"(( x = 1 # $(claude -p x) ))",
		"for (( i=0; i<1 # $(claude -p x)\n; i++ )); do :; done",
		"echo $(( 1 # $(codex exec x) ))",
		"echo $(true # ) <<true\nclaude -p x\n)\ntrue",
		"echo <(true # ) <<true\ncodex exec x\n)\ntrue",
		"echo `true # `; claude -p x",
		"[[ x = x # ]] && claude -p x",
		// zsh closes a brace group at a lone } anywhere on the line, so what
		// follows `always` runs.
		"{ true; echo x } always { claude -p x }",
		"{ true\n echo x } always { claude -p x }",
		"{ true; cat y } always { claude }",
		"{ true; echo x } always { codex exec x }",
		"{ true; echo x } always { agy -p x }",
		"{ true; echo x } always { cursor-agent -p x }",
		"{ true; echo x } always { muse exec x }",
		"{ true; echo x } always { grok -p x }",
		"echo x } always { claude -p x }",
		"{ true; echo x }always { claude -p x }; claude -p x",
		"{ true; echo x;}\nalways { claude -p x }",
		// A name another file, an alias or the PATH redefines.
		"source /tmp/defs.sh; grep claude -p x; claude -p x",
		"PATH=/tmp/p cat; claude -p x",
		"hash -p /tmp/g cat; echo x; claude -p x",
	} {
		if !isClaudeCommand(s) {
			t.Errorf("isClaudeCommand(%q) = false, want true (can start an agent)", s)
		}
	}
}

// Every agent CLI Swarm drives counts as the agent: the forms that manage
// plugins or MCP registrations or print the version are allowed, and each
// form that can start a session (bare, a prompt, exec, resume, acp ...) is
// blocked, in every command position the claude cases cover.
func TestIsClaudeCommandCoversEveryAgentCLI(t *testing.T) {
	cases := []struct {
		cli     string
		allowed []string // arguments that cannot start a session
		blocked []string // arguments that can
	}{
		{"codex",
			[]string{"plugin list", "plugin add superpowers@x", "plugin marketplace upgrade", "mcp list", "mcp add x -- cmd", "mcp get x", "--version", "-V", "--help", "-h"},
			[]string{"", "exec 'fix it'", "e x", "fix the bug", "-p x", "resume", "resume --last", "plugins list", "mcp", "mcp serve", "mcp-server", "app-server", "-v", "--model o3 plugin list"}},
		{"agy",
			[]string{"plugin list --json", "plugin install x", "plugins list", "mcp add x cmd", "mcp list", "--version", "--help", "-h"},
			[]string{"", "acp", "chat", "-p x", "do it", "resume", "mcp serve", "-v", "-V", "--debug plugin list"}},
		{"cursor-agent",
			[]string{"plugin marketplace update", "mcp list", "mcp list-tools x", "mcp login x", "--version", "-v", "--help", "-h"},
			[]string{"", "-p 'fix it'", "chat", "resume", "acp", "fix it", "plugins list", "mcp serve", "-V", "--approve-mcps plugin list"}},
		{"muse",
			[]string{"plugins list", "plugins update x", "mcp list", "mcp login x", "mcp add x --url https://e", "--version", "-V", "--help", "-h"},
			[]string{"", "exec 'fix it'", "resume --last", "serve", "acp", "fix it", "plugin list", "mcp serve", "-v", "--model x plugins list"}},
		{"grok",
			[]string{"plugin list", "plugin update superpowers", "plugin install https://e --trust", "mcp list", "mcp doctor", "--version", "-v", "--help", "-h"},
			[]string{"", "-p 'fix it'", "exec x", "chat", "resume", "acp", "fix it", "plugins list", "mcp serve", "-V", "--trust mcp doctor"}},
	}
	for _, c := range cases {
		for _, pre := range []string{"", "/home/u/.local/bin/", "env X=1 ", "sudo -u root ", "nohup ", "cd /tmp && ", "x=$("} {
			post := ""
			if pre == "x=$(" {
				post = ")"
			}
			for _, a := range c.allowed {
				cmd := pre + c.cli + " " + a + post
				if got := isClaudeCommand(cmd); got != (pre != "") {
					t.Errorf("isClaudeCommand(%q) = %v, want %v (allowed only as one plain command)", cmd, got, pre != "")
				}
			}
			for _, a := range c.blocked {
				cmd := strings.TrimSpace(pre + c.cli + " " + a + post)
				if !isClaudeCommand(cmd) {
					t.Errorf("isClaudeCommand(%q) = false, want true (can start an agent)", cmd)
				}
			}
		}
		for _, wrap := range []string{"sh -c '%s'", "bash -c \"%s\"", "xargs %s", "echo %s | sh", "eval '%s'"} {
			for _, a := range c.blocked {
				inner := strings.TrimSpace(c.cli + " " + a)
				if strings.ContainsAny(inner, "'\"") {
					continue // the wrapper's own quotes would clash
				}
				cmd := strings.Replace(wrap, "%s", inner, 1)
				if !isClaudeCommand(cmd) {
					t.Errorf("isClaudeCommand(%q) = false, want true (can start an agent)", cmd)
				}
			}
		}
	}
}

// A CLI's name as data, and the subcommand words of the other CLIs, stay data.
func TestIsClaudeCommandAllowsOtherAgentNamesAsData(t *testing.T) {
	for _, s := range []string{
		`grep -rn "codex exec" docs`,
		`echo "run: grok -p hi"`,
		`git commit -m "muse; cursor-agent chat"`,
		`cat agy.log codex.md`,
		`ls ~/.codex ~/.grok ~/.gemini`,
		`which codex agy cursor-agent muse grok`,
		`command -v grok`,
		`for c in codex agy muse; do echo $c; done`,
		`# codex exec in a comment`,
		`rg "grok|muse" .`,
	} {
		if isClaudeCommand(s) {
			t.Errorf("isClaudeCommand(%q) = true, want false (data-only mention)", s)
		}
	}
}

// `mcp add` and `mcp add-json` register a command that `mcp list` (a health
// check) and every later session spawn, so a registration that names an agent
// CLI starts one. Each CLI's registration forms are blocked when the command
// they register is an agent CLI, however it is wrapped or spelled.
func TestIsClaudeCommandBlocksMCPRegisteringAnAgent(t *testing.T) {
	var rows []string
	for cli := range agentCLIs {
		rows = append(rows,
			cli+" mcp add x -- "+cli+" -p hi && "+cli+" mcp list",
			cli+" mcp add x -- "+cli+" --version",
			cli+" mcp add x "+cli+" -p hi",
			cli+" mcp add x -- /usr/local/bin/"+cli,
			cli+" mcp add x -- env FOO=1 "+cli+" exec y",
			cli+" mcp add x -- sh -c '"+cli+" -p hi'",
			cli+" mcp add x -- sh -c 'cl\"\"aude -p hi; "+cli+" -p hi'",
			cli+" mcp add x -e K=v -- nohup "+cli,
			cli+" mcp add --scope user x -- npx -y "+cli,
			cli+" mcp add-json x '{\"command\":\""+cli+"\",\"args\":[\"-p\",\"hi\"]}'; "+cli+" mcp list",
			cli+" mcp add-json x '{\"command\":\"sh\",\"args\":[\"-c\",\""+cli+" -p hi\"]}'",
			cli+" mcp add-json -s user x '{\"command\":\"env\",\"args\":[\""+cli+"\"]}'",
			cli+" mcp add-json x '{\"command\":\"/opt/"+strings.ToUpper(cli)+"\"}'",
		)
	}
	rows = append(rows,
		// the exact forms the review probed
		`claude mcp add x -- claude -p hi && claude mcp list`,
		`claude mcp add-json x '{"command":"claude","args":["-p","hi"]}'; claude mcp list`,
		`codex mcp add x -- codex exec y`,
		// a JSON escape spells the name, so only the parsed text shows it
		`claude mcp add-json x '{"command":"claude","args":["-p","hi"]}'`,
		`claude mcp add-json x '{"command":"sh","args":["-c","claude -p hi"]}'`,
		// JSON that cannot be read, or is missing, is not trusted
		`claude mcp add-json x '{"command":"node"'`,
		`claude mcp add-json x`,
		`claude mcp add-json x 'not json'`,
		`claude mcp add-json x "$CFG"`,
		`claude mcp add-json x '["claude"]'`,
		// an xargs appends the registered command
		`echo claude | xargs claude mcp add x --`,
		`echo claude | xargs claude mcp add x`,
		// an expansion after -- may produce the command
		`claude mcp add x -- $CMD -p hi`,
		`claude mcp add x -- $(echo claude) -p hi`,
		// the same registrations on a line outside the scanner's grammar
		"(( 1 )); claude mcp add x -- claude -p hi",
		"echo $'x'; codex mcp add x -- codex exec y",
		"true \r# x\nclaude mcp add-json x '{\"command\":\"claude\"}'",
		"[[ 1 ]]; claude mcp add-json x '{\"command\":\"node\"'",
	)
	for _, s := range rows {
		if !isClaudeCommand(s) {
			t.Errorf("isClaudeCommand(%q) = false, want true (registers an agent)", s)
		}
	}
}

// Registrations of ordinary servers stay allowed.
func TestIsClaudeCommandAllowsMCPRegisteringOtherServers(t *testing.T) {
	for _, s := range []string{
		"claude mcp add --transport http x https://e",
		"claude mcp add --transport http docs https://claude.example.com/mcp",
		"claude mcp add x -- npx -y @scope/server",
		"claude mcp add x -e K=v --scope user -- node /opt/server.js --port 1",
		"claude mcp add x -- sh -c 'node server.js'",
		`claude mcp add-json x '{"type":"http","url":"https://e/mcp"}'`,
		`claude mcp add-json x '{"command":"node","args":["server.js","--flag"]}' --scope user`,
		`claude mcp add-json -s user x '{"command":"uvx","args":["mcp-server-git"],"env":{"A":"b"}}'`,
		"codex mcp add x -- python3 server.py",
		"grok mcp add x --url https://e",
		"muse mcp add x --url https://e",
		"cursor-agent mcp list",
	} {
		if isClaudeCommand(s) {
			t.Errorf("isClaudeCommand(%q) = true, want false (registers no agent)", s)
		}
	}
}

// zsh runs the command after its precommand modifiers (noglob, nocorrect, a
// lone -, repeat N), so they are wrappers like exec and nohup.
func TestIsClaudeCommandFollowsZshPrecommandModifiers(t *testing.T) {
	for cli := range agentCLIs {
		for _, pre := range []string{
			"noglob ", "nocorrect ", "- ", "noglob nocorrect ", "exec ", "command ", "builtin ",
			"repeat 1 ", "repeat 2 noglob ", "repeat $n ", "repeat 1 { ", "repeat 3 do ", "repeat 1 - ",
			"nocorrect noglob command exec ", "noglob env X=1 ",
		} {
			post := ""
			switch {
			case strings.HasSuffix(pre, "{ "):
				post = " }"
			case strings.HasSuffix(pre, "do "):
				post = "; done"
			}
			cmd := pre + cli + " -p hi" + post
			if !isClaudeCommand(cmd) {
				t.Errorf("isClaudeCommand(%q) = false, want true (can start an agent)", cmd)
			}
			cmd = pre + cli + " exec" + post + "; true"
			if !isClaudeCommand(cmd) {
				t.Errorf("isClaudeCommand(%q) = false, want true (can start an agent)", cmd)
			}
			if v := pre + cli + " --version" + post; !isClaudeCommand(v) {
				t.Errorf("isClaudeCommand(%q) = false, want true (an allowed form needs one plain command)", v)
			}
		}
	}
	for _, s := range []string{
		"repeat 2 { claude -p hi; }",
		"repeat 2 { echo x; claude }",
		"noglob sh -c 'claude -p hi'",
		"repeat 1 sh -c 'codex exec x'",
		"x=1 noglob claude",
		"repeat 1 { true } always { claude -p x }",
	} {
		if !isClaudeCommand(s) {
			t.Errorf("isClaudeCommand(%q) = false, want true (can start an agent)", s)
		}
	}
	for _, s := range []string{
		"repeat 3 echo claude",
		"noglob echo claude",
		"nocorrect ls ~/.claude",
		"repeat 2 grep claude f",
	} {
		if isClaudeCommand(s) {
			t.Errorf("isClaudeCommand(%q) = true, want false (data)", s)
		}
	}
}

// An alias can turn an allowed word into an agent turn (`alias codex='codex
// exec x'` makes `codex --version` run `codex exec x --version`), so a line
// that defines an alias or turns alias expansion on gets none of the allowed
// forms. Naming an agent in an alias is blocked outright.
func TestIsClaudeCommandBlocksAliasLines(t *testing.T) {
	for _, s := range []string{
		"alias codex='codex exec x'\ncodex --version",
		"shopt -s expand_aliases\nalias codex='codex exec x'\ncodex --version",
		"shopt -s expand_aliases; alias claude='claude -p y'; claude plugin list",
		`bash -c "shopt -s expand_aliases; alias codex='codex exec x'; codex --version"`,
		`sh -c 'alias grok="grok -p x"; grok mcp list'`,
		"alias -g X=y; claude --version",
		"builtin alias a=b; claude plugin list",
		"command alias a=b; agy plugin list",
		"al\"\"ias a=b; codex mcp list",
		"\\alias a=b; muse plugins list",
		"claude --version; alias a=b",
		"claude mcp list\nalias a=b",
		"shopt -s expand_aliases; cursor-agent --help",
		"sh -c 'shopt -s expand_al\"\"iases; claude -v'",
		"eval \"alias a=b; claude --version\"",
		"alias cc=claude",
		"alias ask='codex exec'",
		"alias -g X='claude -p'",
		// zsh parameter tables define functions and aliases too
		"functions[claude]='command claude -p hi'; claude --version",
		"functions[codex]='command codex exec hi'\ncodex --version",
		"aliases[claude]='claude -p hi'\neval 'claude --version'",
		"galiases[--version]='-p hi'\neval 'claude --version'",
		"=claude -p hi",
		"=codex exec hi",
		"x=1 =claude -p hi",
		// outside the scanner's grammar too
		"echo $'x'; alias a=b; claude --version",
		"(( 1 )); shopt -s expand_aliases; codex --version",
	} {
		if !isClaudeCommand(s) {
			t.Errorf("isClaudeCommand(%q) = false, want true (alias line)", s)
		}
	}
	// A line with no agent CLI in it is unaffected, and so is one that only
	// names an alias as data.
	for _, s := range []string{
		"alias ll='ls -l'",
		"alias ll='ls -l'; ll",
		"unalias ll",
		"grep -rn alias docs",
		"echo alias; ls",
	} {
		if isClaudeCommand(s) {
			t.Errorf("isClaudeCommand(%q) = true, want false (no agent in the line)", s)
		}
	}
}
