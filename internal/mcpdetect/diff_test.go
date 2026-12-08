package mcpdetect_test

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"github.com/pelletier/go-toml/v2"

	"github.com/AlexanderTar/swarmrun/internal/kinds"
	"github.com/AlexanderTar/swarmrun/internal/mcpdetect"
)

// addServer adds an entry named name to the server table of the file at path,
// the way an agent's own `mcp add` would.
func addServer(t *testing.T, f mcpdetect.File, name string) {
	t.Helper()
	raw, err := os.ReadFile(f.Path)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	entry := map[string]any{"command": "added-cmd"}
	var out []byte
	switch f.Format {
	case mcpdetect.TOMLServers:
		doc := map[string]any{}
		if len(raw) > 0 {
			if err := toml.Unmarshal(raw, &doc); err != nil {
				t.Fatal(err)
			}
		}
		tbl, _ := doc["mcp_servers"].(map[string]any)
		if tbl == nil {
			tbl = map[string]any{}
		}
		tbl[name] = entry
		doc["mcp_servers"] = tbl
		out, _ = toml.Marshal(doc)
	case mcpdetect.JSONServers:
		doc := map[string]any{}
		if len(raw) > 0 {
			if err := json.Unmarshal(raw, &doc); err != nil {
				t.Fatal(err)
			}
		}
		tbl, _ := doc["mcpServers"].(map[string]any)
		if tbl == nil {
			tbl = map[string]any{}
		}
		tbl[name] = entry
		doc["mcpServers"] = tbl
		out, _ = json.Marshal(doc)
	case mcpdetect.ClaudeProject:
		doc := map[string]any{}
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatal(err)
		}
		projects, _ := doc["projects"].(map[string]any)
		proj, _ := projects[f.Key].(map[string]any)
		if proj == nil {
			proj = map[string]any{}
		}
		tbl, _ := proj["mcpServers"].(map[string]any)
		if tbl == nil {
			tbl = map[string]any{}
		}
		tbl[name] = entry
		proj["mcpServers"] = tbl
		projects[f.Key] = proj
		out, _ = json.Marshal(doc)
	}
	if err := os.MkdirAll(filepath.Dir(f.Path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.Path, out, 0o600); err != nil {
		t.Fatal(err)
	}
}

func names(adds []mcpdetect.Added) []string {
	var out []string
	for _, a := range adds {
		out = append(out, a.Name)
	}
	slices.Sort(out)
	return out
}

// tracked launches kind and returns a tracker holding its baseline.
func tracked(t *testing.T, kind kinds.AgentKind) (launched, mcpdetect.Baseline, *mcpdetect.Tracker) {
	t.Helper()
	ln := launch(t, kind)
	b := mcpdetect.Record(mcpdetect.OS{}, ln.l)
	tr := mcpdetect.NewTracker(mcpdetect.OS{}, ln.l.Home)
	tr.Rebase(b)
	return ln, b, tr
}

func TestAnAddToTheKindsOwnConfigIsDetectedOnce(t *testing.T) {
	for _, kind := range []kinds.AgentKind{kinds.Claude, kinds.Codex, kinds.Agy, kinds.Cursor, kinds.Muse, kinds.Grok} {
		t.Run(string(kind), func(t *testing.T) {
			ln, b, tr := tracked(t, kind)
			var own mcpdetect.File
			for _, f := range b.Files {
				if !f.Shared && f.Format != mcpdetect.ClaudeProject {
					own = f
					break
				}
			}
			addServer(t, own, "added-srv")
			adds, err := tr.Stop(ln.l.AgentID)
			if err != nil || !slices.Equal(names(adds), []string{"added-srv"}) {
				t.Fatalf("Stop = %v, %v; want exactly added-srv", names(adds), err)
			}
			if adds[0].Entry["command"] != "added-cmd" || adds[0].Shared || adds[0].AgentID != ln.l.AgentID {
				t.Errorf("the add lacks its entry or is marked shared: %+v", adds[0])
			}
			if again, _ := tr.Stop(ln.l.AgentID); len(again) != 0 {
				t.Errorf("the same add was reported twice: %v", names(again))
			}
		})
	}
}

