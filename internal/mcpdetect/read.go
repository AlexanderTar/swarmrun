package mcpdetect

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"

	"github.com/pelletier/go-toml/v2"
)

// Entry is one server as the agent's own config spells it.
type Entry = map[string]any

// Observe returns f with its current state, and the entries it holds. A file
// that is missing comes back with Exists false and no entries; one that
// cannot be parsed (an agent mid-write) comes back with its stat but no
// servers and an error, so the caller can try again later.
//
// prev is the state last seen. When mtime and size are unchanged, nothing is
// read or parsed: the second result is nil and the first is prev unchanged.
func Observe(fsys FS, prev File) (File, map[string]Entry, error) {
	fi, err := fsys.Stat(prev.Path)
	if errors.Is(err, fs.ErrNotExist) {
		prev.Exists, prev.MTimeNS, prev.Size, prev.Hash, prev.Servers = false, 0, 0, "", nil
		return prev, nil, nil
	}
	if err != nil {
		return prev, nil, err
	}
	if prev.Exists && fi.ModTime().UnixNano() == prev.MTimeNS && fi.Size() == prev.Size {
		return prev, nil, nil
	}
	raw, err := fsys.ReadFile(prev.Path)
	if err != nil {
		return prev, nil, err
	}
	sum := sha256.Sum256(raw)
	cur := prev
	cur.Exists, cur.MTimeNS, cur.Size, cur.Hash = true, fi.ModTime().UnixNano(), fi.Size(), hex.EncodeToString(sum[:])
	entries, err := parseServers(prev, raw)
	if err != nil {
		cur.Servers = nil
		return cur, nil, err
	}
	cur.Servers = make(map[string]string, len(entries))
	for name, e := range entries {
		cur.Servers[name] = entryHash(e)
	}
	return cur, entries, nil
}

// entryHash is the hash of one entry's canonical JSON (Go sorts map keys).
func entryHash(e Entry) string {
	b, _ := json.Marshal(e)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func parseServers(f File, raw []byte) (map[string]Entry, error) {
	switch f.Format {
	case TOMLServers:
		var doc struct {
			Servers map[string]Entry `toml:"mcp_servers"`
		}
		if err := toml.Unmarshal(raw, &doc); err != nil {
			return nil, fmt.Errorf("%s: %w", f.Path, err)
		}
		return doc.Servers, nil
	case JSONServers:
		var doc struct {
			Servers map[string]Entry `json:"mcpServers"`
		}
		if err := json.Unmarshal(raw, &doc); err != nil {
			return nil, fmt.Errorf("%s: %w", f.Path, err)
		}
		return doc.Servers, nil
	case ClaudeProject:
		var doc struct {
			Projects map[string]json.RawMessage `json:"projects"`
		}
		if err := json.Unmarshal(raw, &doc); err != nil {
			return nil, fmt.Errorf("%s: %w", f.Path, err)
		}
		var proj struct {
			Servers map[string]Entry `json:"mcpServers"`
		}
		if p := doc.Projects[f.Key]; len(p) > 0 {
			if err := json.Unmarshal(p, &proj); err != nil {
				return nil, fmt.Errorf("%s projects[%s]: %w", f.Path, f.Key, err)
			}
		}
		return proj.Servers, nil
	}
	return nil, fmt.Errorf("mcpdetect: unknown format %q", f.Format)
}
