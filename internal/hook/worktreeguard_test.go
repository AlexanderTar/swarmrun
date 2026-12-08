package hook

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"
	"testing"

	"github.com/AlexanderTar/swarmrun/internal/runtime"
)

const testWorktreesDir = "/Users/x/.swarm/worktrees"

// TestBlocksWorktreeMutation is scenarios G1-G6 and G9: blocksWorktreeMutation
// is a pure function, so these run directly against it, no Handle plumbing.
func TestBlocksWorktreeMutation(t *testing.T) {
	cases := []struct {
		name, cmd, dir string
		want           bool
	}{
		{"G1 remove under worktreesDir", `git worktree remove /Users/x/.swarm/worktrees/repo--slug`, testWorktreesDir, true},
		{"G2 add under worktreesDir with -C", `git -C /some/repo worktree add /Users/x/.swarm/worktrees/repo--new main`, testWorktreesDir, true},
		{"G3 remove outside worktreesDir", `git worktree remove /Users/x/GitHub/other-worktree`, testWorktreesDir, false},
		{"G4a list", `git worktree list`, testWorktreesDir, false},
		{"G4b prune", `git worktree prune`, testWorktreesDir, false},
		{"G5 guard disabled (empty WorktreesDir)", `git worktree remove /Users/x/.swarm/worktrees/repo--slug`, "", false},
		{"G6 status only, no mutation verb", `git status`, testWorktreesDir, false},
		{"G9 directory precedes the verb", `git -C /Users/x/.swarm/worktrees/repo--slug commit -m "worktree add fix"`, testWorktreesDir, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := blocksWorktreeMutation(c.cmd, c.dir); got != c.want {
				t.Fatalf("blocksWorktreeMutation(%q, %q) = %v, want %v", c.cmd, c.dir, got, c.want)
			}
		})
	}
}

// TestWorktreeGuardReasonMatchesTheCallersRole is G7/G8: the Handle-level
// wiring picks the reason by ParentAgentID.
func TestWorktreeGuardReasonMatchesTheCallersRole(t *testing.T) {
	cmd := `git worktree remove /Users/x/.swarm/worktrees/repo--slug`

	t.Run("G7 orchestrator (no parent)", func(t *testing.T) {
		h, ses := seed(t, 0, runtime.Running)
		h.WorktreesDir = testWorktreesDir
		input, _ := json.Marshal(map[string]any{"session_id": "p1", "tool_name": "Bash",
			"tool_input": map[string]string{"command": cmd}})
		out, err := h.Handle(context.Background(), runtime.Claude, "PreToolUse", ses, input)
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]map[string]string
		if err := json.Unmarshal(out, &m); err != nil {
			t.Fatalf("unmarshal: %v: %s", err, out)
		}
		if m["hookSpecificOutput"]["permissionDecision"] != "deny" {
			t.Fatalf("want deny, got %s", out)
		}
		if got := m["hookSpecificOutput"]["permissionDecisionReason"]; got != worktreeGuardOrchestrator {
			t.Fatalf("reason = %q, want worktreeGuardOrchestrator", got)
		}
	})

	t.Run("G8 worker (has a parent)", func(t *testing.T) {
		h, ses := seed(t, 0, runtime.Running)
		h.WorktreesDir = testWorktreesDir
		// The self-FK trick TestParentedAgentQuestionToolIsBlocked... already
		// uses: the FK is satisfied and the hook only tests for non-empty.
		if _, err := h.DB.ExecContext(context.Background(),
			`UPDATE agents SET parent_agent_id = 'agt_1' WHERE id = 'agt_1'`); err != nil {
			t.Fatal(err)
		}
		input, _ := json.Marshal(map[string]any{"session_id": "p1", "tool_name": "Bash",
			"tool_input": map[string]string{"command": cmd}})
		out, err := h.Handle(context.Background(), runtime.Claude, "PreToolUse", ses, input)
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]map[string]string
		if err := json.Unmarshal(out, &m); err != nil {
			t.Fatalf("unmarshal: %v: %s", err, out)
		}
		if m["hookSpecificOutput"]["permissionDecision"] != "deny" {
			t.Fatalf("want deny, got %s", out)
		}
		got := m["hookSpecificOutput"]["permissionDecisionReason"]
		if got != worktreeGuardWorker {
			t.Fatalf("reason = %q, want worktreeGuardWorker", got)
		}
		if strings.Contains(got, "swarm_worktree") {
			t.Fatalf("a worker cannot call swarm_worktree; the reason must not name it: %q", got)
		}
	})
}

