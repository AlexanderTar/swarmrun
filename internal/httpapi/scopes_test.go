package httpapi

import (
	"strings"
	"testing"

	"github.com/AlexanderTar/swarmrun/internal/assistant"
)

func TestEveryRouteCarriesAScope(t *testing.T) {
	e := newEnv(t, func(d *Deps) { d.Dev = true }) // Dev registers the seed route too
	registered := map[string]bool{}
	for _, rt := range e.s.routes {
		key := rt.method + " " + rt.pattern
		registered[key] = true
		sc, ok := routeScope(rt)
		if !ok {
			t.Errorf("%s has no scope tag", key)
			continue
		}
		if sc == assistant.Never {
			continue
		}
		if localOnlyRoute(rt) {
			t.Errorf("%s is local-only but tagged %q, want never", key, sc)
		}
		if strings.HasPrefix(rt.pattern, "/api/auth/") || strings.HasPrefix(rt.pattern, "/oauth/") ||
			strings.HasPrefix(rt.pattern, "/.well-known/") || strings.HasPrefix(rt.pattern, "/assistant/") ||
			rt.pattern == "/api/events" || rt.auth == authOAuth {
			t.Errorf("%s is off limits to assistants but tagged %q, want never", key, sc)
		}
	}
	for key := range routeScopes {
		if !registered[key] {
			t.Errorf("scope tag %q matches no registered route", key)
		}
	}
}
