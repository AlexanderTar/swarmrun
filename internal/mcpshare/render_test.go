package mcpshare

import (
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/AlexanderTar/swarmrun/internal/kinds"
)

// renderFixture holds one server of each transport, a disabled one, and
// secrets in an env value and a header.
func renderFixture(t *testing.T) *Store {
	t.Helper()
	st := Open(t.TempDir())
	for _, sv := range []Server{
		{Name: "files", Transport: "stdio", Command: "npx", Args: []string{"-y", "pkg"},
			Env: map[string]string{"LOG_LEVEL": "debug", "API_TOKEN": "tok-env"}, Enabled: true},
		{Name: "granola", Transport: "http", URL: "https://mcp.example.com/mcp",
			Headers: map[string]string{"Authorization": "Bearer tok-hdr", "Accept": "application/json"}, Enabled: true},
		{Name: "legacy", Transport: "sse", URL: "https://mcp.example.com/sse", Enabled: true},
		{Name: "off", Transport: "stdio", Command: "never", Enabled: false},
	} {
		if err := st.Put(sv); err != nil {
			t.Fatal(err)
		}
	}
	return st
}

func asJSON(t *testing.T, v any) map[string]any {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestRenderNativeShapePerKind(t *testing.T) {
	stdioEnv := map[string]any{"LOG_LEVEL": "debug", "API_TOKEN": "tok-env"}
	hdrs := map[string]any{"Authorization": "Bearer tok-hdr", "Accept": "application/json"}
	cases := []struct {
		kind kinds.AgentKind
		want map[string]any // server name -> native config; absent = skipped
	}{
		{kinds.Claude, map[string]any{
			"files":   map[string]any{"type": "stdio", "command": "npx", "args": []any{"-y", "pkg"}, "env": stdioEnv},
			"granola": map[string]any{"type": "http", "url": "https://mcp.example.com/mcp", "headers": hdrs},
			"legacy":  map[string]any{"type": "sse", "url": "https://mcp.example.com/sse"},
		}},
		{kinds.Cursor, map[string]any{
			"files":   map[string]any{"type": "stdio", "command": "npx", "args": []any{"-y", "pkg"}, "env": stdioEnv},
			"granola": map[string]any{"type": "http", "url": "https://mcp.example.com/mcp", "headers": hdrs},
			"legacy":  map[string]any{"type": "sse", "url": "https://mcp.example.com/sse"},
		}},
		{kinds.Agy, map[string]any{
			"files":   map[string]any{"command": "npx", "args": []any{"-y", "pkg"}, "env": stdioEnv},
			"granola": map[string]any{"serverUrl": "https://mcp.example.com/mcp", "headers": hdrs},
			"legacy":  map[string]any{"serverUrl": "https://mcp.example.com/sse"},
		}},
		{kinds.Muse, map[string]any{ // muse has no sse transport
			"files":   map[string]any{"type": "stdio", "command": "npx", "args": []any{"-y", "pkg"}, "env": stdioEnv},
			"granola": map[string]any{"type": "streamable-http", "url": "https://mcp.example.com/mcp", "headers": hdrs},
		}},
		{kinds.Codex, map[string]any{ // codex has no sse transport; headers are http_headers
			"files":   map[string]any{"command": "npx", "args": []any{"-y", "pkg"}, "env": stdioEnv},
			"granola": map[string]any{"url": "https://mcp.example.com/mcp", "http_headers": hdrs},
		}},
		{kinds.Grok, map[string]any{
			"files":   map[string]any{"command": "npx", "args": []any{"-y", "pkg"}, "env": stdioEnv, "enabled": true},
			"granola": map[string]any{"url": "https://mcp.example.com/mcp", "headers": hdrs, "enabled": true},
			"legacy":  map[string]any{"url": "https://mcp.example.com/sse", "enabled": true},
		}},
	}
	st := renderFixture(t)
	for _, c := range cases {
		t.Run(string(c.kind), func(t *testing.T) {
			got, err := st.Render(c.kind)
			if err != nil {
				t.Fatal(err)
			}
			if gotJSON := asJSON(t, got); !reflect.DeepEqual(gotJSON, c.want) {
				t.Errorf("rendered %v\nwant %v", gotJSON, c.want)
			}
		})
	}
}

func TestRenderResolvesSecretsAndSkipsDisabled(t *testing.T) {
	st := renderFixture(t)
	raw, err := os.ReadFile(st.serversPath())
	if err != nil || strings.Contains(string(raw), "tok-hdr") {
		t.Fatalf("fixture should keep the secret out of servers.json: %v", err)
	}
	got, err := st.Render(kinds.Claude)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(got)
	if !strings.Contains(string(b), "Bearer tok-hdr") || !strings.Contains(string(b), "tok-env") {
		t.Errorf("rendered config should hold the resolved secrets: %s", b)
	}
	if strings.Contains(string(b), "${secret:") || strings.Contains(string(b), "never") {
		t.Errorf("rendered config holds an unresolved reference or the disabled server: %s", b)
	}
}

func TestRenderKeepsEntryOrderSoSwarmCanBeLast(t *testing.T) {
	got, err := renderFixture(t).Render(kinds.Claude)
	if err != nil {
		t.Fatal(err)
	}
	got = append(got, Entry{Name: "swarm", Config: map[string]any{"type": "stdio", "command": "swarm"}})
	b, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	last := strings.LastIndex(s, `"swarm":`)
	for _, n := range []string{"files", "granola", "legacy"} {
		if i := strings.Index(s, `"`+n+`":`); i < 0 || i > last {
			t.Errorf("%s should come before swarm in %s", n, s)
		}
	}
}

func TestRenderKeepsGoodServersWhenOneCannotBeResolved(t *testing.T) {
	st := renderFixture(t)
	if err := os.Remove(st.secretsPath()); err != nil { // every secret reference now dangles
		t.Fatal(err)
	}
	got, err := st.Render(kinds.Claude)
	if err == nil {
		t.Error("a server whose secret is gone should be reported")
	}
	names := []string{}
	for _, e := range got {
		names = append(names, e.Name)
	}
	if !reflect.DeepEqual(names, []string{"legacy"}) {
		t.Errorf("rendered %v, want only the server with no secrets", names)
	}
	if err != nil && !errors.Is(err, ErrInvalid) {
		t.Errorf("error = %v, want ErrInvalid from the dangling reference", err)
	}
}

func TestRenderOfAnEmptyStoreIsEmpty(t *testing.T) {
	got, err := Open(t.TempDir()).Render(kinds.Codex)
	if err != nil || len(got) != 0 {
		t.Errorf("Render of an empty store = %v, %v", got, err)
	}
}
