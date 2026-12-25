package adapter

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/AlexanderTar/swarmrun/internal/mcpshare"
	"github.com/pelletier/go-toml/v2"
)

// Values that must never reach argv, the launch env or a log line.
const (
	sharedEnvSecret = "env-secret-9f3a1c"
	sharedHdrSecret = "hdr-secret-77c1e0"
)

// putSharedServers fills d's shared MCP store: a stdio server with a secret
// env value, an http server with an Authorization header, and a disabled one.
func putSharedServers(t *testing.T, d Deps) {
	t.Helper()
	st := mcpshare.Open(d.Home)
	for _, sv := range []mcpshare.Server{
		{Name: "files", Transport: "stdio", Command: "npx", Args: []string{"-y", "pkg"},
			Env: map[string]string{"LOG_LEVEL": "debug", "API_TOKEN": sharedEnvSecret}, Enabled: true},
		{Name: "granola", Transport: "http", URL: "https://mcp.example.com/mcp",
			Headers: map[string]string{"Authorization": "Bearer " + sharedHdrSecret}, Enabled: true},
		{Name: "off", Transport: "stdio", Command: "never", Enabled: false},
	} {
		if err := st.Put(sv); err != nil {
			t.Fatal(err)
		}
	}
}

// assertNoSharedSecret fails when a shared secret appears in a launch's argv
// or env: a process listing (ps) shows both.
func assertNoSharedSecret(t *testing.T, l Launch) {
	t.Helper()
	all := append(slices.Clone(l.Argv), mapPairs(l.Env)...)
	for _, v := range all {
		for _, secret := range []string{sharedEnvSecret, sharedHdrSecret} {
			if strings.Contains(v, secret) {
				t.Errorf("a shared secret is in the launch command line or env: %.60q", v)
			}
		}
	}
}

func mapPairs(m map[string]string) []string {
	var out []string
	for k, v := range m {
		out = append(out, k+"="+v)
	}
	return out
}

// jsonObjectKeys is the key order of the object at doc[key].
func jsonObjectKeys(t *testing.T, raw []byte, key string) []string {
	t.Helper()
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("not JSON: %v", err)
	}
	dec := json.NewDecoder(strings.NewReader(string(doc[key])))
	if _, err := dec.Token(); err != nil {
		t.Fatalf("%s is not an object: %v", key, err)
	}
	var keys []string
	for dec.More() {
		k, err := dec.Token()
		if err != nil {
			t.Fatal(err)
		}
		keys = append(keys, k.(string))
		var skip json.RawMessage
		if err := dec.Decode(&skip); err != nil {
			t.Fatal(err)
		}
	}
	return keys
}

