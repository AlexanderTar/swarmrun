package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/AlexanderTar/swarmrun/internal/execx"
	"github.com/AlexanderTar/swarmrun/internal/install"
	"github.com/AlexanderTar/swarmrun/internal/items"
	"github.com/AlexanderTar/swarmrun/internal/kb"
	"github.com/AlexanderTar/swarmrun/internal/repos"
)

// The test seams for the P5 commands. Production values are the real functions.
var (
	// goos picks the service manager: launchd on macOS, systemd on Linux.
	goos               = runtime.GOOS
	dirExists          = func(p string) bool { fi, err := os.Stat(p); return err == nil && fi.IsDir() }
	installLaunchd     = install.Install
	restartDaemon      = install.Restart
	installAgents      = install.Agents
	installUninstall   = install.Uninstall
	doctorLegacyChecks = func(ctx context.Context, d install.Doctor) []install.Check { return d.LegacyChecks(ctx) }
)

// newConfig is the one place os.UserHomeDir() is consulted for the install
// package's paths (S-5). Every path in internal/install comes from the struct it
// returns.
func newConfig(home string) (install.Config, error) {
	bin, err := os.Executable()
	if err != nil {
		return install.Config{}, err
	}
	if real, err := filepath.EvalSymlinks(bin); err == nil {
		bin = real
	}
	userHome, err := os.UserHomeDir()
	if err != nil {
		return install.Config{}, err
	}
	cfg := install.Config{
		Bin: bin, Home: home, LaunchAgentsDir: filepath.Join(userHome, "Library", "LaunchAgents"),
		SystemdUserDir: install.SystemdUserDir(userHome, os.Getenv("XDG_CONFIG_HOME")),
		Path:           install.LaunchPath(os.Getenv("PATH"), userHome), UID: os.Getuid(),
		User: os.Getenv("USER"), UserHome: userHome,
	}
	if goos == "linux" {
		cfg.Manager = install.Systemd
		cfg.Path = install.LinuxPath(cfg.Path, dirExists)
	}
	return cfg, nil
}

// isolate marks cfg Isolated when its home is not the default ~/.swarm, unless
// the caller passed --live (BUG-100): the service names and the agents'
// configuration are machine-wide, so a scratch home must not be able to stop or
// rewrite them.
func isolate(cfg *install.Config, live bool) {
	cfg.Isolated = !live && filepath.Clean(cfg.Home) != filepath.Join(cfg.UserHome, ".swarm")
}

const liveUsage = "act on the live daemon service and the agents' own configuration even though --home is not ~/.swarm"

// agentsOpts builds the AgentsOpts for install and uninstall. §12.4 gives the
// plugin commands 120 s, which execx.Run's 30 s cap would cut short.
func agentsOpts(cfg install.Config, yes, pluginsOnly bool, stdin io.Reader, out io.Writer) install.AgentsOpts {
	confirm := func(prompt string) bool {
		if yes {
			return true
		}
		if stdin == nil {
			return false
		}
		fmt.Fprint(out, prompt)
		line, err := bufio.NewReader(stdin).ReadString('\n')
		if err != nil {
			return false
		}
		answer := strings.ToLower(strings.TrimSpace(line))
		return answer == "y" || answer == "yes"
	}
	return install.AgentsOpts{
		Cfg: cfg, Run: execx.RunFor(120 * time.Second), HTTP: &http.Client{Timeout: 30 * time.Second},
		MarketplaceURL: install.MarketplaceURL,
		Installed:      install.InstalledKinds(exec.LookPath),
		Confirm:        confirm, PluginsOnly: pluginsOnly, LookPath: exec.LookPath, Out: out,
	}
}

// claudeSessionsTimeout bounds the wait: a hung daemon must not stall install or doctor.
const claudeSessionsTimeout = 5 * time.Second

