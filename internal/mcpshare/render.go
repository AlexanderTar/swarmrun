package mcpshare

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"

	"github.com/AlexanderTar/swarmrun/internal/kinds"
)

// Entry is one shared server in a kind's native schema, secrets resolved.
type Entry struct {
	Name   string
	Config map[string]any
}

// Servers is the rendered list, in order. It marshals to a JSON object in list
// order, so an adapter appends its own "swarm" entry and it stays last. Its
// values hold real secrets: write them only to a 0600 file (WriteSecretFile).
type Servers []Entry

func (s Servers) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, e := range s {
		if i > 0 {
			b.WriteByte(',')
		}
		k, err := json.Marshal(e.Name)
		if err != nil {
			return nil, err
		}
		v, err := json.Marshal(e.Config)
		if err != nil {
			return nil, err
		}
		b.Write(k)
		b.WriteByte(':')
		b.Write(v)
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

// Map is the servers keyed by name, for TOML documents (table order is free).
func (s Servers) Map() map[string]any {
	m := make(map[string]any, len(s))
	for _, e := range s {
		m[e.Name] = e.Config
	}
	return m
}

// Render returns the enabled shared servers in kind's native schema, sorted by
// name, with secrets resolved. A server the kind has no transport for (sse for
// Codex and Muse) is left out. A server that cannot be rendered, such as one
// whose secret is gone, is left out and reported in the returned error, which
// names servers only and never holds a secret; the rest still come back, so
// one broken entry cannot stop an agent from launching.
func (s *Store) Render(kind kinds.AgentKind) (Servers, error) {
	list, err := s.List()
	if err != nil {
		return nil, err
	}
	var out Servers
	var errs []error
	for _, sv := range list {
		if !sv.Enabled {
			continue
		}
		cfg := native(kind, sv)
		if cfg == nil {
			continue
		}
		res, err := s.Resolve(sv)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		out = append(out, Entry{Name: sv.Name, Config: native(kind, res)})
	}
	return out, errors.Join(errs...)
}

// native is sv in kind's schema, or nil when the kind cannot run its transport.
func native(kind kinds.AgentKind, sv Server) map[string]any {
	stdio := sv.Transport == "stdio"
	c := map[string]any{}
	set := func(k string, v any) { c[k] = v }
	if stdio {
		set("command", sv.Command)
		if len(sv.Args) > 0 {
			set("args", sv.Args)
		}
		if len(sv.Env) > 0 {
			set("env", maps.Clone(sv.Env))
		}
	}
	headers := func(key string) {
		if len(sv.Headers) > 0 {
			set(key, maps.Clone(sv.Headers))
		}
	}
	switch kind {
	case kinds.Claude, kinds.Cursor:
		set("type", sv.Transport)
		if !stdio {
			set("url", sv.URL)
			headers("headers")
		}
	case kinds.Agy:
		if !stdio {
			set("serverUrl", sv.URL)
			headers("headers")
		}
	case kinds.Muse:
		switch sv.Transport {
		case "stdio":
			set("type", "stdio")
		case "http":
			set("type", "streamable-http")
			set("url", sv.URL)
			headers("headers")
		default:
			return nil
		}
	case kinds.Codex:
		if sv.Transport == "sse" {
			return nil
		}
		if !stdio {
			set("url", sv.URL)
			headers("http_headers")
		}
	case kinds.Grok:
		set("enabled", true)
		if !stdio {
			set("url", sv.URL)
			headers("headers")
		}
	default:
		return nil
	}
	return c
}
