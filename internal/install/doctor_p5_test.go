package install_test

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/AlexanderTar/swarmrun/internal/execx"
	"github.com/AlexanderTar/swarmrun/internal/install"
)

// newTestDoctor builds a Doctor whose every seam is fake (S-5, S-6): no real
// command, no real HTTP, no real home.
func newTestDoctor(t *testing.T, c install.Config, installed ...install.Kind) install.Doctor {
	t.Helper()
	f := &execx.Fake{Responses: map[string]execx.Result{
		"tmux -V":                            {Out: "tmux 3.7c\n"},
		"git config --global commit.gpgsign": {Out: "true\n"},
	}}
	return install.Doctor{
		Run: f.Runner(), Home: c.Home, UserHome: c.UserHome, LaunchAgentsDir: c.LaunchAgentsDir,
		Cfg: c, Installed: func(context.Context) []install.Kind { return installed },
		DaemonURL:   "http://127.0.0.1:1",
		OllamaCheck: func(context.Context) error { return nil },
		GhosttyApps: []string{filepath.Join(c.UserHome, "Applications", "Ghostty.app")},
		LookPath:    func(string) (string, error) { return "", os.ErrNotExist },
		HTTP:        &http.Client{Timeout: time.Millisecond},
	}
}

// §11.1: plain doctor fails on a leftover codex MCP table, and on nothing else
// from the legacy list — an operator who kept ~/.swarm/app must still see green.
func TestChecksFailOnlyOnTheCodexMCPTableFromTheLegacyList(t *testing.T) {
	c := fakeHome(t)
	seedFile(t, filepath.Join("codex", "config-v1.toml"), c.Codex("config.toml"))
	if err := os.MkdirAll(filepath.Join(c.Home, "app", "releases"), 0o755); err != nil {
		t.Fatal(err)
	}
	d := newTestDoctor(t, c, install.KindCodex)
	names := map[string]bool{}
	for _, ch := range d.Checks(context.Background()) {
		if !ch.OK {
			names[ch.Name] = true
		}
	}
	if !names["Codex MCP"] {
		t.Error("Codex MCP must fail while [mcp_servers.swarm] exists (§11.1)")
	}
	if names["Swarm 1.x"] {
		t.Error("the release folders must not fail plain doctor; they are --legacy only")
	}
}