const (
	tDir = "/Users/x/.swarm/worktrees"
	tWT  = "/Users/x/.swarm/worktrees/repo--slug"
)

// Data-only mentions: the verb and the daemon's directory appear in quoted
// text, a grep pattern, a commit message, a comment or a heredoc fed to a
// printing command, but no git worktree command runs. None may be blocked.
func TestBlocksWorktreeMutationAllowsDataMentions(t *testing.T) {
	for _, s := range []string{
		`grep -rn "git worktree remove /Users/x/.swarm/worktrees/a" docs`,
		`rg 'git worktree add' /Users/x/.swarm/worktrees/docs`,
		`grep -rn "git worktree remove" /Users/x/.swarm/worktrees/docs 2>&1`,
		`grep -rn "git worktree remove" /Users/x/.swarm/worktrees/docs 2>/dev/null`,
		`echo "git worktree remove /Users/x/.swarm/worktrees/repo--slug"`,
		`echo 'run: git worktree add /Users/x/.swarm/worktrees/y main'`,
		`printf '%s ' git worktree remove /Users/x/.swarm/worktrees/a`,
		`cat git-worktree-remove.md /Users/x/.swarm/worktrees/notes`,
		`git commit -m "docs: git worktree remove /Users/x/.swarm/worktrees/old"`,
		`git commit -m 'fix; git worktree add /Users/x/.swarm/worktrees/y'`,
		`git commit -am "git worktree remove /Users/x/.swarm/worktrees/old"`,
		`git commit --message "git worktree remove /Users/x/.swarm/worktrees/old"`,
		`git commit --message="git worktree remove /Users/x/.swarm/worktrees/old"`,
		`git -C /Users/x/.swarm/worktrees/repo--slug commit -m "worktree add fix"`,
		`git -C /Users/x/.swarm/worktrees/repo--slug commit -m "git worktree add /Users/x/.swarm/worktrees/y"`,
		"cat <<'EOF'\ngit worktree remove /Users/x/.swarm/worktrees/a\nEOF",
		"cat <<EOF\ngit worktree remove /Users/x/.swarm/worktrees/a\nEOF",
		"cat <<-'EOF'\n\tgit worktree remove /Users/x/.swarm/worktrees/a\n\tEOF",
		"git commit -m \"$(cat <<'EOF'\ndocs: git worktree add /Users/x/.swarm/worktrees/a\n(it's) not run\nEOF\n)\"",
		"git commit -m 'one' -m \"$(cat <<'EOF'\ngit worktree remove /Users/x/.swarm/worktrees/a\nEOF\n)\"",
		`# git worktree remove /Users/x/.swarm/worktrees/a`,
		"ls # git worktree remove /Users/x/.swarm/worktrees/a",
		"ls;# git worktree remove /Users/x/.swarm/worktrees/a",
		`git worktree list /Users/x/.swarm/worktrees/a`,
		`git worktree prune`,
		`ls /Users/x/.swarm/worktrees; git worktree list`,
		`git -C /Users/x/.swarm/worktrees/a status worktree add`,
	} {
		if blocksWorktreeMutation(s, tDir) {
			t.Errorf("blocksWorktreeMutation(%q) = true, want false (data-only mention)", s)
		}
	}
}

