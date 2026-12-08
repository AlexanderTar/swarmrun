package install

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/AlexanderTar/swarmrun/internal/db"
	"github.com/AlexanderTar/swarmrun/internal/desktop"
	"github.com/AlexanderTar/swarmrun/internal/execx"
)

type Check struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail"`
}

type Doctor struct {
	Run             execx.Runner
	Home            string // swarm home
	UserHome        string
	LaunchAgentsDir string
	DaemonURL       string
	OllamaCheck     func(context.Context) error // kb.NewOllama().Check in production
	GhosttyApps     []string
	LookPath        func(string) (string, error)
	HTTP            *http.Client
	Cfg             Config                                           // P5: the per-agent checks derive every path from this (S-5)
	Installed       func(context.Context) []Kind                     // P5: which agents to check; InstalledKinds in production
	ClaudeSessions  ClaudeSessionsFunc                               // D4: the daemon's Claude sessions, for the live-session WARN
	Procs           func(context.Context) ([]Proc, error)            // nil skips the orphan-process row
	Session         func(context.Context, string) (SessionRef, bool) // session id -> agent and state
	Tunnel          func(context.Context) (TunnelInfo, error)        // the daemon's tunnel state; nil skips the row
	LAN             func(context.Context) (LANInfo, error)           // the daemon's LAN state; nil skips the row
	Now             func() time.Time                                 // nil means time.Now
}

// LANInfo is the part of the daemon's LAN status the doctor shows.
type LANInfo struct {
	State     string // disabled | waiting | listening | error
	URL       string
	LastError string
}

// TunnelInfo is the part of the daemon's tunnel status the doctor shows.
type TunnelInfo struct {
	State     string // disabled | connecting | connected | error
	PublicURL string
	LastError string
}

var tmuxVersion = regexp.MustCompile(`tmux (\d+)\.(\d+)`)

// Checks runs every prerequisite check in a fixed order: the base checks first
// (P1's eight, then python3 and graphify — their order is asserted), then the
// per-agent blocks, superpowers, and the one legacy item §11.1 says must fail.
func (d Doctor) Checks(ctx context.Context) []Check {
	out := []Check{d.tmux(ctx), d.terminal(), d.ollama(ctx), d.agents(), d.signing(ctx),
		d.service(), d.daemon(ctx), d.data(), d.python3(), d.graphify(ctx)}
	out = append(out, d.orphans(ctx)...)
	if d.Tunnel != nil {
		out = append(out, d.tunnel(ctx))
	}
	if d.LAN != nil {
		out = append(out, d.lan(ctx))
	}
	for _, k := range d.installedKinds(ctx) {
		switch k {
		case KindClaude:
			out = append(out, CheckClaude(ctx, d.Cfg, d.Run, d.ClaudeSessions)...)
		case KindCodex:
			out = append(out, CheckCodex(ctx, d.Cfg, d.Run)...)
		case KindCursor:
			out = append(out, CheckCursor(ctx, d.Cfg, d.Run)...)
		case KindAgy:
			out = append(out, CheckAgy(ctx, d.Cfg, d.Run)...)
		case KindMuse:
			out = append(out, CheckMuse(ctx, d.Cfg, d.Run)...)
		case KindGrok:
			out = append(out, CheckGrok(ctx, d.Cfg, d.Run)...)
		}
	}
	out = append(out, d.pluginUpdates(ctx)...)
	out = append(out, d.mcpSignIn(ctx)...)
	if row, shown := d.selfUpdate(); shown {
		out = append(out, row)
	}
	return append(out, d.superpowers(ctx)...)
}

func (d Doctor) installedKinds(ctx context.Context) []Kind {
	if d.Installed == nil {
		return nil
	}
	return d.Installed(ctx)
}

// superpowers is §12.4's usability check plus its "both variants" warning (I17).
func (d Doctor) superpowers(ctx context.Context) []Check {
	var out []Check
	for _, k := range d.installedKinds(ctx) {
		name := k.Display() + " superpowers"
		if bothSuperpowersVariants(d.Cfg, k) {
			out = append(out, Check{name, false,
				"Both superpowers and superpowers-dev are installed for " + k.Display() + ". Remove one."})
			continue
		}
		ok, detail := SuperpowersOK(d.Cfg, k)
		out = append(out, Check{name, ok, detail})
		if vc, ok := superpowersVersionCheck(d.Cfg, k); ok {
			out = append(out, vc)
		}
	}
	return out
}

