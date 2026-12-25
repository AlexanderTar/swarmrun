package install_test

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/AlexanderTar/swarmrun/internal/execx"
	"github.com/AlexanderTar/swarmrun/internal/install"
)

// codexCuratedList is `codex plugin list` on a machine whose superpowers still
// comes from OpenAI's curated catalog (the state seen on 2026-12-08, 7.0.1).
const codexCuratedList = "Marketplace `openai-curated-remote`\n/x/marketplace.json\n\n" +
	"PLUGIN                             STATUS              VERSION  SOURCE\n" +
	"superpowers@openai-curated-remote  installed, enabled  7.0.1    https://github.com/obra/superpowers.git\n"

func before(t *testing.T, calls []string, first, second string) {
	t.Helper()
	i, j := slices.Index(calls, first), slices.Index(calls, second)
	if i < 0 || j < 0 || i > j {
		t.Errorf("want %q before %q; calls = %v", first, second, calls)
	}
}

func TestSyncInstallsCodexSuperpowersFromTheSuperpowersMarketplace(t *testing.T) {
	p, f := updater(t, fakeHome(t), "codex plugin list", "codex plugin marketplace add obra/superpowers-marketplace",
		"codex plugin add superpowers@superpowers-marketplace",
		"codex plugin add elements-of-style@superpowers-marketplace",
		"codex plugin add episodic-memory@superpowers-marketplace")
	got := results(p.Sync(context.Background(), []install.Kind{install.KindCodex}), install.KindCodex)
	if r := got["superpowers/install"]; r.Plugin == "" || r.Err != nil {
		t.Errorf("superpowers = %+v, want a successful install; calls = %v", r, f.Calls())
	}
}

func TestSyncReplacesCodexsCuratedSuperpowersWithTheMarketplaceOne(t *testing.T) {
	p, f := updater(t, fakeHome(t), "codex plugin marketplace add obra/superpowers-marketplace", "codex plugin marketplace upgrade",
		"codex plugin add superpowers@superpowers-marketplace", "codex plugin remove superpowers@openai-curated-remote",
		"codex plugin add elements-of-style@superpowers-marketplace", "codex plugin add episodic-memory@superpowers-marketplace")
	f.Responses["codex plugin list"] = execx.Result{Out: codexCuratedList}
	got := results(p.Sync(context.Background(), []install.Kind{install.KindCodex}), install.KindCodex)
	if r := got["superpowers/update"]; r.Plugin == "" || r.Err != nil {
		t.Errorf("superpowers = %+v, want a successful update; calls = %v", r, f.Calls())
	}
	// The curated copy goes only after the marketplace one is in.
	before(t, f.Calls(), "codex plugin add superpowers@superpowers-marketplace", "codex plugin remove superpowers@openai-curated-remote")
}

func TestUpdateMovesCodexSuperpowersOffTheCuratedCatalog(t *testing.T) {
	p, f := updater(t, fakeHome(t), "codex plugin marketplace add obra/superpowers-marketplace", "codex plugin marketplace upgrade",
		"codex plugin add superpowers@superpowers-marketplace", "codex plugin remove superpowers@openai-curated-remote")
	f.Responses["codex plugin list"] = execx.Result{Out: codexCuratedList}
	got := p.Update(context.Background(), []install.Kind{install.KindCodex}, never)
	want := []string{"codex plugin list", "codex plugin marketplace add obra/superpowers-marketplace", "codex plugin marketplace upgrade",
		"codex plugin add superpowers@superpowers-marketplace", "codex plugin remove superpowers@openai-curated-remote"}
	if !slices.Equal(f.Calls(), want) {
		t.Errorf("calls = %v, want %v", f.Calls(), want)
	}
	if r := results(got, install.KindCodex)["superpowers/update"]; r.Plugin == "" || r.Err != nil {
		t.Errorf("results = %+v", got)
	}
}