// Real git worktree add/remove under the daemon's directory in every command
// position. Each must stay blocked, alone, after another command, and with a
// trailing comment.
func TestBlocksWorktreeMutationBlocksEveryCommandPosition(t *testing.T) {
	entries := []string{
		"git worktree remove " + tWT,
		"git worktree add " + tWT + " main",
		"git worktree remove --force " + tWT,
		"git -C /some/repo worktree add " + tWT + " main",
		"git -c core.x=1 -C /r worktree remove " + tWT,
		"git --git-dir=/r/.git worktree remove " + tWT,
		"/usr/bin/git worktree remove " + tWT,
		`"git" worktree remove ` + tWT,
		`git "worktree" 'remove' "` + tWT + `"`,
		"ls && git worktree add " + tWT,
		"false || git worktree remove " + tWT,
		"ls &\ngit worktree remove " + tWT,
		"ls\n  git worktree remove " + tWT,
		"(git worktree remove " + tWT + ")",
		"{ git worktree remove " + tWT + "; }",
		"if git worktree remove " + tWT + "; then echo y; fi",
		"x=$(git worktree remove " + tWT + ")",
		"echo $(git worktree add " + tWT + ")",
		"echo `git worktree remove " + tWT + "`",
		`echo "$(git worktree remove ` + tWT + `)"`,
		"cat <(git worktree remove " + tWT + ")",
		"VAR=1 git worktree remove " + tWT,
		"env X=1 git worktree remove " + tWT,
		"sudo git worktree remove " + tWT,
		"nohup git worktree remove " + tWT + " &",
		"timeout 5 git worktree remove " + tWT,
		"xargs git worktree remove " + tWT,
		"find . -exec git worktree remove " + tWT + " ;",
		"sh -c 'git worktree remove " + tWT + "'",
		`bash -lc 'ls; git -C /r worktree remove ` + tWT + `'`,
		`eval "git worktree remove ` + tWT + `"`,
		`trap 'git worktree remove ` + tWT + `' EXIT`,
		"cat <<EOF | bash\ngit worktree remove " + tWT + "\nEOF",
		"bash <<'EOF'\nls\ngit worktree remove " + tWT + "\nEOF",
		`bash <<< 'git worktree remove ` + tWT + `'`,
		"cat <<EOF\n$(git worktree remove " + tWT + ")\nEOF",
		"git worktree remove " + tWT + " 2>&1",
		">out.txt git worktree remove " + tWT,
	}
	for _, e := range entries {
		for _, s := range []string{e, "x; " + e, e + " # note", e + "\n# note", "echo hi # c\n" + e} {
			if !blocksWorktreeMutation(s, tDir) {
				t.Errorf("blocksWorktreeMutation(%q) = false, want true (real mutation)", s)
			}
		}
	}
}

// baseWorktreeRegex is the text match the guard used before it cleared data
// arguments (main at 5c3025de). Every form in the table below was blocked by
// it, so a loosening that lets one through fails here instead of in review.
var baseWorktreeRegex = regexp.MustCompile(`\bgit\b[^|;&]*\bworktree\b[^|;&]*\b(remove|add)\b`)

func baseBlocksWorktreeMutation(cmd, dir string) bool {
	m := baseWorktreeRegex.FindStringIndex(cmd)
	return m != nil && strings.Contains(cmd[m[1]:], dir)
}

