package install

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/AlexanderTar/swarmrun/internal/execx"
)

// git runs real git in a temp repository, with signing off and a fixed identity.
func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "commit.gpgsign=false", "-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "init.defaultBranch=main"}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

// commit adds a file in dir and commits it, returning the new sha.
func commit(t *testing.T, dir, file, subject string) string {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, file), []byte(subject), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, dir, "add", file)
	git(t, dir, "commit", "-m", subject)
	return git(t, dir, "rev-parse", "HEAD")
}

// upstream is a bare origin, the recorded checkout cloned from it, and a second clone to push from.
type upstream struct{ origin, checkout, pusher string }

func newUpstream(t *testing.T) upstream {
	t.Helper()
	root := t.TempDir()
	u := upstream{origin: filepath.Join(root, "origin.git"), checkout: filepath.Join(root, "checkout"), pusher: filepath.Join(root, "pusher")}
	git(t, root, "init", "--bare", "-b", "main", u.origin)
	git(t, root, "clone", u.origin, u.pusher)
	commit(t, u.pusher, "a.txt", "first")
	git(t, u.pusher, "push", "origin", "main")
	git(t, root, "clone", u.origin, u.checkout)
	return u
}

// push commits to origin/main from the second clone and returns the sha.
func (u upstream) push(t *testing.T, subject string) string {
	t.Helper()
	sha := commit(t, u.pusher, strings.ReplaceAll(subject, " ", "-")+".txt", subject)
	git(t, u.pusher, "push", "origin", "main")
	return sha
}

type updateRig struct {
	u        upstream
	cfg      Config
	up       *SelfUpdater
	opened   []UpdateInfo
	notified []UpdateInfo
	openErr  error
}

func newRig(t *testing.T) *updateRig {
	t.Helper()
	r := &updateRig{u: newUpstream(t), cfg: Config{Home: t.TempDir(), Path: os.Getenv("PATH")}}
	if err := r.cfg.RecordSource(r.u.checkout, r.cfg.Path); err != nil {
		t.Fatal(err)
	}
	r.up = r.newUpdater()
	return r
}

// newUpdater is a fresh updater over the same home, as after a daemon restart.
func (r *updateRig) newUpdater() *SelfUpdater {
	return &SelfUpdater{Cfg: r.cfg, Run: execx.Run, Now: time.Now,
		Open:   func(_ context.Context, u UpdateInfo) error { r.opened = append(r.opened, u); return r.openErr },
		Notify: func(_ context.Context, u UpdateInfo) { r.notified = append(r.notified, u) }}
}

func (r *updateRig) state() SelfUpdateState { return ReadSelfUpdateState(r.cfg.Home) }

func TestSelfUpdateOffersAnUpdateWhenMainIsAheadAndNotifiesOnce(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	sha := r.u.push(t, "add the thing")

	r.up.Pass(ctx)
	want := UpdateInfo{SHA: sha, Subject: "add the thing"}
	if len(r.opened) != 1 || r.opened[0] != want || len(r.notified) != 1 || r.notified[0] != want {
		t.Fatalf("opened = %+v notified = %+v, want one request and one notice for %+v", r.opened, r.notified, want)
	}
	if st := r.state(); st.Ready == nil || *st.Ready != want || st.Warn != "" {
		t.Fatalf("state = %+v, want the update ready", st)
	}

	// The same sha an hour later, and again after a daemon restart: the request stays, nobody is told twice.
	r.up.Pass(ctx)
	r.newUpdater().Pass(ctx)
	if len(r.notified) != 1 {
		t.Fatalf("notified %d times for one sha, want 1", len(r.notified))
	}
	if n := len(r.opened); n == 0 || r.opened[n-1] != want {
		t.Fatalf("the request was not kept for the same sha: %+v", r.opened)
	}

	// A newer main is a new notice.
	sha2 := r.u.push(t, "and another")
	r.up.Pass(ctx)
	if n := len(r.notified); n != 2 || r.notified[1].SHA != sha2 {
		t.Fatalf("notified = %+v, want a second notice for %s", r.notified, sha2)
	}
}

func TestSelfUpdateIsQuietWhenTheCheckoutIsCurrent(t *testing.T) {
	r := newRig(t)
	r.up.Pass(context.Background())
	if len(r.opened) != 0 || len(r.notified) != 0 {
		t.Fatalf("opened = %+v notified = %+v for a checkout that is up to date", r.opened, r.notified)
	}
	if st := r.state(); st.Ready != nil || st.Warn != "" || st.CheckedAt.IsZero() {
		t.Fatalf("state = %+v, want a recorded check with nothing ready and no warning", st)
	}
}

func TestSelfUpdateWarnsInsteadOfOfferingWhenTheCheckoutCannotFastForward(t *testing.T) {
	for name, tc := range map[string]func(t *testing.T, r *updateRig){
		"dirty tree": func(t *testing.T, r *updateRig) {
			if err := os.WriteFile(filepath.Join(r.u.checkout, "a.txt"), []byte("edited"), 0o644); err != nil {
				t.Fatal(err)
			}
		},
		"diverged": func(t *testing.T, r *updateRig) { commit(t, r.u.checkout, "local.txt", "local only") },
		"another branch": func(t *testing.T, r *updateRig) {
			git(t, r.u.checkout, "switch", "-c", "feature")
		},
		"origin unreachable": func(t *testing.T, r *updateRig) {
			if err := os.RemoveAll(r.u.origin); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			r.u.push(t, "new main") // origin is ahead of whatever the case does to the checkout
			tc(t, r)
			r.up.Pass(context.Background())
			st := r.state()
			if len(r.opened) != 0 || len(r.notified) != 0 || st.Ready != nil {
				t.Fatalf("opened = %+v notified = %+v state = %+v; a checkout that can't fast-forward must not be offered", r.opened, r.notified, st)
			}
			if st.Warn == "" {
				t.Fatalf("state = %+v, want a WARN reason", st)
			}
		})
	}
}

func TestSelfUpdateOfferClearsAWarningOnceTheCheckoutIsFixed(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	sha := r.u.push(t, "new main")
	if err := os.WriteFile(filepath.Join(r.u.checkout, "a.txt"), []byte("edited"), 0o644); err != nil {
		t.Fatal(err)
	}
	r.up.Pass(ctx)
	if r.state().Warn == "" {
		t.Fatal("no warning for a dirty tree")
	}
	git(t, r.u.checkout, "checkout", "--", "a.txt")
	r.up.Pass(ctx)
	if st := r.state(); st.Warn != "" || st.Ready == nil || st.Ready.SHA != sha {
		t.Fatalf("state = %+v, want the update ready and no warning", st)
	}
}

func TestSelfUpdateFailedRequestIsNotAnnouncedAndIsRetried(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	r.u.push(t, "new main")
	r.openErr = errors.New("database is locked")
	r.up.Pass(ctx)
	if len(r.notified) != 0 || r.state().Notified != "" {
		t.Fatalf("notified = %+v: told the user about a request that was never opened", r.notified)
	}
	r.openErr = nil
	r.up.Pass(ctx)
	if len(r.notified) != 1 {
		t.Fatalf("notified = %d, want 1 once the request opened", len(r.notified))
	}
}
