package assistant

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path"
	"strings"
)

// ErrUnknownRoute is what a route no assistant may call looks like: the same
// words the board's API gives a route that does not exist.
var ErrUnknownRoute = errors.New("Unknown API route.")

// ScopeError says the grant lacks a scope the call needs.
type ScopeError struct{ Scope Scope }

func (e *ScopeError) Error() string {
	return fmt.Sprintf("This assistant isn't allowed to make this call. Grant %s in Swarm → Connected assistants.", e.Scope)
}

// RefusedError is a call the route table refuses outright, whatever the scopes.
type RefusedError struct{ Message string }

func (e *RefusedError) Error() string { return e.Message }

// Resolution is what a call needs: every scope in Need must be held.
type Resolution struct {
	Pattern string
	Need    []Scope
}

// Resolver maps a call to its route's scopes. It returns ErrUnknownRoute for a
// never, local-only or missing route, and a *RefusedError for a body it will
// not allow.
type Resolver interface {
	Resolve(ctx context.Context, method, path string, body []byte) (Resolution, error)
	// List is every route an assistant may call under some scope, sorted by path then method.
	List() []RouteInfo
}

// Call is one API call: Path is the route path without a query string.
type Call struct {
	Method, Path string
	Query        url.Values
	Body         []byte
}

// Result is the handler's answer.
type Result struct {
	Status int
	Header http.Header
	Body   []byte
}

// Dispatcher runs calls against the board's own handlers in-process. Scopes
// are checked here and nowhere else.
type Dispatcher struct {
	Routes  Resolver
	Handler http.Handler
	// Version is what the MCP server reports as its own.
	Version string
}

// ViaAssistant is the via value every dispatched call carries.
const ViaAssistant = "assistant"

// CleanAPIPath reports whether p is a canonical path under /api/. Resolver and
// Dispatcher share it, so both see the same route.
func CleanAPIPath(p string) bool {
	return strings.HasPrefix(p, "/api/") && path.Clean(p) == p
}

// Do runs c as p. The request it builds carries the principal and no
// credential at all: the handlers recognise an assistant by that principal,
// never by a token, so the daemon token is never involved.
func (d *Dispatcher) Do(ctx context.Context, p Principal, c Call) (Result, error) {
	if !CleanAPIPath(c.Path) {
		return Result{}, ErrUnknownRoute
	}
	res, err := d.Routes.Resolve(ctx, c.Method, c.Path, c.Body)
	if err != nil {
		return Result{}, err
	}
	for _, need := range res.Need {
		if !p.Has(need) {
			return Result{}, &ScopeError{Scope: need}
		}
	}
	body := withVia(c.Body)
	req, err := http.NewRequestWithContext(WithPrincipal(ctx, p), c.Method, "/", bytes.NewReader(body))
	if err != nil {
		return Result{}, err
	}
	req.URL = &url.URL{Path: c.Path, RawQuery: c.Query.Encode()}
	req.Header.Set("X-Swarm-Via", ViaAssistant)
	if len(body) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	d.Handler.ServeHTTP(rec, req)
	return Result{Status: rec.Code, Header: rec.Header(), Body: rec.Body.Bytes()}, nil
}

// withVia sets via to assistant in a JSON object body, replacing whatever the
// caller wrote (under any spelling of the key). Any other body is left alone.
func withVia(body []byte) []byte {
	var obj map[string]json.RawMessage
	if json.Unmarshal(body, &obj) != nil || obj == nil {
		return body
	}
	for k := range obj {
		if strings.EqualFold(k, "via") {
			delete(obj, k)
		}
	}
	obj["via"] = json.RawMessage(`"` + ViaAssistant + `"`)
	out, err := json.Marshal(obj)
	if err != nil {
		return body
	}
	return out
}
