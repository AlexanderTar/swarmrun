package install

import (
	"encoding/json"
	"os"
	"path/filepath"
)

// Source is the Swarm source checkout the self-update pulls and builds, and the PATH
// the helper builds with.
type Source struct {
	Checkout  string `json:"checkout"`
	Path      string `json:"path"`
	Installed string `json:"installed,omitempty"` // the checkout commit the installed binary was built from; empty on installs that recorded none
	Recorded  bool   `json:"-"`                   // false when this is the fallback, not something `make install` wrote
}

// SourcePath is the file `make install` records the checkout and PATH in.
func SourcePath(home string) string { return filepath.Join(home, "state", "source.json") }

// ReadSource is the recorded source. With nothing recorded (or an unreadable file) it is
// <home>/src/swarmrun with the daemon's own PATH.
func (c Config) ReadSource() Source {
	fallback := Source{Checkout: filepath.Join(c.Home, "src", "swarmrun"), Path: c.Path}
	b, err := os.ReadFile(SourcePath(c.Home))
	if err != nil {
		return fallback
	}
	var s Source
	if json.Unmarshal(b, &s) != nil || s.Checkout == "" {
		return fallback
	}
	if s.Path == "" {
		s.Path = c.Path
	}
	s.Recorded = true
	return s
}

// RecordSource records checkout and path for the self-update.
func (c Config) RecordSource(checkout, path string) error {
	b, err := json.MarshalIndent(Source{Checkout: checkout, Path: path}, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(SourcePath(c.Home), append(b, '\n'))
}

// RecordInstalled records the checkout commit that was just built and installed, so the hourly
// check compares origin/main with what is installed, not with what the checkout has pulled.
func (c Config) RecordInstalled(sha string) error {
	src := c.ReadSource()
	b, err := json.MarshalIndent(Source{Checkout: src.Checkout, Path: src.Path, Installed: sha}, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(SourcePath(c.Home), append(b, '\n'))
}

// writeFileAtomic replaces path through a 0600 temp file beside it, so a reader never sees half a file.
func writeFileAtomic(path string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	_, err = tmp.Write(b)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		os.Remove(tmp.Name())
	}
	return err
}
