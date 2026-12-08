package install_test

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strings"
	"testing"

	"github.com/AlexanderTar/swarmrun/internal/execx"
	"github.com/AlexanderTar/swarmrun/internal/install"
)

// `codex plugin list` prints every entry of every marketplace (about 8,800
// lines for OpenAI's catalog), and install.log reached 50 MB. A command's log
// entry keeps its argv, its exit status and the last 20 lines of output.
func TestInstallLogKeepsOnlyTheArgvTheExitStatusAndTheLastTwentyLines(t *testing.T) {
	var out strings.Builder
	for i := 1; i <= 300; i++ {
		fmt.Fprintf(&out, "catalog entry %d\n", i)
	}
	f := &execx.Fake{Responses: map[string]execx.Result{"codex plugin list": {Out: out.String()}}}
	var log bytes.Buffer
	srv := marketplaceServer(t)
	p := install.Plugins{Cfg: fakeHome(t), Run: f.Runner(), HTTP: srv.Client(), MarketplaceURL: srv.URL, Log: &log}
	p.Update(context.Background(), []install.Kind{install.KindCodex}, never)

	got := log.String()
	if !strings.Contains(got, "codex plugin list") {
		t.Errorf("the log lost the argv:\n%s", got)
	}
	if !strings.Contains(got, "exit 0") {
		t.Errorf("the log lost the exit status:\n%s", got)
	}
	for _, kept := range []string{"catalog entry 300\n", "catalog entry 281\n"} {
		if !strings.Contains(got, kept) {
			t.Errorf("the last 20 lines must be kept, missing %q", kept)
		}
	}
	for _, dropped := range []string{"catalog entry 280\n", "catalog entry 1\n"} {
		if strings.Contains(got, dropped) {
			t.Errorf("an earlier line was kept: %q", dropped)
		}
	}
}

func TestInstallLogRecordsTheExitStatusOfAFailedCommand(t *testing.T) {
	exitErr := exec.Command("sh", "-c", "exit 3").Run() // a real *exec.ExitError
	f := &execx.Fake{Responses: map[string]execx.Result{"codex plugin list": {Out: "partial", Err: fmt.Errorf("codex: %w: boom", exitErr)}}}
	var log bytes.Buffer
	srv := marketplaceServer(t)
	p := install.Plugins{Cfg: fakeHome(t), Run: f.Runner(), HTTP: srv.Client(), MarketplaceURL: srv.URL, Log: &log}
	p.Update(context.Background(), []install.Kind{install.KindCodex}, never)
	if !strings.Contains(log.String(), "exit 3") {
		t.Errorf("the log lost the failing exit status:\n%s", log.String())
	}
}
