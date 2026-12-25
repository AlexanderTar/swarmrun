package install_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/AlexanderTar/swarmrun/internal/execx"
	"github.com/AlexanderTar/swarmrun/internal/grokhome"
	"github.com/AlexanderTar/swarmrun/internal/install"
)

func never(install.Kind) bool { return false }

func always(install.Kind) bool { return true }

// updater builds Plugins over a scripted runner. Each given command succeeds;
// any other command fails the run (the Fake errors on unknown argv).
func updater(t *testing.T, c install.Config, ok ...string) (install.Plugins, *execx.Fake) {
	t.Helper()
	f := &execx.Fake{Responses: map[string]execx.Result{}}
	for _, cmd := range ok {
		f.Responses[cmd] = execx.Result{Out: "ok"}
	}
	return updaterWith(t, c, f), f
}

func updaterWith(t *testing.T, c install.Config, f *execx.Fake) install.Plugins {
	t.Helper()
	srv := marketplaceServer(t)
	return install.Plugins{Cfg: c, Run: f.Runner(), HTTP: srv.Client(), MarketplaceURL: srv.URL, Log: &bytes.Buffer{}}
}

func results(got []install.PluginResult, kind install.Kind) map[string]install.PluginResult {
	m := map[string]install.PluginResult{}
	for _, r := range got {
		if r.Kind == kind {
			m[r.Plugin+"/"+r.Action] = r
		}
	}
	return m
}

func TestUpdateClaudeRefreshesTheMarketplaceThenOnlyItsInstalledPlugins(t *testing.T) {
	c := fakeHome(t)
	list := string(capture(t, "claude-plugin-list.json"))
	const mp = "@superpowers-marketplace"
	// Every superpowers-marketplace plugin in the real capture, in list order.
	// The capture also holds plugins from other marketplaces (including a second
	// "superpowers@synced"), which must never be touched.
	names := []string{"claude-session-driver", "double-shot-latte", "elements-of-style", "episodic-memory",
		"private-journal-mcp", "superpowers-chrome", "superpowers-developing-for-claude-code", "superpowers-lab", "superpowers"}
	want := []string{"claude plugin list --json", "claude plugin marketplace update superpowers-marketplace"}
	for _, n := range names {
		want = append(want, "claude plugin update "+n+mp)
	}
	f := &execx.Fake{Responses: map[string]execx.Result{"claude plugin list --json": {Out: list}}}
	for _, cmd := range want[1:] {
		f.Responses[cmd] = execx.Result{Out: "ok"}
	}
	p := updaterWith(t, c, f)
	// A running claude agent never defers the update: the new version gets its
	// own folder beside the old one.
	got := p.Update(context.Background(), []install.Kind{install.KindClaude}, always)
	if !slices.Equal(f.Calls(), want) {
		t.Errorf("calls =\n%s\nwant\n%s", strings.Join(f.Calls(), "\n"), strings.Join(want, "\n"))
	}
	for _, r := range got {
		if r.Err != nil || r.Action != "update" {
			t.Errorf("result = %+v, want a successful update", r)
		}
	}
	if len(got) != len(names) {
		t.Errorf("results = %d, want %d", len(got), len(names))
	}
}

func TestUpdateClaudeWithNothingInstalledRunsNoUpdates(t *testing.T) {
	p, f := updater(t, fakeHome(t), "claude plugin list --json")
	f.Responses["claude plugin list --json"] = execx.Result{Out: `[{"id":"ponytail@ponytail","version":"1"}]`}
	if got := p.Update(context.Background(), []install.Kind{install.KindClaude}, never); len(got) != 0 {
		t.Errorf("results = %+v, want none", got)
	}
	if calls := f.Calls(); !slices.Equal(calls, []string{"claude plugin list --json"}) {
		t.Errorf("calls = %v, want only the list", calls)
	}
}

func TestUpdateKeepsGoingWhenOnePluginFails(t *testing.T) {
	p, f := updater(t, fakeHome(t), "claude plugin marketplace update superpowers-marketplace",
		"claude plugin update elements-of-style@superpowers-marketplace")
	f.Responses["claude plugin list --json"] = execx.Result{
		Out: `[{"id":"superpowers@superpowers-marketplace"},{"id":"elements-of-style@superpowers-marketplace"}]`}
	f.Responses["claude plugin update superpowers@superpowers-marketplace"] = execx.Result{Err: errors.New("boom")}
	got := results(p.Update(context.Background(), []install.Kind{install.KindClaude}, never), install.KindClaude)
	if got["superpowers/update"].Err == nil {
		t.Errorf("superpowers update should report its failure: %+v", got)
	}
	if r := got["elements-of-style/update"]; r.Err != nil || r.Plugin == "" {
		t.Errorf("elements-of-style must still update: %+v", got)
	}
}

