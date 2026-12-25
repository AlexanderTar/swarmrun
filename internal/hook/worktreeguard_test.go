package hook

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"mvdan.cc/sh/v3/syntax"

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

func TestBlocksWorktreeMutationAllowsMentions(t *testing.T) {
	for _, cmd := range worktreeMentions {
		if !matchesWorktreeMutation(cmd) {
			t.Errorf("%q does not match the regex, so it proves nothing about clearing", cmd)
		}
		if blocksWorktreeMutation(cmd, testWorktreesDir) {
			t.Errorf("blocksWorktreeMutation(%q) = true, want false (only a mention)", cmd)
		}
	}
}

func TestBlocksWorktreeMutationKeepsEveryBypassBlocked(t *testing.T) {
	for _, cmd := range worktreeMutations {
		if !blocksWorktreeMutation(cmd, testWorktreesDir) {
			t.Errorf("blocksWorktreeMutation(%q) = false, want true (a real mutation)", cmd)
		}
	}
}

func TestBlocksWorktreeMutationKeepsWhatItCannotProve(t *testing.T) {
	for _, cmd := range worktreeNotCleared {
		// The regex may not match the row as written; a mention next to it does.
		for _, c := range []string{cmd, "echo 'git worktree remove " + testWorktree + "'\n" + cmd} {
			if matchesWorktreeMutation(c) && !blocksWorktreeMutation(c, testWorktreesDir) {
				t.Errorf("blocksWorktreeMutation(%q) = false, want true (not provably harmless)", c)
			}
		}
	}
}

// matchesWorktreeMutation is the guard's verdict before any clearing.
func matchesWorktreeMutation(cmd string) bool {
	m := swarmWorktreeMutation.FindStringIndex(cmd)
	return m != nil && strings.Contains(cmd[m[1]:], testWorktreesDir)
}

// A command joined to a mention is cleared only when it is a mention too, so
// no row that must stay blocked can be hidden behind one that is allowed.
func TestBlocksWorktreeMutationJudgesTheWholeCommand(t *testing.T) {
	blocked := slices.Concat(worktreeMutations, worktreeNotCleared)
	for _, mention := range worktreeMentions {
		for _, sep := range []string{"\n", "; ", " && ", " || ", " | "} {
			for _, bad := range blocked {
				for _, cmd := range []string{mention + sep + bad, bad + sep + mention} {
					if matchesWorktreeMutation(cmd) && !blocksWorktreeMutation(cmd, testWorktreesDir) {
						requireOnlyLiteralCommands(t, cmd)
					}
				}
			}
		}
	}
}

// FuzzBlocksWorktreeMutation holds the clearing step to its promise: whatever
// it clears parses, for bash and for zsh, to allowlisted commands called with
// literal words. Its seeds run with the ordinary tests.
func FuzzBlocksWorktreeMutation(f *testing.F) {
	for _, cmd := range slices.Concat(worktreeMentions, worktreeNotCleared, worktreeMutations) {
		f.Add(cmd)
	}
	f.Fuzz(func(t *testing.T, cmd string) {
		// The mention makes the regex match, so every input reaches the parser.
		cmd = "echo 'git worktree remove " + testWorktree + "'\n" + cmd
		if matchesWorktreeMutation(cmd) && !blocksWorktreeMutation(cmd, testWorktreesDir) {
			requireOnlyLiteralCommands(t, cmd)
		}
	})
}

var (
	// printfText is a printf format that can only print its arguments as text.
	printfText = regexp.MustCompile(`^([^%\\]|%[%s]|\\[nt])*$`)
	// runsCode is a grep (ugrep) or rg option that starts a program.
	runsCode = regexp.MustCompile(`^(--(filter|pager|view|pre|hostname-bin|search-zip)|-[^-]*z)`)
)

// requireOnlyLiteralCommands fails unless every node of cmd, in both shells'
// grammars, is one a plain literal command is made of, and no printf format or
// search option among them can run code.
func requireOnlyLiteralCommands(t *testing.T, cmd string) {
	t.Helper()
	for _, lang := range []syntax.LangVariant{syntax.LangBash, syntax.LangZsh} {
		file, err := syntax.NewParser(syntax.Variant(lang)).Parse(strings.NewReader(cmd), "")
		if err != nil {
			t.Errorf("cleared %q, which %v cannot parse: %v", cmd, lang, err)
			return
		}
		syntax.Walk(file, func(n syntax.Node) bool {
			switch n := n.(type) {
			case nil, *syntax.File, *syntax.Word, *syntax.Lit:
			case *syntax.Stmt:
				if n.Cmd == nil || n.Negated || n.Background || n.Coprocess || n.Disown {
					t.Errorf("cleared %q (%v) with a bare, negated or background statement", cmd, lang)
				}
			case *syntax.CallExpr:
				name := ""
				if len(n.Args) > 0 {
					name = n.Args[0].Lit()
				}
				if len(n.Assigns) > 0 || !slices.Contains([]string{"echo", "printf", "grep", "rg", "cat", "git"}, name) ||
					name == "git" && (len(n.Args) < 3 || n.Args[1].Lit() != "commit") {
					t.Errorf("cleared %q (%v), which calls %q", cmd, lang, name)
				}
				for i, w := range n.Args {
					switch arg := wordText(w); {
					case name == "printf" && i == 1 && !printfText.MatchString(arg):
						t.Errorf("cleared %q (%v), whose printf format is %q", cmd, lang, arg)
					case (name == "grep" || name == "rg") && runsCode.MatchString(arg):
						t.Errorf("cleared %q (%v), which gives %s %q", cmd, lang, name, arg)
					}
				}
			case *syntax.BinaryCmd:
				if n.Op == syntax.PipeAll {
					t.Errorf("cleared %q (%v) with |&", cmd, lang)
				}
			case *syntax.Redirect:
				if n.Op != syntax.Hdoc && n.Word.Lit() != "/dev/null" {
					t.Errorf("cleared %q (%v), which redirects to a file", cmd, lang)
				}
			case *syntax.SglQuoted:
				if n.Dollar {
					t.Errorf("cleared %q (%v) with $'..'", cmd, lang)
				}
			case *syntax.DblQuoted:
				if n.Dollar {
					t.Errorf("cleared %q (%v) with $\"..\"", cmd, lang)
				}
			default:
				t.Errorf("cleared %q (%v), which holds a %T", cmd, lang, n)
			}
			return true
		})
	}
}

