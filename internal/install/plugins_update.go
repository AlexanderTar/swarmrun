package install

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/AlexanderTar/swarmrun/internal/grokhome"
)

// commandTimeout bounds one plugin command when Plugins.Timeout is unset.
const commandTimeout = 120 * time.Second

// codexCuratedMarketplace is OpenAI's catalog, where Codex's superpowers used
// to come from.
const codexCuratedMarketplace = "openai-curated-remote"

// updateStrategy is how Update refreshes one kind.
type updateStrategy struct {
	// defers is true when the update rewrites files a running agent of the
	// kind reads, so it waits until none is live. Claude's update writes the
	// new version into its own folder beside the old one instead.
	defers bool
	run    func(p Plugins, ctx context.Context, sources sourceList) []PluginResult
}

// sourceList reads the marketplace's plugin list, once per Update, for the
// kinds that reinstall from a plugin's own git URL.
type sourceList func() ([]MarketplacePlugin, error)

var updateStrategies = map[Kind]updateStrategy{
	KindClaude: {run: Plugins.updateClaude},
	KindCodex:  {defers: true, run: Plugins.updateCodex},
	KindAgy:    {defers: true, run: Plugins.updateAgy},
	KindCursor: {defers: true, run: Plugins.updateCursor},
	KindMuse:   {defers: true, run: Plugins.updateMuse},
	KindGrok:   {defers: true, run: Plugins.updateGrok},
}

// HasUpdateStrategy reports whether Update knows how to refresh k's plugins.
func HasUpdateStrategy(k Kind) bool {
	_, ok := updateStrategies[k]
	return ok
}

// Update refreshes the plugins already installed for each of kinds to their
// newest version; first installs stay in Sync. live reports whether an agent of
// a kind is running (nil means none is): a kind whose update rewrites files in
// place is skipped with a "deferred" result while one is, so it never loses
// plugin files under a running agent. A caller whose agents read a private
// snapshot of a kind's plugins (Codex, once that exists) reports it not live.
// A failure for one kind or plugin never stops the others.
func (p Plugins) Update(ctx context.Context, kinds []Kind, live func(Kind) bool) []PluginResult {
	var (
		list    []MarketplacePlugin
		listErr error
		fetched bool
	)
	sources := func() ([]MarketplacePlugin, error) {
		if !fetched {
			fetched = true
			var body []byte
			if body, listErr = p.fetch(ctx); listErr == nil {
				list, listErr = ParseMarketplace(body)
			}
		}
		return list, listErr
	}
	var out []PluginResult
	for _, k := range kinds {
		st, ok := updateStrategies[k]
		if !ok {
			out = append(out, PluginResult{Kind: k, Action: "skip", Detail: "no update strategy for " + string(k)})
			continue
		}
		if st.defers && live != nil && live(k) {
			out = append(out, PluginResult{Kind: k, Action: "deferred",
				Detail: "an agent of this kind is running; its plugins are updated once it is gone"})
			continue
		}
		out = append(out, st.run(p, ctx, sources)...)
	}
	return out
}

// managed filters an agent's installed plugins to the ones Swarm keeps up to
// date for k: in the support matrix, never superpowers-dev, and from a
// marketplace ok accepts.
func managed(k Kind, installed []InstalledPlugin, ok func(InstalledPlugin) bool) []InstalledPlugin {
	var out []InstalledPlugin
	for _, pl := range installed {
		if SupportedBy(MarketplacePlugin{Name: pl.Name}, k) && ok(pl) {
			out = append(out, pl)
		}
	}
	return out
}

func fromSwarmMarketplace(pl InstalledPlugin) bool { return pl.Marketplace == MarketplaceName }

// refresh runs an optional marketplace refresh, then step for each plugin. A
// failed refresh stops the kind: the plugin steps would act on a stale snapshot.
func (p Plugins) refresh(ctx context.Context, k Kind, refresh func() error, names []string, step func(name string) error) []PluginResult {
	if len(names) == 0 {
		return nil
	}
	if refresh != nil {
		if err := refresh(); err != nil {
			return []PluginResult{{Kind: k, Action: "marketplace", Err: err}}
		}
	}
	var out []PluginResult
	for _, n := range names {
		out = append(out, PluginResult{Kind: k, Plugin: n, Action: "update", Err: step(n)})
	}
	return out
}

func listFailed(k Kind, err error) []PluginResult {
	return []PluginResult{{Kind: k, Action: "update", Detail: "could not read the installed plugins", Err: err}}
}

// listedNone is the result for a kind whose own list names no plugin at all:
// nothing to do, unless superpowers is on disk. Then the list was not
// understood, and a pass that updated nothing must not count as a success
// (BUG-228).
func (p Plugins) listedNone(k Kind) []PluginResult {
	if v, ok := SuperpowersVersion(p.Cfg, k); ok {
		return listFailed(k, fmt.Errorf("%s lists no plugins although superpowers %s is installed", k.Display(), v))
	}
	return nil
}

func names(pls []InstalledPlugin) []string {
	var out []string
	for _, pl := range pls {
		out = append(out, pl.Name)
	}
	return out
}

