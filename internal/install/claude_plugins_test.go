package install_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"testing"

	"github.com/AlexanderTar/swarmrun/internal/install"
)

func writeClaudePlugins(t *testing.T, home, body string) {
	t.Helper()
	p := filepath.Join(home, ".claude", "plugins", "installed_plugins.json")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func writeClaudeSettings(t *testing.T, home, body string) {
	t.Helper()
	p := filepath.Join(home, ".claude", "settings.json")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func mkPluginDir(t *testing.T, home, name string) string {
	t.Helper()
	p := filepath.Join(home, name)
	if err := os.MkdirAll(p, 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func writeClaudePluginsDoc(t *testing.T, home string, plugins map[string]any) {
	t.Helper()
	body, err := json.Marshal(map[string]any{"version": 2, "plugins": plugins})
	if err != nil {
		t.Fatal(err)
	}
	writeClaudePlugins(t, home, string(body))
}

// ClaudePluginDirs returns the install dir of each user-scope plugin from the
// superpowers marketplace that suits every agent kind and is not disabled.
func TestClaudePluginDirs(t *testing.T) {
	user := func(dir string) []any { return []any{map[string]any{"scope": "user", "installPath": dir}} }
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, home string) (want []string)
	}{
		{"a user-scope plugin from the marketplace qualifies", func(t *testing.T, home string) []string {
			dir := mkPluginDir(t, home, "sp")
			writeClaudePluginsDoc(t, home, map[string]any{"superpowers@superpowers-marketplace": user(dir)})
			writeClaudeSettings(t, home, `{"enabledPlugins":{"superpowers@superpowers-marketplace":true}}`)
			return []string{dir}
		}},
		{"other marketplaces are left out", func(t *testing.T, home string) []string {
			sp, cx := mkPluginDir(t, home, "sp"), mkPluginDir(t, home, "cx")
			writeClaudePluginsDoc(t, home, map[string]any{
				"superpowers@superpowers-marketplace": user(sp),
				"context7@claude-plugins-official":    user(cx),
			})
			return []string{sp}
		}},
		{"a skip-always plugin is left out", func(t *testing.T, home string) []string {
			dev, sp := mkPluginDir(t, home, "dev"), mkPluginDir(t, home, "sp")
			writeClaudePluginsDoc(t, home, map[string]any{
				"superpowers-dev@superpowers-marketplace": user(dev),
				"superpowers@superpowers-marketplace":     user(sp),
			})
			return []string{sp}
		}},
		{"an explicitly disabled plugin is left out", func(t *testing.T, home string) []string {
			writeClaudePluginsDoc(t, home, map[string]any{"superpowers@superpowers-marketplace": user(mkPluginDir(t, home, "sp"))})
			writeClaudeSettings(t, home, `{"enabledPlugins":{"superpowers@superpowers-marketplace":false}}`)
			return nil
		}},
		{"a non-user scope is left out", func(t *testing.T, home string) []string {
			sp := mkPluginDir(t, home, "sp")
			writeClaudePluginsDoc(t, home, map[string]any{"superpowers@superpowers-marketplace": []any{
				map[string]any{"scope": "project", "installPath": sp}}})
			return nil
		}},
		{"missing files give nothing", func(*testing.T, string) []string { return nil }},
		{"a malformed plugins file gives nothing", func(t *testing.T, home string) []string {
			writeClaudePlugins(t, home, `{"version":2,"plugins":`)
			return nil
		}},
		{"only the plugins that suit every agent kind are kept", func(t *testing.T, home string) []string {
			sp, es := mkPluginDir(t, home, "sp"), mkPluginDir(t, home, "es")
			writeClaudePluginsDoc(t, home, map[string]any{
				"superpowers@superpowers-marketplace":       user(sp),
				"elements-of-style@superpowers-marketplace": user(es),
				"double-shot-latte@superpowers-marketplace": user(mkPluginDir(t, home, "dsl")),
				"episodic-memory@superpowers-marketplace":   user(mkPluginDir(t, home, "em")),
			})
			want := []string{es, sp}
			sort.Strings(want) // ClaudePluginDirs sorts its output
			return want
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			want := tc.setup(t, home)
			if got := install.ClaudePluginDirs(home); !(len(got) == 0 && len(want) == 0) && !reflect.DeepEqual(got, want) {
				t.Fatalf("ClaudePluginDirs() = %q, want %q", got, want)
			}
		})
	}
}

func TestClaudePluginDirsSkipsMissingInstallPath(t *testing.T) {
	home := t.TempDir()
	valid := filepath.Join(home, "present")
	if err := os.MkdirAll(valid, 0o755); err != nil {
		t.Fatal(err)
	}
	filePath := filepath.Join(home, "file")
	if err := os.WriteFile(filePath, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(home, "absent")
	doc := map[string]any{
		"version": 2,
		"plugins": map[string]any{
			"superpowers@superpowers-marketplace": []any{
				map[string]any{"scope": "user", "installPath": valid},
				map[string]any{"scope": "user", "installPath": missing},
				map[string]any{"scope": "user", "installPath": filePath},
			},
		},
	}
	body, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	writeClaudePlugins(t, home, string(body))
	got := install.ClaudePluginDirs(home)
	want := []string{valid}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ClaudePluginDirs() = %q, want %q (missing dir and file out)", got, want)
	}
}
