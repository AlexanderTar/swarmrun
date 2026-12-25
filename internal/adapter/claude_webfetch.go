package adapter

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// webFetchAgent is Claude Code's built-in web page reader. Sessions that have
// it have no WebFetch tool of their own, so it is their only way to read a page.
const webFetchAgent = "web-fetch"

// webFetchScanLimit keeps the shadow scan inside the 3 s hook timeout: Claude
// Code runs the tool when a PreToolUse hook times out, so a slow scan must
// refuse before that.
const webFetchScanLimit = time.Second

// claudeManagedDirs hold an organization's own .claude/agents (macOS, Linux).
var claudeManagedDirs = []string{"/Library/Application Support/ClaudeCode", "/etc/claude-code"}

// WebFetchCall reports whether a native subagent call asks for the web-fetch
// agent, and why it can't run (nil when it can). It runs only as the plain
// built-in agent in the foreground: an option such as isolation or name turns
// it into something Swarm doesn't track, and an agent of the same name defined
// by a user, project or plugin runs with whatever tools it declares. cwds are
// the folders the session started in and works in now.
func (c *Claude) WebFetchCall(ctx context.Context, in HookInput, cwds ...string) (asked bool, refusal error) {
	var input map[string]any
	if in.ToolName != "Agent" && in.ToolName != "Task" ||
		json.Unmarshal(in.RawToolInput, &input) != nil || input["subagent_type"] != webFetchAgent {
		return false, nil
	}
	if in.AgentID != "" {
		return true, errors.New("a subagent can't start it")
	}
	for k, v := range input {
		switch {
		case k == "description", k == "prompt", k == "subagent_type":
		case k == "run_in_background" && v == false:
		default:
			return true, fmt.Errorf("the %s option is not allowed, pass only description, prompt and subagent_type", k)
		}
	}
	ctx, cancel := context.WithTimeout(ctx, webFetchScanLimit)
	defer cancel()
	s := agentScan{ctx: ctx, seen: map[string]bool{}}
	if err := s.claude(c.d.UserHome, cwds); err != nil {
		return true, err
	}
	return true, nil
}

// agentScan looks for a definition named web-fetch wherever Claude Code loads
// agents from. It errs on the side of refusing: disabled plugins count, and so
// does anything it can't read.
type agentScan struct {
	ctx  context.Context
	seen map[string]bool // folders already walked, by real path
}

func (s agentScan) claude(userHome string, cwds []string) error {
	// These move the folders below, or add plugins to them.
	for _, k := range []string{"CLAUDE_CONFIG_DIR", "CLAUDE_CODE_PLUGIN_CACHE_DIR", "CLAUDE_CODE_PLUGIN_DIRS"} {
		if os.Getenv(k) != "" {
			return cantRuleOut(k, errors.New("it changes where agents load from"))
		}
	}
	bases := append([]string{userHome}, claudeManagedDirs...)
	for _, dir := range cwds {
		// Claude Code stops at the repository root; going on to / only adds folders.
		for bases = append(bases, dir); dir != filepath.Dir(dir); bases = append(bases, dir) {
			dir = filepath.Dir(dir)
		}
	}
	for _, base := range bases {
		if !filepath.IsAbs(base) {
			return cantRuleOut("the session's folders", errors.New("not known"))
		}
		if err := s.walk(filepath.Join(base, ".claude", "agents")); err != nil {
			return err
		}
		if err := s.skillPlugins(filepath.Join(base, ".claude", "skills")); err != nil {
			return err
		}
	}
	plugins := filepath.Join(userHome, ".claude", "plugins")
	if err := s.walk(filepath.Join(plugins, "synced")); err != nil {
		return err
	}
	if err := s.installedPlugins(filepath.Join(plugins, "installed_plugins.json")); err != nil {
		return err
	}
	return s.localMarketplaces(filepath.Join(plugins, "known_marketplaces.json"))
}

// skillPlugins walks each entry of a skills folder that carries a plugin
// manifest: Claude Code loads it as a plugin, agents included.
func (s agentScan) skillPlugins(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return cantRuleOut(dir, err)
	}
	for _, e := range entries {
		root := filepath.Join(dir, e.Name())
		if _, err := os.Stat(filepath.Join(root, ".claude-plugin")); err != nil {
			continue
		}
		if err := s.walk(root); err != nil {
			return err
		}
	}
	return nil
}

func (s agentScan) installedPlugins(list string) error {
	var doc struct {
		Plugins map[string][]claudePluginInstall `json:"plugins"`
	}
	if err := readPluginList(list, &doc); err != nil {
		return err
	}
	for name, installs := range doc.Plugins {
		for _, p := range installs {
			if err := s.recorded("plugin "+name, p.InstallPath); err != nil {
				return err
			}
		}
	}
	return nil
}

