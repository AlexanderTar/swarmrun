package install

import (
	"encoding/json"
	"regexp"
	"strings"
)

// InstalledPlugin is one installed plugin as an agent's own plugin list shows it.
type InstalledPlugin struct {
	Name        string
	Marketplace string // codex: the marketplace in "name@marketplace"
	Version     string
	Provenance  string // muse: where the install came from, e.g. "marketplace-user-added"
	SourcePath  string // muse: the source tree the record refreshes from
}

// codexColumns splits a `codex plugin list` row: its columns are padded with
// two or more spaces, while a column's own text (a status like "installed,
// enabled") only ever has single spaces.
var codexColumns = regexp.MustCompile(`\s{2,}`)

// ParseCodexPluginList reads `codex plugin list`: grouped tables with a row per
// marketplace entry, "name@marketplace  STATUS  VERSION  SOURCE". Only rows
// whose STATUS starts with "installed" are returned, so "not installed" entries
// and the table headings and marketplace paths are ignored.
func ParseCodexPluginList(out []byte) []InstalledPlugin {
	var got []InstalledPlugin
	for line := range strings.SplitSeq(string(out), "\n") {
		cols := codexColumns.Split(strings.TrimSpace(line), -1)
		if len(cols) < 2 || !strings.HasPrefix(cols[1], "installed") {
			continue
		}
		name, marketplace, ok := strings.Cut(cols[0], "@")
		if !ok || name == "" || marketplace == "" {
			continue
		}
		p := InstalledPlugin{Name: name, Marketplace: marketplace}
		if len(cols) > 2 && !strings.Contains(cols[2], "://") {
			p.Version = cols[2] // a row without a version goes straight to its source
		}
		got = append(got, p)
	}
	return got
}

// The JSON parsers below skip an entry without a name, so a listing whose name
// field was renamed counts as empty and listedNone reports it.

// ParseMusePluginList reads `muse plugins list --json`: a record per plugin
// with the version and where it was installed from.
func ParseMusePluginList(out []byte) ([]InstalledPlugin, error) {
	var f struct {
		Plugins []struct {
			Record struct {
				ID      string `json:"id"`
				Version string `json:"version"`
				Source  struct {
					Provenance string `json:"provenance"`
					Path       string `json:"path"`
				} `json:"source"`
			} `json:"record"`
		} `json:"plugins"`
	}
	if err := json.Unmarshal(out, &f); err != nil {
		return nil, err
	}
	var got []InstalledPlugin
	for _, pl := range f.Plugins {
		r := pl.Record
		if r.ID == "" {
			continue
		}
		got = append(got, InstalledPlugin{Name: r.ID, Version: r.Version, Provenance: r.Source.Provenance, SourcePath: r.Source.Path})
	}
	return got, nil
}

// ParseClaudePluginList reads `claude plugin list --json`: a bare array of
// {id: "name@marketplace", version, ...}.
func ParseClaudePluginList(out []byte) ([]InstalledPlugin, error) {
	var list []struct{ ID, Version string }
	if err := json.Unmarshal(out, &list); err != nil {
		return nil, err
	}
	var got []InstalledPlugin
	for _, pl := range list {
		name, marketplace, _ := strings.Cut(pl.ID, "@")
		if name == "" {
			continue
		}
		got = append(got, InstalledPlugin{Name: name, Marketplace: marketplace, Version: pl.Version})
	}
	return got, nil
}

// ParseAgyPluginList reads `agy plugin list --json`: a bare array of
// {name, version, ...}. Without --json agy prints text meant for people.
func ParseAgyPluginList(out []byte) ([]InstalledPlugin, error) {
	var list []struct{ Name, Version string }
	if err := json.Unmarshal(out, &list); err != nil {
		return nil, err
	}
	var got []InstalledPlugin
	for _, pl := range list {
		if pl.Name == "" {
			continue
		}
		got = append(got, InstalledPlugin{Name: pl.Name, Version: pl.Version})
	}
	return got, nil
}