func (p Plugins) updateClaude(ctx context.Context, _ sourceList) []PluginResult {
	out, err := p.run(ctx, "claude", "plugin", "list", "--json")
	if err != nil {
		return listFailed(KindClaude, err)
	}
	installed, err := ParseClaudePluginList(out)
	if err != nil {
		return listFailed(KindClaude, err)
	}
	if len(installed) == 0 {
		return p.listedNone(KindClaude)
	}
	return p.refresh(ctx, KindClaude,
		func() error {
			_, err := p.run(ctx, "claude", "plugin", "marketplace", "update", MarketplaceName)
			return err
		},
		names(managed(KindClaude, installed, fromSwarmMarketplace)),
		func(name string) error {
			_, err := p.run(ctx, "claude", "plugin", "update", name+"@"+MarketplaceName)
			return err
		})
}

func (p Plugins) updateCodex(ctx context.Context, _ sourceList) []PluginResult {
	out, err := p.run(ctx, "codex", "plugin", "list")
	if err != nil {
		return listFailed(KindCodex, err)
	}
	installed := ParseCodexPluginList(out)
	if len(installed) == 0 {
		return p.listedNone(KindCodex)
	}
	pls := managed(KindCodex, installed, func(pl InstalledPlugin) bool {
		return fromSwarmMarketplace(pl) || isCuratedSuperpowers(pl)
	})
	curated := slices.ContainsFunc(pls, isCuratedSuperpowers)
	return p.refresh(ctx, KindCodex,
		func() error {
			if curated {
				// superpowers moves to our marketplace, which codex may not know yet.
				if res, _ := p.addMarketplace(ctx, KindCodex, nil); res.Err != nil {
					return res.Err
				}
			}
			_, err := p.run(ctx, "codex", "plugin", "marketplace", "upgrade")
			return err
		},
		uniqueNames(pls),
		func(name string) error {
			if _, err := p.run(ctx, "codex", "plugin", "add", name+"@"+MarketplaceName); err != nil {
				return err
			}
			if name == "superpowers" && curated {
				return p.removeCuratedSuperpowers(ctx)
			}
			return nil
		})
}

func isCuratedSuperpowers(pl InstalledPlugin) bool {
	return pl.Name == "superpowers" && pl.Marketplace == codexCuratedMarketplace
}

func uniqueNames(pls []InstalledPlugin) []string {
	return slices.Compact(slices.Sorted(slices.Values(names(pls))))
}

// codexHasCuratedSuperpowers reads codex's list for the curated superpowers.
func (p Plugins) codexHasCuratedSuperpowers(ctx context.Context) bool {
	out, err := p.run(ctx, "codex", "plugin", "list")
	return err == nil && slices.ContainsFunc(ParseCodexPluginList(out), isCuratedSuperpowers)
}

// removeCuratedSuperpowers drops the OpenAI-catalog copy once the marketplace
// one is installed, so codex does not load two superpowers.
func (p Plugins) removeCuratedSuperpowers(ctx context.Context) error {
	_, err := p.run(ctx, "codex", "plugin", "remove", "superpowers@"+codexCuratedMarketplace)
	return err
}

// sourcesOf maps the marketplace list onto the installed plugins for k, in the
// marketplace's order.
func sourcesOf(k Kind, list []MarketplacePlugin, have map[string]bool) []MarketplacePlugin {
	var out []MarketplacePlugin
	for _, m := range list {
		if have[m.Name] && SupportedBy(m, k) {
			out = append(out, m)
		}
	}
	return out
}

func (p Plugins) updateAgy(ctx context.Context, sources sourceList) []PluginResult {
	installed, err := p.agyInstalled(ctx)
	if err != nil {
		return listFailed(KindAgy, err)
	}
	if len(installed) == 0 {
		return p.listedNone(KindAgy)
	}
	have := map[string]bool{}
	for _, pl := range installed {
		have[pl.Name] = true
	}
	return p.updateFromSource(ctx, KindAgy, have, sources, func(m MarketplacePlugin) error {
		_, err := p.run(ctx, "agy", "plugin", "install", m.Source.URL)
		return err
	})
}

func (p Plugins) updateCursor(ctx context.Context, sources sourceList) []PluginResult {
	return p.updateFromSource(ctx, KindCursor, p.alreadyInstalled(ctx, KindCursor), sources, func(m MarketplacePlugin) error {
		return p.vendorForCursor(ctx, m, "update")
	})
}

// updateFromSource refreshes the installed plugins (have) of a kind that has no
// update command of its own, one marketplace entry at a time.
func (p Plugins) updateFromSource(ctx context.Context, k Kind, have map[string]bool, sources sourceList, step func(MarketplacePlugin) error) []PluginResult {
	if len(have) == 0 {
		return nil
	}
	list, err := sources()
	if err != nil {
		return []PluginResult{{Kind: k, Action: "marketplace", Err: err}}
	}
	var out []PluginResult
	for _, m := range sourcesOf(k, list, have) {
		out = append(out, PluginResult{Kind: k, Plugin: m.Name, Action: "update", Err: step(m)})
	}
	return out
}

