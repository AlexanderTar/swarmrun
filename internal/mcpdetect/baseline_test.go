package mcpdetect_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/AlexanderTar/swarmrun/internal/adapter"
	"github.com/AlexanderTar/swarmrun/internal/execx"
	"github.com/AlexanderTar/swarmrun/internal/kinds"
	"github.com/AlexanderTar/swarmrun/internal/mcpdetect"
	"github.com/AlexanderTar/swarmrun/internal/mcpshare"
)

const sharedSecret = "baseline-secret-5c1d"

// shortHome is a Swarm home short enough for Codex's socket path guard.
func shortHome(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "sw")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

type launched struct {
	l    mcpdetect.Layout
	deps adapter.Deps
}

// newDeps is a temp Swarm home and user home holding one shared server with a
// secret, the user's real ~/.claude.json and the shared grok config, so a launch
// writes every file the detection must watch.
func newDeps(t *testing.T) adapter.Deps {
	t.Helper()
	d := adapter.Deps{Home: shortHome(t), UserHome: t.TempDir(), Bin: "/usr/local/bin/swarm",
		Run: (&execx.Fake{}).Runner(), Now: func() time.Time { return time.Unix(1_700_000_000, 0) },
		Log: func(string, ...any) {}}
	if err := mcpshare.Open(d.Home).Put(mcpshare.Server{Name: "files", Transport: "stdio", Command: "npx",
		Env: map[string]string{"API_TOKEN": sharedSecret}, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(d.Home, "grok"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d.Home, "grok", "config.toml"),
		[]byte("[mcp_servers.swarm]\ncommand = \"swarm\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return d
}

// launch runs kind's real adapter Launch against a fresh temp home.
func launch(t *testing.T, kind kinds.AgentKind) launched {
	t.Helper()
	return launchAs(t, newDeps(t), kind, "agent-"+string(kind))
}

// launchAs launches agent name of kind under d; two agents under one d share
// the user's files, as two live sessions do.
func launchAs(t *testing.T, d adapter.Deps, kind kinds.AgentKind, name string) launched {
	t.Helper()
	cwd := filepath.Join(d.Home, "work", name)
	if err := os.MkdirAll(cwd, 0o755); err != nil {
		t.Fatal(err)
	}
	userClaude := filepath.Join(d.UserHome, ".claude.json")
	if _, err := os.Stat(userClaude); err != nil {
		if err := os.WriteFile(userClaude, []byte(`{"mcpServers":{"user-wide":{"command":"u"}},"projects":{}}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// the cwd-keyed entry of this agent
	raw, _ := os.ReadFile(userClaude)
	var doc map[string]any
	_ = json.Unmarshal(raw, &doc)
	doc["projects"].(map[string]any)[cwd] = map[string]any{"mcpServers": map[string]any{"local-one": map[string]any{"command": "l"}}}
	out, _ := json.Marshal(doc)
	if err := os.WriteFile(userClaude, out, 0o600); err != nil {
		t.Fatal(err)
	}
	ad, err := adapter.New(kind, d)
	if err != nil {
		t.Fatal(err)
	}
	spec := adapter.Spec{AgentName: name, AgentID: "agt_" + name, SessionID: "ses_" + name,
		Token: "tok", DaemonURL: "http://127.0.0.1:17778", Model: "m", Cwd: cwd, Bin: d.Bin,
		SettingsDir: filepath.Join(d.Home, "run", "launch", "ses_"+name)}
	if _, err := ad.Launch(spec); err != nil {
		t.Fatalf("%s launch: %v", kind, err)
	}
	return launched{deps: d, l: mcpdetect.Layout{Kind: kind, Home: d.Home, UserHome: d.UserHome,
		AgentID: spec.AgentID, AgentName: spec.AgentName, SessionID: spec.SessionID, Cwd: cwd}}
}

// ownFileWithShared finds the recorded file that holds the shared "files" server.
func filesHolding(b mcpdetect.Baseline, name string) []mcpdetect.File {
	var out []mcpdetect.File
	for _, f := range b.Files {
		if _, ok := f.Servers[name]; ok {
			out = append(out, f)
		}
	}
	return out
}

func TestLaunchBaselineRecordsEachKindsOwnConfig(t *testing.T) {
	for _, kind := range []kinds.AgentKind{kinds.Claude, kinds.Codex, kinds.Agy, kinds.Cursor, kinds.Muse, kinds.Grok} {
		t.Run(string(kind), func(t *testing.T) {
			ln := launch(t, kind)
			b := mcpdetect.Record(mcpdetect.OS{}, ln.l)
			held := filesHolding(b, "files")
			if len(held) == 0 {
				t.Fatalf("no recorded file holds the shared server the launch wrote; recorded %+v", b.Files)
			}
			for _, f := range held {
				if !f.Exists || f.Size == 0 || f.MTimeNS == 0 || len(f.Hash) != 64 {
					t.Errorf("%s recorded without mtime, size and hash: %+v", f.Path, f)
				}
			}
			if kind != kinds.Codex { // codex passes swarm by argv, the others write it to the file
				if len(filesHolding(b, "swarm")) == 0 {
					t.Errorf("the swarm entry the launch wrote is not in the baseline")
				}
			}
		})
	}
}

func TestClaudeBaselineHoldsItsProjectEntryAndTheSharedTopLevel(t *testing.T) {
	ln := launch(t, kinds.Claude)
	b := mcpdetect.Record(mcpdetect.OS{}, ln.l)
	var project, top *mcpdetect.File
	for i, f := range b.Files {
		if filepath.Base(f.Path) != ".claude.json" {
			continue
		}
		if f.Format == mcpdetect.ClaudeProject && f.Key == ln.l.Cwd {
			project = &b.Files[i]
		}
		if f.Format == mcpdetect.JSONServers {
			top = &b.Files[i]
		}
	}
	if project == nil || project.Shared || project.Servers["local-one"] == "" {
		t.Errorf("the cwd-keyed entry of ~/.claude.json is not an own file with its server: %+v", project)
	}
	if top == nil || !top.Shared || top.Servers["user-wide"] == "" {
		t.Errorf("the top level of ~/.claude.json is not a shared file with its server: %+v", top)
	}
}

func TestGrokBaselineMarksTheSharedConfigShared(t *testing.T) {
	ln := launch(t, kinds.Grok)
	b := mcpdetect.Record(mcpdetect.OS{}, ln.l)
	var shared, own int
	for _, f := range b.Files {
		if f.Format != mcpdetect.TOMLServers {
			continue
		}
		switch {
		case f.Shared && f.Path == filepath.Join(ln.l.Home, "grok", "config.toml") && f.Servers["swarm"] != "":
			shared++
		case !f.Shared && f.Path == filepath.Join(ln.l.Cwd, ".grok", "config.toml"):
			own++
		}
	}
	if shared != 1 || own != 1 {
		t.Errorf("want the shared grok config and the cwd's .grok/config.toml, got shared=%d own=%d in %+v", shared, own, b.Files)
	}
}

func TestBaselineSurvivesARestartWithoutHoldingSecrets(t *testing.T) {
	ln := launch(t, kinds.Codex)
	b := mcpdetect.Record(mcpdetect.OS{}, ln.l)
	if err := mcpdetect.Save(ln.l.Home, b); err != nil {
		t.Fatal(err)
	}
	got, ok, err := mcpdetect.Load(ln.l.Home, ln.l.AgentID)
	if err != nil || !ok {
		t.Fatalf("Load = %v, %v", ok, err)
	}
	if len(got.Files) != len(b.Files) || got.SessionID != ln.l.SessionID || got.Cwd != ln.l.Cwd {
		t.Errorf("loaded baseline differs: %+v vs %+v", got, b)
	}
	matches, _ := filepath.Glob(filepath.Join(ln.l.Home, "run", "mcp", "*"))
	if len(matches) == 0 {
		t.Fatal("nothing was saved under run/mcp")
	}
	for _, m := range matches {
		raw, _ := os.ReadFile(m)
		if strings.Contains(string(raw), sharedSecret) {
			t.Errorf("%s holds a server secret", m)
		}
		if fi, _ := os.Stat(m); fi.Mode().Perm() != 0o600 {
			t.Errorf("%s mode = %v, want 0600", m, fi.Mode().Perm())
		}
	}
	if _, ok, _ := mcpdetect.Load(ln.l.Home, "agt_other"); ok {
		t.Error("Load found a baseline for an agent that has none")
	}
}
