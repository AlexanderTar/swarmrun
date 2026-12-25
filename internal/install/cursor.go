package install

import (
	"context"
	"encoding/json"
	"os"
	"strings"

	"github.com/AlexanderTar/swarmrun/internal/execx"
)

// cursorEvents is §11.1's list. Cursor's event names are lowerCamelCase, unlike
// codex's and agy's, and it runs hooks through /bin/zsh, so a command is a string.
var cursorEvents = []string{"sessionStart", "beforeSubmitPrompt", "preToolUse", "postToolUse", "preCompact", "stop"}

// isInstalledCursorMCP reports whether entry is the "swarm" server an earlier
// install wrote into ~/.cursor/mcp.json (stdio `<bin> mcp`, kind cursor). Cursor
// launches now carry swarm in their own isolated mcp.json, so install removes
// that entry and nothing else: not another server, nor a "swarm" the user
// configured differently. The binary path is not compared: an old install may
// have used another one.
func isInstalledCursorMCP(entry any) bool {
	sw, _ := entry.(map[string]any)
	args, _ := sw["args"].([]any)
	env, _ := sw["env"].(map[string]any)
	return len(args) == 1 && args[0] == "mcp" && env["SWARM_AGENT_KIND"] == "cursor"
}

// CursorHooks is the whole ~/.cursor/hooks.json swarm produces, for tests and doctor.
func CursorHooks(c Config) []byte {
	hooks := map[string]any{}
	for _, ev := range cursorEvents {
		hooks[ev] = []any{map[string]any{"command": c.Bin + " hook cursor " + ev}}
	}
	body, err := json.MarshalIndent(map[string]any{"version": 1, "hooks": hooks}, "", "  ")
	if err != nil {
		panic(err)
	}
	return append(body, '\n')
}

func WriteCursor(c Config) ([]string, error) {
	var changed []string

	mcpPath := c.Cursor("mcp.json")
	wrote, err := EditJSON(mcpPath, false, func(m map[string]any) error {
		if servers, _ := m["mcpServers"].(map[string]any); isInstalledCursorMCP(servers["swarm"]) {
			delete(servers, "swarm")
		}
		return nil
	})
	if err != nil {
		return changed, err
	}
	if wrote {
		changed = append(changed, mcpPath)
	}

	hooksPath := c.Cursor("hooks.json")
	wrote, err = EditJSON(hooksPath, true, func(m map[string]any) error {
		m["version"] = float64(1)
		hooks, _ := m["hooks"].(map[string]any)
		if hooks == nil {
			hooks = map[string]any{}
			m["hooks"] = hooks
		}
		for _, ev := range cursorEvents {
			var kept []any
			if list, ok := hooks[ev].([]any); ok {
				for _, entry := range list {
					obj, _ := entry.(map[string]any)
					cmd, _ := obj["command"].(string)
					if !isSwarmHookCommand(cmd) {
						kept = append(kept, entry)
					}
				}
			}
			hooks[ev] = append(kept, map[string]any{"command": c.Bin + " hook cursor " + ev})
		}
		return nil
	})
	if err != nil {
		return changed, err
	}
	if wrote {
		changed = append(changed, hooksPath)
	}

	// L23: cursor co-authors by default, and only the global file accepts the key.
	cliPath := c.Cursor("cli-config.json")
	wrote, err = EditJSON(cliPath, true, func(m map[string]any) error {
		attr, _ := m["attribution"].(map[string]any)
		if attr == nil {
			attr = map[string]any{}
			m["attribution"] = attr
		}
		attr["attributeCommitsToAgent"] = false
		attr["attributePRsToAgent"] = false
		return nil
	})
	if err != nil {
		return changed, err
	}
	if wrote {
		changed = append(changed, cliPath)
	}

	skills, _, err := WriteSkills(c, KindCursor)
	return append(changed, skills...), err
}

