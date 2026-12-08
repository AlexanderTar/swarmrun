package mcpdetect

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/pelletier/go-toml/v2"

	"github.com/AlexanderTar/swarmrun/internal/kinds"
	"github.com/AlexanderTar/swarmrun/internal/mcpshare"
)

// Tracker finds the servers a session added, by diffing its files against the
// baseline taken at launch. One Tracker serves every session of a daemon: its
// mutex is the lock that serialises attribution on the files sessions share.
type Tracker struct {
	FS   FS
	Home string

	mu      sync.Mutex
	bases   map[string]*Baseline // by agent id, loaded from disk on first use
	windows map[string]*window   // by session id and call text: an open prefiltered tool call
	claimed map[string]bool      // shared-file adds some session already took, while the server stays in the file
}

// window is one prefiltered tool call between its PreToolUse and PostToolUse.
type window struct {
	text  string
	snaps []File // the shared files as they were at PreToolUse
}

// NewTracker is a Tracker over fsys that keeps baselines under home.
func NewTracker(fsys FS, home string) *Tracker {
	return &Tracker{FS: fsys, Home: home, bases: map[string]*Baseline{}, windows: map[string]*window{}, claimed: map[string]bool{}}
}

// Rebase makes b the baseline of its agent, in memory (Save puts it on disk).
func (t *Tracker) Rebase(b Baseline) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.bases[b.AgentID] = &b
	t.clearWindows(b.SessionID)
}

// clearWindows forgets a session's open tool-call windows: a call whose
// PostToolUse never came (it failed, or the session ended) would otherwise
// keep a snapshot of a past turn for any later call of the same text to read.
func (t *Tracker) clearWindows(sessionID string) {
	maps.DeleteFunc(t.windows, func(k string, _ *window) bool { return strings.HasPrefix(k, sessionID+"\x00") })
}

// Drop forgets an agent's baseline, in memory and on disk.
func (t *Tracker) Drop(agentID string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.bases, agentID)
	_ = os.Remove(path(t.Home, agentID))
}

// base is the agent's baseline, loaded from disk when this process has not
// seen it (after a daemon restart). nil when the agent has none.
func (t *Tracker) base(agentID string) *Baseline {
	if b, ok := t.bases[agentID]; ok {
		return b
	}
	b, ok, err := Load(t.Home, agentID)
	if err != nil || !ok {
		return nil
	}
	t.bases[agentID] = &b
	return &b
}

// prefilter says whether a tool call's text touches MCP config: it mentions
// "mcp" or the name of a watched file. Everything else leaves the files alone.
func prefilter(b *Baseline, text string) bool {
	if strings.Contains(strings.ToLower(text), "mcp") {
		return true
	}
	for _, f := range b.Files {
		if strings.Contains(text, filepath.Base(f.Path)) {
			return true
		}
	}
	return false
}

// Begin is a session's PreToolUse. When the call's text touches MCP config it
// snapshots the shared files, so End can tell what the call itself changed.
// cwd is the directory the tool runs in: a Claude `mcp add` there files its
// server under that project.
func (t *Tracker) Begin(sessionID, agentID, cwd, text string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	b := t.base(agentID)
	if b == nil || b.SessionID != sessionID || !prefilter(b, text) {
		return
	}
	w := &window{text: text}
	watched := slices.Clone(b.Files)
	if b.Kind == kinds.Claude && cwd != "" {
		known := false
		for _, f := range b.Files {
			known = known || f.Format == ClaudeProject && f.Key == cwd
		}
		if !known {
			watched = append(watched, File{Path: userClaude(b), Format: ClaudeProject, Key: cwd, Shared: true})
		}
	}
	for i, f := range watched {
		if !f.Shared {
			continue
		}
		cur, _, err := Observe(t.FS, f)
		if err != nil {
			continue
		}
		w.snaps = append(w.snaps, cur)
		// a shared TOML file keeps its launch baseline: an add no call named
		// must still be new to the turn end's diff
		if i < len(b.Files) && f.Format != TOMLServers {
			b.Files[i] = cur
		}
	}
	t.windows[windowKey(sessionID, text)] = w
}

// windowKey names an open call: a session's parallel calls each keep their own
// window, and End finds the one whose text it was given.
func windowKey(sessionID, text string) string { return sessionID + "\x00" + text }