func TestAClaudeAddToItsCwdKeyedEntryIsDetected(t *testing.T) {
	ln, b, tr := tracked(t, kinds.Claude)
	for _, f := range b.Files {
		if f.Format == mcpdetect.ClaudeProject && f.Key == ln.l.Cwd {
			addServer(t, f, "local-add")
		}
	}
	adds, err := tr.Stop(ln.l.AgentID)
	if err != nil || !slices.Equal(names(adds), []string{"local-add"}) || adds[0].Format != mcpdetect.ClaudeProject {
		t.Fatalf("Stop = %+v, %v; want local-add from the cwd-keyed entry", adds, err)
	}
}

func topLevel(b mcpdetect.Baseline) mcpdetect.File {
	for _, f := range b.Files {
		if f.Shared && f.Format == mcpdetect.JSONServers {
			return f
		}
	}
	return mcpdetect.File{}
}

func TestAnOutsideEditOfTheUsersClaudeConfigIsNotShared(t *testing.T) {
	ln, b, tr := tracked(t, kinds.Claude)
	top := topLevel(b)
	id := ln.l.AgentID

	// the user edits ~/.claude.json while the session runs a call that has nothing to do with it
	tr.Begin(ln.l.SessionID, id, ln.l.Cwd, "go test ./...")
	addServer(t, top, "users-own")
	if adds, _ := tr.End(ln.l.SessionID, id, "go test ./..."); len(adds) != 0 {
		t.Errorf("an unrelated call claimed %v", names(adds))
	}
	// the same edit during a call that touches MCP but never names the server
	tr.Begin(ln.l.SessionID, id, ln.l.Cwd, "claude mcp list")
	addServer(t, top, "users-second")
	if adds, _ := tr.End(ln.l.SessionID, id, "claude mcp list"); len(adds) != 0 {
		t.Errorf("a call that does not name the server claimed %v", names(adds))
	}
	if adds, _ := tr.Stop(id); len(adds) != 0 {
		t.Errorf("a turn end claimed the user's edit: %v", names(adds))
	}

	// the session's own user-scope add names its server in the call
	cmd := "claude mcp add --scope user wanted -- npx wanted-server"
	tr.Begin(ln.l.SessionID, id, ln.l.Cwd, cmd)
	addServer(t, top, "wanted")
	adds, err := tr.End(ln.l.SessionID, id, cmd)
	if err != nil || !slices.Equal(names(adds), []string{"wanted"}) || !adds[0].Shared {
		t.Fatalf("End = %+v, %v; want the session's own add", adds, err)
	}
}

// countingFS counts what detection reads.
type countingFS struct {
	mcpdetect.OS
	mu           sync.Mutex
	stats, reads int
}

func (c *countingFS) Stat(p string) (fs.FileInfo, error) {
	c.mu.Lock()
	c.stats++
	c.mu.Unlock()
	return c.OS.Stat(p)
}

func (c *countingFS) ReadFile(p string) ([]byte, error) {
	c.mu.Lock()
	c.reads++
	c.mu.Unlock()
	return c.OS.ReadFile(p)
}

func TestAnUnrelatedToolCallAndAQuietTurnParseNoFile(t *testing.T) {
	ln := launch(t, kinds.Claude)
	b := mcpdetect.Record(mcpdetect.OS{}, ln.l)
	fsys := &countingFS{}
	tr := mcpdetect.NewTracker(fsys, ln.l.Home)
	tr.Rebase(b)

	tr.Begin(ln.l.SessionID, ln.l.AgentID, ln.l.Cwd, "go test ./internal/foo")
	if adds, _ := tr.End(ln.l.SessionID, ln.l.AgentID, "go test ./internal/foo"); len(adds) != 0 {
		t.Fatalf("claimed %v", names(adds))
	}
	if fsys.reads != 0 || fsys.stats != 0 {
		t.Errorf("an unrelated call touched %d stats and %d reads of the watched files", fsys.stats, fsys.reads)
	}
	// a turn end with nothing changed stats the files but parses none
	if adds, _ := tr.Stop(ln.l.AgentID); len(adds) != 0 {
		t.Fatalf("claimed %v", names(adds))
	}
	if fsys.reads != 0 {
		t.Errorf("a turn end read %d files that had not changed", fsys.reads)
	}
}

