package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// A swarm CLI call made inside an agent says which session made it, so the daemon can name the agent
// in the item's activity; a call from a person's terminal says nothing.
func TestCLISendsTheAgentSessionOnlyWhenRunningInsideAnAgent(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Get("X-Swarm-Session")
		w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	home := t.TempDir()
	writeToken(t, home, "tok")
	c, err := newClient(home, srv.URL)
	if err != nil {
		t.Fatal(err)
	}

	t.Setenv("SWARM_SESSION", "ses_abc")
	if err := c.do("POST", "/api/items", map[string]any{}, nil); err != nil || got != "ses_abc" {
		t.Fatalf("inside an agent: session header = %q, err %v; want ses_abc", got, err)
	}
	t.Setenv("SWARM_SESSION", "")
	if err := c.do("POST", "/api/items", map[string]any{}, nil); err != nil || got != "" {
		t.Fatalf("from a terminal: session header = %q, err %v; want none", got, err)
	}
}