// userClaude is the path of the user's ~/.claude.json among a baseline's files.
func userClaude(b *Baseline) string {
	for _, f := range b.Files {
		if f.Format == ClaudeProject {
			return f.Path
		}
	}
	return ""
}

// End is the matching PostToolUse. It reports the servers new in the agent's
// own files, and the servers new in a shared file that this call's text names
// and no other session took. Only the call Begin opened the window for closes
// it: tools run in parallel, so another call's end must neither read a file
// nor consume the window. A shared-file add is attributed only when the call
// names the server; one made some other way (a script, JSON on stdin) is left
// to the next turn's diff of the agent's own files and never claimed.
func (t *Tracker) End(sessionID, agentID, text string) ([]Added, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	w := t.windows[windowKey(sessionID, text)]
	if w == nil {
		return nil, nil
	}
	delete(t.windows, windowKey(sessionID, text))
	b := t.base(agentID)
	if b == nil || b.SessionID != sessionID {
		return nil, nil
	}
	adds, errs := t.diffOwn(b)
	call := w.text + "\n" + text
	for _, snap := range w.snaps {
		cur, entries, err := Observe(t.FS, snap)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		t.releaseGone(snap, entries)
		for name, e := range entries {
			if _, had := snap.Servers[name]; had || !strings.Contains(call, name) {
				continue
			}
			key := claimKey(snap, name)
			if t.claimed[key] {
				continue
			}
			t.claimed[key] = true
			adds = append(adds, Added{Name: name, Entry: e, Path: snap.Path, Format: snap.Format, Key: snap.Key, Shared: true, AgentID: agentID})
		}
		for i := range b.Files {
			if b.Files[i].Path == cur.Path && b.Files[i].Format == cur.Format && b.Files[i].Key == cur.Key && cur.Format != TOMLServers {
				b.Files[i] = cur
			}
		}
	}
	t.save(b)
	return adds, joinErrs(errs)
}

// Stop reports the servers new in the agent's own files since the last look,
// and the servers new in a shared TOML file (Grok's shared config, meant to
// hold only swarm) that no tool call named: a script or stdin add leaves
// nothing for End to attribute, and would load in every Grok agent unapproved.
// It is the diff for a turn end, the sweep before a home is reclaimed, and the
// capture before a resume rewrites a config. Open tool-call windows end here.
// Other shared files (the user's ~/.claude.json) are left to End.
func (t *Tracker) Stop(agentID string) ([]Added, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	b := t.base(agentID)
	if b == nil {
		return nil, nil
	}
	t.clearWindows(b.SessionID)
	adds, errs := t.diffOwn(b)
	sharedAdds, sharedErrs := t.diffSharedTOML(b)
	t.save(b)
	return append(adds, sharedAdds...), joinErrs(append(errs, sharedErrs...))
}

// diffSharedTOML reports the new servers of the baseline's shared TOML files
// that no session claimed. With no other session watching the file the add is
// this session's; otherwise any of them may have made it and it is Unowned.
func (t *Tracker) diffSharedTOML(b *Baseline) ([]Added, []error) {
	var adds []Added
	var errs []error
	for _, f := range b.Files {
		if !f.Shared || f.Format != TOMLServers {
			continue
		}
		_, entries, err := Observe(t.FS, f)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		t.releaseGone(f, entries)
		unowned := t.othersWatch(b, f.Path)
		for name, e := range entries {
			if _, had := f.Servers[name]; had || name == "swarm" || t.inFlight(b, f.Path, name) {
				continue
			}
			key := claimKey(f, name)
			if t.claimed[key] {
				continue
			}
			t.claimed[key] = true
			adds = append(adds, Added{Name: name, Entry: e, Path: f.Path, Format: f.Format, Key: f.Key, Shared: true, AgentID: b.AgentID, Unowned: unowned})
		}
		// the baseline stays the launch one: an entry taken out of the file and
		// added again (a rejected offer, a script) must still be new next time.
		// The claims keep one add from being reported twice.
	}
	return adds, errs
}