func TestUpdateStopsAKindWhenItsMarketplaceRefreshFails(t *testing.T) {
	p, f := updater(t, fakeHome(t))
	f.Responses["claude plugin list --json"] = execx.Result{Out: `[{"id":"superpowers@superpowers-marketplace"}]`}
	f.Responses["claude plugin marketplace update superpowers-marketplace"] = execx.Result{Err: errors.New("offline")}
	got := p.Update(context.Background(), []install.Kind{install.KindClaude}, never)
	if len(got) != 1 || got[0].Err == nil || got[0].Action != "marketplace" {
		t.Fatalf("results = %+v, want one marketplace failure", got)
	}
	if slices.Contains(f.Calls(), "claude plugin update superpowers@superpowers-marketplace") {
		t.Error("a plugin update ran after the marketplace refresh failed")
	}
}

func TestUpdateGivesEachCommandItsOwnTimeout(t *testing.T) {
	p, f := updater(t, fakeHome(t))
	f.Responses["claude plugin list --json"] = execx.Result{Out: `[{"id":"superpowers@superpowers-marketplace"}]`}
	f.Responses["claude plugin marketplace update superpowers-marketplace"] = execx.Result{Block: true}
	p.Timeout = 30 * time.Millisecond
	start := time.Now()
	got := p.Update(context.Background(), []install.Kind{install.KindClaude}, never)
	if time.Since(start) > 5*time.Second {
		t.Fatal("a hung command was not cut off by the per-command timeout")
	}
	if len(got) != 1 || !errors.Is(got[0].Err, context.DeadlineExceeded) {
		t.Fatalf("results = %+v, want a deadline error", got)
	}
}

func TestUpdateCodexUpgradesTheMarketplaceThenAddsOnlyInstalledPlugins(t *testing.T) {
	// The real capture lists superpowers installed and nine more not installed.
	p, f := updater(t, fakeHome(t), "codex plugin marketplace upgrade", "codex plugin add superpowers@superpowers-marketplace")
	f.Responses["codex plugin list"] = execx.Result{Out: string(capture(t, "codex-plugin-list.txt"))}
	got := p.Update(context.Background(), []install.Kind{install.KindCodex}, never)
	want := []string{"codex plugin list", "codex plugin marketplace upgrade", "codex plugin add superpowers@superpowers-marketplace"}
	if !slices.Equal(f.Calls(), want) {
		t.Errorf("calls = %v, want %v", f.Calls(), want)
	}
	if r := results(got, install.KindCodex)["superpowers/update"]; r.Plugin == "" || r.Err != nil {
		t.Errorf("results = %+v, want a successful superpowers update", got)
	}
}

// agy-plugin-list.json is a real `agy plugin list --json` capture (agy 1.6.4,
// from a throwaway home): a bare array. Without --json agy prints plain text.
// BUG-228: Swarm ran it without --json and expected {"imports":[...]}, so it
// never saw a plugin to update.
func TestUpdateAgyReinstallsEachInstalledPluginFromItsSource(t *testing.T) {
	want := []string{"agy plugin list --json",
		"agy plugin install https://github.com/obra/superpowers.git",
		"agy plugin install https://github.com/obra/the-elements-of-style.git"}
	p, f := updater(t, fakeHome(t), want...)
	f.Responses["agy plugin list --json"] = execx.Result{Out: string(capture(t, "agy-plugin-list.json"))}
	f.Responses["agy plugin list"] = execx.Result{Out: "Installed plugins:\n- superpowers (enabled, 7.1.0)\n"}
	got := p.Update(t.Context(), []install.Kind{install.KindAgy}, never)
	if !slices.Equal(f.Calls(), want) {
		t.Errorf("calls = %v, want %v", f.Calls(), want)
	}
	for _, name := range []string{"superpowers", "elements-of-style"} {
		if r := results(got, install.KindAgy)[name+"/update"]; r.Plugin == "" || r.Err != nil {
			t.Errorf("%s: results = %+v, want a successful update", name, got)
		}
	}
}