func TestUpdateKeepsTheCuratedCodexCopyWhenTheMarketplaceOneFailsToInstall(t *testing.T) {
	p, f := updater(t, fakeHome(t), "codex plugin marketplace add obra/superpowers-marketplace", "codex plugin marketplace upgrade")
	f.Responses["codex plugin list"] = execx.Result{Out: codexCuratedList}
	got := p.Update(context.Background(), []install.Kind{install.KindCodex}, never)
	if slices.Contains(f.Calls(), "codex plugin remove superpowers@openai-curated-remote") {
		t.Errorf("the curated copy was removed although the new one is not installed: %v", f.Calls())
	}
	if r := results(got, install.KindCodex)["superpowers/update"]; r.Err == nil {
		t.Errorf("the failed install must be reported: %+v", got)
	}
}

// seedNativeLocal writes a local plugin checkout holding body, the way a
// developer's own superpowers checkout (provenance native-local) looks.
func seedNativeLocal(t *testing.T, body string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "superpowers")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestUpdateMovesMuseSuperpowersFromALocalCheckoutToTheMarketplace(t *testing.T) {
	c := fakeHome(t)
	// Even a checkout whose files match the marketplace snapshot is a different
	// source: provenance, not content, decides.
	gens := seedMuseGenerations(t, c, "2")
	newest := filepath.Join(gens, "2", "source", ".muse-claude-sources", "0", "superpowers")
	if err := os.MkdirAll(newest, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(newest, "SKILL.md"), []byte("same"), 0o644); err != nil {
		t.Fatal(err)
	}
	local := seedNativeLocal(t, "same")
	p, f := updater(t, c, "muse plugins marketplace add superpowers-marketplace https://github.com/obra/superpowers-marketplace",
		"muse plugins marketplace update superpowers-marketplace",
		"muse plugins remove superpowers", "muse plugins install superpowers@superpowers-marketplace")
	f.Responses["muse plugins list --json"] = execx.Result{Out: museList("native-local", local)}
	f.Responses["muse plugins marketplace list --json"] = execx.Result{Out: `{"marketplaces":[]}`}
	got := p.Update(context.Background(), []install.Kind{install.KindMuse}, never)
	want := []string{"muse plugins list --json", "muse plugins marketplace list --json",
		"muse plugins marketplace add superpowers-marketplace https://github.com/obra/superpowers-marketplace",
		"muse plugins marketplace update superpowers-marketplace",
		"muse plugins remove superpowers", "muse plugins install superpowers@superpowers-marketplace"}
	if !slices.Equal(f.Calls(), want) {
		t.Errorf("calls = %v\nwant    %v", f.Calls(), want)
	}
	if r := results(got, install.KindMuse)["superpowers/update"]; r.Plugin == "" || r.Err != nil {
		t.Errorf("results = %+v", got)
	}
}

// testdata/muse-plugins-list-native-local.json is the real capture with the
// provenance and path of a local checkout, as the user's Mac showed before.
func TestSyncReinstallsMuseSuperpowersFromTheMarketplaceInsteadOfUpdatingTheLocalCheckout(t *testing.T) {
	p, f := updater(t, fakeHome(t), "muse plugins marketplace list --json",
		"muse plugins remove superpowers", "muse plugins install superpowers@superpowers-marketplace",
		"muse plugins install elements-of-style@superpowers-marketplace")
	f.Responses["muse plugins list --json"] = execx.Result{Out: string(capture(t, "muse-plugins-list-native-local.json"))}
	f.Responses["muse plugins marketplace list --json"] = execx.Result{Out: `{"marketplaces":[{"name":"superpowers-marketplace"}]}`}
	got := results(p.Sync(context.Background(), []install.Kind{install.KindMuse}), install.KindMuse)
	if r := got["superpowers/update"]; r.Plugin == "" || r.Err != nil {
		t.Errorf("superpowers = %+v; calls = %v", r, f.Calls())
	}
	if slices.Contains(f.Calls(), "muse plugins update superpowers") {
		t.Errorf("`muse plugins update` keeps the local checkout as the source: %v", f.Calls())
	}
	before(t, f.Calls(), "muse plugins remove superpowers", "muse plugins install superpowers@superpowers-marketplace")
}
