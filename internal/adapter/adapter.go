// Package adapter turns a Swarm session into one agent CLI invocation and back
// (spec §6.3, §11). Every command line here was validated in Phase 0; never
// invent a flag the probes did not run.
package adapter

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"

	"github.com/AlexanderTar/swarmrun/internal/catalog"
	"github.com/AlexanderTar/swarmrun/internal/execx"
	"github.com/AlexanderTar/swarmrun/internal/install"
	"github.com/AlexanderTar/swarmrun/internal/kinds"
	"github.com/AlexanderTar/swarmrun/internal/mcpshare"
)

// Spec is what a caller assembles to launch or resume one agent session.
type Spec struct {
	AgentName, AgentID, SessionID, Token, DaemonURL string
	Model, Effort, Cwd                              string
	Role                                            string // agent role (e.g. "orchestrator"); lets adapters gate launch behaviour
	ProviderSessionID                               string
	Kickoff                                         string
	SettingsDir                                     string // per-launch JSON files: <home>/run/launch/<session id>
	Bin                                             string // absolute path to the swarm binary
	TokenFile                                       string // <home>/run/tokens/<session id>, minted by startSession
	PluginDirs                                      []string
	AdvisorModel                                    string
	Instructions                                    string
	Env                                             map[string]string
	LowTokenCap                                     int // native context cap in tokens for a low-token orchestrator; 0 = none
}

// Launch is what the caller feeds to the spawner.
type Launch struct {
	Argv   []string
	Env    map[string]string
	PreRun [][]string
}

// Dialog is a startup prompt the adapter must answer (§11.5).
type Dialog struct {
	Match   *regexp.Regexp
	Keys    []string
	Fail    bool
	Require *regexp.Regexp
	// Exclude, if non-nil and matching the capture, makes Match not count.
	Exclude *regexp.Regexp
	Title   string
}

// PromptMatcher describes an interactive CLI prompt to be detected in live sessions.
type PromptMatcher struct {
	Match  *regexp.Regexp
	Title  string
	Action string // e.g. "Enter", "Down+Enter", "y"
	// Require, if non-nil, must also match the capture before the keys are pressed.
	Require *regexp.Regexp
	// Exclude, if non-nil and matching the capture, makes Match not count.
	Exclude *regexp.Regexp
}

// HookDecision is what the daemon's hook handler decided; HookOutput renders it
// into the agent's own hook JSON shape.
type HookDecision struct {
	Context string
	Block   bool
	Reason  string
	// UpdatedInput, when set on a PreToolUse decision, is the full rewritten
	// tool_input; Claude renders it as permissionDecision "ask" (never "allow",
	// which would skip the dialog). Other adapters ignore it.
	UpdatedInput json.RawMessage
	// SessionTitle, set on SessionStart and UserPromptSubmit, renames the
	// agent's session (claude hookSpecificOutput.sessionTitle; idempotent).
	// Other adapters ignore it.
	SessionTitle string
}

// HookInput is what ParseHook extracts from an agent's hook stdin.
type HookInput struct {
	ProviderSessionID string
	// AgentID is set only when the hook fired inside a Claude subagent or
	// fork; the main agent's hooks carry none.
	AgentID        string
	Event          string
	ToolName       string
	Command        string
	IsSwarmTool    bool
	Source         string
	TranscriptPath string
	Cwd            string
	RawToolInput   []byte
	ToolResponse   []byte
	Prompt         string // UserPromptSubmit text; empty for adapters that don't send it
	// Model is the live model id the agent's hook reported (raw: may be a
	// launch slug, alias or dated id); Effort is set only where the hook
	// carries it separately. Both empty when the hook says nothing.
	Model  string
	Effort string
	// LastAssistantMessage is the Stop hook's final reply text (Claude, grok); empty when not sent.
	LastAssistantMessage string
	// Reason, StopHookActive and NotificationType are grok's: why a Stop or
	// SessionEnd fired ("end_turn", "shutdown", "user_interrupt"), whether this
	// Stop follows a hook block, and a Notification's kind. Empty/false elsewhere.
	Reason           string
	StopHookActive   bool
	NotificationType string
	// Error, ErrorDetails and Message are grok's failure text: a StopFailure's
	// error class ("rate_limit") with its details, and a Notification's message.
	Error, ErrorDetails, Message string
	// ContextTokens/ContextWindow are an exact context reading a hook carried
	// (cursor preCompact only); zero when absent.
	ContextTokens, ContextWindow int
}