// §25: doctor --legacy reports every leftover.
func TestLegacyChecksListEveryLeftoverAndPassWhenClean(t *testing.T) {
	c := fakeHome(t)
	d := newTestDoctor(t, c)
	got := d.LegacyChecks(context.Background())
	if len(got) != 1 || !got[0].OK || got[0].Name != "Swarm 1.x" {
		t.Fatalf("clean = %+v", got)
	}
	if err := os.MkdirAll(filepath.Join(c.Home, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(c.Home, "bin", "swarm-update.sh"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	got = d.LegacyChecks(context.Background())
	if len(got) != 1 || got[0].OK {
		t.Fatalf("with a leftover = %+v", got)
	}
	if !strings.Contains(got[0].Detail, "launcher script") {
		t.Errorf("detail = %q", got[0].Detail)
	}
}

// §12.4: doctor warns when both superpowers variants are present.
func TestSuperpowersCheckFailsWhenBothVariantsAreInstalled(t *testing.T) {
	c := fakeHome(t)
	for _, name := range []string{"superpowers", "superpowers-dev"} {
		for _, skill := range []string{"brainstorming", "test-driven-development"} {
			p := c.Claude("plugins", "cache", "m1", name, "v1", "skills", skill, "SKILL.md")
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte("#"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	d := newTestDoctor(t, c, install.KindClaude)
	var found bool
	for _, ch := range d.Checks(context.Background()) {
		if ch.Name != "Claude superpowers" {
			continue
		}
		found = true
		if ch.OK {
			t.Error("want a failure when both variants are installed (§12.4)")
		}
		if want := "Both superpowers and superpowers-dev are installed for Claude. Remove one."; ch.Detail != want {
			t.Errorf("detail = %q, want %q", ch.Detail, want)
		}
	}
	if !found {
		t.Fatal("no Claude superpowers check")
	}
}

// P2: the graphify row sits right after python3.
func TestChecksPutsGraphifyRightAfterPython3(t *testing.T) {
	c := fakeHome(t)
	d := newTestDoctor(t, c)
	var names []string
	for _, ch := range d.Checks(context.Background()) {
		names = append(names, ch.Name)
	}
	for i, n := range names {
		if n != "python3" {
			continue
		}
		if i+1 >= len(names) || names[i+1] != "graphify" {
			t.Fatalf("row after python3 = %v, want graphify; order = %v", names[i+1:], names)
		}
		return
	}
	t.Fatalf("no python3 row; order = %v", names)
}

// P1's eight checks stay first, in their original order.
func TestChecksKeepsThePhaseOneOrderFirst(t *testing.T) {
	c := fakeHome(t)
	d := newTestDoctor(t, c)
	got := d.Checks(context.Background())
	want := []string{"tmux", "Ghostty", "Ollama", "Agents", "Commit signing", "Launch agent", "Daemon", "Data"}
	if len(got) < len(want) {
		t.Fatalf("got %d checks", len(got))
	}
	for i, name := range want {
		if got[i].Name != name {
			t.Fatalf("check %d = %q, want %q", i, got[i].Name, name)
		}
	}
}

// A1: every installed kind gets its own skills check, not only Claude.
func TestDoctorChecksSkillsForEveryKind(t *testing.T) {
	c := fakeHome(t)
	for _, k := range install.Kinds {
		if _, _, err := install.WriteSkills(c, k); err != nil {
			t.Fatalf("%s: %v", k, err)
		}
	}
	d := newTestDoctor(t, c, install.Kinds...)
	seen := map[install.Kind]bool{}
	for _, ch := range d.Checks(context.Background()) {
		for _, k := range install.Kinds {
			if ch.Name == k.Display()+" skills" {
				seen[k] = true
				if !ch.OK {
					t.Errorf("%s skills check failed after WriteSkills: %+v", k, ch)
				}
			}
		}
	}
	for _, k := range install.Kinds {
		if !seen[k] {
			t.Errorf("no skills check for %s", k)
		}
	}
}

// Review round 1, Minor 9: the exact user-owned wording A1 promises, not just
// "OK and mentions the skill somehow".
func TestCheckSkillsReportsTheExactUserOwnedDetail(t *testing.T) {
	c := fakeHome(t)
	for _, name := range install.SkillNames() {
		if name == "swarm" {
			continue
		}
		p := filepath.Join(c.SkillsDir(install.KindCodex), name, "SKILL.md")
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, install.SkillBody(name), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// A real user directory, no marker, content that is deliberately not a
	// valid pre-A1 swarm skill body -- genuinely user-owned, not adopted.
	own := filepath.Join(c.SkillsDir(install.KindCodex), "swarm")
	if err := os.MkdirAll(own, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(own, "SKILL.md"), []byte("mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	ch := install.CheckSkills(c, install.KindCodex)
	if !ch.OK {
		t.Fatalf("a user-owned skill must not fail the check: %+v", ch)
	}
	want := "skill swarm for Codex is user-owned; swarm's copy is not installed there"
	if !strings.Contains(ch.Detail, want) {
		t.Errorf("detail = %q, want it to contain %q", ch.Detail, want)
	}
}

// Review round 2, item 2: CheckSkills used adopt=false, so a marker-less
// pre-A1 install (this machine's real shape until the next `swarm install` --
// see the P1 fix report) was reported "user-owned" even though it is
// swarm's own. Doctor is read-only, so there is no adoption risk here the
// way there is for the daemon's automatic refresh: adopt=true lets it agree
// with what an explicit `swarm install` would recognize as pre-A1.
func TestCheckSkillsRecognizesAPreA1InstallAsSwarmOwned(t *testing.T) {
	c := fakeHome(t)
	if _, _, err := install.WriteSkills(c, install.KindCodex); err != nil {
		t.Fatal(err)
	}
	// Replace the fresh "swarm" install with a marker-less pre-A1 shape.
	dst := filepath.Join(c.SkillsDir(install.KindCodex), "swarm")
	if err := os.RemoveAll(dst); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dst, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dst, "SKILL.md"), readTestdata(t, "pre_a1_swarm_skill.md"), 0o644); err != nil {
		t.Fatal(err)
	}

	ch := install.CheckSkills(c, install.KindCodex)
	if !ch.OK {
		t.Fatalf("a pre-A1 install must not fail the check: %+v", ch)
	}
	if strings.Contains(ch.Detail, "user-owned") {
		t.Errorf("a pre-A1 install was reported user-owned: %+v", ch)
	}
}

// A1: ui-ux-pro-max's search script needs python3, but its absence must warn,
// not fail doctor (§ many machines run swarm without it and still work fine
// otherwise).
func TestDoctorWarnsWithoutPython3(t *testing.T) {
	c := fakeHome(t)
	d := newTestDoctor(t, c) // LookPath always errors, so python3 "isn't found"
	ch := findCheck(t, d.Checks(context.Background()), "python3")
	if !ch.OK {
		t.Errorf("python3 must warn, not fail doctor: %+v", ch)
	}
	if !strings.Contains(ch.Detail, "python3") {
		t.Errorf("detail should mention python3: %+v", ch)
	}
}

// seedSuperpowersVersion writes what each kind records about its installed
// superpowers: claude's installed_plugins.json, codex's cache directory name,
// and package.json for the rest (muse nests it under package/).
func seedSuperpowersVersion(t *testing.T, c install.Config, k install.Kind, version string) {
	t.Helper()
	pkg := `{"name":"superpowers","version":"` + version + `"}`
	write := func(p, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	switch k {
	case install.KindClaude:
		write(c.Claude("plugins", "installed_plugins.json"),
			`{"version":2,"plugins":{"superpowers@superpowers-marketplace":[{"scope":"user","version":"`+version+`"}]}}`)
	case install.KindCodex:
		write(c.Codex("plugins", "cache", "openai-curated-remote", "superpowers", version, "README.md"), "#")
	case install.KindAgy:
		write(c.Gemini("config", "plugins", "superpowers", "package.json"), pkg)
	case install.KindCursor:
		write(c.Cursor("plugins", "local", "superpowers", "package.json"), pkg)
	case install.KindMuse:
		write(c.MuseData("plugins", "cache", "local", "superpowers", "4c47173258df", "package", "package.json"), pkg)
	case install.KindGrok:
		write(c.Grok("installed-plugins", "superpowers-21e2a56d", "package.json"), pkg)
	}
}

// Doctor shows each installed kind's superpowers version and fails the row
// below 7.0.2 with the command that kind needs to update; 7.0.2 and later pass.
func TestDoctorReportsSuperpowersVersionPerKindAndWarnsBelowTheMinimum(t *testing.T) {
	update := map[install.Kind]string{
		install.KindClaude: "claude plugin update superpowers@superpowers-marketplace",
		install.KindCodex:  "comes from OpenAI's curated catalog",
		install.KindAgy:    "agy plugin install https://github.com/obra/superpowers.git",
		install.KindCursor: "swarm install",
		install.KindMuse:   "muse plugins update superpowers",
		install.KindGrok:   "remove ~/.swarm/grok/installed-plugins/superpowers-* and rerun swarm install",
	}
	for k, cmd := range update {
		for _, tc := range []struct {
			version string
			ok      bool
		}{{"6.3.0", false}, {"7.0.1", false}, {"7.0.2", true}, {"7.0.10", true}, {"7.1.0", true}, {"8.0.0", true}} {
			t.Run(string(k)+"/"+tc.version, func(t *testing.T) {
				c := fakeHome(t)
				seedSuperpowersVersion(t, c, k, tc.version)
				var row *install.Check
				checks := newTestDoctor(t, c, k).Checks(context.Background())
				for i := range checks {
					if checks[i].Name == k.Display()+" superpowers version" {
						row = &checks[i]
					}
				}
				if row == nil {
					t.Fatalf("no %q row in %+v", k.Display()+" superpowers version", checks)
				}
				if row.OK != tc.ok {
					t.Errorf("OK = %v, want %v (detail %q)", row.OK, tc.ok, row.Detail)
				}
				if !strings.Contains(row.Detail, tc.version) {
					t.Errorf("detail %q does not show version %s", row.Detail, tc.version)
				}
				if got := strings.Contains(row.Detail, cmd); got == tc.ok {
					t.Errorf("detail %q: update command %q present = %v, want %v", row.Detail, cmd, got, !tc.ok)
				}
			})
		}
	}
}

// With no readable version there is nothing to report or warn about: the
// existing "<kind> superpowers" row already says it isn't installed.
func TestDoctorHasNoSuperpowersVersionRowWhenNoVersionIsRecorded(t *testing.T) {
	c := fakeHome(t)
	for _, ch := range newTestDoctor(t, c, install.KindClaude, install.KindCodex).Checks(context.Background()) {
		if strings.HasSuffix(ch.Name, "superpowers version") {
			t.Errorf("unexpected row %+v", ch)
		}
	}
}
