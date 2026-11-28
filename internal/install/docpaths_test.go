package install_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// repoRoots are the top-level entries a backticked path must start with to count
// as repo-rooted. Home paths (~/...), absolute paths, globs and <placeholders>
// are not checked.
var repoRoots = []string{"internal/", "cmd/", "web/", "apps/", "docs/", "assets/", "scripts/", "skills/", "relay/", "testdata/"}

// TestDocPathsExist keeps the README and the new-agent runbook from naming files
// that moved or never existed.
func TestDocPathsExist(t *testing.T) {
	span := regexp.MustCompile("`([^`\\s]+)`")
	for _, doc := range []string{"README.md", "docs/adding-an-agent-kind.md"} {
		body, err := os.ReadFile(filepath.Join("..", "..", doc))
		if err != nil {
			t.Fatalf("%s: %v", doc, err)
		}
		checked := 0
		for _, m := range span.FindAllStringSubmatch(string(body), -1) {
			p := strings.TrimRight(m[1], ".,;:")
			if !isRepoPath(p) {
				continue
			}
			checked++
			if _, err := os.Stat(filepath.Join("..", "..", p)); err != nil {
				t.Errorf("%s names %s, which does not exist", doc, p)
			}
		}
		if checked == 0 {
			t.Errorf("%s: no repo paths found; the path matcher is broken", doc)
		}
	}
}

func isRepoPath(p string) bool {
	if strings.ContainsAny(p, "*<>$(){}|=") {
		return false
	}
	for _, r := range repoRoots {
		if strings.HasPrefix(p, r) {
			return true
		}
	}
	return p == "README.md" || p == "AGENTS.md"
}
