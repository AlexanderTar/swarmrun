package install

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// KindUpdateState is what the hourly updater remembers about one kind. It is
// the file swarm doctor reads and the backoff the next daemon start resumes.
type KindUpdateState struct {
	LastAttempt   time.Time         `json:"last_attempt,omitzero"`
	LastSuccess   time.Time         `json:"last_success,omitzero"`
	Versions      map[string]string `json:"versions,omitempty"`
	Error         string            `json:"error,omitempty"`
	DeferredSince time.Time         `json:"deferred_since,omitzero"` // since when a running agent has held the update back
	NextAttempt   time.Time         `json:"next_attempt,omitzero"`   // no attempt before this (backoff)
	Failures      int               `json:"failures,omitempty"`      // consecutive failed passes
}

// PluginUpdateState is the whole file, by kind.
type PluginUpdateState struct {
	Kinds map[Kind]*KindUpdateState `json:"kinds"`
}

// PluginUpdateStatePath is the state file under the Swarm home.
func PluginUpdateStatePath(home string) string {
	return filepath.Join(home, "state", "plugin-updates.json")
}

// ReadPluginUpdateState reads the state file. A missing file is an empty state;
// an unreadable one is an error together with a usable empty state.
func ReadPluginUpdateState(home string) (PluginUpdateState, error) {
	st := PluginUpdateState{Kinds: map[Kind]*KindUpdateState{}}
	b, err := os.ReadFile(PluginUpdateStatePath(home))
	if errors.Is(err, fs.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return st, err
	}
	var got PluginUpdateState
	if err := json.Unmarshal(b, &got); err != nil {
		return st, fmt.Errorf("%s: %w", PluginUpdateStatePath(home), err)
	}
	if got.Kinds != nil {
		st.Kinds = got.Kinds
	}
	return st, nil
}

// WritePluginUpdateState replaces the file atomically: the new content goes to
// a temp file beside it, which is then renamed over it, so a reader (swarm
// doctor) or a crash never sees half a file.
func WritePluginUpdateState(home string, st PluginUpdateState) error {
	path := PluginUpdateStatePath(home)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".plugin-updates-*.tmp") // 0600
	if err != nil {
		return err
	}
	_, err = tmp.Write(append(b, '\n'))
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		os.Remove(tmp.Name())
	}
	return err
}

// Versions reads the versions of the plugins Swarm keeps up to date for k, by
// plugin name, from the agent's own list. It is empty for a kind whose list
// carries no versions, or when the list cannot be read.
func (p Plugins) Versions(ctx context.Context, k Kind) map[string]string {
	var installed []InstalledPlugin
	switch k {
	case KindClaude:
		out, err := p.run(ctx, "claude", "plugin", "list", "--json")
		if err != nil {
			return nil
		}
		installed, _ = ParseClaudePluginList(out)
	case KindCodex:
		out, err := p.run(ctx, "codex", "plugin", "list")
		if err != nil {
			return nil
		}
		installed = ParseCodexPluginList(out)
	case KindMuse:
		out, err := p.run(ctx, "muse", "plugins", "list", "--json")
		if err != nil {
			return nil
		}
		installed, _ = ParseMusePluginList(out)
	case KindAgy:
		installed, _ = p.agyInstalled(ctx)
	}
	anySource := k == KindMuse || k == KindAgy // agy has no marketplaces
	versions := map[string]string{}
	for _, pl := range managed(k, installed, func(pl InstalledPlugin) bool { return anySource || fromSwarmMarketplace(pl) }) {
		if pl.Version != "" {
			versions[pl.Name] = pl.Version
		}
	}
	if len(versions) == 0 {
		return nil
	}
	return versions
}
