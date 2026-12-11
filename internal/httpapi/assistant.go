package httpapi

import (
	"cmp"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/AlexanderTar/swarmrun/internal/assistant"
	"github.com/AlexanderTar/swarmrun/internal/items"
	"github.com/AlexanderTar/swarmrun/internal/runtime"
)

// Resolve is the assistant dispatcher's route table lookup. It finds the route
// the mux would run for the call and returns the scopes that route needs. A
// route tagged never, a local-only route, an OAuth route or no route at all is
// ErrUnknownRoute, the words a missing route gets.
func (s *Server) Resolve(ctx context.Context, method, p string, body []byte) (assistant.Resolution, error) {
	switch method {
	case http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
	default:
		return assistant.Resolution{}, assistant.ErrUnknownRoute
	}
	if !assistant.CleanAPIPath(p) {
		return assistant.Resolution{}, assistant.ErrUnknownRoute
	}
	req, err := http.NewRequestWithContext(ctx, method, "/", nil)
	if err != nil {
		return assistant.Resolution{}, assistant.ErrUnknownRoute
	}
	req.URL = &url.URL{Path: p}
	_, pattern := s.mux.Handler(req)
	rt, ok := s.routeIndex[pattern]
	if !ok || localOnlyRoute(rt) || rt.auth == authOAuth || rt.auth == authAssistant {
		return assistant.Resolution{}, assistant.ErrUnknownRoute
	}
	sc, tagged := routeScope(rt)
	if !tagged || sc == assistant.Never {
		return assistant.Resolution{}, assistant.ErrUnknownRoute
	}
	res := assistant.Resolution{Pattern: pattern, Need: []assistant.Scope{sc}}
	parts := strings.Split(p, "/") // "", "api", resource, id, ...
	switch pattern {
	case "POST /api/requests/{id}/answer":
		res.Need = []assistant.Scope{s.answerScope(ctx, parts[3])}
	case "PATCH /api/items/{key}":
		res.Need, err = s.patchItemScopes(ctx, parts[3], body)
	}
	return res, err
}

// List is the routes an assistant may call under some scope, by path then method.
// A route's scope is its base one; the two body-dependent routes can need more.
func (s *Server) List() []assistant.RouteInfo {
	var out []assistant.RouteInfo
	for _, rt := range s.routes {
		sc, ok := routeScope(rt)
		if !ok || sc == assistant.Never || localOnlyRoute(rt) || rt.auth == authOAuth || rt.auth == authAssistant {
			continue
		}
		out = append(out, assistant.RouteInfo{Method: rt.method, Path: rt.pattern, Scope: sc})
	}
	slices.SortFunc(out, func(a, b assistant.RouteInfo) int {
		return cmp.Or(cmp.Compare(a.Path, b.Path), cmp.Compare(a.Method, b.Method))
	})
	return out
}

// answerScope: a plain question needs control, every other kind needs approve,
// and so does a request that can't be read (the handler then says why).
func (s *Server) answerScope(ctx context.Context, id string) assistant.Scope {
	if s.RT != nil {
		if req, err := s.RT.RequestByID(ctx, id); err == nil && req.Kind == runtime.KindQuestion {
			return assistant.Control
		}
	}
	return assistant.Approve
}

// patchableFields are the only keys PATCH /api/items/{key} takes from an assistant.
// priority was removed; it is let through so the handler refuses it by name.
var patchableFields = map[string]bool{
	"revision": true, "title": true, "brief": true, "acceptance": true, "priority": true,
	"status": true, "resolved_by": true, "abandon_unmerged": true,
}

func refused(msg string) error { return &assistant.RefusedError{Message: msg} }

// patchItemScopes prices a PATCH by what it changes: text edits are write,
// cancelling and reopening are control, and closing an item as done (with or
// without resolved_by) or abandoning unmerged work is approve. Starting work is
// POST /api/items/{key}/orchestrator, never a status patch, and any field or
// transition not listed here is refused.
func (s *Server) patchItemScopes(ctx context.Context, key string, body []byte) ([]assistant.Scope, error) {
	var f map[string]json.RawMessage
	if json.Unmarshal(body, &f) != nil || f == nil {
		return nil, refused("An item update must be a JSON object.")
	}
	for k := range f {
		if !patchableFields[k] {
			return nil, refused("An assistant can't set " + k + " on an item.")
		}
	}
	need := map[assistant.Scope]bool{}
	for _, k := range []string{"title", "brief", "acceptance"} {
		if _, ok := f[k]; ok {
			need[assistant.Write] = true
		}
	}
	if raw, ok := f["resolved_by"]; ok && string(raw) != "null" {
		need[assistant.Approve] = true
	}
	if raw, ok := f["abandon_unmerged"]; ok {
		var abandon bool
		if json.Unmarshal(raw, &abandon) != nil {
			return nil, refused("abandon_unmerged must be true or false.")
		}
		if abandon {
			need[assistant.Approve] = true
		}
	}
	if raw, ok := f["status"]; ok && string(raw) != "null" {
		var to items.Status
		if json.Unmarshal(raw, &to) != nil {
			return nil, refused("status must be a string.")
		}
		sc, err := s.statusScope(ctx, key, to)
		if err != nil {
			return nil, err
		}
		if sc != "" {
			need[sc] = true
		}
	}
	out := make([]assistant.Scope, 0, len(need))
	for _, sc := range []assistant.Scope{assistant.Write, assistant.Control, assistant.Approve} {
		if need[sc] {
			out = append(out, sc)
		}
	}
	if len(out) == 0 {
		out = append(out, assistant.Write)
	}
	return out, nil
}

// statusScope is the scope moving item key to status to needs; "" means no change.
func (s *Server) statusScope(ctx context.Context, key string, to items.Status) (assistant.Scope, error) {
	switch to {
	case items.Done:
		return assistant.Approve, nil
	case items.Cancelled:
		return assistant.Control, nil
	case items.Blocked:
		return assistant.Write, nil
	}
	it, err := s.Items.Get(ctx, key)
	if err != nil {
		return "", refused("That item can't be read.")
	}
	switch {
	case it.Status == to:
		return "", nil
	case it.Status == items.Blocked: // unblocking restores whatever status it was blocked from
		return assistant.Write, nil
	case to == items.Ready && it.Status == items.Draft: // promote
		return assistant.Write, nil
	case to == items.Ready && (it.Status == items.Done || it.Status == items.Cancelled): // reopen
		return assistant.Control, nil
	}
	msg := "An assistant can't move an item from " + string(it.Status) + " to " + string(to) + "."
	if to == items.InProgress {
		msg += " Starting work is its own call."
	}
	return "", refused(msg)
}

// bodyScopes are the routes whose scope depends on the body or the request they
// act on. The dispatcher prices each call exactly; the handler can't see the
// body in time, so it only requires the grant to hold one of the scopes the call
// could need.
var bodyScopes = map[string][]assistant.Scope{
	"PATCH /api/items/{key}":         {write, control, approve},
	"POST /api/requests/{id}/answer": {control, approve},
}

// assistantHolds is whether p holds what rt needs, for the handler's own check
// behind the dispatcher. A route no assistant may call is held by no one.
func assistantHolds(rt route, p assistant.Principal) bool {
	sc, ok := routeScope(rt)
	if !ok || sc == assistant.Never {
		return false
	}
	if alts, ok := bodyScopes[rt.method+" "+rt.pattern]; ok {
		return slices.ContainsFunc(alts, p.Has)
	}
	return p.Has(sc)
}
