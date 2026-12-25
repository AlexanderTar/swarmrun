// Package mcpdetect finds the MCP servers an agent added to its own config
// while it ran, so Swarm can share them. It knows which files each agent kind
// reads its servers from (Watched), records their state at launch (Record),
// and later reports the servers that are new (Diff). It never stores
// anything: the share policy lives in internal/runtime.
package mcpdetect

import (
	"io/fs"
	"os"
	"path/filepath"

	"github.com/AlexanderTar/swarmrun/internal/adapter"
	"github.com/AlexanderTar/swarmrun/internal/grokhome"
	"github.com/AlexanderTar/swarmrun/internal/kinds"
)

// Format says where in a file the server table is.
type Format string

const (
	// JSONServers is a JSON file with a top-level "mcpServers" object.
	JSONServers Format = "json"
	// TOMLServers is a TOML file with an [mcp_servers] table.
	TOMLServers Format = "toml"
	// ClaudeProject is ~/.claude.json's projects[Key].mcpServers.
	ClaudeProject Format = "claude-project"
)

// File is one watched file and what it held when last looked at. The server
// table is kept as one hash per server name, never as content, so a baseline
// file holds no secret.
type File struct {
	Path   string `json:"path"`
	Format Format `json:"format"`
	// Key is the cwd a ClaudeProject entry is filed under.
	Key string `json:"key,omitempty"`
	// Shared marks a file other sessions write too (the user's ~/.claude.json
	// top level, Grok's shared config): its new entries count as a session's
	// own only inside that session's own tool call.
	Shared  bool   `json:"shared,omitempty"`
	Exists  bool   `json:"exists"`
	MTimeNS int64  `json:"mtime_ns,omitempty"`
	Size    int64  `json:"size,omitempty"`
	Hash    string `json:"hash,omitempty"`
	// Servers is server name -> hash of its entry.
	Servers map[string]string `json:"servers,omitempty"`
}

// Layout is what locates one session's files.
type Layout struct {
	Kind                               kinds.AgentKind
	Home, UserHome                     string // the Swarm home and the user's home
	AgentID, AgentName, SessionID, Cwd string
}

// Watched lists the files a session of l.Kind can add servers to, as empty
// descriptors (Exists false).
func Watched(l Layout) []File {
	launch := filepath.Join(l.Home, "run", "launch", l.SessionID) // adapter.Deps.launchDir
	switch l.Kind {
	case kinds.Claude:
		claudeJSON := filepath.Join(l.UserHome, ".claude.json")
		files := []File{{Path: filepath.Join(l.Cwd, ".mcp.json"), Format: JSONServers}}
		for _, key := range cwdKeys(l.Cwd) {
			files = append(files, File{Path: claudeJSON, Format: ClaudeProject, Key: key})
		}
		return append(files, File{Path: claudeJSON, Format: JSONServers, Shared: true})
	case kinds.Codex:
		return []File{{Path: filepath.Join(adapter.CodexHomeDir(l.Home, l.AgentID), "config.toml"), Format: TOMLServers}}
	case kinds.Agy:
		return []File{{Path: filepath.Join(launch, "agy-home", ".gemini", "config", "mcp_config.json"), Format: JSONServers}}
	case kinds.Cursor:
		return []File{
			{Path: filepath.Join(launch, "cursor-home", ".cursor", "mcp.json"), Format: JSONServers},
			{Path: filepath.Join(l.Cwd, ".cursor", "mcp.json"), Format: JSONServers}, // the workspace file Cursor loads too
		}
	case kinds.Muse:
		return []File{{Path: filepath.Join(launch, "muse-config", "muse", "settings.json"), Format: JSONServers}}
	case kinds.Grok:
		return []File{
			{Path: filepath.Join(l.Cwd, ".grok", "config.toml"), Format: TOMLServers},
			{Path: filepath.Join(grokhome.Dir(l.Home), "config.toml"), Format: TOMLServers, Shared: true},
		}
	}
	return nil
}

// cwdKeys is the cwd and its realpath, the two keys ~/.claude.json may file a
// project under.
func cwdKeys(cwd string) []string {
	keys := []string{cwd}
	if real, err := filepath.EvalSymlinks(cwd); err == nil && real != cwd {
		keys = append(keys, real)
	}
	return keys
}

// FS is the slice of the filesystem detection reads, so a test can count reads.
type FS interface {
	Stat(path string) (fs.FileInfo, error)
	ReadFile(path string) ([]byte, error)
}

// OS is FS over the real filesystem.
type OS struct{}

func (OS) Stat(p string) (fs.FileInfo, error) { return os.Stat(p) }
func (OS) ReadFile(p string) ([]byte, error)  { return os.ReadFile(p) }

// Added is a server found in a watched file that the baseline did not have.
type Added struct {
	Name  string
	Entry Entry
	// Path, Format and Key say where it was found; Shared is set for a file
	// other sessions write too.
	Path    string
	Format  Format
	Key     string
	Shared  bool
	AgentID string
	// Unowned marks a shared-file add found at a turn end with other sessions
	// live: any of them may have made it, so it is removed but never offered.
	Unowned bool
}
