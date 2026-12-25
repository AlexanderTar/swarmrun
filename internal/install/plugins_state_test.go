package install

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func stateFile(home string) string { return filepath.Join(home, "state", "plugin-updates.json") }

func TestPluginStateRecordsEachKindsLastAttemptSuccessErrorAndBackoff(t *testing.T) {
	r := newLoopRig(t, 1)
	r.installd = []Kind{KindClaude, KindCodex}
	r.u.Versions = func(_ context.Context, k Kind) map[string]string {
		return map[string]string{"superpowers": "5.1.0-" + string(k)}
	}
	r.script = func(_ int, kinds []Kind) []PluginResult {
		return []PluginResult{
			{Kind: KindClaude, Plugin: "superpowers", Action: "update"},
			{Kind: KindCodex, Plugin: "superpowers", Action: "update", Err: errors.New("offline")},
		}
	}
	r.u.Loop(r.ctx)
	at := r.calls[0].at
	st, err := ReadPluginUpdateState(r.u.Home)
	if err != nil {
		t.Fatal(err)
	}
	claude, codex := st.Kinds[KindClaude], st.Kinds[KindCodex]
	if claude == nil || codex == nil {
		t.Fatalf("state holds %v, want claude and codex", st.Kinds)
	}
	if !claude.LastAttempt.Equal(at) || !claude.LastSuccess.Equal(at) || claude.Error != "" || claude.Versions["superpowers"] != "5.1.0-claude" {
		t.Errorf("claude = %+v, want attempted and succeeded at %v with its versions", claude, at)
	}
	if !codex.LastAttempt.Equal(at) || !codex.LastSuccess.IsZero() || codex.Error != "offline" || !codex.NextAttempt.Equal(at.Add(time.Hour)) {
		t.Errorf("codex = %+v, want a failed attempt at %v, error offline and the next attempt an hour later", codex, at)
	}
}

func TestPluginStateKeepsWhenADeferralBeganUntilTheKindUpdates(t *testing.T) {
	r := newLoopRig(t, 4)
	r.installd = []Kind{KindCursor}
	r.script = func(call int, _ []Kind) []PluginResult {
		if call <= 3 {
			return []PluginResult{{Kind: KindCursor, Action: "deferred"}}
		}
		return []PluginResult{{Kind: KindCursor, Plugin: "superpowers", Action: "update"}}
	}
	var seen []time.Time
	update := r.u.Update
	r.u.Update = func(ctx context.Context, k []Kind, live func(Kind) bool) []PluginResult {
		if st, _ := ReadPluginUpdateState(r.u.Home); st.Kinds[KindCursor] != nil {
			seen = append(seen, st.Kinds[KindCursor].DeferredSince)
		}
		return update(ctx, k, live)
	}
	r.u.Loop(r.ctx)
	first := r.calls[0].at
	// before passes 2, 3 and 4 the file already says deferral began at pass 1
	if len(seen) != 3 || !seen[0].Equal(first) || !seen[1].Equal(first) || !seen[2].Equal(first) {
		t.Fatalf("deferred_since seen before later passes = %v, want %v throughout", seen, first)
	}
	st, _ := ReadPluginUpdateState(r.u.Home)
	if k := st.Kinds[KindCursor]; !k.DeferredSince.IsZero() || k.LastSuccess.IsZero() {
		t.Fatalf("after the update the state is %+v, want the deferral cleared and a success time", k)
	}
}

func TestPluginStateSurvivesADaemonRestart(t *testing.T) {
	r := newLoopRig(t, 1)
	r.installd = []Kind{KindClaude}
	r.script = func(int, []Kind) []PluginResult {
		return []PluginResult{{Kind: KindClaude, Action: "update", Err: errors.New("offline")}}
	}
	r.u.Loop(r.ctx)
	// a new daemon, 10 minutes after the failed pass: the hour of backoff still holds
	r2 := newLoopRig(t, 1)
	r2.u.Home = r.u.Home
	r2.installd = []Kind{KindClaude}
	r2.now = r.now.Add(10 * time.Minute)
	r2.u.Pass(r2.ctx)
	if len(r2.calls) != 0 {
		t.Fatal("a restarted daemon retried a kind that is still backing off")
	}
}

func TestPluginStateWriteIsAtomic(t *testing.T) {
	home := t.TempDir()
	good := PluginUpdateState{Kinds: map[Kind]*KindUpdateState{KindClaude: {Failures: 2, Error: "boom"}}}
	if err := WritePluginUpdateState(home, good); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(stateFile(home))
	if err != nil {
		t.Fatal(err)
	}
	if ents, _ := os.ReadDir(filepath.Dir(stateFile(home))); len(ents) != 1 {
		t.Fatalf("state dir holds %d entries after a write, want only the file", len(ents))
	}
	if info, _ := os.Stat(stateFile(home)); info.Mode().Perm() != 0o600 {
		t.Fatalf("state file mode = %v, want 0600", info.Mode().Perm())
	}
	// a write that cannot create its temp file must leave the old file untouched
	dir := filepath.Dir(stateFile(home))
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(dir, 0o700)
	if err := WritePluginUpdateState(home, PluginUpdateState{Kinds: map[Kind]*KindUpdateState{KindCodex: {}}}); err == nil {
		t.Fatal("writing into a read-only state dir succeeded; the file must be replaced, never rewritten in place")
	}
	after, _ := os.ReadFile(stateFile(home))
	if string(after) != string(before) {
		t.Fatalf("a failed write changed the state file:\n%s", after)
	}
	got, err := ReadPluginUpdateState(home)
	if err != nil || got.Kinds[KindClaude] == nil || got.Kinds[KindClaude].Error != "boom" {
		t.Fatalf("read back %+v, %v", got, err)
	}
}

func TestPluginStateMissingOrCorruptFileReadsAsEmpty(t *testing.T) {
	home := t.TempDir()
	if st, err := ReadPluginUpdateState(home); err != nil || len(st.Kinds) != 0 {
		t.Fatalf("missing file = %+v, %v; want empty and no error", st, err)
	}
	if err := os.MkdirAll(filepath.Dir(stateFile(home)), 0o700); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(stateFile(home), []byte("{not json"), 0o600)
	st, err := ReadPluginUpdateState(home)
	if err == nil || st.Kinds == nil {
		t.Fatalf("corrupt file = %+v, %v; want an error and a usable empty state", st, err)
	}
}