// WakeTarget is what Wake needs to deliver a native or pasted notice.
// Model is the resolved launch id (via Store.resolveLaunchModel), for
// adapters whose native wake needs --model repeated on every turn (agy;
// see docs/specs/2026-09-26-agy-launch-model.md); it is empty and ignored
// for adapters that don't need it.
type WakeTarget struct {
	SessionID, AgentID, ProviderSessionID, TmuxName, Notice, Model string
}

// Deps are the seams every adapter is built from; nothing here touches the
// network, the keychain or a real process without going through Run/Start.
type Deps struct {
	Home, UserHome, Bin string
	Run                 execx.Runner
	RunEnv              execx.RunnerEnv
	Start               execx.Starter
	StartEnv            execx.StarterEnv
	Now                 func() time.Time
	Log                 func(format string, args ...any)
	PublishWake         func(ctx context.Context, sessionID, notice string) (bool, error)
}

// Adapter is the per-agent-kind seam between the daemon and one CLI.
type Adapter interface {
	Kind() kinds.AgentKind
	Installed(ctx context.Context) (version string, ok bool)
	AuthOK(ctx context.Context) error
	Models(ctx context.Context) ([]catalog.CatalogModel, error)
	SuperpowersInstalled() bool
	Launch(s Spec) (Launch, error)
	Resume(s Spec) (Launch, error)
	// HasConversation reports whether the provider kept a conversation for
	// the id that Resume could reattach to. A session cut off before its
	// first turn has an id but no conversation; resuming it must start
	// fresh. Kinds that cannot tell return true.
	HasConversation(cwd, providerSessionID string) bool
	ProcessNames() []*regexp.Regexp
	IdlePrompt() *regexp.Regexp
	Busy() *regexp.Regexp
	StartupDialogs() []Dialog
	PromptPatterns() []PromptMatcher
	InterruptKeys() []string
	Wake(ctx context.Context, sess WakeTarget) (delivered bool, err error)
	HookOutput(event string, d HookDecision) ([]byte, error)
	ParseHook(event string, stdin []byte) (HookInput, error)
	Idle(capture string) bool
	// TrustFolder is gone (Task 13, dialog-needs-you spec D1-D7): trust is
	// per-session, so each kind's own Launch/Resume does it instead of a
	// standalone call with no session in scope.
	ForgetFolder(ctx context.Context, path string) error
	// DiscoverSession lets a kind with no hook surface recover its own
	// provider session id after launch, given the live pane's OS pid and the
	// session's workspace root. Kinds with a working hook path (claude,
	// codex, cursor, agy) return "", false unconditionally -- they already
	// get this from ParseHook.
	DiscoverSession(ctx context.Context, pid int, workspaceRoot string) (providerSessionID string, ok bool)
}

// ModelObserver is an optional Adapter capability: kinds whose in-session
// /model or /effort change only shows up in a file (transcripts, muse
// session.jsonl) report the current pair from the file tail. ok is false when
// nothing usable was found; callers then leave the recorded model alone.
type ModelObserver interface {
	ObserveModel(transcriptPath, providerSessionID string) (model, effort string, ok bool)
}

// SessionRenamer is an optional Adapter capability: kinds with no launch flag
// or hook field for the session title expose the slash command that sets it,
// pasted into the idle pane. Claude does not implement it (hook sessionTitle).
type SessionRenamer interface {
	RenameCommand(name string) (line string, ok bool)
}

// UsageLimiter is an optional Adapter capability: a kind whose pane shows a
// hard "usage limit reached" line says so here. line is that line; resetsAt is
// the reset it names (zero when the line names none or it does not parse).
// The runtime ends a session that shows it before its first checkpoint and
// marks the kind exhausted until resetsAt. A kind with no known line leaves it
// out. Grok's usage-limit card stays a Needs-you row that marks grok exhausted
// (Grok.ObserveCapture); Codex's rate-limit picker is a model-switch offer, not
// a stop.
type UsageLimiter interface {
	UsageLimit(capture string, now time.Time) (line string, resetsAt time.Time, ok bool)
}

// UsageLimitCurrenter is an optional UsageLimiter capability: the limit line
// is the pane's current state, not words somewhere in its scrollback. The pane
// is idle and the line is the last output above the prompt, with nothing
// printed after it. The runtime ends a session that already has checkpoints
// only on this stricter test (BUG-173), since such an agent may merely quote
// the line in tool output, a diff or a code block.
type UsageLimitCurrenter interface {
	UsageLimitCurrent(capture string, now time.Time) (line string, resetsAt time.Time, ok bool)
}

