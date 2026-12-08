package adapter

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// fakeRealCursorHome fills d.UserHome the way a signed-in machine looks: login
// keychain, git and ssh config, a Claude Code and a Cursor config dir, with the
// user's own MCP servers in ~/.cursor/mcp.json. d.Home is ~/.swarm.
func fakeRealCursorHome(t *testing.T, d *Deps) {
	t.Helper()
	d.Home = filepath.Join(d.UserHome, ".swarm")
	if err := os.MkdirAll(d.Home, 0o755); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		".gitconfig":                                    "[user]\nname = Real\n",
		".ssh/id_ed25519":                               "key",
		"Library/Keychains/login.keychain-db":           "keychain",
		".local/bin/cursor-agent":                       "bin",
		".claude/settings.json":                         `{"hooks":{}}`,
		".claude.json":                                  `{"mcpServers":{"context7":{}}}`,
		".cursor/hooks.json":                            `{"version":1,"hooks":{}}`,
		".cursor/plugins/local/superpowers/plugin.json": "{}",
		".cursor/skills/swarm/SKILL.md":                 "skill",
		".cursor/rules/r.mdc":                           "rule",
		".cursor/AGENTS.md":                             "agents",
		".cursor/skills-cursor/x/SKILL.md":              "x",
		".cursor/extensions/e.json":                     "{}",
		".cursor/chats/c1/store.db":                     "chat",
		".cursor/projects/p/state.json":                 "{}",
		".cursor/statsig-cache.json":                    "{}",
		".cursor/agent-cli-state.json":                  "{}",
		".cursor/mcp.json":                              `{"mcpServers":{"neon":{"command":"npx"},"swarm":{"command":"/old"}}}`,
		".cursor/cli-config.json":                       `{"attribution":{"attributeCommitsToAgent":false}}`,
	}
	for rel, body := range files {
		p := filepath.Join(d.UserHome, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func launchCursorHome(t *testing.T, d Deps) (home string, l Launch) {
	t.Helper()
	l, err := newCursor(d).Launch(cursorSpec(t))
	if err != nil {
		t.Fatal(err)
	}
	home = l.Env["HOME"]
	if home == "" {
		t.Fatalf("Launch.Env has no HOME: %v", l.Env)
	}
	return home, l
}

func isLinkTo(t *testing.T, link, target string) bool {
	t.Helper()
	got, err := os.Readlink(link)
	return err == nil && got == target
}

func exists(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}

// The isolated HOME mirrors the real one so git, ssh, gh and the login
// keychain keep working, but leaves out Claude Code's config: Cursor imports
// Claude's hooks and plugin MCP servers from ~/.claude (probe, SPIKE-102).
func TestCursorHomeMirrorsTheRealHomeExceptClaudeAndCursor(t *testing.T) {
	d := testDeps(t)
	fakeRealCursorHome(t, &d)
	home, _ := launchCursorHome(t, d)

	for _, name := range []string{".gitconfig", ".ssh", "Library", ".local"} {
		if !isLinkTo(t, filepath.Join(home, name), filepath.Join(d.UserHome, name)) {
			t.Errorf("%s must be linked to the real home", name)
		}
	}
	for _, name := range []string{".claude", ".claude.json"} {
		if exists(filepath.Join(home, name)) {
			t.Errorf("%s leaks Claude Code hooks and plugin MCP servers into Cursor; it must not be in the isolated home", name)
		}
	}
	if _, err := os.Stat(filepath.Join(home, "Library", "Keychains", "login.keychain-db")); err != nil {
		t.Errorf("sign-in needs Library/Keychains to resolve: %v", err)
	}
	fi, err := os.Lstat(filepath.Join(home, ".cursor"))
	if err != nil || !fi.IsDir() {
		t.Fatalf(".cursor must be a real directory, got %v, %v", fi, err)
	}
	if exists(filepath.Join(home, ".swarm", "run")) {
		t.Error("the swarm home's run dir must not be reachable from the isolated home")
	}
	if !isLinkTo(t, filepath.Join(home, ".swarm", "specs"), filepath.Join(d.Home, "specs")) {
		t.Error("the shared swarm folders (specs, plans, ...) must be linked under ~/.swarm")
	}
}

// Swarm's hooks guard the agent: a Cursor home without the linked hooks.json
// would run unguarded. Plugins, skills and rules come through links too; the
// per-launch state (chats, projects, caches) stays out so launches don't share it.
func TestCursorHomeLinksHooksPluginsAndSkillsButNotPerLaunchState(t *testing.T) {
	d := testDeps(t)
	fakeRealCursorHome(t, &d)
	home, _ := launchCursorHome(t, d)
	realCursor := filepath.Join(d.UserHome, ".cursor")
	cursor := filepath.Join(home, ".cursor")

	for _, name := range []string{"hooks.json", "plugins", "skills", "rules", "AGENTS.md", "skills-cursor", "extensions"} {
		if !isLinkTo(t, filepath.Join(cursor, name), filepath.Join(realCursor, name)) {
			t.Errorf(".cursor/%s must be linked to the real one", name)
		}
	}
	if b, err := os.ReadFile(filepath.Join(cursor, "hooks.json")); err != nil || !strings.Contains(string(b), `"version":1`) {
		t.Errorf("the linked hooks.json must read as the real one: %q, %v", b, err)
	}
	for _, name := range []string{"chats", "projects", "statsig-cache.json", "agent-cli-state.json"} {
		if exists(filepath.Join(cursor, name)) {
			t.Errorf(".cursor/%s is per-launch state and must not be shared", name)
		}
	}
}

// The user's own servers (neon, ...) must not load; swarm plus the shared
// store's servers do, in a private file, and nothing real is edited.
func TestCursorHomeMCPIsSwarmPlusSharedServersAndPrivate(t *testing.T) {
	d := testDeps(t)
	fakeRealCursorHome(t, &d)
	putSharedServers(t, d)
	realMCP := filepath.Join(d.UserHome, ".cursor", "mcp.json")
	before, _ := os.ReadFile(realMCP)

	home, l := launchCursorHome(t, d)
	path := filepath.Join(home, ".cursor", "mcp.json")
	if fi, err := os.Lstat(path); err != nil || !fi.Mode().IsRegular() {
		t.Fatalf("mcp.json must be a real file of its own, not a link to the user's: %v, %v", fi, err)
	}
	if m := fileMode(t, path); m != 0o600 {
		t.Errorf("mcp.json mode %o, want 600", m)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := jsonObjectKeys(t, raw, "mcpServers"); !slices.Equal(got, []string{"files", "granola", "swarm"}) {
		t.Errorf("servers = %v, want the shared ones then swarm", got)
	}
	var doc struct {
		MCPServers map[string]struct {
			Command string            `json:"command"`
			Env     map[string]string `json:"env"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if sw := doc.MCPServers["swarm"]; sw.Command != "/usr/local/bin/swarm" || sw.Env["SWARM_AGENT_KIND"] != "cursor" {
		t.Errorf("swarm entry = %+v", sw)
	}
	if !strings.Contains(string(raw), sharedEnvSecret) {
		t.Error("the shared server's resolved secret belongs in the private mcp.json")
	}
	assertNoSharedSecret(t, l)
	if after, _ := os.ReadFile(realMCP); string(after) != string(before) {
		t.Errorf("the real ~/.cursor/mcp.json changed: %s", after)
	}
}

// cli-config.json is copied on every launch (Cursor rewrites it with
// tmp+rename, so a link would not survive), so Swarm's attribution keys arrive
// and the agent's own edits never reach the real file.
func TestCursorHomeCopiesCLIConfigOnEveryLaunch(t *testing.T) {
	d := testDeps(t)
	fakeRealCursorHome(t, &d)
	realCfg := filepath.Join(d.UserHome, ".cursor", "cli-config.json")

	home, _ := launchCursorHome(t, d)
	cp := filepath.Join(home, ".cursor", "cli-config.json")
	if fi, err := os.Lstat(cp); err != nil || !fi.Mode().IsRegular() {
		t.Fatalf("cli-config.json must be a copy, not a link: %v, %v", fi, err)
	}
	want, _ := os.ReadFile(realCfg)
	if got, _ := os.ReadFile(cp); string(got) != string(want) {
		t.Errorf("copy = %s, want %s", got, want)
	}

	if err := os.WriteFile(cp, []byte(`{"agent":"edited"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(realCfg); string(got) != string(want) {
		t.Fatalf("an edit in the isolated copy reached the real file: %s", got)
	}
	newer := `{"attribution":{"attributeCommitsToAgent":false},"model":"x"}`
	if err := os.WriteFile(realCfg, []byte(newer), 0o644); err != nil {
		t.Fatal(err)
	}
	launchCursorHome(t, d)
	if got, _ := os.ReadFile(cp); string(got) != newer {
		t.Errorf("a relaunch must re-copy the real file, got %s", got)
	}
}

// A machine with no ~/.cursor (never signed in to the IDE) still launches.
func TestCursorHomeLaunchesWithoutARealCursorDir(t *testing.T) {
	d := testDeps(t)
	home, _ := launchCursorHome(t, d)
	if _, err := os.Stat(filepath.Join(home, ".cursor", "mcp.json")); err != nil {
		t.Errorf("mcp.json must still be written: %v", err)
	}
	if exists(filepath.Join(home, ".cursor", "hooks.json")) {
		t.Error("nothing to link: hooks.json must not appear")
	}
}

// Without --disable-auto-update the updater rewrote the real
// ~/.local/bin/cursor-agent links to run through the isolated HOME (probe).
func TestCursorArgvDisablesAutoUpdate(t *testing.T) {
	d := testDeps(t)
	s := cursorSpec(t)
	l, err := newCursor(d).Launch(s)
	if err != nil {
		t.Fatal(err)
	}
	s.ProviderSessionID = "chat-1"
	r, err := newCursor(d).Resume(s)
	if err != nil {
		t.Fatal(err)
	}
	for name, argv := range map[string][]string{"Launch": l.Argv, "Resume": r.Argv} {
		i := slices.Index(argv, "--disable-auto-update")
		if i < 0 {
			t.Errorf("%s argv has no --disable-auto-update: %v", name, argv)
		} else if i >= len(argv)-1 {
			t.Errorf("%s: the kickoff must stay last: %v", name, argv)
		}
	}
}