// wordText joins the text of a word's parts, without its quotes.
func wordText(w *syntax.Word) string {
	var b strings.Builder
	syntax.Walk(w, func(n syntax.Node) bool {
		switch n := n.(type) {
		case *syntax.Lit:
			b.WriteString(n.Value)
		case *syntax.SglQuoted:
			b.WriteString(n.Value)
		}
		return true
	})
	return b.String()
}

// A long command is parsed only up to a length the hook has time for.
func TestBlocksWorktreeMutationParsesOnlyBoundedCommands(t *testing.T) {
	const mention = "echo 'git worktree remove " + testWorktree + "' "
	fits := mention + strings.Repeat("x", maxMentionLen-len(mention))
	if blocksWorktreeMutation(fits, testWorktreesDir) {
		t.Errorf("a mention of %d bytes was blocked", len(fits))
	}
	if !blocksWorktreeMutation(fits+"x", testWorktreesDir) {
		t.Errorf("a mention of %d bytes was cleared", len(fits)+1)
	}
	for _, unit := range []string{"(", "{ ", "$(", "\"$(", "`", "if ", "a|", "$((", "<<A "} {
		cmd := mention + "; " + strings.Repeat(unit, (maxMentionLen-len(mention)-2)/len(unit))
		if !blocksWorktreeMutation(cmd, testWorktreesDir) {
			t.Errorf("a mention followed by a run of %q was cleared", unit)
		}
	}
}

// TestWorktreeGuardAgainstRealShells runs authored rows only, with a fake git
// first on PATH, in a scratch folder: a cleared mention never reaches git with
// a worktree command, and the subtle forms the guard keeps blocked do.
func TestWorktreeGuardAgainstRealShells(t *testing.T) {
	live := []struct{ shell, cmd string }{
		{"zsh", "printf 'x%n' 'a[$(git worktree remove " + testWorktree + ")]'"},
		{"zsh", "printf '\\u0025n' 'a[$(git worktree remove " + testWorktree + ")]'"},
		{"zsh", "printf 'x %s\\u0025n' y 'a[$(git worktree remove " + testWorktree + ")]'"},
		{"zsh", "{ true; echo x } always { git worktree remove " + testWorktree + " }"},
		{"bash", "cat <<$'E'\nx\nE\ngit worktree remove " + testWorktree + "\n$E"},
		{"zsh", "cat <<$'E'\nx\nE\ngit worktree remove " + testWorktree + "\n$E"},
		{"bash", "true \r# ; git worktree remove " + testWorktree},
		{"zsh", "true \r# ; git worktree remove " + testWorktree},
		{"bash", "echo() { sh -c \"$1\"; }; echo 'git worktree remove " + testWorktree + "'"},
		{"zsh", "echo() { sh -c \"$1\"; }; echo 'git worktree remove " + testWorktree + "'"},
	}
	for _, shell := range []string{"bash", "zsh"} {
		t.Run(shell, func(t *testing.T) {
			t.Parallel()
			path, err := exec.LookPath(shell)
			if err != nil {
				t.Skipf("no %s here", shell)
			}
			gitCalls := fakeGit(t, path)
			for _, cmd := range worktreeMentions {
				if calls := gitCalls(cmd); strings.Contains(calls, "<worktree>") {
					t.Errorf("%s ran a worktree command for the mention %q: %s", shell, cmd, calls)
				}
			}
			for _, l := range live {
				if l.shell != shell {
					continue
				}
				if calls := gitCalls(l.cmd); !strings.Contains(calls, "<worktree>") {
					t.Errorf("%s did not run the mutation in %q; the row is no longer a bypass", shell, l.cmd)
				}
				if !blocksWorktreeMutation(l.cmd, testWorktreesDir) {
					t.Errorf("blocksWorktreeMutation(%q) = false, and %s runs the mutation", l.cmd, shell)
				}
			}
		})
	}
}

// fakeGit puts a git that only records its arguments first on PATH. The
// function it returns runs a command in shell and gives the arguments every git
// call got, each in angle brackets.
func fakeGit(t *testing.T, shell string) func(cmd string) string {
	t.Helper()
	dir := t.TempDir()
	bin, log := filepath.Join(dir, "bin"), filepath.Join(dir, "log")
	if err := os.Mkdir(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	stub := "#!/bin/sh\nprintf '<%s>' \"$@\" >> '" + log + "'\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(stub), 0o700); err != nil {
		t.Fatal(err)
	}
	return func(cmd string) string {
		if err := os.WriteFile(log, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		args := []string{"-c", cmd}
		if filepath.Base(shell) == "zsh" {
			args = []string{"-f", "-c", cmd}
		}
		c := exec.CommandContext(t.Context(), shell, args...)
		c.Dir = t.TempDir()
		c.Env = []string{"HOME=" + dir, "PATH=" + bin + ":/usr/bin:/bin"}
		_ = c.Run() // rows may exit non-zero: a missing file, no rg, no match
		calls, err := os.ReadFile(log)
		if err != nil {
			t.Fatal(err)
		}
		return string(calls)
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
