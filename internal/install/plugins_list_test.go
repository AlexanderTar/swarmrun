package install_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/AlexanderTar/swarmrun/internal/execx"
	"github.com/AlexanderTar/swarmrun/internal/install"
)

func capture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// codex-plugin-list.txt is a real `codex plugin list` capture (codex-cli
// 0.162.1): grouped tables where every marketplace entry is listed and only
// superpowers is installed.
func TestParseCodexPluginListKeepsOnlyInstalledRows(t *testing.T) {
	got := install.ParseCodexPluginList(capture(t, "codex-plugin-list.txt"))
	want := []install.InstalledPlugin{{Name: "superpowers", Marketplace: "superpowers-marketplace", Version: "7.0.2"}}
	if !slices.Equal(got, want) {
		t.Fatalf("installed = %+v, want %+v", got, want)
	}
}

func TestParseCodexPluginListReadsInstalledRowsFromSeveralMarketplaces(t *testing.T) {
	out := "Marketplace `openai-curated-remote`\n/x/marketplace.json\n\n" +
		"PLUGIN                                  STATUS              VERSION  SOURCE\n" +
		"superpowers@openai-curated-remote       installed, enabled  7.0.1    https://github.com/obra/superpowers.git\n" +
		"gmail@openai-curated-remote             not installed                https://example.com/gmail.git\n" +
		"\nMarketplace `superpowers-marketplace`\n/y/marketplace.json\n\n" +
		"PLUGIN                                  STATUS              VERSION  SOURCE\n" +
		"elements-of-style@superpowers-marketplace  installed, disabled  1.0.0  https://github.com/obra/the-elements-of-style.git\n"
	got := install.ParseCodexPluginList([]byte(out))
	want := []install.InstalledPlugin{
		{Name: "superpowers", Marketplace: "openai-curated-remote", Version: "7.0.1"},
		{Name: "elements-of-style", Marketplace: "superpowers-marketplace", Version: "1.0.0"},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("installed = %+v, want %+v", got, want)
	}
}

func TestParseCodexPluginListOfNothingInstalledIsEmpty(t *testing.T) {
	out := "Marketplace `m`\n/p@q/marketplace.json\n\nPLUGIN  STATUS  VERSION  SOURCE\na@m  not installed    https://x/a.git\n"
	if got := install.ParseCodexPluginList([]byte(out)); len(got) != 0 {
		t.Fatalf("installed = %+v, want none", got)
	}
}

// muse-plugins-list.json is a real `muse plugins list --json` capture
// (Muse Code 1.4.25) of superpowers installed from the marketplace.
func TestParseMusePluginListReadsTheRecordAndItsProvenance(t *testing.T) {
	got, err := install.ParseMusePluginList(capture(t, "muse-plugins-list.json"))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("installed = %+v, want one plugin", got)
	}
	p := got[0]
	if p.Name != "superpowers" || p.Version != "7.0.2" || p.Provenance != "marketplace-user-added" {
		t.Errorf("plugin = %+v", p)
	}
	wantPath := "/scratch/muse/data/muse/plugins/marketplaces/superpowers-marketplace/source/.muse-claude-sources/0/superpowers"
	if p.SourcePath != wantPath {
		t.Errorf("source path = %q, want %q", p.SourcePath, wantPath)
	}
}

func TestParseMusePluginListReportsAnUnreadableListing(t *testing.T) {
	if _, err := install.ParseMusePluginList([]byte("not json")); err == nil {
		t.Fatal("want an error for a listing that is not JSON")
	}
}

// BUG-200 for codex: the old parser keyed on each line's first field, so no
// installed plugin was ever recognised and every sync took the install branch.
// With the real capture, superpowers is installed and is updated instead.
func TestSyncRecognisesAnInstalledCodexPluginFromTheRealList(t *testing.T) {
	c := fakeHome(t)
	srv := marketplaceServer(t)
	f := &execx.Fake{Responses: map[string]execx.Result{
		"codex plugin list": {Out: string(capture(t, "codex-plugin-list.txt"))},
		"codex plugin marketplace add obra/superpowers-marketplace":  {Out: "ok"},
		"codex plugin marketplace upgrade":                           {Out: "ok"},
		"codex plugin add superpowers@superpowers-marketplace":       {Out: "ok"},
		"codex plugin add elements-of-style@superpowers-marketplace": {Out: "ok"},
		"codex plugin add episodic-memory@superpowers-marketplace":   {Out: "ok"},
	}}
	p := install.Plugins{Cfg: c, Run: f.Runner(), HTTP: srv.Client(), MarketplaceURL: srv.URL, Log: &bytes.Buffer{}}
	got := p.Sync(context.Background(), []install.Kind{install.KindCodex})
	actions := map[string]string{}
	for _, r := range got {
		if r.Kind == install.KindCodex && r.Plugin != "" {
			actions[r.Plugin] = r.Action
		}
	}
	if actions["superpowers"] != "update" {
		t.Errorf("superpowers action = %q, want update; results = %+v", actions["superpowers"], got)
	}
	if actions["elements-of-style"] != "install" {
		t.Errorf("elements-of-style action = %q, want install", actions["elements-of-style"])
	}
	if !slices.Contains(f.Calls(), "codex plugin marketplace upgrade") {
		t.Errorf("an installed plugin must trigger the marketplace upgrade; calls = %v", f.Calls())
	}
}