// localMarketplaces walks the marketplaces added from a local path: their
// plugins load in place, so the folder counts even when the installed list
// doesn't name it. The other kinds' plugins run from the copy made at install,
// which installedPlugins walks. A kind added later counts as local.
// shortcut: a marketplace only declared in a settings file is missed until
// Claude Code records it here; read extraKnownMarketplaces if that matters.
func (s agentScan) localMarketplaces(list string) error {
	var doc map[string]struct {
		Source struct {
			Source string `json:"source"`
		} `json:"source"`
		InstallLocation string `json:"installLocation"`
	}
	if err := readPluginList(list, &doc); err != nil {
		return err
	}
	for name, m := range doc {
		dir := m.InstallLocation
		switch m.Source.Source {
		case "github", "git", "url", "npm", "settings":
			continue
		case "file": // <marketplace>/.claude-plugin/marketplace.json
			dir = filepath.Dir(dir)
			if filepath.Base(dir) == ".claude-plugin" {
				dir = filepath.Dir(dir)
			}
		}
		if err := s.recorded("marketplace "+name, dir); err != nil {
			return err
		}
	}
	return nil
}

// recorded walks a folder one of Claude Code's lists says it loads from. One
// that isn't there tells nothing about what loads instead, so it refuses.
func (s agentScan) recorded(what, dir string) error {
	if !filepath.IsAbs(dir) {
		return cantRuleOut(what, errors.New("its folder is not known"))
	}
	if _, err := os.Stat(dir); err != nil {
		return cantRuleOut(what, err)
	}
	return s.walk(dir)
}

// readPluginList decodes one of Claude Code's plugin lists into doc. A missing
// list is an empty one.
func readPluginList(list string, doc any) error {
	b, err := os.ReadFile(list)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err == nil {
		err = json.Unmarshal(b, doc)
	}
	if err != nil {
		return cantRuleOut(list, err)
	}
	return nil
}

type claudePluginInstall struct {
	InstallPath string `json:"installPath"`
}

// walk checks every Markdown file under dir, through symlinks. A missing dir
// is fine: most places agents can load from don't exist. The whole plugin is
// walked, not just agents/, because its manifest or marketplace entry can name
// agent files anywhere in it.
// shortcut: node_modules and .git are skipped for speed; read the manifest's
// agents list if a plugin ever keeps an agent there.
func (s agentScan) walk(dir string) error {
	real, err := filepath.EvalSymlinks(dir)
	if errors.Is(err, fs.ErrNotExist) || s.seen[real] {
		return nil
	}
	if err != nil {
		return cantRuleOut(dir, err)
	}
	s.seen[real] = true
	entries, err := os.ReadDir(real)
	if err != nil {
		return cantRuleOut(dir, err)
	}
	for _, e := range entries {
		if s.ctx.Err() != nil {
			return cantRuleOut(dir, errors.New("the check took too long"))
		}
		p, mode := filepath.Join(dir, e.Name()), e.Type()
		if mode&fs.ModeSymlink != 0 {
			fi, err := os.Stat(p)
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil {
				return cantRuleOut(p, err)
			}
			mode = fi.Mode().Type()
		}
		switch {
		case mode.IsDir():
			if e.Name() != "node_modules" && e.Name() != ".git" {
				err = s.walk(p)
			}
		case strings.EqualFold(filepath.Ext(p), ".md"):
			err = checkAgentFile(p, mode)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// brokenAgentName finds the name in frontmatter Go's YAML parser rejects;
// Claude Code's may be more lenient.
var brokenAgentName = regexp.MustCompile(`(?im)^\s*["']?name["']?\s*:[\s>|+"'-]*` + webFetchAgent)

// checkAgentFile refuses a file that defines web-fetch: by its frontmatter
// name, or by its file name, which a plugin agent without a name goes by.
func checkAgentFile(path string, mode fs.FileMode) error {
	shadow := fmt.Errorf("%s defines an agent with the same name", path)
	if strings.EqualFold(strings.TrimSuffix(filepath.Base(path), filepath.Ext(path)), webFetchAgent) {
		return shadow
	}
	if !mode.IsRegular() { // reading a pipe would hang
		return cantRuleOut(path, errors.New("not a regular file"))
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return cantRuleOut(path, err)
	}
	b = bytes.ReplaceAll(bytes.TrimPrefix(b, []byte("\ufeff")), []byte("\r\n"), []byte("\n"))
	front, ok := bytes.CutPrefix(b, []byte("---"))
	if !ok {
		return nil
	}
	front, _, _ = bytes.Cut(front, []byte("\n---"))
	var agent struct {
		Name any `yaml:"name"`
	}
	if err := yaml.Unmarshal(front, &agent); err != nil {
		if brokenAgentName.Match(front) {
			return shadow
		}
		return nil
	}
	if strings.EqualFold(strings.TrimSpace(fmt.Sprint(agent.Name)), webFetchAgent) {
		return shadow
	}
	return nil
}

func cantRuleOut(what string, err error) error {
	return fmt.Errorf("an agent with the same name can't be ruled out (%s: %w)", what, err)
}
