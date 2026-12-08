package adapter

import (
	"os"
	"path/filepath"
	"testing"
)

// Claude keeps a conversation per session id under ~/.claude/projects, and
// writes nothing for a session cut off before its first turn.
func TestClaudeHasConversationOnlyForASavedTranscript(t *testing.T) {
	t.Parallel()
	d := testDeps(t)
	c := newClaude(d)
	// A cwd with dots and underscores: Claude maps every non-alphanumeric
	// char to "-", so the folder name is not just the path with "/" swapped.
	cwd := filepath.Join(t.TempDir(), "my_repo.v2")
	if err := os.MkdirAll(cwd, 0o755); err != nil {
		t.Fatal(err)
	}
	if c.HasConversation(cwd, "saved-id") {
		t.Fatal("no transcript yet, but HasConversation = true")
	}
	path := ClaudeTranscriptPath(d.UserHome, cwd, "saved-id")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !c.HasConversation(cwd, "saved-id") {
		t.Fatal("transcript saved, but HasConversation = false")
	}
	if c.HasConversation(cwd, "other-id") {
		t.Fatal("another session's id must not count as a saved conversation")
	}
}