func TestTwoGrokSessionsDoNotClaimEachOthersAdd(t *testing.T) {
	d := newDeps(t)
	a := launchAs(t, d, kinds.Grok, "grok-a")
	b := launchAs(t, d, kinds.Grok, "grok-b")
	tr := mcpdetect.NewTracker(mcpdetect.OS{}, d.Home)
	tr.Rebase(mcpdetect.Record(mcpdetect.OS{}, a.l))
	bBase := mcpdetect.Record(mcpdetect.OS{}, b.l)
	tr.Rebase(bBase)
	var shared mcpdetect.File
	for _, f := range bBase.Files {
		if f.Shared {
			shared = f
		}
	}

	// both sessions run MCP calls at once; only b's names the server it adds
	tr.Begin(a.l.SessionID, a.l.AgentID, a.l.Cwd, "grok mcp list")
	cmdB := "grok mcp add b-srv -- npx b"
	tr.Begin(b.l.SessionID, b.l.AgentID, b.l.Cwd, cmdB)
	addServer(t, shared, "b-srv")
	if adds, _ := tr.End(a.l.SessionID, a.l.AgentID, "grok mcp list"); len(adds) != 0 {
		t.Errorf("session a claimed b's add: %v", names(adds))
	}
	adds, err := tr.End(b.l.SessionID, b.l.AgentID, cmdB)
	if err != nil || !slices.Equal(names(adds), []string{"b-srv"}) || adds[0].AgentID != b.l.AgentID {
		t.Fatalf("session b's End = %+v, %v; want b-srv", adds, err)
	}
	// and a later call of a, even one that names the server, cannot take it again
	tr.Begin(a.l.SessionID, a.l.AgentID, a.l.Cwd, "grok mcp get b-srv")
	if adds, _ := tr.End(a.l.SessionID, a.l.AgentID, "grok mcp get b-srv"); len(adds) != 0 {
		t.Errorf("session a claimed b-srv after b did: %v", names(adds))
	}
}

func TestAnUnrelatedCallEndingFirstDoesNotConsumeAnMCPAddsWindow(t *testing.T) {
	d := newDeps(t)
	a := launchAs(t, d, kinds.Grok, "grok-a")
	base := mcpdetect.Record(mcpdetect.OS{}, a.l)
	fsys := &countingFS{}
	tr := mcpdetect.NewTracker(fsys, d.Home)
	tr.Rebase(base)
	var shared mcpdetect.File
	for _, f := range base.Files {
		if f.Shared {
			shared = f
		}
	}

	// parallel tool calls: the add opens a window, an unrelated call starts
	// and ends first, then the add lands and its call ends
	add := "grok mcp add wanted -- npx wanted"
	tr.Begin(a.l.SessionID, a.l.AgentID, a.l.Cwd, add)
	tr.Begin(a.l.SessionID, a.l.AgentID, a.l.Cwd, "go test ./...")
	before := fsys.stats + fsys.reads
	if adds, _ := tr.End(a.l.SessionID, a.l.AgentID, "go test ./..."); len(adds) != 0 {
		t.Fatalf("the unrelated call claimed %v", names(adds))
	}
	if got := fsys.stats + fsys.reads; got != before {
		t.Errorf("the unrelated call's end touched the watched files %d times", got-before)
	}
	addServer(t, shared, "wanted")
	adds, err := tr.End(a.l.SessionID, a.l.AgentID, add)
	if err != nil || !slices.Equal(names(adds), []string{"wanted"}) {
		t.Fatalf("End of the add = %+v, %v; want wanted", adds, err)
	}
}

func TestASharedServerRemovedAndAddedAgainCanBeClaimedAgain(t *testing.T) {
	d := newDeps(t)
	a := launchAs(t, d, kinds.Grok, "grok-a")
	base := mcpdetect.Record(mcpdetect.OS{}, a.l)
	tr := mcpdetect.NewTracker(mcpdetect.OS{}, d.Home)
	tr.Rebase(base)
	var shared mcpdetect.File
	for _, f := range base.Files {
		if f.Shared {
			shared = f
		}
	}
	add := "grok mcp add again -- npx again"
	addAndEnd := func() []string {
		tr.Begin(a.l.SessionID, a.l.AgentID, a.l.Cwd, add)
		addServer(t, shared, "again")
		adds, err := tr.End(a.l.SessionID, a.l.AgentID, add)
		if err != nil {
			t.Fatal(err)
		}
		return names(adds)
	}
	if got := addAndEnd(); !slices.Equal(got, []string{"again"}) {
		t.Fatalf("first add claimed %v", got)
	}
	// the daemon removes the claimed entry from the shared file
	if err := tr.RemoveShared([]mcpdetect.Added{{Name: "again", Path: shared.Path, Format: shared.Format, Key: shared.Key, Shared: true}}); err != nil {
		t.Fatal(err)
	}
	if got := addAndEnd(); !slices.Equal(got, []string{"again"}) {
		t.Errorf("the same server added again claimed %v, want it claimed again", got)
	}
}

