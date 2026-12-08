package install

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/AlexanderTar/swarmrun/internal/mcpshare"
)

func mcpSignInRows(t *testing.T, d Doctor) map[string]Check {
	t.Helper()
	rows := map[string]Check{}
	for _, c := range d.mcpSignIn(context.Background()) {
		rows[c.Name] = c
	}
	return rows
}

func putShared(t *testing.T, home string, servers ...mcpshare.Server) {
	t.Helper()
	for _, sv := range servers {
		sv.Enabled = !strings.HasPrefix(sv.Name, "off-")
		if err := mcpshare.Open(home).Put(sv); err != nil {
			t.Fatal(err)
		}
	}
}

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestDoctorListsSharedServersMissingSignInPerKind(t *testing.T) {
	home, user := t.TempDir(), t.TempDir()
	cfg := Config{Home: home, UserHome: user}
	putShared(t, home,
		mcpshare.Server{Name: "granola", Transport: "http", URL: "https://mcp.granola.example/mcp"},
		mcpshare.Server{Name: "notion", Transport: "http", URL: "https://mcp.notion.example/mcp"},
		// a static token in a header needs no sign-in, a local server never does, a switched-off one is not used
		mcpshare.Server{Name: "tokened", Transport: "http", URL: "https://t.example/mcp", Headers: map[string]string{"Authorization": "Bearer abc"}},
		mcpshare.Server{Name: "files", Transport: "stdio", Command: "npx"},
		mcpshare.Server{Name: "off-remote", Transport: "http", URL: "https://off.example/mcp"},
	)
	d := Doctor{Home: home, UserHome: user, Cfg: cfg,
		Installed: func(context.Context) []Kind { return []Kind{KindClaude, KindGrok, KindAgy} }}

	rows := mcpSignInRows(t, d)
	grok, agy := rows[KindGrok.Display()+" MCP sign-in"], rows[KindAgy.Display()+" MCP sign-in"]
	for name, row := range map[string]Check{"grok": grok, "agy": agy} {
		if !row.OK || !strings.Contains(row.Detail, "granola") || !strings.Contains(row.Detail, "notion") {
			t.Errorf("%s row = %+v, want a warning naming granola and notion", name, row)
		}
		for _, not := range []string{"tokened", "files", "off-remote"} {
			if strings.Contains(row.Detail, not) {
				t.Errorf("%s row names %s, which needs no sign-in: %s", name, not, row.Detail)
			}
		}
	}
	if len(rows) != 2 {
		t.Errorf("rows = %v, want one for grok and one for agy (claude's sign-in is in the keychain, which doctor can't read)", rows)
	}

	// grok signs in granola; agy signs in both
	writeFile(t, cfg.Grok("mcp_credentials.json"), `{"granola":{"access_token":"x"}}`)
	writeFile(t, cfg.Gemini("antigravity", "mcp_oauth_tokens.json"), `{"granola":{},"notion":{}}`)
	rows = mcpSignInRows(t, d)
	if g := rows[KindGrok.Display()+" MCP sign-in"]; !strings.Contains(g.Detail, "notion") || strings.Contains(g.Detail, "granola") {
		t.Errorf("grok row after granola signed in = %q, want only notion missing", g.Detail)
	}
	if _, ok := rows[KindAgy.Display()+" MCP sign-in"]; ok {
		t.Errorf("agy has every server signed in but still has a row: %+v", rows)
	}
	if strings.Contains(rows[KindGrok.Display()+" MCP sign-in"].Detail, "access_token") {
		t.Error("the row shows the credentials file's content")
	}
}

func TestDoctorShowsNoMCPSignInRowWithoutSharedRemoteServersOrKinds(t *testing.T) {
	home, user := t.TempDir(), t.TempDir()
	d := Doctor{Home: home, UserHome: user, Cfg: Config{Home: home, UserHome: user},
		Installed: func(context.Context) []Kind { return []Kind{KindGrok} }}
	if rows := mcpSignInRows(t, d); len(rows) != 0 {
		t.Errorf("no shared servers, rows = %v", rows)
	}
	putShared(t, home, mcpshare.Server{Name: "granola", Transport: "http", URL: "https://mcp.granola.example/mcp"})
	d.Installed = func(context.Context) []Kind { return []Kind{KindCodex} }
	if rows := mcpSignInRows(t, d); len(rows) != 0 {
		t.Errorf("only a kind without a checkable sign-in file is installed, rows = %v", rows)
	}
}

func TestDoctorSignInIsNotFooledByAShortNameInsideOtherJSON(t *testing.T) {
	home, user := t.TempDir(), t.TempDir()
	cfg := Config{Home: home, UserHome: user}
	putShared(t, home, mcpshare.Server{Name: "api", Transport: "http", URL: "https://api.example/mcp"})
	// "api" appears inside another server's key and values, but api itself is not signed in
	writeFile(t, cfg.Grok("mcp_credentials.json"), `{"rapid-tools":{"access_token":"api-token","url":"https://rapid.example/mcp"}}`)
	d := Doctor{Home: home, UserHome: user, Cfg: cfg,
		Installed: func(context.Context) []Kind { return []Kind{KindGrok} }}
	if row, ok := mcpSignInRows(t, d)[KindGrok.Display()+" MCP sign-in"]; !ok || !strings.Contains(row.Detail, "api") {
		t.Errorf("rows = %+v, want a warning that api is not signed in", row)
	}
	// signed in by the server's name, or by its URL under another key
	writeFile(t, cfg.Grok("mcp_credentials.json"), `{"api":{"access_token":"x"}}`)
	if rows := mcpSignInRows(t, d); len(rows) != 0 {
		t.Errorf("signed in by name still has rows: %+v", rows)
	}
	writeFile(t, cfg.Grok("mcp_credentials.json"), `{"k1":{"url":"https://api.example/mcp"}}`)
	if rows := mcpSignInRows(t, d); len(rows) != 0 {
		t.Errorf("signed in by url still has rows: %+v", rows)
	}
}
