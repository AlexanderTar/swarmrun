package adapter

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/AlexanderTar/swarmrun/internal/catalog"
	"github.com/AlexanderTar/swarmrun/internal/kinds"
	"github.com/AlexanderTar/swarmrun/internal/mcpshare"
)

type Cursor struct{ base }

func newCursor(d Deps) *Cursor { return &Cursor{base{d: d, kind: kinds.Cursor}} }

func init() { register(kinds.Cursor, func(d Deps) Adapter { return newCursor(d) }) }

// PreRunOutput is the placeholder the spawner replaces with the trimmed stdout of
// the last PreRun command (cursor's create-chat id, §11.1).
const PreRunOutput = "{{prerun}}"

// CursorMCPEnv is the env block of the swarm server in a launch's isolated mcp.json.
// Cursor passes no environment to MCP servers, and an unset variable arrives as
// the literal text ${env:NAME}, which the shim treats as unset (P0-1, L16).
func CursorMCPEnv() map[string]string {
	return map[string]string{
		"SWARM_URL":        "${env:SWARM_URL}",
		"SWARM_SESSION":    "${env:SWARM_SESSION}",
		"SWARM_TOKEN_FILE": "${env:SWARM_TOKEN_FILE}",
		"SWARM_AGENT_KIND": "cursor",
	}
}

// argv is every flag Launch and Resume pass to `cursor-agent`, one line each:
//
//   - --resume <chat>: the chat id PreRun's create-chat produced (Launch), or
//     the provider session id to reattach to (Resume).
//   - --yolo: Swarm supervises tool use itself (hooks); cursor's own
//     permission prompts would otherwise block a headless session with
//     nobody in the terminal to answer them.
//   - --trust: skips the "Trust this workspace" dialog (P-U1); cursorTrust
//     below still detects it in case a future version reintroduces it.
//   - --approve-mcps: skips a per-server MCP approval prompt for the swarm
//     server registered in cursor-home/.cursor/mcp.json.
//   - --sandbox disabled: cursor's own sandbox would otherwise restrict
//     tool use on top of --yolo.
//   - --model <model>: the agent's configured model.
//   - --workspace <cwd>: the session's working directory.
//   - --plugin-dir <dir> (repeated): every plugin directory Spec carries.
//   - --disable-auto-update: cursor's updater otherwise rewrites the real
//     ~/.local/bin/cursor-agent links to paths running through the isolated
//     HOME, which break when the launch dir is reclaimed (probe 2026-12-08).
//
// The one env var, HOME=<launch>/cursor-home (setupEnv), is how the MCP
// servers are isolated: cursor reads the user's servers from
// $HOME/.cursor/mcp.json only; CURSOR_DATA_DIR does not move that file.
func (c *Cursor) argv(s Spec, chat string) []string {
	a := []string{"cursor-agent", "--resume", chat, "--yolo", "--trust", "--approve-mcps", "--sandbox", "disabled",
		"--disable-auto-update", "--model", c.modelArg(s), "--workspace", s.Cwd}
	for _, p := range s.PluginDirs {
		a = append(a, "--plugin-dir", p)
	}
	return append(a, s.Kickoff)
}

// cursorHomeDenylist is every real `~` entry setupEnv must NOT link into the
// isolated HOME (muse.go's pattern, one level narrower): .cursor is rebuilt
// below, and .claude / .claude.json would leak Claude Code's hooks and plugin
// MCP servers into Cursor, which imports both (probe SPIKE-102). The other
// agents' personal roots stay out as they do for Muse.
var cursorHomeDenylist = map[string]bool{
	".claude": true, ".claude.json": true, ".codex": true, ".cursor": true,
	".agents": true, ".gemini": true,
}

// cursorOwnEntries are the ~/.cursor entries each launch gets its own of:
// per-launch state, plus the two files setupEnv writes or copies itself.
var cursorOwnEntries = map[string]bool{
	"chats": true, "projects": true, "statsig-cache.json": true,
	"agent-cli-state.json": true, "mcp.json": true, "cli-config.json": true,
}

