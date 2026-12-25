package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/AlexanderTar/swarmrun/internal/mcpshare"
)

func runMCPStore(t *testing.T, home, stdin string, args ...string) (int, string, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	full := append([]string{"mcp", "--home", home}, args...)
	code := runWithStdin(full, strings.NewReader(stdin), &out, &errOut)
	return code, out.String(), errOut.String()
}

func mustRun(t *testing.T, home, stdin string, args ...string) string {
	t.Helper()
	code, out, errOut := runMCPStore(t, home, stdin, args...)
	if code != 0 {
		t.Fatalf("swarm mcp %v exit %d: %s%s", args, code, out, errOut)
	}
	return out
}

func TestMCPAddHTTPServerStoresItAndListHidesTheSecret(t *testing.T) {
	home := t.TempDir()
	mustRun(t, home, "", "add", "granola", "--url", "https://mcp.example.com/mcp?api_key=URLSECRET",
		"--header", "Authorization=Bearer HEADERSECRET", "--header", "Accept=application/json")
	out := mustRun(t, home, "", "list")
	if !strings.Contains(out, "granola") || !strings.Contains(out, "http") || !strings.Contains(out, "enabled") {
		t.Errorf("list lacks the server's name, transport or state:\n%s", out)
	}
	for _, leak := range []string{"HEADERSECRET", "URLSECRET", "Bearer"} {
		if strings.Contains(out, leak) {
			t.Errorf("list output leaks %q:\n%s", leak, out)
		}
	}
	got, err := mcpshare.Open(home).Get("granola")
	if err != nil {
		t.Fatal(err)
	}
	if got.Transport != "http" || got.Headers["Accept"] != "application/json" || got.Source.Kind != "cli" || !got.Enabled {
		t.Errorf("stored server %+v", got)
	}
	res, _ := mcpshare.Open(home).Resolve(got)
	if res.Headers["Authorization"] != "Bearer HEADERSECRET" {
		t.Errorf("the header secret was not kept: %+v", res.Headers)
	}
	if fi, err := os.Stat(filepath.Join(home, "mcp", "secrets.json")); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("secrets.json: %v %v", fi, err)
	}
}

func TestMCPAddStdioServerAfterDoubleDash(t *testing.T) {
	home := t.TempDir()
	mustRun(t, home, "", "add", "slack", "--env", "SLACK_BOT_TOKEN=xoxb-SECRET", "--env", "LOG=1",
		"--", "npx", "-y", "@slack/mcp", "--flag")
	got, err := mcpshare.Open(home).Get("slack")
	if err != nil {
		t.Fatal(err)
	}
	if got.Transport != "stdio" || got.Command != "npx" || strings.Join(got.Args, " ") != "-y @slack/mcp --flag" || got.Env["LOG"] != "1" {
		t.Errorf("stored server %+v", got)
	}
	if strings.Contains(got.Env["SLACK_BOT_TOKEN"], "xoxb") {
		t.Errorf("env secret stored in the clear: %+v", got.Env)
	}
	out := mustRun(t, home, "", "list")
	if strings.Contains(out, "xoxb-SECRET") || strings.Contains(out, "@slack/mcp") {
		t.Errorf("list shows a secret or the arguments:\n%s", out)
	}
}

func TestMCPAddEnvWithoutValueTakesItFromTheEnvironment(t *testing.T) {
	t.Setenv("MCP_TEST_API_KEY", "from-the-environment")
	home := t.TempDir()
	mustRun(t, home, "", "add", "x", "--env", "MCP_TEST_API_KEY", "--", "server")
	got, _ := mcpshare.Open(home).Get("x")
	res, _ := mcpshare.Open(home).Resolve(got)
	if res.Env["MCP_TEST_API_KEY"] != "from-the-environment" {
		t.Errorf("env = %+v", res.Env)
	}
}

func TestMCPAddRefusesSwarmNamesDuplicatesAndIncompleteServers(t *testing.T) {
	home := t.TempDir()
	for _, args := range [][]string{
		{"add", "swarm-extra", "--url", "https://h/mcp"},
		{"add", "nothing"},
		{"add", "both", "--url", "https://h/mcp", "--", "cmd"},
	} {
		if code, _, errOut := runMCPStore(t, home, "", args...); code == 0 || errOut == "" {
			t.Errorf("swarm mcp %v exit %d, stderr %q; want a refusal", args, code, errOut)
		}
	}
	if list, _ := mcpshare.Open(home).List(); len(list) != 0 {
		t.Errorf("a refused add stored %+v", list)
	}
	mustRun(t, home, "", "add", "dup", "--url", "https://h/mcp")
	if code, _, _ := runMCPStore(t, home, "", "add", "dup", "--url", "https://other/mcp"); code == 0 {
		t.Error("adding an existing name succeeded")
	}
	if got, _ := mcpshare.Open(home).Get("dup"); got.URL != "https://h/mcp" {
		t.Errorf("a refused add changed the server: %+v", got)
	}
}