// StartupStaller is an optional Adapter capability: a kind whose launch can sit
// on an unchanged pane longer than the runtime's default startup stall limit
// (30 s) says how long a quiet pane is still a normal start. Grok needs it: its
// leader handshake and first session start both wait on macOS FSEvents, which
// can take minutes on a loaded machine (TASK-1438).
type StartupStaller interface {
	StartupStallTimeout() time.Duration
}

// BackgroundWaker is an optional Adapter capability for kinds whose harness
// re-invokes an idle agent when its background command exits (BUG-172). Only
// kinds with a proven-live idle wake implement it: claude and muse (probed
// 2026-11-10) and grok (probed 2026-11-10, second probe); research
// BUG-172/background-wake.md. Codex, cursor and agy have no proven wake.
// Those kinds leave this out entirely and keep the stall alert.
type BackgroundWaker interface {
	// BackgroundRunning matches an idle pane whose background command is
	// still running. Nil means the kind reports no signal.
	BackgroundRunning() *regexp.Regexp
	// WakesOnBackgroundExit reports whether the harness wakes an idle agent
	// when the background command exits. Only proven-live kinds say true.
	WakesOnBackgroundExit() bool
}

// base carries what every adapter needs and supplies the shared Idle rule.
type base struct {
	d    Deps
	kind kinds.AgentKind
}

func (b base) Kind() kinds.AgentKind { return b.kind }

// ansiEscape strips terminal escape sequences before a Busy regex sees the
// capture. Live incident (2026-09-19): the spinner line renders with a
// leading SGR color escape (e.g. "\x1b[38;5;174m·..."), so a plain Busy
// pattern anchored at line-start never matched it and a genuinely busy
// session got reported idle/waiting. IdlePrompt is deliberately NOT run
// through this: it relies on the raw, unstripped capture to tell an empty
// prompt's dim placeholder text (wrapped in its own escape codes) apart from
// a real human draft (plain, unescaped) -- stripping first would erase that
// distinction.
// The char class includes '?' for CSI private-mode sequences (e.g.
// "\x1b[?25l" to hide the cursor, "\x1b[?1049h" for the alt screen) --
// common in real tmux captures and missed by earlier versions of this regex
// (agent-hover-preview implementation, 2026-09-20: caught by a test feeding
// a raw capture containing "\x1b[?25l", which leaked through unstripped).
var ansiEscape = regexp.MustCompile("\x1b\\[[0-9;?]*[A-Za-z]")

// StripANSI removes terminal escape sequences from a tmux capture.
func StripANSI(s string) string { return ansiEscape.ReplaceAllString(s, "") }

// idle is §11.3: the idle prompt matches and no line matches Busy. RE2 has no
// lookahead, so the two checks are separate.
func idle(a Adapter, capture string) bool {
	if !a.IdlePrompt().MatchString(capture) {
		return false
	}
	if bz := a.Busy(); bz != nil && bz.MatchString(StripANSI(capture)) {
		return false
	}
	return true
}

func (b base) ForgetFolder(context.Context, string) error { return nil }

func (b base) HasConversation(string, string) bool { return true }

// errNotImplemented is what Models returns from every real adapter: P1's
// internal/catalog already owns model fetching, and duplicating it here would be
// two implementations of one thing. Models stays on the interface because the
// catalog's per-kind fetcher selection reads it; see the note in the Type ledger.
var errNotImplemented = errors.New("not implemented")

// newUUIDv4 is a v4 UUID for `claude --session-id`. Task 6 is the only caller
// today; it lives here (R1) because no task after this one may edit adapter.go.
func newUUIDv4() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err) // crypto/rand cannot fail on darwin; a silent bad id would be worse
	}
	b[6] = (b[6] & 0x0f) | 0x40 // version 4
	b[8] = (b[8] & 0x3f) | 0x80 // variant 10
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// writeFileAtomic is install.WriteFileAtomic (temp file in the same folder,
// fsync, rename; keeps an existing target's mode). Tasks 7, 8 and 9 rewrite
// the agents' own config files with it; a half-written TOML or JSON would
// make an agent unstartable. Review round 3, item 2: one implementation,
// shared with every ~/.claude.json writer.
func writeFileAtomic(path string, data []byte, mode os.FileMode) error {
	return install.WriteFileAtomic(path, data, mode)
}

// writeSecretFile is writeFileAtomic for launch files that carry (or will
// carry) a shared MCP server's secrets: it forces 0600 even when the file
// already exists at another mode, which writeFileAtomic would keep.
func writeSecretFile(path string, data []byte) error {
	return mcpshare.WriteSecretFile(path, data)
}