// setupEnv builds the isolated HOME <launch>/cursor-home (probe layout, SPIKE-102):
// every real `~` entry except cursorHomeDenylist is linked (Library stays, so
// sign-in through Library/Keychains works), the swarm home gets only its shared
// folders, and .cursor is a real dir holding a private mcp.json (shared
// servers, swarm last), a copy of cli-config.json (cursor rewrites it with
// tmp+rename, so a link would not hold; the copy keeps install's attribution
// keys) and links to everything else real, hooks.json and plugins and skills
// included: without the linked hooks.json Swarm's guards would not fire. The
// user's own servers in the real mcp.json never load. When instructions are
// set it also writes a workspace AGENTS.md.
func (c *Cursor) setupEnv(s Spec) (map[string]string, error) {
	home := filepath.Join(c.d.launchDir(s.SessionID), "cursor-home")
	cursorDir := filepath.Join(home, ".cursor")
	if err := os.MkdirAll(cursorDir, 0o700); err != nil {
		return nil, err
	}
	// The swarm home is excluded by absolute path, as in muse.go: linking it
	// would cycle through this launch dir.
	swarmHome := filepath.Clean(c.d.Home)
	if entries, err := os.ReadDir(c.d.UserHome); err == nil {
		for _, e := range entries {
			src := filepath.Join(c.d.UserHome, e.Name())
			if cursorHomeDenylist[e.Name()] || src == swarmHome {
				continue
			}
			if err := symlinkIfExists(src, filepath.Join(home, e.Name())); err != nil {
				return nil, err
			}
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	if err := linkSwarmShared(home, c.d.UserHome, c.d.Home, c.d.Log); err != nil {
		return nil, err
	}

	realCursor := filepath.Join(c.d.UserHome, ".cursor")
	if entries, err := os.ReadDir(realCursor); err == nil {
		for _, e := range entries {
			if cursorOwnEntries[e.Name()] || strings.Contains(e.Name(), ".tmp") {
				continue
			}
			if err := symlinkIfExists(filepath.Join(realCursor, e.Name()),
				filepath.Join(cursorDir, e.Name())); err != nil {
				return nil, err
			}
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	if cfg, err := os.ReadFile(filepath.Join(realCursor, "cli-config.json")); err == nil {
		if err := writeFileAtomic(filepath.Join(cursorDir, "cli-config.json"), cfg, 0o600); err != nil {
			return nil, err
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	}

	servers := append(c.d.sharedServers(kinds.Cursor), mcpshare.Entry{Name: "swarm",
		Config: map[string]any{"command": s.Bin, "args": []string{"mcp"}, "env": CursorMCPEnv()}})
	mcpCfg, err := json.Marshal(map[string]any{"mcpServers": servers})
	if err != nil {
		return nil, err
	}
	if err := writeSecretFile(filepath.Join(cursorDir, "mcp.json"), mcpCfg); err != nil {
		return nil, err
	}
	if s.Instructions != "" && s.Cwd != "" {
		if err := os.MkdirAll(s.Cwd, 0o755); err != nil {
			return nil, err
		}
		if err := writeFileAtomic(filepath.Join(s.Cwd, "AGENTS.md"),
			[]byte(s.Instructions), 0o644); err != nil {
			return nil, err
		}
	}
	return map[string]string{"HOME": home}, nil
}

func (c *Cursor) Launch(s Spec) (Launch, error) {
	env, err := c.setupEnv(s)
	if err != nil {
		return Launch{}, err
	}
	return Launch{Argv: c.argv(s, PreRunOutput), Env: env,
		PreRun: [][]string{{"cursor-agent", "create-chat"}}}, nil
}

func (c *Cursor) Resume(s Spec) (Launch, error) {
	env, err := c.setupEnv(s)
	if err != nil {
		return Launch{}, err
	}
	return Launch{Argv: c.argv(s, s.ProviderSessionID), Env: env}, nil
}

var (
	cursorProcess = []*regexp.Regexp{regexp.MustCompile(`^node$`)}
	// P0-4: "→ " followed by nothing or an entirely dim placeholder, and no
	// "ctrl+c to stop" on that line.
	cursorIdle = regexp.MustCompile("(?m)^(?:\u001b\\[[0-9;]*m|\\s)*\u2192\\s*(?:(?:\u001b\\[[0-9;]*m)*(?:Add a follow-up|[^\u001b\n]*\u001b\\[(?:0;)?2m[^\n]*))?(?:\u001b\\[[0-9;]*m|\\s)*$")
	cursorBusy = regexp.MustCompile(`ctrl\+c to stop`)
	// cursorQueued is the follow-ups box hint (probe 2026-10-29): a line pasted or
	// queued while no turn runs can sit there and never start.
	cursorQueued = regexp.MustCompile(`enter steer\s*·[^\n]*esc cancel`)
	// cursorQueuedEdit is the box hint when the cancelled prompt was left in the
	// composer (probe 2026-10-29): not idle either, but Enter would replay that prompt.
	cursorQueuedEdit = regexp.MustCompile(`↑ to edit`)
	// cursorEmptyComposer is the composer's placeholder: only then is Enter safe.
	cursorEmptyComposer = regexp.MustCompile(`(?m)^\s*→ Add a follow-up`)
)

func (c *Cursor) ProcessNames() []*regexp.Regexp { return cursorProcess }
func (c *Cursor) IdlePrompt() *regexp.Regexp     { return cursorIdle }
func (c *Cursor) Busy() *regexp.Regexp           { return cursorBusy }

// Idle is false while the follow-ups box holds an item, so a notice never stacks
// on a stranded one; the "Stranded follow-up" prompt pattern submits the one it can.
func (c *Cursor) Idle(capture string) bool {
	plain := StripANSI(capture)
	return idle(c, capture) && !cursorQueued.MatchString(plain) && !cursorQueuedEdit.MatchString(plain)
}

var (
	cursorAllowDeny = regexp.MustCompile(`(?i)allow\s*/\s*deny`)
	cursorContinue  = regexp.MustCompile(`(?i)do you want to continue\?`)
	// cursorTrust/cursorTrustQuit are D7 (dialog-needs-you spec): --trust
	// already avoids this dialog (P-U1); these are detect-only, so a
	// regression in the flag -- or a future version's new wording -- still
	// surfaces as a Needs-you row instead of stalling the pane silently.
	cursorTrust     = regexp.MustCompile(`Trust this workspace`)
	cursorTrustQuit = regexp.MustCompile(`\[q\] Quit`)
)

func (c *Cursor) StartupDialogs() []Dialog { // --yolo --trust --approve-mcps
	return []Dialog{{Match: cursorTrust, Require: cursorTrustQuit, Title: "Trust this workspace"}}
}
func (c *Cursor) PromptPatterns() []PromptMatcher {
	return []PromptMatcher{
		{Match: cursorAllowDeny, Title: "Permission prompt (Allow/Deny)", Action: "Enter"},
		{Match: cursorContinue, Title: "Continue confirmation", Action: "y"},
		// Behind a running turn the queued item runs by itself; with no busy footer it
		// is stranded (server error, probe 2026-10-29). One plain Enter with the
		// composer empty submits it; Up+Enter never does (Up opens the line for
		// editing, Enter only closes the edit). The "↑ to edit" variant holds the
		// cancelled prompt in the composer, where Enter would replay it: no keys.
		{Match: cursorQueued, Require: cursorEmptyComposer, Exclude: cursorBusy, Title: "Stranded follow-up", Action: "Enter"},
		{Match: cursorTrust, Require: cursorTrustQuit, Title: "Trust this workspace"},
	}
}
func (c *Cursor) InterruptKeys() []string { return []string{"C-c"} }

func (c *Cursor) HookOutput(event string, d HookDecision) ([]byte, error) {
	if d.Block {
		if event == "stop" {
			return json.Marshal(map[string]string{"followup_message": d.Reason})
		}
		return json.Marshal(map[string]string{"permission": "deny",
			"user_message": d.Reason, "agent_message": d.Reason})
	}
	if d.Context == "" {
		return nil, nil
	}
	return json.Marshal(map[string]string{"additional_context": d.Context})
}

func (c *Cursor) ParseHook(event string, stdin []byte) (HookInput, error) {
	var raw struct {
		ConversationID string          `json:"conversation_id"`
		TranscriptPath *string         `json:"transcript_path"`
		ToolName       string          `json:"tool_name"`
		ToolInput      json.RawMessage `json:"tool_input"`
		ToolResponse   json.RawMessage `json:"tool_response"`
		Prompt         string          `json:"prompt"`
		Model          string          `json:"model"`
		ContextTokens  int             `json:"context_tokens"`      // preCompact only
		ContextWindow  int             `json:"context_window_size"` // preCompact only
	}
	if len(stdin) > 0 {
		if err := json.Unmarshal(stdin, &raw); err != nil {
			return HookInput{}, err
		}
	}
	var tp string
	if raw.TranscriptPath != nil {
		tp = *raw.TranscriptPath
	}
	var cmd string
	if len(raw.ToolInput) > 0 {
		var inputWithCmd struct {
			Command string `json:"command"`
		}
		_ = json.Unmarshal(raw.ToolInput, &inputWithCmd)
		cmd = inputWithCmd.Command
	}
	return HookInput{
		ProviderSessionID: raw.ConversationID,
		Event:             event,
		ToolName:          raw.ToolName,
		Command:           cmd,
		TranscriptPath:    tp,
		RawToolInput:      raw.ToolInput,
		ToolResponse:      raw.ToolResponse,
		Prompt:            raw.Prompt,
		Model:             raw.Model,
		ContextTokens:     raw.ContextTokens,
		ContextWindow:     raw.ContextWindow,
		IsSwarmTool:       strings.HasPrefix(raw.ToolName, "MCP:swarm_"),
	}, nil
}

func (c *Cursor) Installed(ctx context.Context) (string, bool) {
	out, err := c.d.Run(ctx, "cursor-agent", "--version")
	if err != nil {
		return "", false
	}
	fields := strings.Fields(string(out))
	if len(fields) == 0 {
		return "", false
	}
	return fields[len(fields)-1], true
}

func (c *Cursor) AuthOK(ctx context.Context) error {
	out, err := c.d.Run(ctx, "cursor-agent", "status")
	if err != nil || !strings.Contains(string(out), "Logged in") {
		return fmt.Errorf("Cursor isn't signed in. Run `cursor-agent login` in a terminal.")
	}
	return nil
}

func (c *Cursor) Models(ctx context.Context) ([]catalog.CatalogModel, error) {
	return nil, fmt.Errorf("use catalog.CursorFetcher: %w", errNotImplemented)
}

func (c *Cursor) SuperpowersInstalled() bool {
	m1, _ := filepath.Glob(filepath.Join(c.d.UserHome, ".cursor", "plugins", "cache", "*", "superpowers", "*", "skills", "brainstorming", "SKILL.md"))
	if len(m1) > 0 {
		return true
	}
	if _, err := os.Stat(filepath.Join(c.d.UserHome, ".cursor", "plugins", "local", "superpowers", "skills", "brainstorming", "SKILL.md")); err == nil {
		return true
	}
	return false
}

// Wake is a no-op: cursor has no native wake today, only the tmux paste
// fallback. If one is ever added, it must read sess.Model (resolved via
// Store.resolveLaunchModel, same as agy's Wake) -- cursor's own catalog
// entries are slug-encoded too (docs/specs/2026-09-26-agy-launch-model.md).
func (c *Cursor) Wake(ctx context.Context, sess WakeTarget) (bool, error) {
	return false, nil
}

// DiscoverSession is a no-op: the hook path (ParseHook) already populates
// ProviderSessionID for this kind.
func (c *Cursor) DiscoverSession(context.Context, int, string) (string, bool) { return "", false }

// modelArg is the --model value: a low-token orchestrator's model gets
// "[context=200k]" when ~/.cursor/cli-config.json lists 200k for that model,
// else it is left unchanged (the daemon's backstop still applies).
func (c *Cursor) modelArg(s Spec) string {
	if s.LowTokenCap <= 0 {
		return s.Model
	}
	body, err := os.ReadFile(filepath.Join(c.d.UserHome, ".cursor", "cli-config.json"))
	if err != nil {
		return s.Model
	}
	var cfg struct {
		ModelParameters map[string][]struct {
			ID    string `json:"id"`
			Value string `json:"value"`
		} `json:"modelParameters"`
	}
	if json.Unmarshal(body, &cfg) != nil {
		return s.Model
	}
	for _, p := range cfg.ModelParameters[s.Model] {
		if p.ID == "context" && p.Value == "200k" {
			return s.Model + "[context=200k]"
		}
	}
	return s.Model
}

// RenameCommand implements SessionRenamer.
func (*Cursor) RenameCommand(name string) (string, bool) { return "/rename " + name, true }