// bothSuperpowersVariants reports whether an agent has superpowers and
// superpowers-dev at the same time (§12.4: they conflict).
func bothSuperpowersVariants(c Config, k Kind) bool {
	var roots []string
	switch k {
	case KindClaude:
		roots = []string{c.Claude("plugins", "cache", "*", "%s", "*")}
	case KindCodex:
		roots = []string{c.Codex("plugins", "cache", "*", "%s", "*")}
	case KindAgy:
		roots = []string{c.Gemini("config", "plugins", "%s")}
	case KindCursor:
		roots = []string{c.Cursor("plugins", "cache", "*", "%s", "*"), c.Cursor("plugins", "local", "%s")}
	case KindMuse:
		roots = []string{c.MuseData("plugins", "cache", "*", "%s", "*")}
	}
	present := func(name string) bool {
		for _, pattern := range roots {
			hits, _ := filepath.Glob(fmt.Sprintf(pattern, name))
			if len(hits) > 0 {
				return true
			}
		}
		return false
	}
	return present("superpowers") && present("superpowers-dev")
}

// LegacyChecks is `swarm doctor --legacy` (§25). Its details are diagnostics, not
// §17 copy.
func (d Doctor) LegacyChecks(ctx context.Context) []Check {
	left := Leftovers(d.Cfg)
	if len(left) == 0 {
		return []Check{{"Swarm 1.x", true, "No Swarm 1.x state left."}}
	}
	var lines []string
	for _, l := range left {
		lines = append(lines, l.What+" at "+l.Path)
	}
	return []Check{{"Swarm 1.x", false, strings.Join(lines, "; ")}}
}

func (d Doctor) tmux(ctx context.Context) Check {
	missing, old := "tmux isn't installed. Install it: brew install tmux", " is too old. Install tmux 3.6 or later: brew install tmux"
	if d.Cfg.Manager == Systemd {
		// Most Linux distributions ship a tmux older than 3.6.
		fix := "brew install tmux (Homebrew on Linux) or build it from source; distribution packages are often older"
		missing, old = "tmux isn't installed. Install tmux 3.6 or later: "+fix, " is too old. Install tmux 3.6 or later: "+fix
	}
	out, err := d.Run(ctx, "tmux", "-V")
	if err != nil {
		return Check{"tmux", false, missing}
	}
	v := strings.TrimSpace(string(out))
	m := tmuxVersion.FindStringSubmatch(v)
	if m == nil {
		return Check{"tmux", false, v + old}
	}
	major, _ := strconv.Atoi(m[1])
	minor, _ := strconv.Atoi(m[2])
	if major < 3 || (major == 3 && minor < 6) {
		return Check{"tmux", false, v + old}
	}
	return Check{"tmux", true, v}
}

// terminal is Ghostty on macOS, where the menu bar opens it; on Linux the
// daemon opens whichever terminal desktop.TerminalArgv finds.
func (d Doctor) terminal() Check {
	if d.Cfg.Manager != Systemd {
		return d.ghostty()
	}
	argv, err := desktop.TerminalArgv(d.LookPath, nil)
	if err != nil {
		return Check{"Terminal", false, err.Error()}
	}
	return Check{"Terminal", true, argv[0]}
}

func (d Doctor) ghostty() Check {
	for _, app := range d.GhosttyApps {
		if _, err := os.Stat(app); err == nil {
			return Check{"Ghostty", true, app}
		}
	}
	return Check{"Ghostty", false, "Ghostty isn't installed. Install it: brew install --cask ghostty"}
}

func (d Doctor) ollama(ctx context.Context) Check {
	if err := d.OllamaCheck(ctx); err != nil {
		return Check{"Ollama", false, err.Error()}
	}
	return Check{"Ollama", true, "The embedding model is ready."}
}