func (p Plugins) updateGrok(ctx context.Context, _ sourceList) []PluginResult {
	if !grokNativeSuperpowers(p.Cfg) {
		return nil
	}
	return p.refresh(ctx, KindGrok, nil, []string{"superpowers"}, func(name string) error {
		_, err := p.run(ctx, "env", append(grokhome.EnvArgs(p.Cfg.Home), grokhome.Bin, "plugin", "update", name)...)
		return err
	})
}

func (p Plugins) updateMuse(ctx context.Context, _ sourceList) []PluginResult {
	out, err := p.run(ctx, "muse", "plugins", "list", "--json")
	if err != nil {
		return listFailed(KindMuse, err)
	}
	installed, err := ParseMusePluginList(out)
	if err != nil {
		return listFailed(KindMuse, err)
	}
	if len(installed) == 0 {
		return p.listedNone(KindMuse)
	}
	pls := managed(KindMuse, installed, func(InstalledPlugin) bool { return true })
	foreign := slices.ContainsFunc(pls, museForeign)
	return p.refresh(ctx, KindMuse,
		func() error {
			if foreign {
				// A local checkout moves to our marketplace, which muse may not know yet.
				if res, _ := p.addMarketplace(ctx, KindMuse, nil); res.Err != nil {
					return res.Err
				}
			}
			_, err := p.run(ctx, "muse", "plugins", "marketplace", "update", MarketplaceName)
			return err
		},
		names(pls),
		func(name string) error {
			// `muse plugins update` only re-reads a record's install-time source
			// path, so a marketplace plugin never moves with it (probed
			// 2026-12-08). Remove, then install, picks up the newest snapshot.
			for _, pl := range pls {
				if pl.Name == name && !museForeign(pl) && p.museCurrent(pl) {
					return nil
				}
			}
			return p.museReinstall(ctx, name)
		})
}

// museForeign is a plugin installed from somewhere other than a marketplace,
// such as a local checkout (provenance "native-local"). An unknown provenance
// is left alone.
func museForeign(pl InstalledPlugin) bool {
	return pl.Provenance != "" && !strings.HasPrefix(pl.Provenance, "marketplace")
}

func (p Plugins) museFromElsewhere(ctx context.Context, name string) bool {
	out, err := p.run(ctx, "muse", "plugins", "list", "--json")
	if err != nil {
		return false
	}
	installed, err := ParseMusePluginList(out)
	return err == nil && slices.ContainsFunc(installed, func(pl InstalledPlugin) bool { return pl.Name == name && museForeign(pl) })
}

func (p Plugins) museReinstall(ctx context.Context, name string) error {
	if _, err := p.run(ctx, "muse", "plugins", "remove", name); err != nil {
		return err
	}
	_, err := p.run(ctx, "muse", "plugins", "install", name+"@"+MarketplaceName)
	return err
}

// museMarketplaceDir is where muse keeps the marketplace's snapshots.
func (p Plugins) museMarketplaceDir() string {
	return p.Cfg.MuseData("plugins", "marketplaces", MarketplaceName)
}

// museNewestSource is the source tree of the marketplace's newest snapshot: the
// highest numbered generation (each `marketplace update` writes a new one named
// by its time in nanoseconds), or the original top-level tree before any.
func (p Plugins) museNewestSource() string {
	root := p.museMarketplaceDir()
	ents, _ := os.ReadDir(filepath.Join(root, "generations"))
	newest := ""
	for _, e := range ents {
		if e.IsDir() && (newest == "" || cmp.Or(cmp.Compare(len(e.Name()), len(newest)), strings.Compare(e.Name(), newest)) > 0) {
			newest = e.Name()
		}
	}
	if newest == "" {
		return filepath.Join(root, "source")
	}
	return filepath.Join(root, "generations", newest)
}

// museCurrent reports whether pl already runs what the newest snapshot holds:
// it was installed from that snapshot, or from an older one with identical
// content. A fresh generation appears on every `marketplace update` even when
// nothing upstream changed, so the path alone would reinstall every hour.
func (p Plugins) museCurrent(pl InstalledPlugin) bool {
	newest := p.museNewestSource()
	if within(newest, pl.SourcePath) {
		return true
	}
	hits, _ := filepath.Glob(filepath.Join(newest, "source", ".muse-claude-sources", "*", pl.Name))
	if len(hits) == 0 || pl.SourcePath == "" {
		return false
	}
	have, err := treeDigest(pl.SourcePath)
	if err != nil {
		return false // the old snapshot was garbage-collected
	}
	for _, h := range hits {
		if want, err := treeDigest(h); err == nil && want == have {
			return true
		}
	}
	return false
}

func within(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// treeDigest fingerprints a directory's file names and contents, ignoring .git.
// ponytail: it reads every file on each hourly run; fine for plugin-sized trees.
func treeDigest(dir string) (string, error) {
	h := sha256.New()
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, path)
		if d.IsDir() {
			if d.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		io.WriteString(h, rel+"\x00")
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		defer f.Close()
		_, err = io.Copy(h, f)
		return err
	})
	return hex.EncodeToString(h.Sum(nil)), err
}