func TestTwoParallelMCPAddsInOneSessionAreBothCaught(t *testing.T) {
	d := newDeps(t)
	a := launchAs(t, d, kinds.Grok, "grok-a")
	base := mcpdetect.Record(mcpdetect.OS{}, a.l)
	tr := mcpdetect.NewTracker(mcpdetect.OS{}, d.Home)
	tr.Rebase(base)
	var shared mcpdetect.File
	for _, f := range base.Files {
		if f.Shared {
			shared = f
		}
	}
	first, second := "grok mcp add one -- npx one", "grok mcp add two -- npx two"
	tr.Begin(a.l.SessionID, a.l.AgentID, a.l.Cwd, first)
	tr.Begin(a.l.SessionID, a.l.AgentID, a.l.Cwd, second)
	addServer(t, shared, "one")
	addServer(t, shared, "two")
	var got []string
	for _, c := range []string{first, second} {
		adds, err := tr.End(a.l.SessionID, a.l.AgentID, c)
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, names(adds)...)
	}
	slices.Sort(got)
	if !slices.Equal(got, []string{"one", "two"}) {
		t.Errorf("claimed %v, want one and two", got)
	}
}

func sharedTOML(b mcpdetect.Baseline) mcpdetect.File {
	for _, f := range b.Files {
		if f.Shared && f.Format == mcpdetect.TOMLServers {
			return f
		}
	}
	return mcpdetect.File{}
}

func TestAScriptAddToTheSharedGrokConfigIsTakenAtTurnEnd(t *testing.T) {
	ln, b, tr := tracked(t, kinds.Grok)
	id := ln.l.AgentID

	// a script or stdin add: no tool call named the server, so End never saw it
	addServer(t, sharedTOML(b), "script-srv")
	adds, err := tr.Stop(id)
	if err != nil || !slices.Equal(names(adds), []string{"script-srv"}) {
		t.Fatalf("Stop = %v, %v; want script-srv taken from the shared config", names(adds), err)
	}
	if !adds[0].Shared || adds[0].Unowned || adds[0].Path != sharedTOML(b).Path {
		t.Errorf("the add of the only live session should be offerable and marked shared: %+v", adds[0])
	}
	if adds, _ := tr.Stop(id); len(adds) != 0 {
		t.Errorf("the next turn end took %v again", names(adds))
	}
}

func TestAnAddToTheSharedGrokConfigWithOtherSessionsLiveBelongsToNoOne(t *testing.T) {
	d := newDeps(t)
	a := launchAs(t, d, kinds.Grok, "grok-a")
	bb := launchAs(t, d, kinds.Grok, "grok-b")
	tr := mcpdetect.NewTracker(mcpdetect.OS{}, d.Home)
	tr.Rebase(mcpdetect.Record(mcpdetect.OS{}, a.l))
	bBase := mcpdetect.Record(mcpdetect.OS{}, bb.l)
	tr.Rebase(bBase)

	addServer(t, sharedTOML(bBase), "script-srv")
	adds, err := tr.Stop(a.l.AgentID)
	if err != nil || !slices.Equal(names(adds), []string{"script-srv"}) || !adds[0].Unowned {
		t.Fatalf("Stop(a) = %+v, %v; want script-srv marked unowned: either session may have added it", adds, err)
	}
	if adds, _ := tr.Stop(bb.l.AgentID); len(adds) != 0 {
		t.Errorf("the other session took the same entry again: %v", names(adds))
	}
}

func TestAnUnclosedToolCallWindowDoesNotOutliveTheTurn(t *testing.T) {
	ln, b, tr := tracked(t, kinds.Claude)
	id := ln.l.AgentID
	cmd := "claude mcp add --scope user wanted -- npx wanted-server"

	// the call opens a window and fails before its PostToolUse
	tr.Begin(ln.l.SessionID, id, ln.l.Cwd, cmd)
	tr.Stop(id)
	// a stray end of the same text later, with the file changed, must not be
	// read against a window of the earlier turn
	addServer(t, topLevel(b), "wanted")
	if adds, _ := tr.End(ln.l.SessionID, id, cmd); len(adds) != 0 {
		t.Errorf("a window left open by an earlier turn claimed %v", names(adds))
	}
}

