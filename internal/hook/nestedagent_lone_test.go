package hook

import (
	"regexp"
	"testing"
)

// loneAllowedShape is the test's own statement of the one shape the allowed
// forms may take: a bare agent CLI name, then plain words or whole
// single-quoted words, with nothing else around them.
var loneAllowedShape = regexp.MustCompile(`^[ \t]*(?:claude|codex|agy|cursor-agent|muse|grok)(?:[ \t]+(?:[A-Za-z0-9@._:/,+%=-]+|'[^'\x00-\x08\x0a-\x1f\x7f]*'))*[ \t]*$`)

// Whatever the guard allows is either what the plain verdict (every command
// that names an agent CLI) allows, or one plain command of the shape above.
// The commands are generated: each allowed form is wrapped, prefixed, followed
// and joined with every shell construct that could change what runs.
func TestIsClaudeCommandAllowsOnlyPlainVerdictOrALoneCommand(t *testing.T) {
	var forms []string
	for cli := range agentCLIs {
		for _, a := range []string{"--version", "-v", "-V", "--help", "-h", "plugin list", "plugins list", "mcp list",
			"mcp add x -- npx y", "mcp add --transport http x https://e", "doctor", "config list", "plugin marketplace update"} {
			forms = append(forms, cli+" "+a)
		}
	}
	pres := [][2]string{
		{"", ""}, {"env ", ""}, {"env X=1 ", ""}, {"X=1 ", ""}, {"/usr/bin/", ""}, {"=", ""}, {"sudo ", ""},
		{"(", ")"}, {"{ ", "; }"}, {"x=$(", ")"}, {"`", "`"}, {"sh -c '", "'"}, {"exec ", ""}, {"command ", ""},
		{"noglob ", ""}, {"repeat 1 ", ""}, {"! ", ""}, {"time ", ""}, {"xargs ", ""}, {"nohup ", ""},
		{"echo x; ", ""}, {"true && ", ""}, {"true\n", ""}, {"eval '", "'"}, {"\\", ""}, {"\"", "\""}, {"'", "'"},
		{"cat <<E\n", "\nE"}, {"functions[x]=y; ", ""}, {"alias a=b; ", ""}, {"PATH=/x ", ""}, {"hash -p /x cat; ", ""},
		{"case x in x) ", ";; esac"}, {"{ true } always { ", " }"}, {"repeat 1 { ", " }"}, {"$'", "'"},
	}
	sufs := []string{"", " &", "; true", "\ntrue", " | cat", " > f", " 2>&1", " # c", " $X", " $(true)", " `true`", " *", " {a,b}",
		" \"x\"", " \\x", " ~", " !x", "\r", "\x00", " (x)", " ; ((1))", " <<E\nclaude -p x\nE"}
	n := 0
	for _, f := range forms {
		for _, pre := range pres {
			for _, suf := range sufs {
				cmd := pre[0] + f + suf + pre[1]
				n++
				if isClaudeCommand(cmd) || !baselineBlocks(cmd) {
					continue
				}
				if !loneAllowedShape.MatchString(cmd) {
					t.Errorf("isClaudeCommand(%q) = false, but the plain verdict blocks it and it is not one plain command", cmd)
				}
			}
		}
	}
	if n < 5000 {
		t.Fatalf("generated only %d commands", n)
	}
}

// A lone plain command that is not an allowed form, and an allowed form that
// registers an agent, stay blocked: the shape lets a form through to the
// allowlist, it does not allow it.
func TestIsClaudeCommandLoneCommandStillNeedsAnAllowedForm(t *testing.T) {
	for _, s := range []string{
		"claude", "claude -p hi", "codex exec hi", "grok -p hi", "agy chat", "claude mcp serve",
		"claude mcp add x -- claude -p hi", "codex mcp add x -- codex exec y", "claude mcp add-json x '{\"command\":\"claude\"}'",
		"claude mcp add-json x 'not json'", "claude --debug plugin list",
	} {
		if !isClaudeCommand(s) {
			t.Errorf("isClaudeCommand(%q) = false, want true", s)
		}
	}
}
