package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/AlexanderTar/swarmrun/internal/assistant"
	"github.com/AlexanderTar/swarmrun/internal/items"
)

var allScopes = []assistant.Scope{assistant.Read, assistant.Write, assistant.Control, assistant.Approve, assistant.Admin}

func principalWith(scopes ...assistant.Scope) assistant.Principal {
	return assistant.Principal{GrantID: "gnt_test", ClientName: "Test Assistant", Scopes: scopes}
}

func dispatcherFor(s *Server) *assistant.Dispatcher {
	return &assistant.Dispatcher{Routes: s, Handler: s.Handler()}
}

// without returns allScopes minus drop.
func without(drop assistant.Scope) []assistant.Scope {
	var out []assistant.Scope
	for _, sc := range allScopes {
		if sc != drop {
			out = append(out, sc)
		}
	}
	return out
}

// concretePath fills a route pattern's wildcards with a placeholder.
func concretePath(pattern string) string {
	segs := strings.Split(pattern, "/")
	for i, seg := range segs {
		if strings.HasPrefix(seg, "{") {
			segs[i] = "x"
		}
	}
	return strings.Join(segs, "/")
}

func TestEveryAssistantRouteNeedsExactlyItsScope(t *testing.T) {
	e := newEnv(t, func(d *Deps) { d.Dev = true })
	d := dispatcherFor(e.s)
	checked := 0
	for _, rt := range e.s.routes {
		sc, _ := routeScope(rt)
		if sc == assistant.Never {
			continue
		}
		// these two are scoped by what they carry; their own tests cover them
		if rt.pattern == "/api/requests/{id}/answer" || rt.pattern == "/api/items/{key}" && rt.method == "PATCH" {
			continue
		}
		checked++
		path := concretePath(rt.pattern)
		res, err := e.s.Resolve(context.Background(), rt.method, path, nil)
		if err != nil || !reflect.DeepEqual(res.Need, []assistant.Scope{sc}) {
			t.Errorf("%s %s: need %v, err %v; want [%s]", rt.method, rt.pattern, res.Need, err, sc)
		}
		// a grant with every other scope is stopped, naming the missing one, before any handler runs
		_, err = d.Do(context.Background(), principalWith(without(sc)...), assistant.Call{Method: rt.method, Path: path})
		var se *assistant.ScopeError
		if !errors.As(err, &se) || se.Scope != sc || !strings.Contains(err.Error(), string(sc)) {
			t.Errorf("%s %s without %s: err = %v", rt.method, rt.pattern, sc, err)
		}
	}
	if checked < 30 {
		t.Fatalf("checked only %d routes", checked)
	}
}

func TestAnswerScopeFollowsTheKindOfRequest(t *testing.T) {
	e, seed := newRequestServer(t)
	d := dispatcherFor(e.s)
	answer := func(id string, scopes ...assistant.Scope) (assistant.Result, error) {
		return d.Do(context.Background(), principalWith(scopes...), assistant.Call{Method: "POST",
			Path: "/api/requests/" + id + "/answer", Body: []byte(`{"text":"Yes, keep it.","via":"board"}`)})
	}
	scopeOf := func(err error) assistant.Scope {
		var se *assistant.ScopeError
		if errors.As(err, &se) {
			return se.Scope
		}
		return ""
	}
	// a question needs control; approve does not stand in for it
	if _, err := answer(seed.QuestionID, assistant.Read, assistant.Write, assistant.Approve, assistant.Admin); scopeOf(err) != assistant.Control {
		t.Fatalf("question without control: err = %v", err)
	}
	// any other kind needs approve; control does not stand in for it
	if _, err := answer(seed.ApprovalID, assistant.Read, assistant.Write, assistant.Control, assistant.Admin); scopeOf(err) != assistant.Approve {
		t.Fatalf("approval without approve: err = %v", err)
	}
	// a request that does not exist needs the stricter scope
	if _, err := answer("req_nope", assistant.Control); scopeOf(err) != assistant.Approve {
		t.Fatalf("missing request with control only: err = %v", err)
	}
	res, err := answer(seed.QuestionID, assistant.Read, assistant.Control)
	if err != nil || res.Status != http.StatusOK {
		t.Fatalf("question with control = %d %s (%v)", res.Status, res.Body, err)
	}
	var got map[string]any
	json.Unmarshal(res.Body, &got)
	if got["state"] != "answered" || got["responded_via"] != "assistant" {
		t.Fatalf("answered request = %v", got)
	}
	// the non-question kind gets past the scope gate with approve
	if _, err := answer(seed.ApprovalID, assistant.Read, assistant.Approve); scopeOf(err) != "" {
		t.Fatalf("approval with approve: err = %v", err)
	}
}