func TestVersionsReadsAgysRealPluginList(t *testing.T) {
	p, f := updater(t, fakeHome(t))
	f.Responses["agy plugin list --json"] = execx.Result{Out: string(capture(t, "agy-plugin-list.json"))}
	want := map[string]string{"superpowers": "7.1.0", "elements-of-style": "1.0.0"}
	if got := p.Versions(t.Context(), install.KindAgy); !maps.Equal(got, want) {
		t.Fatalf("versions = %v, want %v", got, want)
	}
}

// BUG-228: a listing that names no plugin while superpowers is on disk means
// Swarm can't read the list, so the pass is a failure, not a success with
// nothing to do. With nothing on disk it is a plain success. Entries without a
// readable name (the kind renamed the field) count as naming no plugin.
func TestUpdateFailsAKindWhoseListIsEmptyWhileSuperpowersIsInstalled(t *testing.T) {
	for _, tc := range []struct {
		kind      install.Kind
		cmd, none string
		nameless  string
		file      func(install.Config) string
		body      string
	}{
		{install.KindAgy, "agy plugin list --json", "[]", `[{"plugin":"superpowers","version":"7.0.1"}]`,
			func(c install.Config) string { return c.Gemini("config", "plugins", "superpowers", "package.json") }, `{"version":"7.0.1"}`},
		{install.KindClaude, "claude plugin list --json", "[]", `[{"plugin":"superpowers@superpowers-marketplace","version":"7.0.1"}]`,
			func(c install.Config) string { return c.Claude("plugins", "installed_plugins.json") },
			`{"plugins":{"superpowers@superpowers-marketplace":[{"version":"7.0.1"}]}}`},
		{install.KindCodex, "codex plugin list", "no tables here\n", "@superpowers-marketplace  installed, enabled  7.0.1\n",
			func(c install.Config) string {
				return c.Codex("plugins", "cache", "superpowers-marketplace", "superpowers", "7.0.1", "x")
			}, ""},
		{install.KindMuse, "muse plugins list --json", `{"plugins":[]}`, `{"plugins":[{"record":{"plugin":"superpowers","version":"7.0.1"}}]}`,
			func(c install.Config) string {
				return c.MuseData("plugins", "cache", "m", "superpowers", "1", "package", "package.json")
			}, `{"version":"7.0.1"}`},
	} {
		t.Run(string(tc.kind), func(t *testing.T) {
			c := fakeHome(t)
			p, f := updater(t, c)
			f.Responses[tc.cmd] = execx.Result{Out: tc.none}
			if got := p.Update(t.Context(), []install.Kind{tc.kind}, never); len(got) != 0 {
				t.Fatalf("nothing installed: results = %+v, want none", got)
			}
			mkdirs(t, filepath.Dir(tc.file(c)))
			if err := os.WriteFile(tc.file(c), []byte(tc.body), 0o600); err != nil {
				t.Fatal(err)
			}
			for _, listing := range []string{tc.none, tc.nameless} {
				f.Responses[tc.cmd] = execx.Result{Out: listing}
				got := p.Update(t.Context(), []install.Kind{tc.kind}, never)
				if len(got) != 1 || got[0].Kind != tc.kind || got[0].Err == nil || !strings.Contains(got[0].Err.Error(), "superpowers 7.0.1") {
					t.Errorf("superpowers 7.0.1 on disk, listing %q: results = %+v, want one failure that names it", listing, got)
				}
			}
		})
	}
}

func TestUpdateAgyFailsOnAListingItCannotRead(t *testing.T) {
	p, f := updater(t, fakeHome(t))
	f.Responses["agy plugin list --json"] = execx.Result{Out: "Installed plugins:\n- superpowers (enabled, 7.1.0)\n"}
	f.Responses["agy plugin list"] = f.Responses["agy plugin list --json"]
	got := p.Update(t.Context(), []install.Kind{install.KindAgy}, never)
	if len(got) != 1 || got[0].Err == nil {
		t.Fatalf("results = %+v, want one failure", got)
	}
}

