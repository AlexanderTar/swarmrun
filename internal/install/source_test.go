package install

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSourceFallsBackWhenNothingIsRecorded(t *testing.T) {
	cfg := Config{Home: t.TempDir(), Path: "/opt/homebrew/bin:/usr/bin"}
	got := cfg.ReadSource()
	if want := filepath.Join(cfg.Home, "src", "swarmrun"); got.Checkout != want || got.Recorded {
		t.Fatalf("checkout = %q recorded = %v, want the fallback %q", got.Checkout, got.Recorded, want)
	}
	if got.Path != cfg.Path {
		t.Fatalf("path = %q, want the daemon's %q", got.Path, cfg.Path)
	}
}

func TestRecordedSourceWinsOverTheFallbackAndSurvivesARewrite(t *testing.T) {
	cfg := Config{Home: t.TempDir(), Path: "/usr/bin"}
	checkout := t.TempDir()
	if err := cfg.RecordSource(checkout, "/opt/go/bin:/usr/bin"); err != nil {
		t.Fatal(err)
	}
	got := cfg.ReadSource()
	if got.Checkout != checkout || got.Path != "/opt/go/bin:/usr/bin" || !got.Recorded {
		t.Fatalf("source = %+v, want the recorded checkout and PATH", got)
	}
	if err := cfg.RecordSource(checkout, "/usr/local/bin"); err != nil {
		t.Fatal(err)
	}
	if got := cfg.ReadSource(); got.Path != "/usr/local/bin" {
		t.Fatalf("path after a second record = %q", got.Path)
	}
	fi, err := os.Stat(SourcePath(cfg.Home))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("source file = %v, %v; want mode 0600", fi, err)
	}
}

func TestUnreadableSourceFileFallsBack(t *testing.T) {
	cfg := Config{Home: t.TempDir(), Path: "/usr/bin"}
	if err := os.MkdirAll(filepath.Dir(SourcePath(cfg.Home)), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(SourcePath(cfg.Home), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := cfg.ReadSource(); got.Recorded || got.Checkout != filepath.Join(cfg.Home, "src", "swarmrun") {
		t.Fatalf("source = %+v, want the fallback for a corrupt file", got)
	}
}
