package install

import (
	"context"
	"encoding/json"
	"os"
	"strings"

	"github.com/AlexanderTar/swarmrun/internal/mcpshare"
)

// mcpSignInFile is where a kind keeps the sign-in of the MCP servers it
// connects to, for the kinds whose file Swarm can look at. Claude and Codex
// keep theirs in the keychain, and Cursor and Muse give no file to read, so
// they get no row.
func (d Doctor) mcpSignInFile(k Kind) string {
	switch k {
	case KindGrok:
		return d.Cfg.Grok("mcp_credentials.json")
	case KindAgy:
		return d.Cfg.Gemini("antigravity", "mcp_oauth_tokens.json")
	}
	return ""
}

const (
	grokSignInHint = "In a Swarm Grok session open /mcps and press i on each."
	agySignInHint  = "Sign in once to each from agy in your own terminal; Swarm agents reuse the token file."
)

// mcpSignIn is one "<Kind> MCP sign-in" row per installed kind that has shared
// remote servers it is not signed in to. A warning, like the plugin rows: the
// server still loads, it just cannot connect until signed in. A remote server
// with a static secret in a header needs no sign-in, a local one never does.
// It reads each sign-in file only to look for the server's name or URL among
// its keys, and shows no content of it.
func (d Doctor) mcpSignIn(ctx context.Context) []Check {
	servers, err := mcpshare.Open(d.Home).List()
	if err != nil {
		return nil
	}
	var remote []mcpshare.Server
	for _, sv := range servers {
		if sv.Enabled && sv.Transport != "stdio" && !hasSecretHeader(sv) {
			remote = append(remote, sv)
		}
	}
	if len(remote) == 0 {
		return nil
	}
	var out []Check
	for _, k := range d.installedKinds(ctx) {
		file := d.mcpSignInFile(k)
		if file == "" {
			continue
		}
		// a missing file is a kind nobody has signed in on: every remote server is missing
		signed := signedInTo(file)
		var missing []string
		for _, sv := range remote {
			if !signed[sv.Name] && !signed[sv.URL] {
				missing = append(missing, sv.Name)
			}
		}
		if len(missing) == 0 {
			continue
		}
		hint := grokSignInHint
		if k == KindAgy {
			hint = agySignInHint
		}
		out = append(out, Check{k.Display() + " MCP sign-in", true,
			"Warning: not signed in to " + strings.Join(missing, ", ") + ". " + hint})
	}
	return out
}

// signedInTo is the set of server names and URLs a sign-in file holds a login
// for: its top-level keys, and a "url" or "server_url" string inside a key's
// object. A missing or unparseable file holds none. Matching whole keys, not
// text, keeps a short server name from matching unrelated JSON.
func signedInTo(file string) map[string]bool {
	set := map[string]bool{}
	raw, err := os.ReadFile(file)
	if err != nil {
		return set
	}
	var doc map[string]any
	if json.Unmarshal(raw, &doc) != nil {
		return set
	}
	for k, v := range doc {
		set[k] = true
		if obj, ok := v.(map[string]any); ok {
			for _, f := range []string{"url", "server_url"} {
				if u, ok := obj[f].(string); ok {
					set[u] = true
				}
			}
		}
	}
	return set
}

// hasSecretHeader is true when a header holds a stored secret (mcpshare moved
// it to secrets.json), i.e. the server authenticates with a static token.
func hasSecretHeader(sv mcpshare.Server) bool {
	for _, v := range sv.Headers {
		if strings.Contains(v, "${secret:") {
			return true
		}
	}
	return false
}