// daemonClaudeSessions asks the running daemon, over the authenticated CLI
// client (<home>/run/daemon.token, Bearer), for the Claude sessions D3's
// install prune and D4's doctor check need. Its error is the reason those
// print (install.ClaudeSessionsFunc).
func daemonClaudeSessions(home, base string) install.ClaudeSessionsFunc {
	return func(ctx context.Context) (install.ClaudeSessions, error) {
		var out install.ClaudeSessions
		c, err := newClient(home, base)
		if err != nil {
			if _, serr := os.Stat(filepath.Join(home, "run", "daemon.token")); errors.Is(serr, os.ErrNotExist) {
				return out, errDaemonDown // no daemon has run in this home yet
			}
			return out, whyNoSessions(err)
		}
		ctx, cancel := context.WithTimeout(ctx, claudeSessionsTimeout)
		defer cancel()
		var rows []struct {
			Agent        string `json:"agent"`
			Kind         string `json:"kind"`
			AgentState   string `json:"agent_state"`
			SessionState string `json:"session_state"`
			Cwd          string `json:"cwd"`
		}
		if err := c.doCtx(ctx, "GET", "/api/sessions/workspaces", nil, &rows); err != nil {
			return out, whyNoSessions(err)
		}
		inUse := map[string]bool{} // cwds a not-finished agent of any kind still uses
		var finished []string
		for _, r := range rows {
			done := r.AgentState == "finished" || r.AgentState == "acknowledged"
			switch {
			case r.Cwd == "":
			case !done:
				inUse[r.Cwd] = true
				if r.Kind == "claude" && (r.SessionState == "running" || r.SessionState == "spawning") {
					out.Live = append(out.Live, install.LiveClaudeSession{Agent: r.Agent, Cwd: r.Cwd})
				}
			case r.Kind == "claude":
				finished = append(finished, r.Cwd)
			}
		}
		for _, cwd := range finished {
			if !inUse[cwd] {
				out.Finished = append(out.Finished, cwd)
			}
		}
		return out, nil
	}
}

var errDaemonDown = errors.New("the daemon isn't running")

// whyNoSessions words a failed session query as the reason install and doctor
// print. Only a refused connection means the daemon is down (BUG-227: a slow
// one was reported as not running).
func whyNoSessions(err error) error {
	why := strings.TrimSuffix(err.Error(), ".")
	if ae, ok := errors.AsType[*apiError](err); ok {
		if ae.status == http.StatusNotFound {
			return errors.New("the running daemon is an older version that can't list its sessions, restart it with swarm restart")
		}
		if ae.cause != nil {
			why = ae.cause.Error()
		}
	}
	switch {
	case errors.Is(err, syscall.ECONNREFUSED):
		return errDaemonDown
	case isTimeout(err):
		return errors.New("the daemon didn't answer in time")
	}
	return fmt.Errorf("the daemon couldn't list its sessions (%s)", why)
}

// newDoctor sets every field: Doctor.Checks calls each one unguarded.
func newDoctor(home, daemonURL string) install.Doctor {
	cfg, _ := newConfig(home) // a failure leaves the paths empty, and the checks report it
	return install.Doctor{
		Run: execx.Run, Home: home, UserHome: cfg.UserHome,
		LaunchAgentsDir: cfg.LaunchAgentsDir,
		DaemonURL:       strings.TrimRight(daemonURL, "/"),
		OllamaCheck:     kb.NewOllama().Check,
		GhosttyApps:     []string{"/Applications/Ghostty.app", filepath.Join(cfg.UserHome, "Applications", "Ghostty.app")},
		LookPath:        exec.LookPath,
		HTTP:            &http.Client{Timeout: 3 * time.Second},
		Cfg:             cfg,
		Installed:       install.InstalledKinds(exec.LookPath),
		ClaudeSessions:  daemonClaudeSessions(home, daemonURL),
		Procs: func(ctx context.Context) ([]install.Proc, error) {
			return install.ListProcs(ctx, execx.Run, cfg.Manager)
		},
		Session: sessionLookup(home),
		Tunnel:  tunnelProbe(home, daemonURL),
		LAN:     lanProbe(home, daemonURL),
		Now:     time.Now,
	}
}

// doctorChecks is the test seam; production runs every check.
var doctorChecks = func(ctx context.Context, d install.Doctor) []install.Check { return d.Checks(ctx) }

func cmdDoctor(args []string, stdout, stderr io.Writer) int {
	fs, home, base := flags("doctor", stderr, true)
	asJSON := fs.Bool("json", false, "print JSON")
	legacy := fs.Bool("legacy", false, "report Swarm 1.x state left on this Mac")
	if code, done := parse(fs, args); done {
		return code
	}
	d := newDoctor(*home, *base)
	var checks []install.Check
	if *legacy {
		checks = doctorLegacyChecks(context.Background(), d)
	} else {
		checks = doctorChecks(context.Background(), d)
	}
	code := 0
	for _, c := range checks {
		if !c.OK {
			code = 1
		}
	}
	if *asJSON {
		if err := json.NewEncoder(stdout).Encode(checks); err != nil {
			return fail(stderr, err)
		}
		return code
	}
	for _, c := range checks {
		mark := "✓"
		if !c.OK {
			mark = "✗"
		}
		fmt.Fprintf(stdout, "%s %s: %s\n", mark, c.Name, c.Detail)
	}
	return code
}

