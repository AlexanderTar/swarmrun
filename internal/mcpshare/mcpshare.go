// Package mcpshare is Swarm's shared MCP server list: one neutral record per
// server in <home>/mcp/servers.json, with secret-looking values moved to
// <home>/mcp/secrets.json and referenced as ${secret:<server>/<key>}. Both
// files are 0600 and written atomically; secret values never leave
// secrets.json except through Resolve.
package mcpshare

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"
)

// Errors callers can test with errors.Is.
var (
	ErrReservedName = errors.New("mcpshare: names starting with swarm are reserved")
	ErrNotFound     = errors.New("mcpshare: no such server")
	ErrInvalid      = errors.New("mcpshare: invalid server")
)

// Source says where a server came from.
type Source struct {
	Kind  string    `json:"kind"`
	Agent string    `json:"agent,omitempty"`
	At    time.Time `json:"at"`
}

// Server is one shared MCP server in the neutral schema.
type Server struct {
	Name      string            `json:"name"`
	Transport string            `json:"transport"` // stdio, http or sse
	Command   string            `json:"command,omitempty"`
	Args      []string          `json:"args,omitempty"`
	Env       map[string]string `json:"env,omitempty"`
	URL       string            `json:"url,omitempty"`
	Headers   map[string]string `json:"headers,omitempty"`
	Enabled   bool              `json:"enabled"`
	Source    Source            `json:"source"`
}

// Store is the shared list under one Swarm home.
type Store struct{ dir string }

// Open returns the store under home (home/mcp). It creates nothing until a write.
func Open(home string) *Store { return &Store{dir: filepath.Join(home, "mcp")} }

type serversFile struct {
	Servers []Server `json:"servers"`
}