func TestMCPAddJSONFromArgumentAndFromStdin(t *testing.T) {
	home := t.TempDir()
	mustRun(t, home, "", "add-json", "a", `{"type":"http","url":"https://h/mcp","headers":{"Authorization":"Bearer ARGSECRET"}}`)
	mustRun(t, home, `{"command":"npx","args":["-y","pkg"],"env":{"API_KEY":"STDINSECRET"}}`, "add-json", "b", "-")
	a, _ := mcpshare.Open(home).Get("a")
	b, _ := mcpshare.Open(home).Get("b")
	if a.Transport != "http" || a.URL != "https://h/mcp" || strings.Contains(a.Headers["Authorization"], "ARGSECRET") {
		t.Errorf("a = %+v", a)
	}
	if b.Transport != "stdio" || b.Command != "npx" || strings.Contains(b.Env["API_KEY"], "STDINSECRET") {
		t.Errorf("b = %+v", b)
	}
	if rb, _ := mcpshare.Open(home).Resolve(b); rb.Env["API_KEY"] != "STDINSECRET" {
		t.Errorf("stdin secret lost: %+v", rb.Env)
	}
	if code, _, _ := runMCPStore(t, home, "", "add-json", "c", "{broken"); code == 0 {
		t.Error("add-json accepted broken JSON")
	}
	if code, _, _ := runMCPStore(t, home, "", "add-json", "swarmish", `{"command":"x"}`); code == 0 {
		t.Error("add-json accepted a swarm name")
	}
}

func TestMCPDisableEnableAndRemove(t *testing.T) {
	home := t.TempDir()
	mustRun(t, home, "", "add", "x", "--url", "https://h/mcp", "--header", "Authorization=Bearer GONE-SECRET")
	mustRun(t, home, "", "disable", "x")
	if out := mustRun(t, home, "", "list"); !strings.Contains(out, "disabled") {
		t.Errorf("list after disable:\n%s", out)
	}
	mustRun(t, home, "", "enable", "x")
	if out := mustRun(t, home, "", "list"); strings.Contains(out, "disabled") || !strings.Contains(out, "enabled") {
		t.Errorf("list after enable:\n%s", out)
	}
	mustRun(t, home, "", "remove", "x")
	if out := mustRun(t, home, "", "list"); strings.Contains(out, "x ") && strings.Contains(out, "https") {
		t.Errorf("removed server still listed:\n%s", out)
	}
	if b, _ := os.ReadFile(filepath.Join(home, "mcp", "secrets.json")); strings.Contains(string(b), "GONE-SECRET") {
		t.Error("remove left the secret behind")
	}
	for _, sub := range []string{"remove", "enable", "disable"} {
		if code, _, errOut := runMCPStore(t, home, "", sub, "x"); code == 0 || !strings.Contains(errOut, "x") {
			t.Errorf("%s of a missing server: exit %d stderr %q", sub, code, errOut)
		}
	}
}

func TestMCPListWithNoServersSaysSo(t *testing.T) {
	out := mustRun(t, t.TempDir(), "", "list")
	if strings.TrimSpace(out) == "" {
		t.Error("list printed nothing for an empty store")
	}
}

func TestMCPUsageErrorsExitTwo(t *testing.T) {
	home := t.TempDir()
	for _, args := range [][]string{{"add"}, {"remove"}, {"add-json", "a"}, {"enable"}, {"frobnicate"}} {
		if code, _, errOut := runMCPStore(t, home, "", args...); code != 2 || errOut == "" {
			t.Errorf("swarm mcp %v: exit %d stderr %q, want 2 and a message", args, code, errOut)
		}
	}
}

func TestMCPAddHeaderWithoutValueTakesItFromTheEnvironment(t *testing.T) {
	t.Setenv("X-Env-Auth", "Bearer FROMENV")
	home := t.TempDir()
	mustRun(t, home, "", "add", "granola", "--url", "https://h/mcp", "--header", "Authorization=Bearer X", "--header", "X-Env-Auth")
	got, err := mcpshare.Open(home).Get("granola")
	if err != nil {
		t.Fatal(err)
	}
	res, _ := mcpshare.Open(home).Resolve(got)
	if res.Headers["X-Env-Auth"] != "Bearer FROMENV" {
		t.Errorf("header not taken from the environment: %+v", res.Headers)
	}
}

func TestMCPAddHeaderNamedButUnsetInTheEnvironmentIsRefused(t *testing.T) {
	home := t.TempDir()
	code, _, errOut := runMCPStore(t, home, "", "add", "granola", "--url", "https://h/mcp", "--header", "MCP_TEST_UNSET_HEADER")
	if code != 2 || !strings.Contains(errOut, "MCP_TEST_UNSET_HEADER") {
		t.Errorf("exit %d stderr %q, want 2 naming the unset variable", code, errOut)
	}
}