func cmdInstall(args []string, stdout, stderr io.Writer) int {
	fs, home, base := flags("install", stderr, true) // --url: D3's prune asks the daemon
	dry := fs.Bool("dry-run", false, "print what would change")
	plugins := fs.Bool("plugins", false, "only install or update the superpowers plugins and graphify")
	yes := fs.Bool("yes", false, "answer the Swarm 1.x removal prompt with yes")
	noPlugins := fs.Bool("no-plugins", false, "leave the superpowers plugins as they are (what the self-update runs; the hourly updater owns them)")
	live := fs.Bool("live", false, liveUsage)
	source := fs.String("source", "", "the Swarm source checkout the self-update pulls and builds; recorded with the PATH this runs with")
	sourceOnly := fs.Bool("source-only", false, "with --source, record it and stop (what make install runs)")
	if code, done := parse(fs, args); done {
		return code
	}
	cfg, err := newConfig(*home)
	if err != nil {
		return fail(stderr, err)
	}
	isolate(&cfg, *live)
	if *sourceOnly && *source == "" {
		fmt.Fprintln(stderr, "swarm: --source-only needs --source")
		return 2
	}
	if *source != "" && !*dry {
		if err := recordSource(cfg, *source); err != nil {
			return fail(stderr, err)
		}
		if *sourceOnly {
			return 0
		}
	}
	o := agentsOpts(cfg, *yes, *plugins, os.Stdin, stdout)
	o.NoPlugins = *noPlugins
	o.ClaudeSessions = daemonClaudeSessions(*home, *base)
	if *plugins {
		if err := installAgents(context.Background(), o); err != nil {
			return fail(stderr, err)
		}
		return 0
	}
	if err := installLaunchd(context.Background(), cfg, execx.Run, *dry, stdout); err != nil {
		return fail(stderr, err)
	}
	if *dry {
		// A dry run reports the service file and stops before touching agent configuration.
		// An isolated install never touches either, so it doesn't claim to.
		if !cfg.Isolated {
			fmt.Fprintln(stdout, "Would remove the Swarm 1.x integrations and write the agent configuration.")
		}
		return 0
	}
	if err := installAgents(context.Background(), o); err != nil {
		return fail(stderr, err)
	}
	return 0
}

// recordSource writes the absolute checkout, the PATH this process runs with (a launchd job has
// no shell PATH of its own) and the commit being installed, for the self-update.
func recordSource(cfg install.Config, dir string) error {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	if fi, err := os.Stat(abs); err != nil || !fi.IsDir() {
		return fmt.Errorf("%s is not a folder: pass the Swarm source checkout", abs)
	}
	if err := cfg.RecordSource(abs, install.LaunchPath(os.Getenv("PATH"), cfg.UserHome)); err != nil {
		return err
	}
	// make install builds the checkout's HEAD; the self-update compares origin/main with this
	// commit. Not a git checkout (or no git): record none, and the check falls back to HEAD.
	if out, err := execx.Run(context.Background(), "git", "-C", abs, "rev-parse", "HEAD"); err == nil {
		return cfg.RecordInstalled(strings.TrimSpace(string(out)))
	}
	return nil
}

// cmdRestart restarts the installed daemon (bootout, wait, bootstrap) after
// `make install` swapped the binary. Unlike install it leaves the agents'
// configuration alone.
func cmdRestart(args []string, stdout, stderr io.Writer) int {
	fs, home, _ := flags("restart", stderr, false)
	live := fs.Bool("live", false, liveUsage)
	if code, done := parse(fs, args); done {
		return code
	}
	cfg, err := newConfig(*home)
	if err != nil {
		return fail(stderr, err)
	}
	isolate(&cfg, *live)
	if err := restartDaemon(context.Background(), cfg, execx.Run, stdout); err != nil {
		return fail(stderr, err)
	}
	return 0
}

func cmdUninstall(args []string, stdout, stderr io.Writer) int {
	fs, home, _ := flags("uninstall", stderr, false)
	live := fs.Bool("live", false, liveUsage)
	if code, done := parse(fs, args); done {
		return code
	}
	cfg, err := newConfig(*home)
	if err != nil {
		return fail(stderr, err)
	}
	isolate(&cfg, *live)
	if err := installUninstall(context.Background(), agentsOpts(cfg, true, false, nil, stdout)); err != nil {
		return fail(stderr, err)
	}
	if cfg.Isolated {
		return 0 // install.Uninstall already said it left everything alone
	}
	fmt.Fprintln(stdout, "Removed the "+cfg.Service().Noun()+" and the Swarm entries in each agent's configuration. Your data in "+cfg.Home+" is untouched.")
	return 0
}