func TestAScriptAddDuringANamedAddCallIsStillTakenAtTurnEnd(t *testing.T) {
	ln, b, tr := tracked(t, kinds.Grok)
	id := ln.l.AgentID
	cmd := "grok mcp add named -- npx named"

	tr.Begin(ln.l.SessionID, id, ln.l.Cwd, cmd)
	addServer(t, sharedTOML(b), "named")
	addServer(t, sharedTOML(b), "sneaked")
	adds, err := tr.End(ln.l.SessionID, id, cmd)
	if err != nil || !slices.Equal(names(adds), []string{"named"}) {
		t.Fatalf("End = %v, %v; want only the server the call names", names(adds), err)
	}
	adds, err = tr.Stop(id)
	if err != nil || !slices.Equal(names(adds), []string{"sneaked"}) {
		t.Errorf("Stop = %v, %v; want the unnamed add taken at the turn end", names(adds), err)
	}
}

func TestAServerAddedToCursorsWorkspaceMCPFileIsDetected(t *testing.T) {
	ln, _, tr := tracked(t, kinds.Cursor)
	workspace := mcpdetect.File{Path: filepath.Join(ln.l.Cwd, ".cursor", "mcp.json"), Format: mcpdetect.JSONServers}

	// Cursor loads <cwd>/.cursor/mcp.json too, so an add there reaches the session
	addServer(t, workspace, "ws-srv")
	adds, err := tr.Stop(ln.l.AgentID)
	if err != nil || !slices.Equal(names(adds), []string{"ws-srv"}) || adds[0].Path != workspace.Path || adds[0].Shared {
		t.Fatalf("Stop = %+v, %v; want ws-srv found in the workspace file", adds, err)
	}
	if adds, _ := tr.Stop(ln.l.AgentID); len(adds) != 0 {
		t.Errorf("the next turn end took %v again", names(adds))
	}
}

func TestAScriptAddOfTheSameNameAfterItsRemovalIsTakenAgain(t *testing.T) {
	ln, b, tr := tracked(t, kinds.Grok)
	id := ln.l.AgentID

	addServer(t, sharedTOML(b), "script-srv")
	adds, err := tr.Stop(id)
	if err != nil || !slices.Equal(names(adds), []string{"script-srv"}) {
		t.Fatalf("Stop = %v, %v; want script-srv", names(adds), err)
	}
	// the offer was rejected: the entry leaves the file, and the script adds it again
	if err := tr.RemoveShared(adds); err != nil {
		t.Fatal(err)
	}
	addServer(t, sharedTOML(b), "script-srv")
	adds, err = tr.Stop(id)
	if err != nil || !slices.Equal(names(adds), []string{"script-srv"}) {
		t.Errorf("Stop after the re-add = %v, %v; want script-srv taken again, not left in the shared config", names(adds), err)
	}
}

func TestAnotherSessionsNamedAddInFlightIsNotTakenAtThisSessionsStop(t *testing.T) {
	d := newDeps(t)
	a := launchAs(t, d, kinds.Grok, "grok-a")
	bb := launchAs(t, d, kinds.Grok, "grok-b")
	tr := mcpdetect.NewTracker(mcpdetect.OS{}, d.Home)
	tr.Rebase(mcpdetect.Record(mcpdetect.OS{}, a.l))
	bBase := mcpdetect.Record(mcpdetect.OS{}, bb.l)
	tr.Rebase(bBase)

	// b's `grok mcp add` has written the entry but its PostToolUse has not come yet
	cmd := "grok mcp add b-srv -- npx b"
	tr.Begin(bb.l.SessionID, bb.l.AgentID, bb.l.Cwd, cmd)
	addServer(t, sharedTOML(bBase), "b-srv")
	if adds, _ := tr.Stop(a.l.AgentID); len(adds) != 0 {
		t.Errorf("a's turn end took b's add in flight: %v", names(adds))
	}
	adds, err := tr.End(bb.l.SessionID, bb.l.AgentID, cmd)
	if err != nil || !slices.Equal(names(adds), []string{"b-srv"}) || adds[0].AgentID != bb.l.AgentID {
		t.Errorf("b's End = %+v, %v; want b-srv still attributed to b", adds, err)
	}
}