// Real mutations the old text match blocked: unknown wrappers, code fed to a
// shell or interpreter, indirect git and functions, a directory a substitution
// or stdin supplies, and a data command whose output reaches a shell.
var worktreeStaysBlocked = []string{
	"taskpolicy -b git worktree remove " + tWT,
	"sandbox-exec -n no-network git worktree remove " + tWT,
	"busybox git worktree remove " + tWT,
	"parallel --halt now,fail=1 git worktree remove ::: " + tWT,
	"someunknowntool --flag git -C /r worktree add " + tWT + " main",
	"echo 'git worktree remove " + tWT + "' | sh",
	"printf 'git worktree remove " + tWT + "\\n' | bash",
	"echo git worktree remove " + tWT + " | bash -s",
	"echo git worktree remove " + tWT + " |& zsh",
	"echo 'git worktree add " + tWT + "' | sudo bash",
	"cat <<EOF | sh\ngit worktree remove " + tWT + "\nEOF",
	"cat <<'EOF' | sh\ngit worktree remove " + tWT + "\nEOF",
	"echo 'git worktree remove " + tWT + "' > s.sh; sh s.sh",
	"echo 'git worktree remove " + tWT + "' >> s.sh && . s.sh",
	"cat > s.sh <<'EOF'\ngit worktree remove " + tWT + "\nEOF\nsh s.sh",
	"{ echo 'git worktree remove " + tWT + "'; } | sh",
	"( echo 'git worktree remove " + tWT + "' ) | sh",
	"echo 'git worktree remove " + tWT + "' | tee s.sh; sh s.sh",
	"echo() { sh -c \"$1\"; }; echo 'git worktree remove " + tWT + "'",
	"function echo { sh -c \"$1\"; }; echo 'git worktree remove " + tWT + "'",
	"alias echo=eval; echo 'git worktree remove " + tWT + "'",
	"echo 'git worktree remove " + tWT + "'; eval \"$_\"",
	"printf -v c '%s' 'git worktree remove " + tWT + "'; eval \"$c\"",
	"rg --pre 'git worktree remove " + tWT + "' x .",
	"echo ok && git worktree remove " + tWT,
	"echo 'a' ; git worktree remove " + tWT,
	"git commit -m x; git worktree remove " + tWT,
	"git commit -m \"$(git worktree remove " + tWT + ")\"",
	"git commit -m \"$(cat <<EOF\n$(git worktree remove " + tWT + ")\nEOF\n)\"",
	"git commit -m \"$(cat <<'EOF'\nmsg\nEOF\n; git worktree remove " + tWT + "\n)\"",
	"git commit -m \"$(cat <<'EOF'\nmsg\nEOF\n)\"; git worktree remove " + tWT,
	"git commit -m \"$(cat <<'EOF'\nmsg\nEOF\n)$(git worktree remove " + tWT + ")\"",
	"echo \"$(git worktree remove " + tWT + ")\"",
	"echo <(git worktree remove " + tWT + ")",
	"echo $'\\'' ; git worktree remove " + tWT + " ; echo $'\\''",
	"cat <<'EOF' ; git worktree remove " + tWT + "\nbody\nEOF",
	"cat <<'EOF'\nbody\nEOF\ngit worktree remove " + tWT,
	"python3 -c 'import os; os.system(\"git worktree remove " + tWT + "\")'",
	"perl -e 'system(\"git worktree remove " + tWT + "\")'",
	"node -e 'require(\"child_process\").execSync(\"git worktree remove " + tWT + "\")'",
	"osascript -e 'do shell script \"git worktree remove " + tWT + "\"'",
	"$(which git) worktree remove " + tWT,
	"f() { git worktree remove \"$1\"; }; f " + tWT,
	"git worktree remove $(echo " + tWT + ")",
	"git worktree remove `echo " + tWT + "`",
	"xargs git worktree remove <<< " + tWT,
	"git worktree remove /elsewhere; echo " + tWT,
	"(( x = 1 # $(git worktree remove " + tWT + ") ))",
	"for (( i=0; i<1 # $(git worktree remove " + tWT + ")\n; i++ )); do :; done",
	"export PATH=/tmp/p:$PATH; grep git worktree remove " + tWT,
	"hash -p /tmp/g grep; grep git worktree remove " + tWT,
	"enable -f /tmp/g.so grep; grep git worktree remove " + tWT,
	// A ) inside a # comment must not end the substitution for the scanner:
	// the shell reads the heredoc marker in the comment and runs line 2.
	"echo $(true # ) <<true\ngit worktree remove " + tWT + "\n)\ntrue",
	"cat $(true # ) <<true\ngit worktree remove " + tWT + "\n)\ntrue",
	"echo <(true # ) <<true\ngit worktree remove " + tWT + "\n)\ntrue",
	"echo $(true; # ) <<true\ngit worktree remove " + tWT + "\n)\ntrue",
	// \r is a word character for the shell, so a # after it starts no comment.
	"true \r# ; git worktree remove " + tWT,
	"ls \r# $(git worktree remove " + tWT + ")",
	// A quoted or escaped heredoc delimiter keeps its blank: the quote after
	// the body is not an argument that covers the real line.
	"cat <<'E F'\nx\nE F\ngit worktree remove " + tWT + "\n# '",
	"cat <<E\\ F\nx\nE F\ngit worktree remove " + tWT + "\n# '",
	"cat <<\"E F\"\nx\nE F\ngit worktree remove " + tWT + "\n# '",
	// A case pattern's ) also closes a substitution early for a scanner
	// that does not know case.
	"echo $(case x in x) git worktree remove " + tWT + " ;; esac)",
	// $'E' and $"E" are quote removal for the shell: the delimiter is E, so
	// the line after it runs. A reader that keeps the $ never sees the end.
	"cat <<$'E'\nx\nE\ngit worktree remove " + tWT + "\n$E",
	"cat <<$\"E\"\nx\nE\ngit worktree remove " + tWT + "\n$E",
	"cat <<$'E F'\nx\nE F\ngit worktree remove " + tWT + "\n$E F",
	"cat <<$\"E F\"\nx\nE F\ngit worktree remove " + tWT + "\n$E F",
	// A shell function or alias a sourced file or eval defines can make grep
	// or cat run its argument.
	"source /tmp/defs.sh; grep git worktree remove " + tWT,
	". /tmp/defs.sh; cat git worktree remove " + tWT,
	"eval \"$DEFS\"; echo git worktree remove " + tWT,
	"PATH=/tmp/p grep git worktree remove " + tWT,
	"export PATH=/tmp/p; echo git worktree remove " + tWT,
	"shopt -s expand_aliases; alias echo=sh; echo git worktree remove " + tWT,
	// Arithmetic text is not a comment and a substitution in it still runs.
	"echo $(( 1 # $(git worktree remove " + tWT + ") ))",
	"[[ x = x # ]] && git worktree remove " + tWT,
}

