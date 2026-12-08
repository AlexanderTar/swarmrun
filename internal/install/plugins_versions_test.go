package install_test

import (
	"context"
	"maps"
	"testing"

	"github.com/AlexanderTar/swarmrun/internal/execx"
	"github.com/AlexanderTar/swarmrun/internal/install"
)

func TestVersionsListsOnlyThePluginsSwarmKeepsUpToDate(t *testing.T) {
	for _, tc := range []struct {
		kind install.Kind
		cmd  string
		out  string
		want map[string]string
	}{
		{install.KindClaude, "claude plugin list --json", string(capture(t, "claude-plugin-list.json")), map[string]string{
			"claude-session-driver": "4.0.0", "double-shot-latte": "1.2.0", "elements-of-style": "1.0.0", "episodic-memory": "1.6.0",
			"private-journal-mcp": "2.0.1", "superpowers-chrome": "3.0.5", "superpowers-developing-for-claude-code": "0.3.1",
			"superpowers-lab": "0.5.0", "superpowers": "6.3.0"}},
		{install.KindCodex, "codex plugin list", string(capture(t, "codex-plugin-list.txt")), map[string]string{"superpowers": "7.0.2"}},
		{install.KindMuse, "muse plugins list --json", string(capture(t, "muse-plugins-list.json")), map[string]string{"superpowers": "7.0.2"}},
		{install.KindCursor, "", "", nil},
	} {
		t.Run(string(tc.kind), func(t *testing.T) {
			p := updaterWith(t, fakeHome(t), &execx.Fake{Responses: map[string]execx.Result{tc.cmd: {Out: tc.out}}})
			got := p.Versions(context.Background(), tc.kind)
			if !maps.Equal(got, tc.want) {
				t.Fatalf("versions = %v, want %v", got, tc.want)
			}
		})
	}
}