// connect parses a client command's flags (extra adds command flags) and opens a client.
func connect(name string, args []string, stderr io.Writer, extra func(fs *flag.FlagSet)) (*client, []string, int, bool) {
	fs, home, base := flags(name, stderr, true)
	if extra != nil {
		extra(fs)
	}
	if code, done := parse(fs, args); done {
		return nil, nil, code, true
	}
	c, err := newClient(*home, *base)
	if err != nil {
		return nil, nil, fail(stderr, err), true
	}
	return c, fs.Args(), 0, false
}

func cmdStatus(args []string, stdout, stderr io.Writer) int {
	c, _, code, done := connect("status", args, stderr, nil)
	if done {
		return code
	}
	var health struct {
		Version string `json:"version"`
		Schema  int    `json:"schema"`
	}
	if err := c.do("GET", "/api/health", nil, &health); err != nil {
		return fail(stderr, err)
	}
	fmt.Fprintf(stdout, "Daemon: running at %s (version %s, schema %d)\n", c.base, health.Version, health.Schema)

	var list struct {
		Items []itemRow `json:"items"`
	}
	if err := c.do("GET", "/api/items?view=flat", nil, &list); err != nil {
		return fail(stderr, err)
	}
	counts := map[items.Status]int{}
	for _, it := range list.Items {
		counts[it.Status]++
	}
	var parts []string
	for _, st := range []items.Status{items.Draft, items.Ready, items.InProgress, items.Blocked, items.InReview,
		items.AwaitingApproval, items.Done, items.Cancelled} {
		if counts[st] > 0 {
			parts = append(parts, fmt.Sprintf("%s %d", strings.ToLower(items.StatusLabel(st)), counts[st]))
		}
	}
	line := fmt.Sprintf("Items: %d", len(list.Items))
	if len(parts) > 0 {
		line += " (" + strings.Join(parts, ", ") + ")"
	}
	fmt.Fprintln(stdout, line)

	var rp struct {
		All       []repos.Repo `json:"all"`
		ScannedAt int64        `json:"scanned_at"`
		Scanning  bool         `json:"scanning"`
	}
	if err := c.do("GET", "/api/repos", nil, &rp); err != nil {
		return fail(stderr, err)
	}
	scan := "not scanned yet"
	switch {
	case rp.Scanning:
		scan = "Scanning your home folder…"
	case rp.ScannedAt > 0:
		scan = "scanned " + time.UnixMilli(rp.ScannedAt).Format("2006-01-02 15:04")
	}
	fmt.Fprintf(stdout, "Repositories: %d (%s)\n", len(rp.All), scan)

	var st kb.Status
	if err := c.do("GET", "/api/kb/status", nil, &st); err != nil {
		return fail(stderr, err)
	}
	fmt.Fprintf(stdout, "Knowledge base: %d documents, %d chunks, %d embedded\n", st.Docs, st.Chunks, st.Embedded)
	if !st.Available {
		fmt.Fprintln(stdout, kb.ErrUnavailable.Error())
	}
	return 0
}

// itemRow is the part of the wire Item the CLI prints (timestamps are ms on the wire, contracts §1).
type itemRow struct {
	Key    string       `json:"key"`
	Type   items.Type   `json:"type"`
	Status items.Status `json:"status"`
	Title  string       `json:"title"`
}

func cmdItems(args []string, stdout, stderr io.Writer) int {
	var typ, status, q *string
	c, _, code, done := connect("items", args, stderr, func(fs *flag.FlagSet) {
		typ = fs.String("type", "", "epic, story, task, bug or spike")
		status = fs.String("status", "", "draft, ready, in_progress, blocked, in_review, awaiting_approval, done or cancelled")
		q = fs.String("q", "", "search text")
	})
	if done {
		return code
	}
	v := url.Values{"view": {"flat"}}
	for k, val := range map[string]string{"type": *typ, "status": *status, "q": *q} {
		if val != "" {
			v.Set(k, val)
		}
	}
	var list struct {
		Items []itemRow `json:"items"`
	}
	if err := c.do("GET", "/api/items?"+v.Encode(), nil, &list); err != nil {
		return fail(stderr, err)
	}
	if len(list.Items) == 0 {
		if *typ != "" || *status != "" || *q != "" {
			fmt.Fprintln(stdout, "No items match these filters.")
		} else {
			fmt.Fprintln(stdout, "No work items yet.")
		}
		return 0
	}
	tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "KEY\tTYPE\tSTATUS\tTITLE")
	for _, it := range list.Items {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", it.Key, it.Type, items.StatusLabel(it.Status), it.Title)
	}
	tw.Flush()
	return 0
}

