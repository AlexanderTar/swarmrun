package mcpshare

import (
	"fmt"

	"github.com/AlexanderTar/swarmrun/internal/kinds"
)

// FromNative is Render's inverse for one entry: the neutral server for an
// entry an agent of kind wrote in its own config (parsed JSON or TOML, so
// lists and maps hold any). Secrets stay inline, so the result is a Server to
// Put, never to log. An entry with nothing to run, or one the agent switched
// off, is ErrInvalid. kind is accepted for the day a kind spells an entry
// differently: today every kind's keys are read the same way.
func FromNative(_ kinds.AgentKind, name string, cfg map[string]any) (Server, error) {
	if on, ok := cfg["enabled"].(bool); ok && !on {
		return Server{}, fmt.Errorf("%w: %s is switched off", ErrInvalid, name)
	}
	sv := Server{Name: name, Enabled: true}
	url := firstString(cfg, "url", "serverUrl")
	switch cmd := firstString(cfg, "command"); {
	case url != "":
		sv.Transport, sv.URL = "http", url
		if firstString(cfg, "type") == "sse" {
			sv.Transport = "sse"
		}
		sv.Headers = stringMap(cfg["headers"])
		if sv.Headers == nil {
			sv.Headers = stringMap(cfg["http_headers"])
		}
	case cmd != "":
		sv.Transport, sv.Command = "stdio", cmd
		sv.Args = stringList(cfg["args"])
		sv.Env = stringMap(cfg["env"])
	default:
		return Server{}, fmt.Errorf("%w: %s has no command or url", ErrInvalid, name)
	}
	return sv, nil
}

func firstString(cfg map[string]any, keys ...string) string {
	for _, k := range keys {
		if s, ok := cfg[k].(string); ok && s != "" {
			return s
		}
	}
	return ""
}

func stringList(v any) []string {
	switch l := v.(type) {
	case []string:
		return append([]string(nil), l...)
	case []any:
		out := make([]string, 0, len(l))
		for _, e := range l {
			if s, ok := e.(string); ok {
				out = append(out, s)
			}
		}
		if len(out) > 0 {
			return out
		}
	}
	return nil
}

func stringMap(v any) map[string]string {
	switch m := v.(type) {
	case map[string]string:
		if len(m) > 0 {
			out := make(map[string]string, len(m))
			for k, s := range m {
				out[k] = s
			}
			return out
		}
	case map[string]any:
		out := map[string]string{}
		for k, e := range m {
			if s, ok := e.(string); ok {
				out[k] = s
			}
		}
		if len(out) > 0 {
			return out
		}
	}
	return nil
}
