package adapter

import (
	"os"
	"path/filepath"
	"testing"
)

// writeCodexPlugin puts one superpowers version in the user's plugin cache.
func writeCodexPlugin(t *testing.T, d Deps, version, body string) string {
	t.Helper()
	p := filepath.Join(d.UserHome, ".codex", "plugins", "cache", "superpowers-marketplace", "superpowers", version, "skills", "brainstorming", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func snapshotFile(codexHome, version string) string {
	return filepath.Join(codexHome, "plugins", "cache", "superpowers-marketplace", "superpowers", version, "skills", "brainstorming", "SKILL.md")
}

// `codex plugin add` deletes the old plugin folder and writes the new one.
func codexUpdatesPlugin(t *testing.T, d Deps, oldVersion, newVersion, body string) {
	t.Helper()
	if err := os.RemoveAll(filepath.Join(d.UserHome, ".codex", "plugins", "cache", "superpowers-marketplace", "superpowers", oldVersion)); err != nil {
		t.Fatal(err)
	}
	writeCodexPlugin(t, d, newVersion, body)
}

func TestCodexAgentReadsAPrivateSnapshotOfThePluginsThatAnUpdateCannotChange(t *testing.T) {
	d := testDeps(t)
	src := writeCodexPlugin(t, d, "6.3.0", "old skill")
	l, err := newCodex(d).Launch(codexSpec(t))
	if err != nil {
		t.Fatal(err)
	}
	codexHome := l.Env["CODEX_HOME"]
	plugins := filepath.Join(codexHome, "plugins")
	if fi, err := os.Lstat(plugins); err != nil || !fi.IsDir() {
		t.Fatalf("CODEX_HOME/plugins is %s (%v); want a real folder inside the agent's home, not a link to ~/.codex", modeOf(fi), err)
	}
	if got, _ := os.ReadFile(snapshotFile(codexHome, "6.3.0")); string(got) != "old skill" {
		t.Fatalf("snapshot holds %q, want the plugin as it was at launch", got)
	}
	codexUpdatesPlugin(t, d, "6.3.0", "7.0.2", "new skill")
	if _, err := os.Stat(src); err == nil {
		t.Fatal("the update did not remove the old plugin folder; the test does not model codex plugin add")
	}
	if got, err := os.ReadFile(snapshotFile(codexHome, "6.3.0")); err != nil || string(got) != "old skill" {
		t.Fatalf("after the update the running agent reads %q, %v; want its plugins untouched", got, err)
	}
}

func TestCodexSnapshotIsRefreshedOnResume(t *testing.T) {
	d := testDeps(t)
	writeCodexPlugin(t, d, "6.3.0", "old skill")
	c := newCodex(d)
	l, err := c.Launch(codexSpec(t))
	if err != nil {
		t.Fatal(err)
	}
	codexUpdatesPlugin(t, d, "6.3.0", "7.0.2", "new skill")
	spec := codexSpec(t)
	spec.ProviderSessionID = "thread-1"
	if _, err := c.Resume(spec); err != nil {
		t.Fatal(err)
	}
	codexHome := l.Env["CODEX_HOME"]
	if got, _ := os.ReadFile(snapshotFile(codexHome, "7.0.2")); string(got) != "new skill" {
		t.Fatalf("after Resume the snapshot holds %q, want the updated plugin", got)
	}
	if _, err := os.Stat(snapshotFile(codexHome, "6.3.0")); !os.IsNotExist(err) {
		t.Fatalf("the old version is still in the snapshot after Resume: %v", err)
	}
}

// An agent launched before snapshots existed has CODEX_HOME/plugins linked to
// ~/.codex/plugins; resuming it must replace the link, never write through it.
func TestCodexResumeReplacesAnOldPluginsLinkWithASnapshot(t *testing.T) {
	d := testDeps(t)
	src := writeCodexPlugin(t, d, "6.3.0", "old skill")
	codexHome := CodexHomeDir(d.Home, "ag_01")
	if err := os.MkdirAll(codexHome, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(d.UserHome, ".codex", "plugins"), filepath.Join(codexHome, "plugins")); err != nil {
		t.Fatal(err)
	}
	spec := codexSpec(t)
	spec.ProviderSessionID = "thread-1"
	if _, err := newCodex(d).Resume(spec); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Lstat(filepath.Join(codexHome, "plugins")); err != nil || !fi.IsDir() {
		t.Fatalf("CODEX_HOME/plugins is %s (%v); want a snapshot folder", modeOf(fi), err)
	}
	if got, _ := os.ReadFile(src); string(got) != "old skill" {
		t.Fatalf("the user's own plugin file changed to %q", got)
	}
}

func modeOf(fi os.FileInfo) string {
	if fi == nil {
		return "missing"
	}
	return fi.Mode().String()
}
