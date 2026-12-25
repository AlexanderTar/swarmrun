package install

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	"github.com/AlexanderTar/swarmrun/internal/execx"
)

// CheckSelfUpdateEnv reports which build tools the update helper finds on the PATH recorded at
// install (not the caller's), and on a Mac whether `make build` will sign with the Swarm Dev
// identity. Without it the build signs ad hoc, and launchd refuses the replaced binary.
func (c Config) CheckSelfUpdateEnv(ctx context.Context, run execx.Runner) []Check {
	path := c.ReadSource().Path
	tools := []string{"git", "make", "go", "pnpm", "node"}
	mac := c.Manager != Systemd
	if mac {
		tools = append(tools, "swift", "codesign")
	}
	var out []Check
	for _, tool := range tools {
		if p := lookIn(path, tool); p != "" {
			out = append(out, Check{Name: tool, OK: true, Detail: p})
		} else {
			out = append(out, Check{Name: tool, Detail: "not found on the PATH recorded for the helper (" + path + ")"})
		}
	}
	if mac {
		out = append(out, c.signingCheck(ctx, run))
	}
	return out
}

func (c Config) signingCheck(ctx context.Context, run execx.Runner) Check {
	const name = "signing identity"
	b, err := run(ctx, "security", "find-identity", "-v", "-p", "codesigning")
	switch {
	case err != nil:
		return Check{Name: name, Detail: "could not list signing identities: " + err.Error()}
	case strings.Contains(string(b), `"Swarm Dev"`):
		return Check{Name: name, OK: true, Detail: "Swarm Dev"}
	}
	return Check{Name: name, Detail: `no "Swarm Dev" identity: make build would sign ad hoc and launchd would refuse the new daemon`}
}

// lookIn finds an executable called name in the PATH-style list, or "".
func lookIn(path, name string) string {
	for dir := range strings.SplitSeq(path, ":") {
		if dir == "" {
			continue
		}
		p := filepath.Join(dir, name)
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() && fi.Mode()&0o111 != 0 {
			return p
		}
	}
	return ""
}
