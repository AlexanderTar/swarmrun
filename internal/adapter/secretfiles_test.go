package adapter

import (
	"os"
	"path/filepath"
	"testing"
)

func fileMode(t *testing.T, path string) os.FileMode {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return fi.Mode().Perm()
}

// The MCP launch files will carry shared servers' resolved secrets, so each
// ends at 0600 on a fresh launch and when a 0644 copy is already there
// (a Resume, or a file an older Swarm wrote).
func TestAgyMCPConfigEndsPrivateEvenWhenItExistedAt0644(t *testing.T) {
	d := testDeps(t)
	spec := agySpec(t)
	l, err := newAgy(d).Launch(spec)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(l.Env["HOME"], ".gemini", "config", "mcp_config.json")
	if m := fileMode(t, path); m != 0o600 {
		t.Errorf("fresh launch: mcp_config.json mode %o, want 600", m)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := newAgy(d).Launch(spec); err != nil {
		t.Fatal(err)
	}
	if m := fileMode(t, path); m != 0o600 {
		t.Errorf("relaunch over a 0644 copy: mcp_config.json mode %o, want 600", m)
	}
}

func TestCursorMCPConfigEndsPrivateEvenWhenItExistedAt0644(t *testing.T) {
	d := testDeps(t)
	spec := cursorSpec(t)
	path := filepath.Join(d.launchDir(spec.SessionID), "cursor-home", ".cursor", "mcp.json")
	if _, err := newCursor(d).setupEnv(spec); err != nil {
		t.Fatal(err)
	}
	if m := fileMode(t, path); m != 0o600 {
		t.Errorf("fresh launch: mcp.json mode %o, want 600", m)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := newCursor(d).setupEnv(spec); err != nil {
		t.Fatal(err)
	}
	if m := fileMode(t, path); m != 0o600 {
		t.Errorf("relaunch over a 0644 copy: mcp.json mode %o, want 600", m)
	}
}

func TestCodexConfigTomlEndsPrivateWhetherOrNotTrustChanges(t *testing.T) {
	home := t.TempDir()
	cfg := filepath.Join(home, "config.toml")
	if err := os.WriteFile(cfg, []byte("[projects.\"/other\"]\ntrust_level = \"trusted\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cwd := t.TempDir()
	if err := writeCodexTrust(home, cwd); err != nil {
		t.Fatal(err)
	}
	if m := fileMode(t, cfg); m != 0o600 {
		t.Errorf("trust added to a 0644 config.toml: mode %o, want 600", m)
	}
	if err := os.Chmod(cfg, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := writeCodexTrust(home, cwd); err != nil { // already trusted: no rewrite needed
		t.Fatal(err)
	}
	if m := fileMode(t, cfg); m != 0o600 {
		t.Errorf("already-trusted 0644 config.toml: mode %o, want 600", m)
	}
	fresh := t.TempDir()
	if err := writeCodexTrust(fresh, cwd); err != nil {
		t.Fatal(err)
	}
	if m := fileMode(t, filepath.Join(fresh, "config.toml")); m != 0o600 {
		t.Errorf("new config.toml: mode %o, want 600", m)
	}
}