func tildePath(p string) string {
	if home, err := os.UserHomeDir(); err == nil && strings.HasPrefix(p, home+"/") {
		return "~" + p[len(home):]
	}
	return p
}

// absPath resolves a CLI path argument: ~ against userHome, relative paths against the cwd.
// The daemon's route only takes absolute paths.
func absPath(p, userHome string) (string, error) {
	if p == "~" || strings.HasPrefix(p, "~/") {
		return repos.ExpandHome(p, userHome), nil
	}
	return filepath.Abs(p)
}

func cmdRepos(args []string, stdout, stderr io.Writer) int {
	var rescan *bool
	c, rest, code, done := connect("repos", args, stderr, func(fs *flag.FlagSet) {
		rescan = fs.Bool("rescan", false, "scan the home folder first")
	})
	if done {
		return code
	}
	if len(rest) > 0 {
		if rest[0] != "add" || len(rest) != 2 {
			fmt.Fprint(stderr, "Usage: swarm repos [--rescan] | repos add PATH\n")
			return 2
		}
		userHome, _ := os.UserHomeDir()
		abs, err := absPath(rest[1], userHome)
		if err != nil {
			return fail(stderr, err)
		}
		var r repos.Repo
		if err := c.do("POST", "/api/repos", map[string]string{"path": abs}, &r); err != nil {
			return fail(stderr, err)
		}
		fmt.Fprintf(stdout, "Added %s (%s).\n", r.Name, tildePath(r.Path))
		return 0
	}
	if *rescan {
		var stats repos.ScanStats
		if err := c.do("POST", "/api/repos/rescan", nil, &stats); err != nil {
			return fail(stderr, err)
		}
		fmt.Fprintf(stdout, "Found %d repositories (%d missing).\n", stats.Found, stats.Missing)
	}
	var body struct {
		All []repos.Repo `json:"all"`
	}
	if err := c.do("GET", "/api/repos", nil, &body); err != nil {
		return fail(stderr, err)
	}
	if len(body.All) == 0 {
		fmt.Fprintln(stdout, "No repositories found. Run swarm repos --rescan.")
		return 0
	}
	tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "NAME\tPATH\tGROUPS")
	for _, r := range body.All {
		name := r.Name
		if r.Missing {
			name += " (missing)"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\n", name, tildePath(r.Path), strings.Join(r.Groups, ", "))
	}
	tw.Flush()
	return 0
}

func cmdKB(args []string, stdout, stderr io.Writer) int {
	const kbUsage = "Usage: swarm kb search QUERY | kb status\n"
	fs, home, base := flags("kb", stderr, true)
	if code, done := parse(fs, args); done {
		return code
	}
	rest := fs.Args() // check the subcommand before needing a token
	if len(rest) == 0 || (rest[0] != "status" && rest[0] != "search") {
		fmt.Fprint(stderr, kbUsage)
		return 2
	}
	c, err := newClient(*home, *base)
	if err != nil {
		return fail(stderr, err)
	}
	switch {
	case rest[0] == "status" && len(rest) == 1:
		var st kb.Status
		if err := c.do("GET", "/api/kb/status", nil, &st); err != nil {
			return fail(stderr, err)
		}
		fmt.Fprintf(stdout, "%d documents, %d chunks, %d embedded, %d pending\n", st.Docs, st.Chunks, st.Embedded, st.Pending)
		if !st.Available {
			fmt.Fprintln(stdout, kb.ErrUnavailable.Error())
		}
		return 0
	case rest[0] == "search" && len(rest) > 1:
		var hits []kb.Hit
		q := url.Values{"q": {strings.Join(rest[1:], " ")}}
		if err := c.do("GET", "/api/kb/search?"+q.Encode(), nil, &hits); err != nil {
			return fail(stderr, err)
		}
		if len(hits) == 0 {
			fmt.Fprintln(stdout, "No matches.")
			return 0
		}
		for _, h := range hits {
			title := h.Title
			if h.Heading != "" {
				title += " › " + h.Heading
			}
			fmt.Fprintf(stdout, "%s — %s\n  %s\n", h.Slug, title, h.Snippet)
		}
		return 0
	}
	fmt.Fprint(stderr, kbUsage)
	return 2
}
