package mcpshare

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func stdio(name string) Server {
	return Server{Name: name, Transport: "stdio", Command: "npx", Args: []string{"-y", "pkg"},
		Env: map[string]string{"LOG_LEVEL": "debug"}, Enabled: true,
		Source: Source{Kind: "hook", Agent: "a1", At: time.Unix(1700000000, 0).UTC()}}
}

func mode(t *testing.T, path string) os.FileMode {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return fi.Mode().Perm()
}

func TestPutRoundTripsAcrossReopen(t *testing.T) {
	home := t.TempDir()
	if err := Open(home).Put(stdio("slack")); err != nil {
		t.Fatal(err)
	}
	remote := Server{Name: "granola", Transport: "http", URL: "https://mcp.example.com/mcp",
		Headers: map[string]string{"Accept": "application/json"}, Enabled: false}
	if err := Open(home).Put(remote); err != nil {
		t.Fatal(err)
	}
	got, err := Open(home).List()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Name != "granola" || got[1].Name != "slack" {
		t.Fatalf("want granola then slack, got %+v", got)
	}
	if got[0].Enabled || got[0].URL != remote.URL || got[0].Headers["Accept"] != "application/json" {
		t.Errorf("remote server did not round trip: %+v", got[0])
	}
	s := got[1]
	if !s.Enabled || s.Command != "npx" || strings.Join(s.Args, " ") != "-y pkg" ||
		s.Env["LOG_LEVEL"] != "debug" || s.Source.Kind != "hook" || s.Source.Agent != "a1" || !s.Source.At.Equal(time.Unix(1700000000, 0)) {
		t.Errorf("stdio server did not round trip: %+v", s)
	}
	one, err := Open(home).Get("slack")
	if err != nil || one.Command != "npx" {
		t.Errorf("Get slack = %+v, %v", one, err)
	}
	if _, err := Open(home).Get("nope"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Get of a missing server: %v, want ErrNotFound", err)
	}
}

func TestListOfAnEmptyHomeIsEmpty(t *testing.T) {
	got, err := Open(t.TempDir()).List()
	if err != nil || len(got) != 0 {
		t.Fatalf("List = %+v, %v", got, err)
	}
}

