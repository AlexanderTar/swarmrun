package hook

import (
	"regexp"
	"strings"
)

// swarmWorktreeMutation matches an agent trying to add or remove a worktree
// under the daemon's directory itself. It is deliberately narrow: `remove` and
// `add` are the two operations that desynchronize the worktrees table, and
// `remove` under ~/.swarm/worktrees is the measured actor behind ~210 stale
// rows (docs/specs/2026-09-23-worktree-cleanup-enforcement.md §1). `prune` and
// `list` are read-only-ish bookkeeping and are not blocked.
var swarmWorktreeMutation = regexp.MustCompile(`\bgit\b[^|;&]*\bworktree\b[^|;&]*\b(remove|add)\b`)

// worktreeGuardOrchestrator is the reason an orchestrator sees: it can see and
// call the swarm_worktree tool.
const worktreeGuardOrchestrator = "[swarm] ~/.swarm/worktrees belongs to the daemon. " +
	"Use the swarm_worktree tool (op: \"create\" / \"remove\") instead — its remove refuses a dirty " +
	"or unmerged tree and keeps the daemon's records straight, which raw git does not. " +
	"If superpowers:finishing-a-development-branch told you a path under worktrees/ is yours to " +
	"clean up: for a swarm worktree that is wrong. Skip that step."

// worktreeGuardWorker is the reason a parented agent sees. swarm_worktree is
// Roles: orchestratorRole (mcpserver/orchestrator.go:18), so a coder cannot
// see or call it: naming that tool to a worker is a dead end, and workers
// following superpowers Step 6 are the population most likely to hit this
// guard. Same ParentAgentID != "" test nativeQuestionRelay already uses.
const worktreeGuardWorker = "[swarm] ~/.swarm/worktrees belongs to the daemon, not to you — " +
	"your orchestrator and the daemon remove worktrees. " +
	"If superpowers:finishing-a-development-branch told you a path under worktrees/ is yours to " +
	"clean up: for a swarm worktree that is wrong. Skip that step and write your " +
	"`completed` checkpoint instead."

// blocksWorktreeMutation reports whether cmd mutates a worktree under
// worktreesDir. worktreesDir empty disables the check.
//
// The regex decides, as it always has: a `git ... worktree ... remove|add`
// with the directory after the verb. The directory must come after the verb,
// not merely appear somewhere in the command: `git -C ~/.swarm/worktrees/x
// commit -m "worktree add fix"` has both and is a legitimate commit. The one
// change is that maskData first blanks the text proven to be data (arguments
// of echo, printf, grep, rg and cat, commit messages, comments, heredoc bodies
// of those commands), so a mention in them no longer matches. The directory is
// then searched in the original text, so nothing the old match blocked is
// allowed by moving the directory into data.
//
// Masking applies only to a command line inside the small grammar of
// plainDataLine (shellgrammar.go). Outside it nothing is masked and the verdict
// is exactly the old text match: a control character other than a newline (a
// \r, a tab inside a line), a backslash, $'..' or $"..", (( or [[, a heredoc
// delimiter that is not a plain word, a # inside a $( ), <( ) or backtick
// substitution, and any of the words eval, source, ., alias, function, hash,
// enable, trap, coproc, xargs, env, case, a shell's name, PATH= and $_ (even
// inside quotes) leave the whole line unmasked. This is what keeps a form the
// reader mis-reads from clearing a real mutation.
//
// Known limits. Harmless but still blocked: a mention inside an sh -c or eval
// string, a $( ) or backtick substitution (only the commit-message heredoc
// wrapper is read), a trap action, or a git log --grep; anything on a line with
// a pipe, an output redirect (a heredoc written to a file too), a ( ) group or
// a function definition, because there the output of a data command may reach
// a shell; a comment on such a line too. Not covered, so a mutation could pass:
// a name that something else redefines before this command line or in the
// environment (a PATH script named echo or grep, a shell function exported from
// the environment, a DEBUG trap set earlier), and a shell where # does not
// start a comment.
func blocksWorktreeMutation(cmd, worktreesDir string) bool {
	if worktreesDir == "" {
		return false
	}
	m := swarmWorktreeMutation.FindStringIndex(maskData(cmd))
	return m != nil && strings.Contains(cmd[m[1]:], worktreesDir)
}