var (
	nameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*$`)
	refRe  = regexp.MustCompile(`\$\{secret:([^}]+)\}`)
)

func (s *Store) serversPath() string { return filepath.Join(s.dir, "servers.json") }
func (s *Store) secretsPath() string { return filepath.Join(s.dir, "secrets.json") }

func ref(server, key string) string { return "${secret:" + server + "/" + key + "}" }

// isSecretHeader and isSecretEnv are the key patterns whose values are secrets.
func isSecretHeader(key string) bool {
	k := strings.ToLower(key)
	switch k {
	case "token", "secret", "password", "apikey":
		return true
	}
	for _, suf := range []string{"authorization", "-key", "-token", "-secret", "-password", "apikey"} {
		if strings.HasSuffix(k, suf) {
			return true
		}
	}
	return false
}

func isSecretEnv(key string) bool {
	k := strings.ToUpper(key)
	switch k {
	case "TOKEN", "SECRET", "PASSWORD", "APIKEY":
		return true
	}
	for _, suf := range []string{"_TOKEN", "_KEY", "_SECRET", "_PASSWORD", "APIKEY"} {
		if strings.HasSuffix(k, suf) {
			return true
		}
	}
	return false
}

func readJSON(path string, v any) error {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, v); err != nil {
		return fmt.Errorf("mcpshare: %s is not valid: %w", path, err)
	}
	return nil
}

func (s *Store) load() (map[string]Server, error) {
	var f serversFile
	if err := readJSON(s.serversPath(), &f); err != nil {
		return nil, err
	}
	m := make(map[string]Server, len(f.Servers))
	for _, sv := range f.Servers {
		m[sv.Name] = sv
	}
	return m, nil
}

func (s *Store) loadSecrets() (map[string]string, error) {
	m := map[string]string{}
	if err := readJSON(s.secretsPath(), &m); err != nil {
		return nil, err
	}
	return m, nil
}

// List returns every server, sorted by name, with secrets still as references.
func (s *Store) List() ([]Server, error) {
	m, err := s.load()
	if err != nil {
		return nil, err
	}
	return sorted(m), nil
}

func sorted(m map[string]Server) []Server {
	out := slices.Collect(maps.Values(m))
	slices.SortFunc(out, func(a, b Server) int { return cmp.Compare(a.Name, b.Name) })
	return out
}

// Get returns one server, secrets still as references.
func (s *Store) Get(name string) (Server, error) {
	m, err := s.load()
	if err != nil {
		return Server{}, err
	}
	sv, ok := m[name]
	if !ok {
		return Server{}, fmt.Errorf("%w: %s", ErrNotFound, name)
	}
	return sv, nil
}

// lock runs fn holding an exclusive lock on the store, so the daemon's hooks
// and the CLI never lose each other's update.
func (s *Store) lock(fn func() error) error {
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return err
	}
	if err := os.Chmod(s.dir, 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(s.dir, ".lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	defer syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	return fn()
}

// Validate says whether sv could be stored: a valid name that is not reserved,
// and the fields its transport needs.
func Validate(sv Server) error { return validate(sv) }

func validate(sv Server) error {
	if sv.Name == "" || !nameRe.MatchString(sv.Name) {
		return fmt.Errorf("%w: name %q must be letters, digits, '.', '_' or '-'", ErrInvalid, sv.Name)
	}
	if strings.HasPrefix(strings.ToLower(sv.Name), "swarm") {
		return fmt.Errorf("%w: %s", ErrReservedName, sv.Name)
	}
	switch sv.Transport {
	case "stdio":
		if sv.Command == "" {
			return fmt.Errorf("%w: %s is stdio and needs a command", ErrInvalid, sv.Name)
		}
	case "http", "sse":
		if sv.URL == "" {
			return fmt.Errorf("%w: %s is %s and needs a url", ErrInvalid, sv.Name, sv.Transport)
		}
	default:
		return fmt.Errorf("%w: transport %q is not stdio, http or sse", ErrInvalid, sv.Transport)
	}
	return nil
}

// Put adds or replaces a server, moving secret-looking values to secrets.json.
// A value that already is a ${secret:...} reference to a stored secret stays a
// reference, so a stored server can be put back after an edit.
func (s *Store) Put(sv Server) error { return s.put(sv, false) }

// ErrExists is what PutNew returns when the name is already taken.
var ErrExists = errors.New("mcpshare: a server with that name already exists")

// PutNew is Put that refuses to replace: the existence check and the write
// happen under one lock, so two concurrent adds cannot overwrite each other.
func (s *Store) PutNew(sv Server) error { return s.put(sv, true) }

func (s *Store) put(sv Server, mustBeNew bool) error {
	if err := validate(sv); err != nil {
		return err
	}
	return s.lock(func() error {
		servers, err := s.load()
		if err != nil {
			return err
		}
		if _, ok := servers[sv.Name]; ok && mustBeNew {
			return fmt.Errorf("%w: %s", ErrExists, sv.Name)
		}
		old, err := s.loadSecrets()
		if err != nil {
			return err
		}
		if err := checkRefs(sv, old); err != nil {
			return err
		}
		secrets := make(map[string]string, len(old))
		for k, v := range old {
			if !strings.HasPrefix(k, sv.Name+"/") {
				secrets[k] = v
			}
		}
		sv.Env, err = extract(sv.Name, sv.Env, isSecretEnv, old, secrets)
		if err != nil {
			return err
		}
		sv.Headers, err = extract(sv.Name, sv.Headers, isSecretHeader, old, secrets)
		if err != nil {
			return err
		}
		if sv.Source.At.IsZero() {
			sv.Source.At = time.Now().UTC()
		}
		servers[sv.Name] = sv
		return s.save(servers, secrets)
	})
}

// checkRefs refuses a ${secret:...} reference anywhere in sv unless it points
// at one of sv's own stored secrets: a server could otherwise read another
// server's token by naming it in its own URL, args, env or headers.
func checkRefs(sv Server, secrets map[string]string) error {
	vals := slices.Concat([]string{sv.URL}, sv.Args, slices.Collect(maps.Values(sv.Env)), slices.Collect(maps.Values(sv.Headers)))
	for _, v := range vals {
		for _, m := range refRe.FindAllStringSubmatch(v, -1) {
			if !strings.HasPrefix(m[1], sv.Name+"/") {
				return fmt.Errorf("%w: %s may only refer to its own secrets", ErrInvalid, sv.Name)
			}
			if _, ok := secrets[m[1]]; !ok {
				return fmt.Errorf("%w: %s refers to a secret that does not exist", ErrInvalid, sv.Name)
			}
		}
	}
	return nil
}

// extract returns a copy of vals with secret values replaced by references,
// filling secrets with the values it moved or carried over from old.
func extract(server string, vals map[string]string, isSecret func(string) bool, old, secrets map[string]string) (map[string]string, error) {
	if vals == nil {
		return nil, nil
	}
	out := make(map[string]string, len(vals))
	for k, v := range vals {
		if ms := refRe.FindAllStringSubmatch(v, -1); ms != nil {
			for _, m := range ms {
				secrets[m[1]] = old[m[1]] // checkRefs: it is this server's own and exists
			}
			out[k] = v
			continue
		}
		if v == "" || !isSecret(k) {
			out[k] = v
			continue
		}
		id := server + "/" + k
		if prev, ok := secrets[id]; ok && prev != v {
			return nil, fmt.Errorf("%w: %s has two different secrets named %s", ErrInvalid, server, k)
		}
		secrets[id] = v
		out[k] = ref(server, k)
	}
	return out, nil
}

// save writes secrets first so a reference in servers.json never dangles.
func (s *Store) save(servers map[string]Server, secrets map[string]string) error {
	sb, err := json.MarshalIndent(secrets, "", "  ")
	if err != nil {
		return err
	}
	if err := WriteSecretFile(s.secretsPath(), append(sb, '\n')); err != nil {
		return err
	}
	b, err := json.MarshalIndent(serversFile{Servers: sorted(servers)}, "", "  ")
	if err != nil {
		return err
	}
	return WriteSecretFile(s.serversPath(), append(b, '\n'))
}

// Remove deletes a server and its secrets.
func (s *Store) Remove(name string) error {
	return s.lock(func() error {
		servers, err := s.load()
		if err != nil {
			return err
		}
		if _, ok := servers[name]; !ok {
			return fmt.Errorf("%w: %s", ErrNotFound, name)
		}
		secrets, err := s.loadSecrets()
		if err != nil {
			return err
		}
		delete(servers, name)
		maps.DeleteFunc(secrets, func(k, _ string) bool { return strings.HasPrefix(k, name+"/") })
		return s.save(servers, secrets)
	})
}

// SetEnabled turns a server on or off.
func (s *Store) SetEnabled(name string, enabled bool) error {
	return s.lock(func() error {
		servers, err := s.load()
		if err != nil {
			return err
		}
		sv, ok := servers[name]
		if !ok {
			return fmt.Errorf("%w: %s", ErrNotFound, name)
		}
		sv.Enabled = enabled
		servers[name] = sv
		secrets, err := s.loadSecrets()
		if err != nil {
			return err
		}
		return s.save(servers, secrets)
	})
}

// Resolve returns a copy of sv with every ${secret:...} reference replaced by
// its value. The result holds real secrets: write it only to a 0600 file, and
// never log it or put it in argv.
func (s *Store) Resolve(sv Server) (Server, error) {
	secrets, err := s.loadSecrets()
	if err != nil {
		return Server{}, err
	}
	if err := checkRefs(sv, secrets); err != nil {
		return Server{}, err
	}
	sub := func(v string) string {
		return refRe.ReplaceAllStringFunc(v, func(r string) string {
			return secrets[refRe.FindStringSubmatch(r)[1]] // checkRefs: own and present
		})
	}
	mapVals := func(m map[string]string) map[string]string {
		if m == nil {
			return nil
		}
		out := make(map[string]string, len(m))
		for k, v := range m {
			out[k] = sub(v)
		}
		return out
	}
	out := sv
	out.Env, out.Headers = mapVals(sv.Env), mapVals(sv.Headers)
	out.URL = sub(sv.URL)
	out.Args = slices.Clone(sv.Args)
	for i := range out.Args {
		out.Args[i] = sub(out.Args[i])
	}
	return out, nil
}

// WriteSecretFile writes data to path atomically (temp file in the same
// folder, fsync, rename) with mode 0600 from creation, even when path already
// exists at another mode: install.WriteFileAtomic keeps the old mode, which
// would leave a secret-bearing file readable by others.
func WriteSecretFile(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