// RemoveLegacyCursor removes v1's mcp.json entry, its hooks and the v1 local-plugin
// link. It leaves every other local plugin alone (§12.4: uninstall keeps plugins).
func RemoveLegacyCursor(c Config) ([]string, error) {
	var changed []string

	mcpPath := c.Cursor("mcp.json")
	wrote, err := EditJSON(mcpPath, false, dropLegacyMCPServer(c.Bin))
	if err != nil {
		return changed, err
	}
	if wrote {
		changed = append(changed, mcpPath)
	}

	hooksPath := c.Cursor("hooks.json")
	wrote, err = EditJSON(hooksPath, false, func(m map[string]any) error {
		hooks, _ := m["hooks"].(map[string]any)
		if hooks == nil {
			return nil
		}
		for ev, v := range hooks {
			list, ok := v.([]any)
			if !ok {
				continue
			}
			var kept []any
			for _, entry := range list {
				obj, _ := entry.(map[string]any)
				cmd, _ := obj["command"].(string)
				if !isLegacyHookCommand(c.Bin)(cmd) {
					kept = append(kept, entry)
				}
			}
			if len(kept) == 0 {
				delete(hooks, ev)
				continue
			}
			hooks[ev] = kept
		}
		return nil
	})
	if err != nil {
		return changed, err
	}
	if wrote {
		changed = append(changed, hooksPath)
	}

	link := c.Cursor("plugins", "local", "swarm")
	removed, realDir, err := RemoveLink(link)
	if err != nil {
		return changed, err
	}
	if removed {
		changed = append(changed, link)
	} else if realDir {
		// A real v1 folder (not what this machine has, but possible elsewhere):
		// cursor has no uninstall command, so the folder is removed directly.
		if err := os.RemoveAll(link); err != nil {
			return changed, err
		}
		changed = append(changed, link)
	}
	return changed, nil
}

func CheckCursor(ctx context.Context, c Config, run execx.Runner) []Check {
	return []Check{cursorHookCheck(c), cursorAttributionCheck(c), CheckSkills(c, KindCursor)}
}

func cursorHookCheck(c Config) Check {
	p := c.Cursor("hooks.json")
	body, err := os.ReadFile(p)
	if err != nil {
		return Check{"Cursor hooks", false, "Not installed. Run swarm install."}
	}
	var f struct {
		Hooks map[string][]struct {
			Command string `json:"command"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal(body, &f); err != nil {
		return Check{"Cursor hooks", false, "Invalid " + p + ". Run swarm install."}
	}
	var missing []string
	for _, ev := range cursorEvents {
		found := false
		for _, h := range f.Hooks[ev] {
			found = found || h.Command == c.Bin+" hook cursor "+ev
		}
		if !found {
			missing = append(missing, ev)
		}
	}
	if len(missing) > 0 {
		return Check{"Cursor hooks", false, "Missing or stale: " + strings.Join(missing, ", ") + ". Run swarm install."}
	}
	if _, err := os.Stat(c.Bin); err != nil {
		return Check{"Cursor hooks", false, "The hook binary is missing: " + c.Bin + ". Run make install."}
	}
	return Check{"Cursor hooks", true, p}
}

// cursorAttributionCheck is L23's "swarm doctor checks it" and the precondition for
// §23.4 item 8.
func cursorAttributionCheck(c Config) Check {
	p := c.Cursor("cli-config.json")
	body, err := os.ReadFile(p)
	if err != nil {
		return Check{"Cursor attribution", false, "Not set. Run swarm install."}
	}
	var f struct {
		Attribution struct {
			Commits *bool `json:"attributeCommitsToAgent"`
			PRs     *bool `json:"attributePRsToAgent"`
		} `json:"attribution"`
	}
	if err := json.Unmarshal(body, &f); err != nil {
		return Check{"Cursor attribution", false, "Invalid " + p + ". Run swarm install."}
	}
	on := func(b *bool) bool { return b == nil || *b }
	if on(f.Attribution.Commits) || on(f.Attribution.PRs) {
		return Check{"Cursor attribution", false,
			"Cursor still attributes commits or PRs to the agent in " + p + ". Run swarm install."}
	}
	return Check{"Cursor attribution", true, "Cursor adds no agent attribution."}
}