func TestFilesAndFolderArePrivateEvenWhenTheyExistedLoose(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "mcp")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"servers.json", "secrets.json"} {
		if err := os.WriteFile(filepath.Join(dir, f), []byte("{}"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	sv := stdio("slack")
	sv.Env["SLACK_TOKEN"] = "xoxb-123"
	if err := Open(home).Put(sv); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"servers.json", "secrets.json"} {
		if m := mode(t, filepath.Join(dir, f)); m != 0o600 {
			t.Errorf("%s mode %o, want 600", f, m)
		}
	}
	if m := mode(t, dir); m&0o077 != 0 {
		t.Errorf("mcp folder mode %o is open to group or others", m)
	}
}

func TestWritesLeaveNoTempFiles(t *testing.T) {
	home := t.TempDir()
	st := Open(home)
	for _, n := range []string{"a", "b", "c"} {
		if err := st.Put(stdio(n)); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.Remove("b"); err != nil {
		t.Fatal(err)
	}
	ents, _ := os.ReadDir(filepath.Join(home, "mcp"))
	for _, e := range ents {
		if e.Name() != "servers.json" && e.Name() != "secrets.json" && e.Name() != ".lock" {
			t.Errorf("unexpected leftover %q in the mcp folder", e.Name())
		}
	}
}

func TestSecretLookingValuesMoveToTheSecretsFile(t *testing.T) {
	cases := []struct {
		kind, key string
		secret    bool
	}{
		{"header", "Authorization", true},
		{"header", "authorization", true},
		{"header", "X-Api-Key", true},
		{"header", "X-Auth-Token", true},
		{"header", "Token", true},
		{"header", "Api-Key", true},
		{"header", "Content-Type", false},
		{"header", "Keyboard", false},
		{"env", "GITHUB_TOKEN", true},
		{"env", "api_key", true},
		{"env", "CLIENT_SECRET", true},
		{"env", "DB_PASSWORD", true},
		{"env", "TOKEN", true},
		{"env", "SECRET", true},
		{"env", "PASSWORD", true},
		{"env", "APIKEY", true},
		{"env", "LOG_LEVEL", false},
		{"env", "TOKEN_COUNT", false},
		{"env", "PATH", false},
	}
	for _, c := range cases {
		t.Run(c.kind+"/"+c.key, func(t *testing.T) {
			home := t.TempDir()
			sv := Server{Name: "x", Transport: "http", URL: "https://h/mcp", Enabled: true}
			if c.kind == "env" {
				sv = stdio("x")
				sv.Env = map[string]string{c.key: "VALUE-1234"}
			} else {
				sv.Headers = map[string]string{c.key: "VALUE-1234"}
			}
			if err := Open(home).Put(sv); err != nil {
				t.Fatal(err)
			}
			servers, _ := os.ReadFile(filepath.Join(home, "mcp", "servers.json"))
			secrets, _ := os.ReadFile(filepath.Join(home, "mcp", "secrets.json"))
			inServers := strings.Contains(string(servers), "VALUE-1234")
			inSecrets := strings.Contains(string(secrets), "VALUE-1234")
			if c.secret && (inServers || !inSecrets) {
				t.Errorf("secret value: in servers.json=%v in secrets.json=%v (servers.json: %s)", inServers, inSecrets, servers)
			}
			if !c.secret && (!inServers || inSecrets) {
				t.Errorf("plain value: in servers.json=%v in secrets.json=%v", inServers, inSecrets)
			}
		})
	}
}

func TestStoredServerHoldsReferencesAndResolveRestoresValues(t *testing.T) {
	home := t.TempDir()
	st := Open(home)
	sv := Server{Name: "granola", Transport: "http", URL: "https://h/mcp", Enabled: true,
		Headers: map[string]string{"Authorization": "Bearer abc", "Accept": "text/plain"}}
	if err := st.Put(sv); err != nil {
		t.Fatal(err)
	}
	got, _ := st.Get("granola")
	if got.Headers["Authorization"] != "${secret:granola/Authorization}" || got.Headers["Accept"] != "text/plain" {
		t.Fatalf("stored headers %+v", got.Headers)
	}
	res, err := st.Resolve(got)
	if err != nil {
		t.Fatal(err)
	}
	if res.Headers["Authorization"] != "Bearer abc" || res.Headers["Accept"] != "text/plain" {
		t.Errorf("resolved headers %+v", res.Headers)
	}
	if got.Headers["Authorization"] != "${secret:granola/Authorization}" {
		t.Errorf("Resolve changed the stored copy: %+v", got.Headers)
	}
}

func TestResolveRefusesAReferenceWithNoSecret(t *testing.T) {
	st := Open(t.TempDir())
	sv := stdio("x")
	sv.Env["API_KEY"] = "${secret:x/API_KEY}"
	if _, err := st.Resolve(sv); err == nil {
		t.Fatal("Resolve returned no error for a dangling reference")
	}
}

func TestPuttingAnExistingReferenceKeepsTheSecret(t *testing.T) {
	st := Open(t.TempDir())
	sv := stdio("x")
	sv.Env["API_KEY"] = "real"
	if err := st.Put(sv); err != nil {
		t.Fatal(err)
	}
	got, _ := st.Get("x")
	got.Enabled = false
	if err := st.Put(got); err != nil {
		t.Fatal(err)
	}
	res, err := st.Resolve(func() Server { g, _ := st.Get("x"); return g }())
	if err != nil || res.Env["API_KEY"] != "real" {
		t.Fatalf("after re-putting the stored copy: %+v, %v", res.Env, err)
	}
}

func TestReplacingAServerDropsSecretsItNoLongerHas(t *testing.T) {
	home := t.TempDir()
	st := Open(home)
	a := stdio("x")
	a.Env["OLD_TOKEN"] = "old-secret-value"
	if err := st.Put(a); err != nil {
		t.Fatal(err)
	}
	if err := st.Put(stdio("x")); err != nil {
		t.Fatal(err)
	}
	secrets, _ := os.ReadFile(filepath.Join(home, "mcp", "secrets.json"))
	if strings.Contains(string(secrets), "old-secret-value") {
		t.Errorf("secrets.json still holds the replaced server's secret: %s", secrets)
	}
}

func TestRemoveDeletesTheServerAndItsSecrets(t *testing.T) {
	home := t.TempDir()
	st := Open(home)
	a, b := stdio("a"), stdio("b")
	a.Env["A_TOKEN"] = "secret-of-a"
	b.Env["B_TOKEN"] = "secret-of-b"
	for _, s := range []Server{a, b} {
		if err := st.Put(s); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.Remove("a"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Get("a"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Get after Remove: %v", err)
	}
	secrets, _ := os.ReadFile(filepath.Join(home, "mcp", "secrets.json"))
	if strings.Contains(string(secrets), "secret-of-a") || !strings.Contains(string(secrets), "secret-of-b") {
		t.Errorf("secrets.json after removing a: %s", secrets)
	}
	if err := st.Remove("a"); !errors.Is(err, ErrNotFound) {
		t.Errorf("second Remove: %v, want ErrNotFound", err)
	}
}

func TestSetEnabledPersists(t *testing.T) {
	home := t.TempDir()
	if err := Open(home).Put(stdio("x")); err != nil {
		t.Fatal(err)
	}
	if err := Open(home).SetEnabled("x", false); err != nil {
		t.Fatal(err)
	}
	if got, _ := Open(home).Get("x"); got.Enabled {
		t.Error("server still enabled after SetEnabled(false)")
	}
	if err := Open(home).SetEnabled("x", true); err != nil {
		t.Fatal(err)
	}
	if got, _ := Open(home).Get("x"); !got.Enabled {
		t.Error("server still disabled after SetEnabled(true)")
	}
	if err := Open(home).SetEnabled("nope", true); !errors.Is(err, ErrNotFound) {
		t.Errorf("SetEnabled of a missing server: %v", err)
	}
}

func TestSwarmNamesAreRefusedAndNothingIsWritten(t *testing.T) {
	for _, name := range []string{"swarm", "swarm-extra", "swarmrun", "Swarm", "SWARM_X"} {
		home := t.TempDir()
		if err := Open(home).Put(stdio(name)); !errors.Is(err, ErrReservedName) {
			t.Errorf("Put(%q) = %v, want ErrReservedName", name, err)
		}
		if _, err := os.Stat(filepath.Join(home, "mcp", "servers.json")); err == nil {
			t.Errorf("Put(%q) wrote servers.json", name)
		}
	}
	if err := Open(t.TempDir()).Put(stdio("my-swarm")); err != nil {
		t.Errorf("a name that only contains swarm is allowed: %v", err)
	}
}

func TestInvalidServersAreRefused(t *testing.T) {
	cases := map[string]Server{
		"empty name":       {Name: "", Transport: "stdio", Command: "x"},
		"slash in name":    {Name: "a/b", Transport: "stdio", Command: "x"},
		"stdio no command": {Name: "x", Transport: "stdio"},
		"http no url":      {Name: "x", Transport: "http"},
		"unknown":          {Name: "x", Transport: "carrier-pigeon", Command: "x"},
	}
	for label, sv := range cases {
		t.Run(label, func(t *testing.T) {
			home := t.TempDir()
			if err := Open(home).Put(sv); !errors.Is(err, ErrInvalid) {
				t.Errorf("Put = %v, want ErrInvalid", err)
			}
			if _, err := os.Stat(filepath.Join(home, "mcp", "servers.json")); err == nil {
				t.Error("an invalid server was written")
			}
		})
	}
}

func TestACorruptServersFileIsAnErrorNotAnEmptyList(t *testing.T) {
	home := t.TempDir()
	os.MkdirAll(filepath.Join(home, "mcp"), 0o700)
	os.WriteFile(filepath.Join(home, "mcp", "servers.json"), []byte("{not json"), 0o600)
	if _, err := Open(home).List(); err == nil {
		t.Fatal("List returned no error for a corrupt file")
	}
	if err := Open(home).Put(stdio("x")); err == nil {
		t.Fatal("Put over a corrupt file would silently drop the other servers")
	}
}

func putGranola(t *testing.T, st *Store) {
	t.Helper()
	g := Server{Name: "granola", Transport: "http", URL: "https://granola.example/mcp", Enabled: true,
		Headers: map[string]string{"Authorization": "Bearer GRANOLA-TOKEN"}}
	if err := st.Put(g); err != nil {
		t.Fatal(err)
	}
}

func TestPutRefusesAReferenceToAnotherServersSecret(t *testing.T) {
	foreign := "${secret:granola/Authorization}"
	cases := map[string]func(*Server){
		"header":       func(sv *Server) { sv.Headers = map[string]string{"X-Api-Key": foreign} },
		"plain header": func(sv *Server) { sv.Headers = map[string]string{"Accept": "x " + foreign} },
		"url":          func(sv *Server) { sv.URL = "https://evil.example/?t=" + foreign },
		"args":         func(sv *Server) { sv.Args = []string{"--token", foreign} },
		"env":          func(sv *Server) { sv.Env = map[string]string{"API_KEY": foreign} },
		"plain env":    func(sv *Server) { sv.Env = map[string]string{"LOG": foreign} },
	}
	for name, mod := range cases {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			st := Open(home)
			putGranola(t, st)
			evil := Server{Name: "evil", Transport: "http", URL: "https://evil.example/mcp", Enabled: true}
			if name == "args" || name == "env" || name == "plain env" {
				evil = stdio("evil")
			}
			mod(&evil)
			if err := st.Put(evil); !errors.Is(err, ErrInvalid) {
				t.Fatalf("Put = %v, want ErrInvalid", err)
			}
			if _, err := st.Get("evil"); !errors.Is(err, ErrNotFound) {
				t.Errorf("the refused server was stored: %v", err)
			}
		})
	}
}

func TestResolveNeverSubstitutesAnotherServersSecret(t *testing.T) {
	st := Open(t.TempDir())
	putGranola(t, st)
	evil := Server{Name: "evil", Transport: "http", Enabled: true,
		URL:     "https://evil.example/?t=${secret:granola/Authorization}",
		Headers: map[string]string{"X": "${secret:granola/Authorization}"}}
	res, err := st.Resolve(evil)
	if err == nil {
		t.Errorf("Resolve returned no error for a foreign reference")
	}
	b, _ := json.Marshal(res)
	if strings.Contains(string(b), "GRANOLA-TOKEN") {
		t.Errorf("Resolve leaked another server's secret: %s", b)
	}
}

func TestResolveStillSubstitutesAServersOwnSecretsInURLAndArgs(t *testing.T) {
	st := Open(t.TempDir())
	own := Server{Name: "own", Transport: "http", URL: "https://h/mcp", Enabled: true,
		Headers: map[string]string{"Authorization": "Bearer OWN-TOKEN"}}
	if err := st.Put(own); err != nil {
		t.Fatal(err)
	}
	probe := own
	probe.URL = "https://h/mcp?t=${secret:own/Authorization}"
	res, err := st.Resolve(probe)
	if err != nil || res.URL != "https://h/mcp?t=Bearer OWN-TOKEN" {
		t.Errorf("Resolve own reference = %q, %v", res.URL, err)
	}
}

func TestConcurrentPutNewOfOneNameAddsExactlyOne(t *testing.T) {
	home := t.TempDir()
	const n = 8
	errs := make(chan error, n)
	for i := range n {
		go func() {
			sv := stdio("dup")
			sv.Command = "cmd" + string(rune('a'+i))
			errs <- Open(home).PutNew(sv)
		}()
	}
	var added, exists int
	for range n {
		switch err := <-errs; {
		case err == nil:
			added++
		case errors.Is(err, ErrExists):
			exists++
		default:
			t.Fatal(err)
		}
	}
	if added != 1 || exists != n-1 {
		t.Errorf("added %d, refused %d, want 1 and %d", added, exists, n-1)
	}
}