// inFlight says whether another session has an open tool-call window on the
// shared file at path whose call names the server: that session's End will
// attribute it, so this session's turn end must leave it in the file.
func (t *Tracker) inFlight(b *Baseline, path, name string) bool {
	for k, w := range t.windows {
		if !strings.HasPrefix(k, b.SessionID+"\x00") && strings.Contains(w.text, name) &&
			slices.ContainsFunc(w.snaps, func(f File) bool { return f.Path == path }) {
			return true
		}
	}
	return false
}

// othersWatch says whether a session other than b's has the shared file at
// path in its baseline, among the baselines in memory and those on disk.
func (t *Tracker) othersWatch(b *Baseline, path string) bool {
	watches := func(o *Baseline) bool {
		return slices.ContainsFunc(o.Files, func(f File) bool { return f.Shared && f.Path == path })
	}
	for id, o := range t.bases {
		if id != b.AgentID && watches(o) {
			return true
		}
	}
	files, _ := filepath.Glob(filepath.Join(t.Home, "run", "mcp", "*.json"))
	for _, f := range files {
		id := strings.TrimSuffix(filepath.Base(f), ".json")
		if _, loaded := t.bases[id]; loaded || id == b.AgentID {
			continue
		}
		if o, ok, err := Load(t.Home, id); err == nil && ok && watches(&o) {
			return true
		}
	}
	return false
}

// claimKey names one server of one shared file in the claimed set.
func claimKey(f File, name string) string {
	return strings.Join([]string{f.Path, string(f.Format), f.Key, name}, "|")
}

// releaseGone lets any session claim again a server that left the file.
func (t *Tracker) releaseGone(f File, entries map[string]Entry) {
	prefix := claimKey(f, "")
	for k := range t.claimed {
		if name, ok := strings.CutPrefix(k, prefix); ok {
			if _, there := entries[name]; !there {
				delete(t.claimed, k)
			}
		}
	}
}

// diffOwn observes every non-shared file, reports its new servers and moves
// the baseline on. A file that does not parse (an agent mid-write) is left as
// it was, so the next look reads it again.
func (t *Tracker) diffOwn(b *Baseline) ([]Added, []error) {
	var adds []Added
	var errs []error
	for i, f := range b.Files {
		if f.Shared {
			continue
		}
		cur, entries, err := Observe(t.FS, f)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		for name := range cur.Servers {
			if _, had := f.Servers[name]; !had {
				adds = append(adds, Added{Name: name, Entry: entries[name], Path: f.Path, Format: f.Format, Key: f.Key, AgentID: b.AgentID})
			}
		}
		b.Files[i] = cur
	}
	return adds, errs
}

// save writes the baseline back, so a restart does not report an add twice.
func (t *Tracker) save(b *Baseline) {
	_ = Save(t.Home, *b) // best effort: a failure costs a repeat report, which the store refuses as a duplicate
}

// RemoveShared deletes adds found in a shared TOML file from it: Grok's shared
// config is meant to hold only swarm, and an add left there would reach every
// other Grok agent. It runs under the tracker's lock, so two sessions never
// rewrite the file at once.
func (t *Tracker) RemoveShared(adds []Added) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	byPath := map[string][]string{}
	for _, a := range adds {
		if a.Shared && a.Format == TOMLServers {
			byPath[a.Path] = append(byPath[a.Path], a.Name)
			// the entry is leaving the file, so any session may add it again
			delete(t.claimed, claimKey(File{Path: a.Path, Format: a.Format, Key: a.Key}, a.Name))
		}
	}
	var errs []error
	for p, ns := range byPath {
		raw, err := t.FS.ReadFile(p)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		doc := map[string]any{}
		if err := toml.Unmarshal(raw, &doc); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", p, err))
			continue
		}
		tbl, _ := doc["mcp_servers"].(map[string]any)
		maps.DeleteFunc(tbl, func(k string, _ any) bool { return slices.Contains(ns, k) })
		out, err := toml.Marshal(doc)
		if err == nil {
			err = mcpshare.WriteSecretFile(p, out)
		}
		if err != nil {
			errs = append(errs, err)
		}
	}
	return joinErrs(errs)
}

func joinErrs(errs []error) error {
	if len(errs) == 0 {
		return nil
	}
	return fmt.Errorf("mcpdetect: %w", errors.Join(errs...))
}