// obj is v as a JSON/TOML object, or nil: a missing key then fails an
// assertion instead of panicking the test.
func obj(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

func argAfter(argv []string, flag string) string {
	if i := slices.Index(argv, flag); i >= 0 && i+1 < len(argv) {
		return argv[i+1]
	}
	return ""
}

func TestClaudeLaunchFilesHoldSharedServersWithSwarmLast(t *testing.T) {
	d := testDeps(t)
	putSharedServers(t, d)
	s := claudeSpec(t, d)
	stale := filepath.Join(s.Cwd, ".mcp.json")
	if err := os.WriteFile(stale, []byte(`{"mcpServers":{}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	l, err := newClaude(d).Launch(s)
	if err != nil {
		t.Fatal(err)
	}
	assertNoSharedSecret(t, l)
	launchFile := argAfter(l.Argv, "--mcp-config")
	for _, path := range []string{launchFile, stale} {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := jsonObjectKeys(t, raw, "mcpServers"); !reflect.DeepEqual(got, []string{"files", "granola", "swarm"}) {
			t.Errorf("%s servers = %v, want files, granola, swarm (swarm last, disabled left out)", filepath.Base(path), got)
		}
		var doc struct {
			MCPServers map[string]map[string]any `json:"mcpServers"`
		}
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatal(err)
		}
		files, granola := doc.MCPServers["files"], doc.MCPServers["granola"]
		if files["type"] != "stdio" || obj(files["env"])["API_TOKEN"] != sharedEnvSecret {
			t.Errorf("%s: stdio server not rendered with its resolved env: %v", filepath.Base(path), files)
		}
		if granola["type"] != "http" || obj(granola["headers"])["Authorization"] != "Bearer "+sharedHdrSecret {
			t.Errorf("%s: http server not rendered with its resolved header: %v", filepath.Base(path), granola)
		}
		if m := fileMode(t, path); m != 0o600 {
			t.Errorf("%s mode %o, want 600 (it held secrets and existed at 0644)", filepath.Base(path), m)
		}
	}
}

func TestClaudeLaunchWithNoSharedServersStillHasSwarm(t *testing.T) {
	d := testDeps(t)
	l, err := newClaude(d).Launch(claudeSpec(t, d))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(argAfter(l.Argv, "--mcp-config"))
	if err != nil {
		t.Fatal(err)
	}
	if got := jsonObjectKeys(t, raw, "mcpServers"); !reflect.DeepEqual(got, []string{"swarm"}) {
		t.Errorf("servers = %v, want only swarm", got)
	}
}

func readCodexConfig(t *testing.T, l Launch) (map[string]any, string) {
	t.Helper()
	path := filepath.Join(l.Env["CODEX_HOME"], "config.toml")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := toml.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	return doc, path
}

func TestCodexConfigTomlHoldsSharedServersAndArgvHoldsNoSecret(t *testing.T) {
	d := testDeps(t)
	putSharedServers(t, d)
	s := codexSpec(t)
	home := CodexHomeDir(d.Home, s.AgentID)
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte("model_provider = \"x\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	l, err := newCodex(d).Launch(s)
	if err != nil {
		t.Fatal(err)
	}
	assertNoSharedSecret(t, l)
	doc, path := readCodexConfig(t, l)
	servers, _ := doc["mcp_servers"].(map[string]any)
	if len(servers) != 2 {
		t.Fatalf("mcp_servers = %v, want files and granola", servers)
	}
	files, _ := servers["files"].(map[string]any)
	granola, _ := servers["granola"].(map[string]any)
	if files["command"] != "npx" || obj(files["env"])["API_TOKEN"] != sharedEnvSecret {
		t.Errorf("files = %v", files)
	}
	if granola["url"] != "https://mcp.example.com/mcp" ||
		obj(granola["http_headers"])["Authorization"] != "Bearer "+sharedHdrSecret {
		t.Errorf("granola = %v", granola)
	}
	if doc["model_provider"] != "x" {
		t.Errorf("the rest of config.toml was lost: %v", doc)
	}
	if _, ok := doc["projects"]; !ok {
		t.Errorf("the folder trust entry was lost: %v", doc)
	}
	if m := fileMode(t, path); m != 0o600 {
		t.Errorf("config.toml mode %o, want 600", m)
	}
	if !strings.Contains(strings.Join(l.Argv, " "), "mcp_servers.swarm.command") {
		t.Errorf("the swarm server must still be registered through -c: %v", l.Argv)
	}
}

func TestCodexRelaunchDropsASharedServerRemovedSinceLastLaunch(t *testing.T) {
	d := testDeps(t)
	putSharedServers(t, d)
	s := codexSpec(t)
	if _, err := newCodex(d).Launch(s); err != nil {
		t.Fatal(err)
	}
	if err := mcpshare.Open(d.Home).Remove("granola"); err != nil {
		t.Fatal(err)
	}
	l, err := newCodex(d).Resume(Spec{AgentID: s.AgentID, Cwd: s.Cwd, Bin: s.Bin, ProviderSessionID: "thr_1"})
	if err != nil {
		t.Fatal(err)
	}
	doc, _ := readCodexConfig(t, l)
	servers, _ := doc["mcp_servers"].(map[string]any)
	if _, ok := servers["granola"]; ok || servers["files"] == nil {
		t.Errorf("after removing granola the resumed config holds %v, want files only", servers)
	}
}

func TestAgyMCPConfigHoldsSharedServersWithSwarmLast(t *testing.T) {
	d := testDeps(t)
	putSharedServers(t, d)
	s := agySpec(t)
	l, err := newAgy(d).Launch(s)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(l.Env["HOME"], ".gemini", "config", "mcp_config.json")
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if l, err = newAgy(d).Launch(s); err != nil { // a relaunch over a 0644 copy
		t.Fatal(err)
	}
	assertNoSharedSecret(t, l)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := jsonObjectKeys(t, raw, "mcpServers"); !reflect.DeepEqual(got, []string{"files", "granola", "swarm"}) {
		t.Errorf("servers = %v, want files, granola, swarm", got)
	}
	var doc struct {
		MCPServers map[string]map[string]any `json:"mcpServers"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	granola := doc.MCPServers["granola"]
	if granola["serverUrl"] != "https://mcp.example.com/mcp" || granola["url"] != nil ||
		obj(granola["headers"])["Authorization"] != "Bearer "+sharedHdrSecret {
		t.Errorf("granola must use serverUrl and carry its resolved header: %v", granola)
	}
	if obj(doc.MCPServers["files"]["env"])["API_TOKEN"] != sharedEnvSecret {
		t.Errorf("files env not resolved: %v", doc.MCPServers["files"])
	}
	if m := fileMode(t, path); m != 0o600 {
		t.Errorf("mcp_config.json mode %o, want 600", m)
	}
}

func TestAgyHomeLinksTheMCPOAuthTokenFileWhenTheUserHasOne(t *testing.T) {
	d := testDeps(t)
	real := filepath.Join(d.UserHome, ".gemini", "antigravity", "mcp_oauth_tokens.json")
	if err := os.MkdirAll(filepath.Dir(real), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(real, []byte(`{"granola":"signed-in"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	l, err := newAgy(d).Launch(agySpec(t))
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(l.Env["HOME"], ".gemini", "antigravity", "mcp_oauth_tokens.json"))
	if err != nil || string(got) != `{"granola":"signed-in"}` {
		t.Errorf("the agent home should read the user's token file: %q, %v", got, err)
	}
}

func TestAgyHomeHasNoTokenFileWhenTheUserHasNone(t *testing.T) {
	d := testDeps(t)
	l, err := newAgy(d).Launch(agySpec(t))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(l.Env["HOME"], ".gemini", "antigravity", "mcp_oauth_tokens.json")); !os.IsNotExist(err) {
		t.Errorf("no token file expected, got err %v", err)
	}
}

func TestMuseSettingsHoldSharedServersWithSwarmLast(t *testing.T) {
	d := testDeps(t)
	putSharedServers(t, d)
	s := museSpec(t)
	l, err := newMuse(d).Launch(s)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(l.Env["XDG_CONFIG_HOME"], "muse", "settings.json")
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if l, err = newMuse(d).Launch(s); err != nil {
		t.Fatal(err)
	}
	assertNoSharedSecret(t, l)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := jsonObjectKeys(t, raw, "mcpServers"); !reflect.DeepEqual(got, []string{"files", "granola", "swarm"}) {
		t.Errorf("servers = %v, want files, granola, swarm", got)
	}
	var doc struct {
		MCPServers map[string]map[string]any `json:"mcpServers"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	granola := doc.MCPServers["granola"]
	if granola["type"] != "streamable-http" || obj(granola["headers"])["Authorization"] != "Bearer "+sharedHdrSecret {
		t.Errorf("granola must be streamable-http with its resolved header: %v", granola)
	}
	if doc.MCPServers["swarm"]["mode"] != "optional" {
		t.Errorf("the swarm entry changed: %v", doc.MCPServers["swarm"])
	}
	if m := fileMode(t, path); m != 0o600 {
		t.Errorf("settings.json mode %o, want 600", m)
	}
}

func TestGrokLaunchWritesSharedServersToTheProjectConfigOnly(t *testing.T) {
	d := testDeps(t)
	putSharedServers(t, d)
	shared := filepath.Join(d.Home, "grok", "config.toml") // the Swarm grok home, with swarm only
	const sharedBody = "[mcp_servers.swarm]\ncommand = \"/usr/local/bin/swarm\"\nargs = [\"mcp\"]\n"
	if err := os.MkdirAll(filepath.Dir(shared), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(shared, []byte(sharedBody), 0o600); err != nil {
		t.Fatal(err)
	}
	s := grokSpec(t)
	project := filepath.Join(s.Cwd, ".grok", "config.toml")
	if err := os.MkdirAll(filepath.Dir(project), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(project, []byte("model = \"keep-me\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	l, err := newGrok(d).Launch(s)
	if err != nil {
		t.Fatal(err)
	}
	assertNoSharedSecret(t, l)
	raw, err := os.ReadFile(project)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := toml.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	servers := obj(doc["mcp_servers"])
	if len(servers) != 2 {
		t.Fatalf("project mcp_servers = %v, want files and granola", servers)
	}
	if obj(servers["files"])["command"] != "npx" || obj(obj(servers["files"])["env"])["API_TOKEN"] != sharedEnvSecret ||
		obj(servers["files"])["enabled"] != true {
		t.Errorf("files = %v", servers["files"])
	}
	if obj(servers["granola"])["url"] != "https://mcp.example.com/mcp" ||
		obj(obj(servers["granola"])["headers"])["Authorization"] != "Bearer "+sharedHdrSecret {
		t.Errorf("granola = %v", servers["granola"])
	}
	if doc["model"] != "keep-me" {
		t.Errorf("the rest of the project config was lost: %v", doc)
	}
	if m := fileMode(t, project); m != 0o600 {
		t.Errorf("project config mode %o, want 600", m)
	}
	// The shared home may be rewritten for other reasons (plugin refresh), but
	// it must keep swarm and never gain a shared server.
	sharedRaw, err := os.ReadFile(shared)
	if err != nil {
		t.Fatal(err)
	}
	var sharedDoc map[string]any
	if err := toml.Unmarshal(sharedRaw, &sharedDoc); err != nil {
		t.Fatal(err)
	}
	sharedServers := obj(sharedDoc["mcp_servers"])
	if sharedServers["swarm"] == nil || sharedServers["files"] != nil || sharedServers["granola"] != nil {
		t.Errorf("the shared grok config must hold swarm only: %v", sharedServers)
	}
	if strings.Contains(string(sharedRaw), sharedEnvSecret) || strings.Contains(string(sharedRaw), sharedHdrSecret) {
		t.Error("a shared secret reached the shared grok config")
	}
}

func TestGrokResumeDropsASharedServerRemovedSinceLastLaunch(t *testing.T) {
	d := testDeps(t)
	putSharedServers(t, d)
	s := grokSpec(t)
	if _, err := newGrok(d).Launch(s); err != nil {
		t.Fatal(err)
	}
	if err := mcpshare.Open(d.Home).Remove("granola"); err != nil {
		t.Fatal(err)
	}
	s.ProviderSessionID = "grok-sess-1"
	if _, err := newGrok(d).Resume(s); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(s.Cwd, ".grok", "config.toml"))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := toml.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	servers := obj(doc["mcp_servers"])
	if servers["granola"] != nil || servers["files"] == nil {
		t.Errorf("after removing granola the project config holds %v, want files only", servers)
	}
}

func TestGrokLaunchWithNoSharedServersWritesNoProjectConfig(t *testing.T) {
	d := testDeps(t)
	s := grokSpec(t)
	if _, err := newGrok(d).Launch(s); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(s.Cwd, ".grok")); !os.IsNotExist(err) {
		t.Errorf("an agent with no shared servers should leave its folder alone: %v", err)
	}
}

// A config file that does not parse is skipped with a log line, and that line
// must not echo the file's content (a decode error can quote it).
func TestUnparseableAgentConfigIsLoggedWithoutItsContent(t *testing.T) {
	d := testDeps(t)
	putSharedServers(t, d)
	var logs []string
	d.Log = func(f string, a ...any) { logs = append(logs, fmt.Sprintf(f, a...)) }
	bad := "api_token = \"" + sharedHdrSecret + "\"\n[[[broken\n"

	cs := codexSpec(t)
	home := CodexHomeDir(d.Home, cs.AgentID)
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(bad), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := newCodex(d).Launch(cs); err != nil {
		t.Fatal(err)
	}
	gs := grokSpec(t)
	if err := os.MkdirAll(filepath.Join(gs.Cwd, ".grok"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gs.Cwd, ".grok", "config.toml"), []byte(bad), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := newGrok(d).Launch(gs); err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(logs, "\n")
	if !strings.Contains(joined, "shared MCP servers") {
		t.Fatalf("the skipped merge should be logged: %q", joined)
	}
	if strings.Contains(joined, sharedHdrSecret) || strings.Contains(joined, sharedEnvSecret) {
		t.Errorf("a secret reached the log: %s", joined)
	}
}
