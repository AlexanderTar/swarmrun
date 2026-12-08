package install

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// toolDir is a folder holding an empty executable for each name.
func toolDir(t *testing.T, names ...string) string {
	t.Helper()
	dir := t.TempDir()
	for _, n := range names {
		if err := os.WriteFile(filepath.Join(dir, n), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func envByName(checks []Check) map[string]Check {
	m := map[string]Check{}
	for _, c := range checks {
		m[c.Name] = c
	}
	return m
}

func envConfig(t *testing.T, manager ServiceManager, path string) Config {
	t.Helper()
	cfg := Config{Home: t.TempDir(), Manager: manager, Path: "/nonexistent"}
	if err := cfg.RecordSource(t.TempDir(), path); err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestCheckEnvLooksOnTheRecordedPathNotTheCallers(t *testing.T) {
	t.Setenv("PATH", toolDir(t, "pnpm", "go", "git", "make", "node")) // the shell has everything; the helper's PATH does not
	helperPath := toolDir(t, "go", "git", "make", "node")
	got := envByName(envConfig(t, Systemd, helperPath).CheckSelfUpdateEnv(context.Background(), nil))
	if !got["go"].OK || got["go"].Detail != filepath.Join(helperPath, "go") {
		t.Errorf("go = %+v, want it found on the recorded PATH", got["go"])
	}
	if got["pnpm"].OK {
		t.Errorf("pnpm = %+v: the shell has it but the helper's PATH does not", got["pnpm"])
	}
	if _, has := got["swift"]; has {
		t.Errorf("swift is checked on Linux, where there is no menu bar app")
	}
}

func TestCheckEnvReportsTheSigningIdentityOnAMac(t *testing.T) {
	path := toolDir(t, "go", "pnpm", "node", "git", "make", "swift", "codesign")
	for name, tc := range map[string]struct {
		out string
		ok  bool
	}{
		"Swarm Dev present": {`  1) ABCDEF "Swarm Dev"` + "\n     1 valid identities found\n", true},
		"no identity":       {"     0 valid identities found\n", false},
	} {
		t.Run(name, func(t *testing.T) {
			run := func(_ context.Context, cmd string, args ...string) ([]byte, error) {
				if cmd != "security" {
					t.Fatalf("ran %s %v", cmd, args)
				}
				return []byte(tc.out), nil
			}
			checks := envConfig(t, Launchd, path).CheckSelfUpdateEnv(context.Background(), run)
			got := envByName(checks)
			if got["signing identity"].OK != tc.ok || got["signing identity"].Detail == "" {
				t.Fatalf("signing identity = %+v, want ok = %v with a detail", got["signing identity"], tc.ok)
			}
			if !got["swift"].OK {
				t.Errorf("swift = %+v", got["swift"])
			}
		})
	}
}