// sharedServers is the user's enabled shared MCP servers in kind's native
// schema, secrets resolved (mcpshare.Render). A broken entry or an unreadable
// store is logged (server names only, never a value) and skipped: shared
// servers never stop an agent from launching. Append the swarm entry last, and
// write the result only with writeSecretFile.
func (d Deps) sharedServers(kind kinds.AgentKind) mcpshare.Servers {
	servers, err := mcpshare.Open(d.Home).Render(kind)
	if err != nil {
		d.Log("%s: shared MCP servers: %v", kind, err)
	}
	return servers
}

// writeTOMLMCP makes the [mcp_servers] tables of the TOML file at cfg (codex's
// config.toml, grok's per-launch project config) exactly the shared servers,
// so a server removed since the last launch does not linger, and keeps every
// other key. It writes 0600, even over a 0644 copy, and does nothing when
// there is nothing to add and nothing to drop.
func writeTOMLMCP(cfg string, servers mcpshare.Servers) error {
	raw, err := os.ReadFile(cfg)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	var doc map[string]any
	if len(raw) > 0 {
		if err := toml.Unmarshal(raw, &doc); err != nil {
			return fmt.Errorf("%s does not parse: %w", filepath.Base(cfg), err)
		}
	}
	if doc == nil {
		doc = map[string]any{}
	}
	if _, had := doc["mcp_servers"]; !had && len(servers) == 0 {
		return nil
	}
	if len(servers) == 0 {
		delete(doc, "mcp_servers")
	} else {
		doc["mcp_servers"] = servers.Map()
	}
	out, err := toml.Marshal(doc)
	if err != nil {
		return err
	}
	return writeSecretFile(cfg, out)
}

// registry is filled by each adapter's own file through register() in an init
// function. It exists so each adapter task adds exactly one file and never edits
// this one. Two implementers staging explicit paths into one shared file is how
// work gets lost, and --amend is forbidden in a shared worktree.
var registry = map[kinds.AgentKind]func(Deps) Adapter{}

func register(k kinds.AgentKind, make func(Deps) Adapter) { registry[k] = make }

func init() { register(kinds.Fake, func(d Deps) Adapter { return NewFake(d) }) }

func New(kind kinds.AgentKind, d Deps) (Adapter, error) {
	make, ok := registry[kind]
	if !ok {
		return nil, fmt.Errorf("unsupported agent kind %q", kind)
	}
	return make(d), nil
}

// All returns every registered adapter. Until Tasks 6-9 land it holds only the
// fake one, which is what Task 3's test asserts; Task 9 tightens it to all five.
func All(d Deps) map[kinds.AgentKind]Adapter {
	out := make(map[kinds.AgentKind]Adapter, len(registry))
	for k, make := range registry {
		out[k] = make(d)
	}
	return out
}

// launchDir is the per-launch settings folder: <home>/run/launch/<session id>.
// It is created 0700 and holds the JSON files claude and codex read.
func (d Deps) launchDir(sessionID string) string {
	return filepath.Join(d.Home, "run", "launch", sessionID)
}

// writeLaunchFile writes one per-launch config file (0600) and returns its path.
func (d Deps) writeLaunchFile(sessionID, name string, body []byte) (string, error) {
	dir := d.launchDir(sessionID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	p := filepath.Join(dir, name)
	return p, writeSecretFile(p, body)
}

var nonAlnum = regexp.MustCompile(`[^A-Za-z0-9]`)

// EncodeCwd turns a workspace path into the directory-name encoding an
// agent's own transcript store uses: every "/" becomes "-" (claude's caller
// then maps every other non-alphanumeric char to "-" too). trimLeading
// drops the resulting leading dash (cursor's convention); claude keeps it.
// The path is resolved through EvalSymlinks first ("realpath"); a cwd that
// no longer exists (or never did, e.g. in a test) falls back to the path as
// given rather than erroring the whole lookup.
func EncodeCwd(cwd string, trimLeading bool) string {
	real, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		real = cwd
	}
	enc := strings.ReplaceAll(real, "/", "-")
	if trimLeading {
		enc = strings.TrimPrefix(enc, "-")
	}
	return enc
}

// ClaudeTranscriptPath is where Claude Code keeps the conversation of
// providerSessionID for a session started in cwd. Claude maps every
// non-alphanumeric char of the cwd to "-", not just "/".
func ClaudeTranscriptPath(userHome, cwd, providerSessionID string) string {
	enc := nonAlnum.ReplaceAllString(EncodeCwd(cwd, false), "-")
	return filepath.Join(userHome, ".claude", "projects", enc, providerSessionID+".jsonl")
}