func (d Doctor) agents() Check {
	var found, all []string
	for _, k := range Kinds {
		bin := agentBinaries[k]
		all = append(all, bin)
		if _, err := d.LookPath(bin); err == nil {
			found = append(found, bin)
		}
	}
	if len(found) == 0 {
		return Check{"Agents", false, "Install at least one agent CLI: " +
			strings.Join(all[:len(all)-1], ", ") + " or " + all[len(all)-1] + "."}
	}
	return Check{"Agents", true, strings.Join(found, ", ")}
}

// python3 warns, but never fails doctor (A1): the vendored ui-ux-pro-max
// skill's search script needs it, but plenty of swarm setups work fine
// without ever running it.
func (d Doctor) python3() Check {
	if _, err := d.LookPath("python3"); err != nil {
		return Check{"python3", true, "python3 isn't installed. ui-ux-pro-max's search script needs it: install it if you use that skill."}
	}
	return Check{"python3", true, "python3 is installed."}
}

// graphify gates on the pinned CLI. uv is looked up only when graphify itself
// is missing, too old, or unparseable, to pick the fix text — a correct
// graphify installed some other way (e.g. pipx) passes without uv.
func (d Doctor) graphify(ctx context.Context) Check {
	out, err := d.Run(ctx, "graphify", "--version")
	v := ""
	if err == nil {
		v = strings.TrimSpace(string(out))
		if i := strings.Index(v, "\n"); i >= 0 {
			v = v[:i]
		}
	}
	if v == "" {
		return Check{"graphify", false, d.graphifyMissingDetail()}
	}
	have, parseable := parseDottedVersion(v)
	if !parseable {
		return Check{"graphify", false, d.graphifyTooOldDetail(v)}
	}
	switch c := compareVersions(have, parseMust(GraphifyVersion)); {
	case c == 0:
		return Check{"graphify", true, v}
	case c > 0:
		return Check{"graphify", true, "graphify " + have + " is newer than the tested " + GraphifyVersion + ". Run swarm install to use the tested version."}
	default:
		return Check{"graphify", false, d.graphifyTooOldDetail(v)}
	}
}

// graphifyMissingDetail picks the missing-graphify fix text: the plain install
// hint when uv exists, the brew hint when it does not.
func (d Doctor) graphifyMissingDetail() string {
	if d.LookPath != nil {
		if _, err := d.LookPath("uv"); err == nil {
			return "graphify isn't installed. Install it: swarm install (or uv tool install graphifyy==" + GraphifyVersion + ")."
		}
	}
	return "uv isn't installed. Install it: " + uvInstall(d.Cfg) + ", then run swarm install."
}

// uvInstall is how to get uv: Homebrew on macOS, Astral's installer on Linux,
// where Homebrew is the exception.
func uvInstall(c Config) string {
	if c.Manager == Systemd {
		return "curl -LsSf https://astral.sh/uv/install.sh | sh"
	}
	return "brew install uv"
}

// graphifyTooOldDetail picks the too-old fix text the same way.
func (d Doctor) graphifyTooOldDetail(output string) string {
	if d.LookPath != nil {
		if _, err := d.LookPath("uv"); err == nil {
			return output + " is too old. Install graphify " + GraphifyVersion + ": swarm install."
		}
	}
	return "uv isn't installed. Install it: " + uvInstall(d.Cfg) + ", then run swarm install."
}

// parseDottedVersion parses the version out of `graphify --version` output.
func parseDottedVersion(s string) (string, bool) {
	m := graphifyVersionRE.FindStringSubmatch(s)
	if m == nil {
		return "", false
	}
	return m[1] + "." + m[2] + "." + m[3], true
}

func parseMust(v string) [3]int {
	var out [3]int
	for i, p := range strings.Split(v, ".") {
		out[i], _ = strconv.Atoi(p)
	}
	return out
}

func compareVersions(have string, want [3]int) int {
	var h [3]int
	for i, p := range strings.Split(have, ".") {
		h[i], _ = strconv.Atoi(p)
	}
	for i := 0; i < 3; i++ {
		if h[i] != want[i] {
			if h[i] > want[i] {
				return 1
			}
			return -1
		}
	}
	return 0
}

func (d Doctor) signing(ctx context.Context) Check {
	out, err := d.Run(ctx, "git", "config", "--global", "commit.gpgsign")
	if err != nil || strings.TrimSpace(string(out)) != "true" {
		return Check{"Commit signing", false, "Commit signing is off. Enable it in git config."}
	}
	return Check{"Commit signing", true, "commit.gpgsign is true."}
}

