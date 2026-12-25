package install

import (
	"encoding/json"
	"os"
	"path/filepath"
)

// MinSuperpowersVersion is the oldest superpowers release Swarm's skills are
// written against; doctor fails the version row below it.
const MinSuperpowersVersion = "7.0.2"

// superpowersUpdate is what to do, per kind, when its superpowers is older
// than MinSuperpowersVersion.
func superpowersUpdate(k Kind) string {
	switch k {
	case KindClaude:
		return "claude plugin update superpowers@" + MarketplaceName
	case KindCodex:
		return "run swarm install, which installs superpowers from " + MarketplaceName + " and removes the OpenAI curated copy"
	case KindAgy:
		return "agy plugin install https://github.com/obra/superpowers.git"
	case KindCursor:
		return "run swarm install, which pulls the newest superpowers"
	case KindMuse:
		return "run swarm install, which reinstalls superpowers from " + MarketplaceName + " when it is a local checkout"
	case KindGrok:
		return "remove ~/.swarm/grok/installed-plugins/superpowers-* and rerun swarm install"
	}
	return "reinstall superpowers"
}

// SuperpowersVersion is the newest superpowers version k has installed, read
// from where k records it, and false when none can be read. Claude records it
// in installed_plugins.json, Codex in its cache directory name, and the rest
// in the plugin's package.json.
func SuperpowersVersion(c Config, k Kind) (string, bool) {
	var found []string
	fromPackageJSON := func(patterns ...string) {
		for _, pat := range patterns {
			hits, _ := filepath.Glob(pat)
			for _, h := range hits {
				body, err := os.ReadFile(h)
				if err != nil {
					continue
				}
				var pkg struct{ Version string }
				if json.Unmarshal(body, &pkg) == nil {
					found = append(found, pkg.Version)
				}
			}
		}
	}
	switch k {
	case KindClaude:
		body, err := os.ReadFile(c.Claude("plugins", "installed_plugins.json"))
		if err != nil {
			return "", false
		}
		var doc struct {
			Plugins map[string][]struct{ Version string } `json:"plugins"`
		}
		if json.Unmarshal(body, &doc) != nil {
			return "", false
		}
		for key, entries := range doc.Plugins {
			if name, _ := splitPluginKey(key); name == "superpowers" {
				for _, e := range entries {
					found = append(found, e.Version)
				}
			}
		}
	case KindCodex:
		hits, _ := filepath.Glob(c.Codex("plugins", "cache", "*", "superpowers", "*"))
		for _, h := range hits {
			found = append(found, filepath.Base(h))
		}
	case KindAgy:
		fromPackageJSON(c.Gemini("config", "plugins", "superpowers", "package.json"))
	case KindCursor:
		fromPackageJSON(c.Cursor("plugins", "local", "superpowers", "package.json"))
	case KindMuse:
		fromPackageJSON(c.MuseData("plugins", "cache", "*", "superpowers", "*", "package", "package.json"))
	case KindGrok:
		fromPackageJSON(c.Grok("installed-plugins", "superpowers-*", "package.json"))
	}
	best, bestParts := "", [3]int{}
	for _, v := range found {
		if parts, ok := parseVersion(v); ok && (best == "" || compareVersions(v, bestParts) > 0) {
			best, bestParts = v, parts
		}
	}
	return best, best != ""
}

// superpowersVersionCheck is the doctor row for one kind: the version it runs,
// failing below MinSuperpowersVersion with that kind's update command. No row
// when no version can be read: "<kind> superpowers" already reports a missing
// install.
func superpowersVersionCheck(c Config, k Kind) (Check, bool) {
	v, ok := SuperpowersVersion(c, k)
	if !ok {
		return Check{}, false
	}
	name := k.Display() + " superpowers version"
	if compareVersions(v, parseMust(MinSuperpowersVersion)) < 0 {
		return Check{name, false, v + " is older than " + MinSuperpowersVersion + ". Update it: " + superpowersUpdate(k)}, true
	}
	return Check{name, true, v}, true
}