func TestBlocksWorktreeMutationKeepsWhatTheTextMatchBlocked(t *testing.T) {
	for _, s := range worktreeStaysBlocked {
		if !blocksWorktreeMutation(s, tDir) {
			t.Errorf("blocksWorktreeMutation(%q) = false, want true (real mutation)", s)
		}
	}
	// The table is only a guard if the old match blocked each form too.
	for _, s := range worktreeStaysBlocked {
		if !baseBlocksWorktreeMutation(s, tDir) {
			t.Errorf("table entry %q was not blocked by the old text match; move it out of the regression guard", s)
		}
	}
}

// Unterminated quotes, substitutions and heredocs leave the scanner at the
// end of its input; they must not panic, and what is unreadable stays blocked.
func TestBlocksWorktreeMutationSurvivesUnterminatedInput(t *testing.T) {
	for _, s := range []string{
		`git worktree remove '` + tWT, `git worktree remove "` + tWT, `git worktree remove $(` + tWT,
		"git worktree remove `" + tWT, `git worktree remove \`, `echo 'x | sh`, `echo "a" | `,
		`git worktree remove $'\`, `f() { git worktree remove "$1"`, "a |\n", "|", "||", "|&", "<<", "echo >",
		"git worktree remove " + tWT + " <<'EOF'", "echo $(cat <<'EOF'\nx", "echo ${", "echo ${x:-'",
	} {
		blocksWorktreeMutation(s, tDir)
	}
	for _, s := range []string{
		`echo '` + "git worktree remove " + tWT,
		`echo "$(` + "git worktree remove " + tWT,
		"echo $(cat <<'EOF'\ngit worktree remove " + tWT,
	} {
		if !blocksWorktreeMutation(s, tDir) {
			t.Errorf("blocksWorktreeMutation(%q) = false, want true (unreadable input stays blocked)", s)
		}
	}
}

// Outside the small grammar maskData reads (plain words, quoted strings,
// plain heredocs) nothing is masked, so the verdict is exactly the old text
// match. Each token below is outside it; every generated command holds one.
func TestBlocksWorktreeMutationOutsideTheGrammarIsTheOldVerdict(t *testing.T) {
	exotic := []string{
		"$'x'", "$\"x\"", "((1))", "[[ 1 ]]", "true \r# x", "x\ty", "echo \\# x",
		"eval true", "source f", ". f", "alias a=b", "hash -r", "enable -n x", "trap : EXIT",
		"coproc cat", "function f { :; }", "PATH=/x", "env true", "xargs true", "sh -c true",
		"bash -c true", "case x in x) ;; esac", "echo $_", "echo ${_}",
		"cat <<'E F'\nb\nE F", "cat <<E\\ F\nb\nE F", "cat <<$'E'\nb\nE", "cat <<$\"E\"\nb\nE",
		"cat <<-'E.F'\nb\nE.F",
	}
	data := []string{
		"echo 'git worktree remove " + tWT + "'",
		"git commit -m \"git worktree add " + tWT + "\"",
		"grep -n 'git worktree remove' " + tWT,
		"# git worktree remove " + tWT,
		"cat <<'EOF'\ngit worktree remove " + tWT + "\nEOF",
		"git worktree list " + tWT,
		"ls " + tWT,
	}
	seps := []string{"\n", "; ", " && ", " ; # c\n"}
	n := 0
	for _, d := range data {
		for _, x := range exotic {
			for _, sep := range seps {
				for _, cmd := range []string{d + sep + x, x + sep + d, x + sep + d + sep + x} {
					n++
					if got, want := blocksWorktreeMutation(cmd, tDir), baseBlocksWorktreeMutation(cmd, tDir); got != want {
						t.Errorf("blocksWorktreeMutation(%q) = %v, the old text match says %v", cmd, got, want)
					}
				}
			}
		}
	}
	if n < 500 {
		t.Fatalf("generated only %d commands", n)
	}
}