// service is the daemon's service row: the launch agent on macOS, the
// systemd user unit on Linux.
func (d Doctor) service() Check {
	if d.Cfg.Manager == Systemd {
		return systemdCheck(d.Cfg)
	}
	return d.launchAgent()
}

func (d Doctor) launchAgent() Check {
	path := filepath.Join(d.LaunchAgentsDir, Label+".plist")
	body, err := os.ReadFile(path)
	if err != nil {
		return Check{"Launch agent", false, "Not installed. Run swarm install."}
	}
	s := string(body)
	if !strings.Contains(s, "<string>daemon</string>") || !strings.Contains(s, "<key>PATH</key>") {
		return Check{"Launch agent", false, "The launch agent is from Swarm 1.x. Run swarm install."}
	}
	return Check{"Launch agent", true, path}
}

func (d Doctor) daemon(ctx context.Context) Check {
	down := Check{"Daemon", false, "The daemon isn't running. Run swarm install."}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, d.DaemonURL+"/api/health", nil)
	if err != nil {
		return down
	}
	resp, err := d.HTTP.Do(req)
	if err != nil {
		return down
	}
	defer resp.Body.Close()
	var h struct {
		OK      bool   `json:"ok"`
		Version string `json:"version"`
		Schema  int    `json:"schema"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(&h) != nil || !h.OK {
		return down
	}
	return Check{"Daemon", true, fmt.Sprintf("Running (version %s, schema %d).", h.Version, h.Schema)}
}

// tunnel reports the relay tunnel: off is fine, a connection that failed is not.
// With the daemon down the daemon row already fails, so this one stays quiet.
func (d Doctor) tunnel(ctx context.Context) Check {
	info, err := d.Tunnel(ctx)
	if err != nil {
		return Check{"Tunnel", true, "Not checked: the daemon isn't running."}
	}
	switch info.State {
	case "connected":
		return Check{"Tunnel", true, "Connected to " + info.PublicURL + "."}
	case "connecting":
		return Check{"Tunnel", true, "Connecting to " + info.PublicURL + "."}
	case "error":
		return Check{"Tunnel", false, "Can't reach " + info.PublicURL + ": " + info.LastError}
	}
	return Check{"Tunnel", true, "Off. Turn it on with swarm tunnel enable."}
}

// lan reports LAN access: off is fine, waiting for a network is fine, but a
// listener that failed or a swarm.local that Bonjour refused is not.
func (d Doctor) lan(ctx context.Context) Check {
	info, err := d.LAN(ctx)
	if err != nil {
		return Check{"LAN", true, "Not checked: the daemon isn't running."}
	}
	switch info.State {
	case "listening":
		if info.LastError != "" {
			return Check{"LAN", false, "Serving " + info.URL + ", but " + info.LastError}
		}
		return Check{"LAN", true, "Serving " + info.URL + "."}
	case "waiting":
		return Check{"LAN", true, "Waiting for a network."}
	case "error":
		return Check{"LAN", false, info.LastError}
	}
	return Check{"LAN", true, "Off. Turn it on with swarm lan enable."}
}

func (d Doctor) data() Check {
	if HasLegacyData(filepath.Join(d.Home, "swarm.db")) {
		return Check{"Data", false, db.ErrLegacy.Error()}
	}
	return Check{"Data", true, "No Swarm 1.x data."}
}

// pluginUpdateStale is how long a kind may go without a successful update, or
// stay held back by a running agent, before the doctor row warns.
const pluginUpdateStale = 24 * time.Hour

// pluginUpdates is one "<Kind> plugin updates" row per installed agent, from
// the hourly updater's state file. A row warns (OK with the warning in the
// detail, like python3: it must never fail doctor, since a kind with agents
// always running stays deferred for days) when the last attempt failed, the last
// success is over a day old, or a running agent has held the update back for
// over a day. A kind the updater has not attempted yet is fine: only the
// installed daemon runs it.
func (d Doctor) pluginUpdates(ctx context.Context) []Check {
	kinds := d.installedKinds(ctx)
	if len(kinds) == 0 {
		return nil
	}
	now := time.Now
	if d.Now != nil {
		now = d.Now
	}
	st, err := ReadPluginUpdateState(d.Home)
	var out []Check
	for _, k := range kinds {
		name := k.Display() + " plugin updates"
		if err != nil {
			out = append(out, Check{name, false, "Can't read the update state: " + err.Error()})
			continue
		}
		out = append(out, kindUpdateCheck(name, st.Kinds[k], now()))
	}
	return out
}

func kindUpdateCheck(name string, s *KindUpdateState, now time.Time) Check {
	if s == nil || s.LastAttempt.IsZero() {
		return Check{name, true, "Not run yet. The installed daemon updates plugins hourly."}
	}
	switch {
	case s.Error != "":
		detail := "Warning: the last update failed: " + s.Error + "."
		if !s.NextAttempt.IsZero() {
			detail += " Next attempt " + s.NextAttempt.Local().Format("Jan 2 15:04") + "."
		}
		return Check{name, true, detail}
	case !s.DeferredSince.IsZero() && now.Sub(s.DeferredSince) > pluginUpdateStale:
		return Check{name, true, "Warning: held back since " + s.DeferredSince.Local().Format("Jan 2 15:04") +
			" by a running agent of this kind; it updates once none is running."}
	case !s.LastSuccess.IsZero() && now.Sub(s.LastSuccess) > pluginUpdateStale:
		return Check{name, true, "Warning: last updated " + s.LastSuccess.Local().Format("Jan 2 15:04") + ", over a day ago."}
	case s.LastSuccess.IsZero():
		return Check{name, true, "Not updated yet; held back since " + s.DeferredSince.Local().Format("Jan 2 15:04") + " by a running agent."}
	}
	detail := "Updated " + s.LastSuccess.Local().Format("Jan 2 15:04") + "."
	var vs []string
	for _, n := range slices.Sorted(maps.Keys(s.Versions)) {
		vs = append(vs, n+" "+s.Versions[n])
	}
	if len(vs) > 0 {
		detail += " " + strings.Join(vs, ", ") + "."
	}
	return Check{name, true, detail}
}

// selfUpdate is the "Swarm updates" row, from the hourly check's state and the last run's:
// current, an update ready (sha and subject), a warning that blocks updates, or the last
// failure. It is left out until the hourly check or an update has written something, so a home
// the installed daemon never ran in (a test's, a scratch one) shows no row. A failure before anything was installed (start, pull, build) is a warning, since the
// installed daemon and app are untouched; one at install, register or restart may have left them
// half replaced, so it fails the row.
func (d Doctor) selfUpdate() (Check, bool) {
	const name = "Swarm updates"
	now := time.Now
	if d.Now != nil {
		now = d.Now
	}
	st := ReadSelfUpdateState(d.Home)
	run, hasRun := ReadSelfUpdateRun(d.Home)
	if st.CheckedAt.IsZero() && !hasRun {
		return Check{}, false
	}
	var status string
	switch {
	case st.Ready != nil:
		status = "Update ready: " + shortSHA(st.Ready.SHA) + " " + st.Ready.Subject + ". Approve it in Needs you."
	case st.Warn != "":
		status = "Warning: " + st.Warn
	case st.Declined != nil:
		status = "Update " + shortSHA(st.Declined.SHA) + " " + st.Declined.Subject + " was sent back; Swarm asks again when origin/main moves on."
	case st.CheckedAt.IsZero():
		status = "Not checked since the update ran."
	default:
		status = "Up to date with origin/main (checked " + st.CheckedAt.Local().Format("Jan 2 15:04") + ")."
	}
	switch {
	case hasRun && run.State == RunRunning && now().Sub(run.StartedAt) < 2*time.Hour:
		return Check{name, true, "Updating to " + shortSHA(run.SHA) + " since " + run.StartedAt.Local().Format("15:04") + "."}, true
	case hasRun && run.State == RunFailed:
		detail := "The last update failed at the " + run.Failed + " step: " + run.Error
		switch run.Failed {
		case "start", "pull", "build":
			return Check{name, true, "Warning: " + detail + " The installed Swarm is unchanged. " + status}, true
		}
		return Check{name, false, detail + " Check the installed Swarm, then run make install and swarm restart. " + status}, true
	}
	return Check{name, true, status}, true
}

func shortSHA(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}