func seedGrokSuperpowers(t *testing.T, c install.Config) {
	t.Helper()
	skill := c.Grok("installed-plugins", "superpowers-21e2a56d", "skills", "brainstorming", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(skill), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(skill, []byte("# b"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestUpdateGrokRunsPluginUpdateInTheSwarmGrokHome(t *testing.T) {
	c := fakeHome(t)
	seedGrokSuperpowers(t, c)
	cmd := "env " + strings.Join(grokhome.EnvArgs(c.Home), " ") + " grok plugin update superpowers"
	p, f := updater(t, c, cmd)
	got := p.Update(context.Background(), []install.Kind{install.KindGrok}, never)
	if !slices.Equal(f.Calls(), []string{cmd}) {
		t.Errorf("calls = %v, want %v", f.Calls(), []string{cmd})
	}
	if r := results(got, install.KindGrok)["superpowers/update"]; r.Plugin == "" || r.Err != nil {
		t.Errorf("results = %+v", got)
	}
	if !strings.Contains(cmd, "GROK_DISABLE_AUTOUPDATER=1") || !strings.Contains(cmd, "GROK_HOME="+c.Grok()) {
		t.Errorf("the grok update must run isolated and without its own self-update: %s", cmd)
	}
}

func TestUpdateGrokWithoutAnInstalledSuperpowersRunsNothing(t *testing.T) {
	p, f := updater(t, fakeHome(t))
	if got := p.Update(context.Background(), []install.Kind{install.KindGrok}, never); len(got) != 0 || len(f.Calls()) != 0 {
		t.Errorf("results = %+v, calls = %v; want neither", got, f.Calls())
	}
}

// museList is `muse plugins list --json` for superpowers installed from path.
func museList(provenance, path string) string {
	return fmt.Sprintf(`{"plugins":[{"record":{"id":"superpowers","version":"7.0.2","source":{"provenance":%q,"path":%q}}}]}`, provenance, path)
}

func seedMuseGenerations(t *testing.T, c install.Config, names ...string) string {
	t.Helper()
	dir := c.MuseData("plugins", "marketplaces", install.MarketplaceName, "generations")
	for _, n := range names {
		if err := os.MkdirAll(filepath.Join(dir, n, "source"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// `muse plugins update` never moves a marketplace plugin (probed 2026-12-08):
// the record keeps its install-time source path. Only remove + install picks up
// the newest generation that `marketplace update` wrote.
func TestUpdateMuseReinstallsWhenTheInstalledSourceIsNotTheNewestGeneration(t *testing.T) {
	c := fakeHome(t)
	gens := seedMuseGenerations(t, c, "1796723002053501000", "1796723026557662000")
	stale := filepath.Join(gens, "1796723002053501000", "source", ".muse-claude-sources", "0", "superpowers")
	p, f := updater(t, c, "muse plugins marketplace update superpowers-marketplace",
		"muse plugins remove superpowers", "muse plugins install superpowers@superpowers-marketplace")
	f.Responses["muse plugins list --json"] = execx.Result{Out: museList("marketplace-user-added", stale)}
	got := p.Update(context.Background(), []install.Kind{install.KindMuse}, never)
	want := []string{"muse plugins list --json", "muse plugins marketplace update superpowers-marketplace",
		"muse plugins remove superpowers", "muse plugins install superpowers@superpowers-marketplace"}
	if !slices.Equal(f.Calls(), want) {
		t.Errorf("calls = %v, want %v", f.Calls(), want)
	}
	if r := results(got, install.KindMuse)["superpowers/update"]; r.Plugin == "" || r.Err != nil {
		t.Errorf("results = %+v", got)
	}
}

func TestUpdateMuseLeavesAPluginAlreadyOnTheNewestGeneration(t *testing.T) {
	c := fakeHome(t)
	gens := seedMuseGenerations(t, c, "1796723002053501000", "1796723026557662000")
	current := filepath.Join(gens, "1796723026557662000", "source", ".muse-claude-sources", "0", "superpowers")
	p, f := updater(t, c, "muse plugins marketplace update superpowers-marketplace")
	f.Responses["muse plugins list --json"] = execx.Result{Out: museList("marketplace-user-added", current)}
	got := p.Update(context.Background(), []install.Kind{install.KindMuse}, never)
	for _, call := range f.Calls() {
		if strings.HasPrefix(call, "muse plugins remove") || strings.HasPrefix(call, "muse plugins install") {
			t.Errorf("a current plugin was reinstalled: %v", f.Calls())
		}
	}
	for _, r := range got {
		if r.Err != nil {
			t.Errorf("result = %+v", r)
		}
	}
}

// Every `marketplace update` writes a new generation, even when upstream did
// not change. A plugin installed from an older generation with identical
// content is current: reinstalling it hourly would be pointless churn.
func TestUpdateMuseLeavesAPluginWhoseOlderSnapshotHoldsTheSameContent(t *testing.T) {
	c := fakeHome(t)
	gens := seedMuseGenerations(t, c, "1796723002053501000", "1796723026557662000")
	plugin := func(gen, body string) string {
		dir := filepath.Join(gens, gen, "source", ".muse-claude-sources", "0", "superpowers")
		if err := os.MkdirAll(filepath.Join(dir, "skills"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "skills", "SKILL.md"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	installed := plugin("1796723002053501000", "same")
	plugin("1796723026557662000", "same")
	p, f := updater(t, c, "muse plugins marketplace update superpowers-marketplace")
	f.Responses["muse plugins list --json"] = execx.Result{Out: museList("marketplace-user-added", installed)}
	p.Update(context.Background(), []install.Kind{install.KindMuse}, never)
	for _, call := range f.Calls() {
		if strings.HasPrefix(call, "muse plugins remove") {
			t.Fatalf("an unchanged plugin was reinstalled: %v", f.Calls())
		}
	}

	// The same layout with changed upstream content does reinstall.
	plugin("1796723026557662000", "changed upstream")
	p, f = updater(t, c, "muse plugins marketplace update superpowers-marketplace",
		"muse plugins remove superpowers", "muse plugins install superpowers@superpowers-marketplace")
	f.Responses["muse plugins list --json"] = execx.Result{Out: museList("marketplace-user-added", installed)}
	p.Update(context.Background(), []install.Kind{install.KindMuse}, never)
	if !slices.Contains(f.Calls(), "muse plugins remove superpowers") {
		t.Errorf("a plugin behind the newest snapshot was not reinstalled: %v", f.Calls())
	}
}

func TestUpdateReportsAMuseReinstallThatFailedAfterTheRemove(t *testing.T) {
	c := fakeHome(t)
	gens := seedMuseGenerations(t, c, "1", "2")
	stale := filepath.Join(gens, "1", "source", "superpowers")
	p, f := updater(t, c, "muse plugins marketplace update superpowers-marketplace", "muse plugins remove superpowers")
	f.Responses["muse plugins list --json"] = execx.Result{Out: museList("marketplace-user-added", stale)}
	f.Responses["muse plugins install superpowers@superpowers-marketplace"] = execx.Result{Err: errors.New("no snapshot")}
	got := p.Update(context.Background(), []install.Kind{install.KindMuse}, never)
	if r := results(got, install.KindMuse)["superpowers/update"]; r.Err == nil {
		t.Errorf("a failed reinstall must be reported: %+v", got)
	}
}

// seedCursorVendor stands in for what `git pull` leaves: a clone with a cursor
// manifest and one skill file whose content says which version it is.
func seedCursorVendor(t *testing.T, c install.Config, name, version string) {
	t.Helper()
	v := c.Vendor(name)
	for path, body := range map[string]string{
		filepath.Join(".git", "HEAD"):                        "ref: refs/heads/main",
		filepath.Join(".cursor-plugin", "plugin.json"):       `{"skills":"./skills/"}`,
		filepath.Join("skills", "brainstorming", "SKILL.md"): version,
	} {
		p := filepath.Join(v, path)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestUpdateCursorSwapsInTheNewCopyWhenTheFolderAlreadyExists(t *testing.T) {
	c := fakeHome(t)
	local := c.Cursor("plugins", "local", "superpowers")
	if err := os.MkdirAll(filepath.Join(local, "skills", "brainstorming"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"skills/brainstorming/SKILL.md": "7.0.1", "stale-only-in-old.txt": "x"} {
		if err := os.WriteFile(filepath.Join(local, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	seedCursorVendor(t, c, "superpowers", "7.0.2")
	p, f := updater(t, c, "git -C "+c.Vendor("superpowers")+" pull --ff-only")
	got := p.Update(context.Background(), []install.Kind{install.KindCursor}, never)

	if r := results(got, install.KindCursor)["superpowers/update"]; r.Plugin == "" || r.Err != nil {
		t.Fatalf("results = %+v; calls = %v", got, f.Calls())
	}
	body, err := os.ReadFile(filepath.Join(local, "skills", "brainstorming", "SKILL.md"))
	if err != nil || string(body) != "7.0.2" {
		t.Errorf("installed skill = %q, %v; want the new copy 7.0.2", body, err)
	}
	if _, err := os.Stat(filepath.Join(local, "stale-only-in-old.txt")); !os.IsNotExist(err) {
		t.Errorf("a file only the old copy had survived the swap: %v", err)
	}
	ents, _ := os.ReadDir(filepath.Dir(local))
	for _, e := range ents {
		if e.Name() != "superpowers" {
			t.Errorf("left %q beside the plugin after the swap", e.Name())
		}
	}
}

func TestUpdateCursorKeepsTheOldCopyWhenTheNewOneCannotBeBuilt(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads unreadable files")
	}
	c := fakeHome(t)
	local := c.Cursor("plugins", "local", "superpowers")
	if err := os.MkdirAll(local, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(local, "SKILL.md"), []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	seedCursorVendor(t, c, "superpowers", "new")
	// A file the copy cannot read stops the new copy half way.
	if err := os.WriteFile(filepath.Join(c.Vendor("superpowers"), "zz-unreadable.md"), []byte("x"), 0o000); err != nil {
		t.Fatal(err)
	}
	p, _ := updater(t, c, "git -C "+c.Vendor("superpowers")+" pull --ff-only")
	got := p.Update(context.Background(), []install.Kind{install.KindCursor}, never)
	if r := results(got, install.KindCursor)["superpowers/update"]; r.Err == nil {
		t.Errorf("a copy that cannot be finished must fail the update: %+v", got)
	}
	if body, err := os.ReadFile(filepath.Join(local, "SKILL.md")); err != nil || string(body) != "old" {
		t.Errorf("installed copy = %q, %v; want it untouched", body, err)
	}
	ents, _ := os.ReadDir(filepath.Dir(local))
	for _, e := range ents {
		if e.Name() != "superpowers" {
			t.Errorf("left %q beside the plugin after the failed swap", e.Name())
		}
	}
}

// Claude is the only kind whose update leaves files a running agent reads
// alone; every other kind waits while an agent of that kind is live.
func TestUpdateDefersTheInPlaceKindsWhileAnAgentOfThatKindIsLive(t *testing.T) {
	for _, k := range []install.Kind{install.KindCodex, install.KindAgy, install.KindCursor, install.KindMuse, install.KindGrok} {
		t.Run(string(k), func(t *testing.T) {
			p, f := updater(t, fakeHome(t))
			got := p.Update(context.Background(), []install.Kind{k}, func(x install.Kind) bool { return x == k })
			if len(got) != 1 || got[0].Kind != k || got[0].Action != "deferred" || got[0].Err != nil {
				t.Fatalf("results = %+v, want one deferred result", got)
			}
			if len(f.Calls()) != 0 {
				t.Errorf("a deferred kind ran %v", f.Calls())
			}
		})
	}
}

func TestUpdateDefersOnlyTheKindWithALiveAgent(t *testing.T) {
	p, f := updater(t, fakeHome(t), "claude plugin list --json")
	got := p.Update(context.Background(), []install.Kind{install.KindClaude, install.KindMuse},
		func(k install.Kind) bool { return k == install.KindMuse })
	if r := results(got, install.KindMuse); len(r) != 1 || r["/deferred"].Action != "deferred" {
		t.Errorf("muse results = %+v, want deferred", r)
	}
	if !slices.Contains(f.Calls(), "claude plugin list --json") {
		t.Errorf("claude did not run while muse was deferred: %v", f.Calls())
	}
	for _, c := range f.Calls() {
		if strings.Contains(c, "muse") {
			t.Errorf("muse ran while deferred: %v", f.Calls())
		}
	}
}

func TestUpdateRunsAKindWhenNoAgentOfItIsLive(t *testing.T) {
	p, f := updater(t, fakeHome(t), "muse plugins list --json")
	got := p.Update(context.Background(), []install.Kind{install.KindMuse}, nil)
	for _, r := range got {
		if r.Action == "deferred" {
			t.Errorf("deferred with no live agent: %+v", r)
		}
	}
	if !slices.Contains(f.Calls(), "muse plugins list --json") {
		t.Errorf("calls = %v, want the list to run", f.Calls())
	}
}