func TestMCPListShowsOnlySchemeAndHostOfAURL(t *testing.T) {
	home := t.TempDir()
	mustRun(t, home, "", "add", "tokenpath", "--url", "https://user:PASS@mcp.example.com/mcp/PATHTOKEN-abc123?k=Q")
	out := mustRun(t, home, "", "list")
	if !strings.Contains(out, "https://mcp.example.com") {
		t.Errorf("list lacks the host:\n%s", out)
	}
	for _, leak := range []string{"PATHTOKEN", "PASS", "k=Q"} {
		if strings.Contains(out, leak) {
			t.Errorf("list output leaks %q:\n%s", leak, out)
		}
	}
}

// fakeOfferDaemon answers POST /api/mcp/offers as a daemon would for the given
// session role, and keeps what it was sent.
func fakeOfferDaemon(t *testing.T, home string, offered bool) (calls *[]map[string]any, session *string) {
	t.Helper()
	var got []map[string]any
	var ses string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/mcp/offers" {
			http.NotFound(w, r)
			return
		}
		ses = r.Header.Get("X-Swarm-Session")
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		got = append(got, body)
		json.NewEncoder(w).Encode(map[string]bool{"offered": offered})
	}))
	t.Cleanup(srv.Close)
	writeToken(t, home, "tok")
	t.Setenv("SWARM_URL", srv.URL)
	return &got, &ses
}

func TestAWorkersMCPAddIsOfferedToTheDaemonAndNotStored(t *testing.T) {
	home := t.TempDir()
	calls, session := fakeOfferDaemon(t, home, true)
	t.Setenv("SWARM_SESSION", "ses_worker")
	t.Setenv("WORKER_TOKEN", "WORKERSECRET")

	out := mustRun(t, home, "", "add", "w-srv", "--env", "WORKER_TOKEN", "--", "npx", "w-server")
	mustRun(t, home, `{"command":"npx","args":["j"]}`, "add-json", "j-srv", "-")

	if len(*calls) != 2 || *session != "ses_worker" {
		t.Fatalf("daemon calls = %v from session %q; want both adds offered from ses_worker", *calls, *session)
	}
	if (*calls)[0]["name"] != "w-srv" || (*calls)[1]["name"] != "j-srv" {
		t.Errorf("the offers do not carry the server names: %v", *calls)
	}
	if list, _ := mcpshare.Open(home).List(); len(list) != 0 {
		t.Errorf("a worker's add reached the store: %+v", list)
	}
	if !strings.Contains(out, "w-srv") || strings.Contains(out, "WORKERSECRET") {
		t.Errorf("output should say the server was offered, without secrets:\n%s", out)
	}
}

func TestATopLevelOrchestratorsMCPAddStoresAsBefore(t *testing.T) {
	home := t.TempDir()
	calls, _ := fakeOfferDaemon(t, home, false) // the daemon says: not a worker, store it yourself
	t.Setenv("SWARM_SESSION", "ses_orch")

	mustRun(t, home, "", "add", "o-srv", "--", "npx", "o-server")

	if len(*calls) != 1 {
		t.Errorf("the session add asked the daemon %d times, want once", len(*calls))
	}
	if _, err := mcpshare.Open(home).Get("o-srv"); err != nil {
		t.Errorf("a top-level orchestrator's add was not stored: %v", err)
	}
}

func TestAnMCPAddWithNoSessionStoresWithoutTheDaemon(t *testing.T) {
	home := t.TempDir()
	calls, _ := fakeOfferDaemon(t, home, true)
	t.Setenv("SWARM_SESSION", "")

	mustRun(t, home, "", "add", "u-srv", "--", "npx", "u-server")

	if len(*calls) != 0 {
		t.Errorf("a terminal add called the daemon: %v", *calls)
	}
	if _, err := mcpshare.Open(home).Get("u-srv"); err != nil {
		t.Errorf("the user's add was not stored: %v", err)
	}
}

func TestAWorkersMCPAddFailsWhenTheDaemonCannotBeReached(t *testing.T) {
	home := t.TempDir()
	writeToken(t, home, "tok")
	t.Setenv("SWARM_URL", "http://127.0.0.1:1")
	t.Setenv("SWARM_SESSION", "ses_worker")

	code, _, errOut := runMCPStore(t, home, "", "add", "w-srv", "--", "npx", "w-server")

	if code == 0 {
		t.Errorf("the add succeeded with no daemon to offer it to; stderr: %s", errOut)
	}
	if list, _ := mcpshare.Open(home).List(); len(list) != 0 {
		t.Errorf("a worker's add was stored when the offer failed: %+v", list)
	}
}
