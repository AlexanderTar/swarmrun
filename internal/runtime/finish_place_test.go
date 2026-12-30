package runtime

import (
	"context"
	"database/sql"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/AlexanderTar/swarmrun/internal/execx"
)

// TestFinishPromptReportsWhereTheCodeIs checks the finish question against real
// git repos: already on the default branch, pushed, not pushed, a squash, a
// local-only main, and a repo with no remote. Git errors keep today's wording.
func TestFinishPromptReportsWhereTheCodeIs(t *testing.T) {
	t.Parallel()

	t.Run("on origin's default branch", func(t *testing.T) {
		t.Parallel()
		s, _, _ := newStore(t)
		ep := seedEpicWithTask(t, s)
		dir, sha := initMainRepo(t)
		addOrigin(t, dir)
		seedFinishRepoAt(t, s, "proj", githubRemote, "main", dir)
		calls := watchLocalGit(t, s)
		want := finishQuestion(ep.Key, "Branch main at "+sha[:7]+", already on origin/main.")
		if got := promptFor(t, s, KindAcceptEpic, ep.ID, oneGit("proj", "main", sha)).Question; got != want {
			t.Fatalf("question = %q, want %q", got, want)
		}
		assertNoNetwork(t, calls())
	})

	t.Run("no remote uses the local default branch", func(t *testing.T) {
		t.Parallel()
		s, _, _ := newStore(t)
		ep := seedEpicWithTask(t, s)
		dir, sha := initMainRepo(t)
		seedFinishRepoAt(t, s, "docs", "", "main", dir)
		want := finishQuestion(ep.Key, "Branch main at "+sha[:7]+", already on main.")
		if got := promptFor(t, s, KindAcceptEpic, ep.ID, oneGit("docs", "main", sha)).Question; got != want {
			t.Fatalf("question = %q, want %q", got, want)
		}
	})

	t.Run("pushed branch", func(t *testing.T) {
		t.Parallel()
		s, _, _ := newStore(t)
		ep := seedEpicWithTask(t, s)
		dir, _ := initMainRepo(t)
		addOrigin(t, dir)
		sha := commitOnBranch(t, dir, "feature", "feature.txt", "feature.txt")
		gitCmd(t, dir, "push", "-q", "origin", "feature")
		seedFinishRepoAt(t, s, "proj", githubRemote, "main", dir)
		want := finishQuestion(ep.Key, "Branch feature at "+sha[:7]+", pushed.")
		got := promptFor(t, s, KindAcceptEpic, ep.ID, oneGit("proj", "feature", sha)).Question
		if got != want {
			t.Fatalf("question = %q, want %q", got, want)
		}
	})

	t.Run("only on local main", func(t *testing.T) {
		t.Parallel()
		s, _, _ := newStore(t)
		ep := seedEpicWithTask(t, s)
		dir, _ := initMainRepo(t)
		addOrigin(t, dir)
		sha := commitFileIn(t, dir, "local.txt", "local\n")
		seedFinishRepoAt(t, s, "proj", githubRemote, "main", dir)
		want := finishQuestion(ep.Key, "Branch main at "+sha[:7]+", not pushed.")
		if got := promptFor(t, s, KindAcceptEpic, ep.ID, oneGit("proj", "main", sha)).Question; got != want {
			t.Fatalf("question = %q, want %q", got, want)
		}
	})

	t.Run("squash already on origin's default branch", func(t *testing.T) {
		t.Parallel()
		s, _, _ := newStore(t)
		ep := seedEpicWithTask(t, s)
		dir, _ := initMainRepo(t)
		addOrigin(t, dir)
		sha := commitOnBranch(t, dir, "feature", "feature.txt", "feature.txt")
		// One different commit on main: same feature bytes, plus a later file.
		// A second commit of only feature.txt can hash-collide with the branch
		// commit when the parent, tree and message match in the same second.
		gitCmd(t, dir, "checkout", "-q", "main")
		if err := os.WriteFile(filepath.Join(dir, "feature.txt"), []byte("feature.txt"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "later.txt"), []byte("later"), 0o644); err != nil {
			t.Fatal(err)
		}
		gitCmd(t, dir, "add", "feature.txt", "later.txt")
		gitCmd(t, dir, "commit", "-q", "-m", "land")
		gitCmd(t, dir, "push", "-q", "origin", "main")
		if gitOk(dir, "merge-base", "--is-ancestor", sha, "refs/remotes/origin/main") {
			t.Fatal("precondition: a squashed commit is not an ancestor of origin/main")
		}
		seedFinishRepoAt(t, s, "proj", githubRemote, "main", dir)
		want := finishQuestion(ep.Key, "Branch feature at "+sha[:7]+", already on origin/main.")
		if got := promptFor(t, s, KindAcceptEpic, ep.ID, oneGit("proj", "feature", sha)).Question; got != want {
			t.Fatalf("question = %q, want %q", got, want)
		}
	})

	t.Run("mixed landed pushed and unpushed", func(t *testing.T) {
		t.Parallel()
		s, _, _ := newStore(t)
		ep := seedEpicWithTask(t, s)
		landedDir, landed := initMainRepo(t)
		addOrigin(t, landedDir)
		pushedDir, _ := initMainRepo(t)
		addOrigin(t, pushedDir)
		pushed := commitOnBranch(t, pushedDir, "feature", "feature.txt", "feature.txt")
		gitCmd(t, pushedDir, "push", "-q", "origin", "feature")
		freshDir, _ := initMainRepo(t)
		addOrigin(t, freshDir)
		fresh := commitFileIn(t, freshDir, "local.txt", "local\n")
		seedFinishRepoAt(t, s, "a", githubRemote, "main", landedDir)
		seedFinishRepoAt(t, s, "b", githubRemote, "main", pushedDir)
		seedFinishRepoAt(t, s, "c", githubRemote, "main", freshDir)
		gitJSON := "[" + strings.Join([]string{
			gitObj("a", "main", landed),
			gitObj("b", "feature", pushed),
			gitObj("c", "main", fresh),
		}, ",") + "]"
		want := finishQuestion(ep.Key,
			"Already on the default branch: a main at "+landed[:7]+". "+
				"Pushed: b feature at "+pushed[:7]+". "+
				"Not pushed: c main at "+fresh[:7]+".")
		if got := promptFor(t, s, KindAcceptEpic, ep.ID, gitJSON).Question; got != want {
			t.Fatalf("question = %q, want %q", got, want)
		}
	})

	t.Run("nothing pushed keeps today's wording", func(t *testing.T) {
		t.Parallel()
		s, _, _ := newStore(t)
		ep := seedEpicWithTask(t, s)
		aDir, _ := initMainRepo(t)
		addOrigin(t, aDir)
		a := commitFileIn(t, aDir, "a.txt", "a\n")
		bDir, _ := initMainRepo(t)
		addOrigin(t, bDir)
		b := commitFileIn(t, bDir, "b.txt", "b\n")
		seedFinishRepoAt(t, s, "a", githubRemote, "main", aDir)
		seedFinishRepoAt(t, s, "b", githubRemote, "main", bDir)
		gitJSON := "[" + gitObj("a", "main", a) + "," + gitObj("b", "main", b) + "]"
		want := finishQuestion(ep.Key, "Not pushed: a main at "+a[:7]+", b main at "+b[:7]+".")
		if got := promptFor(t, s, KindAcceptEpic, ep.ID, gitJSON).Question; got != want {
			t.Fatalf("question = %q, want %q", got, want)
		}
	})

	t.Run("git error unknown repo and empty base stay not pushed", func(t *testing.T) {
		t.Parallel()
		s, _, _ := newStore(t)
		ep := seedEpicWithTask(t, s)
		calls := watchLocalGit(t, s)
		seedFinishRepoAt(t, s, "broken", githubRemote, "main", t.TempDir())
		if got, want := promptFor(t, s, KindAcceptEpic, ep.ID, oneGit("broken", "main", "3f9c2ab0123456")).Question,
			finishQuestion(ep.Key, "Branch main at 3f9c2ab, not pushed."); got != want {
			t.Fatalf("git error question = %q, want %q", got, want)
		}
		if got, want := promptFor(t, s, KindAcceptEpic, ep.ID, oneGit("missing", "b", "3f9c2ab0123456")).Question,
			finishQuestion(ep.Key, "Branch b at 3f9c2ab, not pushed."); got != want {
			t.Fatalf("unknown repo question = %q, want %q", got, want)
		}
		seedFinishRepoAt(t, s, "nobase", githubRemote, "", t.TempDir())
		if got, want := promptFor(t, s, KindAcceptEpic, ep.ID, oneGit("nobase", "b", "3f9c2ab0123456")).Question,
			finishQuestion(ep.Key, "Branch b at 3f9c2ab, not pushed."); got != want {
			t.Fatalf("empty base question = %q, want %q", got, want)
		}
		assertNoNetwork(t, calls())
	})

	t.Run("a frozen question is replayed after git changes", func(t *testing.T) {
		t.Parallel()
		s, _, _ := newStore(t)
		ctx := t.Context()
		ep := seedEpicWithTask(t, s)
		dir, sha := initMainRepo(t)
		addOrigin(t, dir)
		seedFinishRepoAt(t, s, "proj", githubRemote, "main", dir)
		openAcceptRowGit(t, s, "req_landed", "accept_epic", ep.Key, oneGit("proj", "main", sha))
		req, err := s.RequestByID(ctx, "req_landed")
		if err != nil {
			t.Fatal(err)
		}
		var first NativePrompt
		if err := s.tx(ctx, func(tx *sql.Tx) error {
			var err error
			first, err = s.storedNativePromptTx(ctx, tx, req)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		want := finishQuestion(ep.Key, "Branch main at "+sha[:7]+", already on origin/main.")
		if first.Question != want {
			t.Fatalf("question = %q, want %q", first.Question, want)
		}
		gitCmd(t, dir, "update-ref", "-d", "refs/remotes/origin/main")
		req, err = s.RequestByID(ctx, "req_landed")
		if err != nil {
			t.Fatal(err)
		}
		var again NativePrompt
		if err := s.tx(ctx, func(tx *sql.Tx) error {
			var err error
			again, err = s.storedNativePromptTx(ctx, tx, req)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if again.Question != first.Question {
			t.Fatalf("replay = %q, want the frozen %q", again.Question, first.Question)
		}
		live := promptFor(t, s, KindAcceptEpic, ep.ID, oneGit("proj", "main", sha)).Question
		if live == first.Question || !strings.Contains(live, "not pushed") {
			t.Fatalf("a fresh question after the ref is gone = %q, want not pushed", live)
		}
	})
}

func finishQuestion(key, rest string) string {
	return "Finish " + key + " \"Build it\"? " + rest
}

func oneGit(repo, branch, sha string) string {
	return "[" + gitObj(repo, branch, sha) + "]"
}

func gitObj(repo, branch, sha string) string {
	return `{"repo":"` + repo + `","branch":"` + branch + `","sha":"` + sha + `"}`
}

func seedFinishRepoAt(t *testing.T, s *Store, name, remote, base, path string) {
	t.Helper()
	mustExec(t, s.DB, `INSERT INTO repos (id, name, path, remote_url, remote_owner, default_branch, source, created_at, updated_at)
		VALUES (?, ?, ?, ?, 'o', ?, 'manual', 1, 1)`, "repo_"+name, name, path, nullIf(remote), base)
}

// watchLocalGit records every command the question builder runs and fails the
// test if one leaves the machine.
func watchLocalGit(t *testing.T, s *Store) func() []string {
	t.Helper()
	var calls []string
	s.Exec = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		calls = append(calls, name+" "+strings.Join(args, " "))
		return execx.Run(ctx, name, args...)
	}
	return func() []string { return calls }
}

func assertNoNetwork(t *testing.T, calls []string) {
	t.Helper()
	for _, c := range calls {
		if strings.HasPrefix(c, "gh ") || strings.Contains(c, " fetch") || strings.Contains(c, " push") || strings.Contains(c, " ls-remote") {
			t.Errorf("question builder reached the network: %s", c)
		}
	}
}

func initMainRepo(t *testing.T) (dir, head string) {
	t.Helper()
	dir = filepath.Join(t.TempDir(), "proj")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	gitCmd(t, dir, "init", "-q", "-b", "main")
	gitCmd(t, dir, "config", "user.email", "t@example.com")
	gitCmd(t, dir, "config", "user.name", "t")
	gitCmd(t, dir, "config", "commit.gpgsign", "false")
	commitFileIn(t, dir, "README.md", "hi\n")
	return dir, gitCmd(t, dir, "rev-parse", "HEAD")
}

func addOrigin(t *testing.T, repo string) {
	t.Helper()
	bare := filepath.Join(t.TempDir(), "origin.git")
	gitCmd(t, filepath.Dir(bare), "init", "--bare", "-q", "-b", "main", bare)
	gitCmd(t, repo, "remote", "add", "origin", bare)
	gitCmd(t, repo, "push", "-q", "origin", "main")
	gitCmd(t, repo, "rev-parse", "--verify", "refs/remotes/origin/main")
}

func commitOnBranch(t *testing.T, dir, branch, name, body string) string {
	t.Helper()
	gitCmd(t, dir, "checkout", "-q", "-b", branch)
	return commitFileIn(t, dir, name, body)
}

func commitFileIn(t *testing.T, dir, name, body string) string {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	gitCmd(t, dir, "add", name)
	gitCmd(t, dir, "commit", "-q", "-m", name)
	return gitCmd(t, dir, "rev-parse", "HEAD")
}

func gitCmd(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

func gitOk(dir string, args ...string) bool {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	return cmd.Run() == nil
}