func TestPatchItemScopeFollowsTheBody(t *testing.T) {
	e := newEnv(t)
	mk := func(status items.Status) string {
		it, err := e.items.Create(bg, items.CreateInput{Type: items.Chore, Title: "A chore"}, items.User("board"))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.s.DB.ExecContext(bg, `UPDATE items SET status = ? WHERE key = ?`, string(status), it.Key); err != nil {
			t.Fatal(err)
		}
		return it.Key
	}
	W, C, A := assistant.Write, assistant.Control, assistant.Approve
	cases := []struct {
		name string
		from items.Status
		body string
		need []assistant.Scope // nil means refused
	}{
		{"edit title", items.Draft, `{"revision":1,"title":"New"}`, []assistant.Scope{W}},
		{"edit every text field", items.InProgress, `{"revision":1,"title":"T","brief":"B","acceptance":["a"],"priority":2}`, []assistant.Scope{W}},
		{"draft to ready", items.Draft, `{"revision":1,"status":"ready"}`, []assistant.Scope{W}},
		{"ready to blocked", items.Ready, `{"revision":1,"status":"blocked"}`, []assistant.Scope{W}},
		{"in progress to blocked", items.InProgress, `{"revision":1,"status":"blocked"}`, []assistant.Scope{W}},
		{"unblock to ready", items.Blocked, `{"revision":1,"status":"ready"}`, []assistant.Scope{W}},
		{"unblock to in progress", items.Blocked, `{"revision":1,"status":"in_progress"}`, []assistant.Scope{W}},
		// an item can be blocked from any status, so unblocking can restore any of them
		{"unblock back to in review", items.Blocked, `{"revision":1,"status":"in_review"}`, []assistant.Scope{W}},
		{"unblock back to awaiting approval", items.Blocked, `{"revision":1,"status":"awaiting_approval"}`, []assistant.Scope{W}},
		{"unblock never skips what done needs", items.Blocked, `{"revision":1,"status":"done"}`, []assistant.Scope{A}},
		{"unblock never skips what cancelling needs", items.Blocked, `{"revision":1,"status":"cancelled"}`, []assistant.Scope{C}},
		{"cancel", items.InProgress, `{"revision":1,"status":"cancelled"}`, []assistant.Scope{C}},
		{"cancel from draft", items.Draft, `{"revision":1,"status":"cancelled"}`, []assistant.Scope{C}},
		{"reopen a done item", items.Done, `{"revision":1,"status":"ready"}`, []assistant.Scope{C}},
		{"reopen a cancelled item", items.Cancelled, `{"revision":1,"status":"ready"}`, []assistant.Scope{C}},
		{"done", items.InReview, `{"revision":1,"status":"done"}`, []assistant.Scope{A}},
		{"resolve a draft as done", items.Draft, `{"revision":1,"status":"done","resolved_by":"EPIC-1"}`, []assistant.Scope{A}},
		{"abandon unmerged", items.InReview, `{"revision":1,"status":"done","resolved_by":"EPIC-1","abandon_unmerged":true}`, []assistant.Scope{A}},
		{"abandon without a status", items.Ready, `{"revision":1,"abandon_unmerged":true}`, []assistant.Scope{A}},
		{"edit and cancel need both", items.Ready, `{"revision":1,"title":"T","status":"cancelled"}`, []assistant.Scope{W, C}},
		{"edit and done", items.Ready, `{"revision":1,"priority":1,"status":"done"}`, []assistant.Scope{W, A}},
		{"same status is no change", items.Ready, `{"revision":1,"status":"ready","title":"T"}`, []assistant.Scope{W}},
		// starting work is POST /api/items/{key}/orchestrator, never a PATCH
		{"ready to in progress", items.Ready, `{"revision":1,"status":"in_progress"}`, nil},
		{"draft to in progress", items.Draft, `{"revision":1,"status":"in_progress"}`, nil},
		{"back to draft", items.Ready, `{"revision":1,"status":"draft"}`, nil},
		{"into review", items.InProgress, `{"revision":1,"status":"in_review"}`, nil},
		{"into awaiting approval", items.InProgress, `{"revision":1,"status":"awaiting_approval"}`, nil},
		{"reopen to in progress", items.Done, `{"revision":1,"status":"in_progress"}`, nil},
		{"unknown status", items.Ready, `{"revision":1,"status":"launched"}`, nil},
		{"repos have no patch field", items.Draft, `{"revision":1,"repos":["r"]}`, nil},
		{"unlisted field", items.Draft, `{"revision":1,"tdd_exempt":"docs"}`, nil},
		{"override reason", items.Ready, `{"revision":1,"status":"in_progress","override_reason":"I say so"}`, nil},
		{"waivers", items.Ready, `{"revision":1,"waive":[{"gate":"final_review","reason":"x"}]}`, nil},
		{"workflow", items.Ready, `{"revision":1,"workflow":{}}`, nil},
		{"via smuggled into the body is no field", items.Ready, `{"revision":1,"via":"board"}`, nil},
		{"not JSON", items.Ready, `not json`, nil},
		{"not an object", items.Ready, `[1]`, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			key := mk(c.from)
			res, err := e.s.Resolve(context.Background(), "PATCH", "/api/items/"+key, []byte(c.body))
			if c.need == nil {
				var re *assistant.RefusedError
				if !errors.As(err, &re) {
					t.Fatalf("got need %v, err %v; want a refusal", res.Need, err)
				}
				return
			}
			if err != nil || !sameScopes(res.Need, c.need) {
				t.Fatalf("need %v, err %v; want %v", res.Need, err, c.need)
			}
		})
	}
}

