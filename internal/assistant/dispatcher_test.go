package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// fakeRoutes resolves "METHOD path" keys; anything else is an unknown route.
type fakeRoutes map[string]Resolution

func (f fakeRoutes) Resolve(_ context.Context, method, path string, _ []byte) (Resolution, error) {
	if r, ok := f[method+" "+path]; ok {
		return r, nil
	}
	return Resolution{}, ErrUnknownRoute
}

func (fakeRoutes) List() []RouteInfo { return nil }

// recorder is a handler that remembers the one request it served.
type recorder struct {
	calls int
	req   *http.Request
	body  string
}

func (h *recorder) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.calls++
	h.req = r
	b, _ := io.ReadAll(r.Body)
	h.body = string(b)
	w.Header().Set("X-Seen", "1")
	w.WriteHeader(http.StatusCreated)
	io.WriteString(w, `{"ok":true}`)
}

func TestDispatchNeedsEveryScope(t *testing.T) {
	routes := fakeRoutes{"POST /api/x": {Pattern: "POST /api/x", Need: []Scope{Write, Control}}}
	cases := []struct {
		name    string
		scopes  []Scope
		missing Scope // "" means the call runs
	}{
		{"holds both", []Scope{Read, Write, Control}, ""},
		{"lacks write", []Scope{Read, Control}, Write},
		{"lacks control", []Scope{Read, Write, Approve, Admin}, Control},
		{"read only", []Scope{Read}, Write},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := &recorder{}
			d := &Dispatcher{Routes: routes, Handler: h}
			res, err := d.Do(context.Background(), Principal{GrantID: "gnt_1", Scopes: c.scopes}, Call{Method: "POST", Path: "/api/x"})
			if c.missing == "" {
				if err != nil || h.calls != 1 || res.Status != http.StatusCreated || res.Header.Get("X-Seen") != "1" || string(res.Body) != `{"ok":true}` {
					t.Fatalf("res=%+v err=%v calls=%d", res, err, h.calls)
				}
				return
			}
			var se *ScopeError
			if !errors.As(err, &se) || se.Scope != c.missing || !strings.Contains(err.Error(), string(c.missing)) {
				t.Fatalf("err = %v, want a ScopeError for %s", err, c.missing)
			}
			if h.calls != 0 {
				t.Fatalf("the handler ran %d times without the scope", h.calls)
			}
		})
	}
}

func TestDispatchSpeaksAsTheAssistantAndNeverCarriesACredential(t *testing.T) {
	routes := fakeRoutes{"POST /api/requests/r1/answer": {Need: []Scope{Control}}}
	h := &recorder{}
	d := &Dispatcher{Routes: routes, Handler: h}
	p := Principal{GrantID: "gnt_7", ClientName: "Muse", Scopes: []Scope{Control}}
	_, err := d.Do(context.Background(), p, Call{Method: "POST", Path: "/api/requests/r1/answer",
		Query: url.Values{"a": {"1"}}, Body: []byte(`{"text":"yes","via":"cli"}`)})
	if err != nil || h.calls != 1 {
		t.Fatalf("err=%v calls=%d", err, h.calls)
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(h.body), &body); err != nil || body["via"] != "assistant" || body["text"] != "yes" {
		t.Fatalf("body = %s (%v)", h.body, err)
	}
	r := h.req
	if r.Header.Get("X-Swarm-Via") != "assistant" {
		t.Errorf("X-Swarm-Via = %q", r.Header.Get("X-Swarm-Via"))
	}
	for _, name := range []string{"Authorization", "Cookie"} {
		if v := r.Header.Get(name); v != "" {
			t.Errorf("%s = %q, want none: a dispatched call carries no credential", name, v)
		}
	}
	got, ok := PrincipalFrom(r.Context())
	if !ok || got.GrantID != "gnt_7" || got.ClientName != "Muse" {
		t.Errorf("principal = %+v, %v", got, ok)
	}
	if r.URL.Path != "/api/requests/r1/answer" || r.URL.Query().Get("a") != "1" || r.Method != "POST" {
		t.Errorf("request = %s %s", r.Method, r.URL)
	}
}

func TestDispatchSetsViaOnAnEmptyBodyToo(t *testing.T) {
	h := &recorder{}
	d := &Dispatcher{Routes: fakeRoutes{"POST /api/x": {Need: []Scope{Read}}}, Handler: h}
	if _, err := d.Do(context.Background(), Principal{Scopes: []Scope{Read}}, Call{Method: "POST", Path: "/api/x"}); err != nil {
		t.Fatal(err)
	}
	if h.req.Header.Get("X-Swarm-Via") != "assistant" {
		t.Fatalf("X-Swarm-Via = %q", h.req.Header.Get("X-Swarm-Via"))
	}
}

func TestDispatchRefusesWhatIsNotTheBoardAPI(t *testing.T) {
	// even a resolver that would allow them cannot make the dispatcher leave /api/
	routes := fakeRoutes{}
	for _, p := range []string{"/assistant/mcp", "/oauth/token", "/.well-known/x", "/mcp", "/api", "/apix", "/api/../mcp", "/api//x", ""} {
		routes["POST "+p] = Resolution{Need: []Scope{Read}}
	}
	h := &recorder{}
	d := &Dispatcher{Routes: routes, Handler: h}
	for p := range routes {
		_, err := d.Do(context.Background(), Principal{Scopes: []Scope{Read, Write, Control, Approve, Admin}}, Call{Method: "POST", Path: strings.TrimPrefix(p, "POST ")})
		if !errors.Is(err, ErrUnknownRoute) || err.Error() != "Unknown API route." {
			t.Errorf("%q: err = %v, want Unknown API route.", p, err)
		}
	}
	if h.calls != 0 {
		t.Fatalf("the handler ran %d times", h.calls)
	}
}

func TestDispatchPassesTheResolversRefusalThrough(t *testing.T) {
	refused := &RefusedError{Message: "No."}
	d := &Dispatcher{Routes: refusingRoutes{refused}, Handler: &recorder{}}
	_, err := d.Do(context.Background(), Principal{Scopes: []Scope{Read}}, Call{Method: "PATCH", Path: "/api/items/X"})
	if !errors.Is(err, refused) {
		t.Fatalf("err = %v", err)
	}
}

type refusingRoutes struct{ err error }

func (r refusingRoutes) Resolve(context.Context, string, string, []byte) (Resolution, error) {
	return Resolution{}, r.err
}

func (refusingRoutes) List() []RouteInfo { return nil }

func TestNeverIsHeldByNoOne(t *testing.T) {
	p := Principal{Scopes: []Scope{Read, Never}}
	if p.Has(Never) || !p.Has(Read) || p.Has(Write) {
		t.Fatalf("Has: never=%v read=%v write=%v", p.Has(Never), p.Has(Read), p.Has(Write))
	}
}