func sameScopes(a, b []assistant.Scope) bool {
	return slices.Equal(slices.Sorted(slices.Values(a)), slices.Sorted(slices.Values(b)))
}

// An assistant that holds only the scope for a status change cannot make a bigger one: a
// grant with write alone cannot cancel, and the item is untouched.
func TestPatchItemWithoutTheBodysScopeChangesNothing(t *testing.T) {
	e := newEnv(t)
	d := dispatcherFor(e.s)
	it, err := e.items.Create(bg, items.CreateInput{Type: items.Chore, Title: "Keep me"}, items.User("board"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = d.Do(context.Background(), principalWith(assistant.Read, assistant.Write), assistant.Call{Method: "PATCH",
		Path: "/api/items/" + it.Key, Body: []byte(`{"revision":1,"status":"cancelled"}`)})
	var se *assistant.ScopeError
	if !errors.As(err, &se) || se.Scope != assistant.Control {
		t.Fatalf("err = %v, want a ScopeError for control", err)
	}
	if got, _ := e.items.Get(bg, it.Key); got.Status != items.Draft || got.Revision != 1 {
		t.Fatalf("item = %s rev %d, want it untouched", got.Status, got.Revision)
	}
	// the same grant can edit it
	res, err := d.Do(context.Background(), principalWith(assistant.Read, assistant.Write), assistant.Call{Method: "PATCH",
		Path: "/api/items/" + it.Key, Body: []byte(`{"revision":1,"title":"Renamed"}`)})
	if err != nil || res.Status != http.StatusOK {
		t.Fatalf("edit = %d %s (%v)", res.Status, res.Body, err)
	}
}

func TestViaIsTheBoardsUnlessAnAssistantPrincipalIsPresent(t *testing.T) {
	req := func(ctx context.Context, header string) *http.Request {
		r := httptest.NewRequest("POST", "/api/items", nil).WithContext(ctx)
		if header != "" {
			r.Header.Set("X-Swarm-Via", header)
		}
		return r
	}
	asAssistant := assistant.WithPrincipal(context.Background(), principalWith(assistant.Read))
	cases := []struct {
		name   string
		ctx    context.Context
		header string
		want   string
	}{
		{"board caller claims assistant", context.Background(), "assistant", "board"},
		{"cli stays cli", context.Background(), "cli", "cli"},
		{"menubar stays menubar", context.Background(), "menubar", "menubar"},
		{"nothing is board", context.Background(), "", "board"},
		{"junk is board", context.Background(), "root", "board"},
		{"assistant principal with no header", asAssistant, "", "assistant"},
		{"assistant principal claims the board", asAssistant, "board", "assistant"},
		{"assistant principal claims cli", asAssistant, "cli", "assistant"},
	}
	for _, c := range cases {
		if got := via(req(c.ctx, c.header)); got != c.want {
			t.Errorf("%s: via = %q, want %q", c.name, got, c.want)
		}
		if got := viaOf(c.ctx, c.header); got != c.want {
			t.Errorf("%s: viaOf = %q, want %q", c.name, got, c.want)
		}
	}
}

func TestBoardCallersCannotRecordAnAssistantAnswer(t *testing.T) {
	e, seed := newRequestServer(t)
	rec := e.post(t, "/api/requests/"+seed.QuestionID+"/answer", `{"text":"Yes.","via":"assistant"}`)
	var got map[string]any
	json.Unmarshal(rec.Body.Bytes(), &got)
	if rec.Code != 200 || got["responded_via"] != "board" {
		t.Fatalf("answer with via=assistant = %d, responded_via %v; want board", rec.Code, got["responded_via"])
	}
}

// The principal in a context is the whole of an assistant's authority, so it
// must never open what the network cannot: a local-only route stays closed to
// it even when the request also looks like a loopback caller holding the daemon token.
func TestAssistantPrincipalDoesNotUnlockLocalOnlyRoutesInTheHandler(t *testing.T) {
	e := newEnv(t)
	for _, c := range []struct{ method, path string }{
		{"GET", "/api/bootstrap"}, {"GET", "/api/bugs"}, {"POST", "/api/dev/seed"}, {"PUT", "/api/lan"}, {"GET", "/api/events"},
		{"GET", "/api/auth/grants"}, {"POST", "/oauth/token"},
	} {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second) // /api/events would stream until then
		defer cancel()
		r := localReq(c.method, c.path, nil).WithContext(assistant.WithPrincipal(ctx, principalWith(allScopes...)))
		r.Header.Set("Authorization", "Bearer "+daemonToken)
		rec := httptest.NewRecorder()
		e.s.Handler().ServeHTTP(rec, r)
		wantErr404 := rec.Code == 404 && (strings.Contains(rec.Body.String(), "Unknown API route.") || strings.Contains(rec.Body.String(), "not_found"))
		if !wantErr404 || strings.Contains(rec.Body.String(), daemonToken) {
			t.Errorf("%s %s = %d %s, want a 404", c.method, c.path, rec.Code, rec.Body)
		}
	}
}

func TestAssistantOriginIsOnlyForPrincipalContexts(t *testing.T) {
	r := localReq("GET", "/api/health", nil)
	if got := RequestOrigin(r); got != OriginLocal {
		t.Fatalf("plain request origin = %q", got)
	}
	r = r.WithContext(assistant.WithPrincipal(r.Context(), principalWith(assistant.Read)))
	if got := RequestOrigin(r); got != OriginAssistant {
		t.Fatalf("principal request origin = %q", got)
	}
}

// The handlers hold an assistant to its grant themselves, so a call that skips the
// dispatcher still can't do more than the grant allows.
func TestHandlerRefusesAnAssistantWithoutTheRoutesScopeEvenBypassingTheDispatcher(t *testing.T) {
	e := newServicesOnly(t, nil)
	it, err := e.items.Create(bg, items.CreateInput{Type: items.Chore, Title: "Existing"}, items.User("board"))
	if err != nil {
		t.Fatal(err)
	}
	call := func(method, path, body string, scopes ...assistant.Scope) *httptest.ResponseRecorder {
		r := localReq(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r = r.WithContext(assistant.WithPrincipal(r.Context(), principalWith(scopes...)))
		rec := httptest.NewRecorder()
		e.s.Handler().ServeHTTP(rec, r)
		return rec
	}
	create := `{"type":"chore","title":"Bypass"}`
	patch := `{"revision":1,"title":"Renamed"}`
	R, W, C, A := assistant.Read, assistant.Write, assistant.Control, assistant.Approve
	for _, c := range []struct {
		what               string
		method, path, body string
		scopes             []assistant.Scope
		refused            bool
	}{
		{"create without write", "POST", "/api/items", create, []assistant.Scope{R, C, A}, true},
		{"create with write", "POST", "/api/items", create, []assistant.Scope{R, W}, false},
		{"read without read", "GET", "/api/items", "", []assistant.Scope{W}, true},
		{"read with read", "GET", "/api/items", "", []assistant.Scope{R}, false},
		{"rescan repos without admin", "POST", "/api/repos/rescan", "{}", []assistant.Scope{R, W, C, A}, true},
		{"settings without admin", "PATCH", "/api/settings", "{}", []assistant.Scope{R, W, C, A}, true},
		// body-dependent routes keep their finer check in the dispatcher; the handler wants at least one of their scopes
		{"patch holding none of its scopes", "PATCH", "/api/items/" + it.Key, patch, []assistant.Scope{R}, true},
		{"patch holding write", "PATCH", "/api/items/" + it.Key, patch, []assistant.Scope{R, W}, false},
		{"answer holding neither control nor approve", "POST", "/api/requests/req_x/answer", `{"text":"y"}`, []assistant.Scope{R, W, assistant.Admin}, true},
		{"answer holding approve only", "POST", "/api/requests/req_x/answer", `{"text":"y"}`, []assistant.Scope{R, A}, false},
		{"answer holding control only", "POST", "/api/requests/req_x/answer", `{"text":"y"}`, []assistant.Scope{R, C}, false},
	} {
		rec := call(c.method, c.path, c.body, c.scopes...)
		if got := rec.Code == http.StatusForbidden; got != c.refused {
			t.Errorf("%s = %d %s, want refused=%v", c.what, rec.Code, rec.Body, c.refused)
		}
	}
	if _, body := e.api("GET", "/api/items?q=Bypass", nil); !strings.Contains(string(body), `"Bypass"`) {
		t.Errorf("the create with write never ran: %s", body)
	}
	if got, err := e.items.Get(bg, it.Key); err != nil || got.Title != "Renamed" {
		t.Errorf("the patch with write never ran: %+v %v", got, err)
	}
}
