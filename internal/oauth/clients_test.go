package oauth

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

var bg = context.Background()

func TestRegisterClientStoresWhatWasSent(t *testing.T) {
	s, _, _ := newStore(t)
	uris := []string{"https://grok.com/connectors-oauth-exchange-code/", "https://www.cursor.com/agents/mcp/oauth/callback", "cursor://anysphere.cursor-mcp/oauth/callback"}
	c, err := s.RegisterClient(bg, "Grok Bot", uris)
	if err != nil || c.ID == "" {
		t.Fatalf("register = %+v, %v", c, err)
	}
	got, err := s.Client(bg, c.ID)
	if err != nil || got.Name != "Grok Bot" || !reflect.DeepEqual(got.RedirectURIs, uris) || !got.CreatedAt.Equal(c.CreatedAt) {
		t.Fatalf("read back = %+v, %v", got, err)
	}
	if _, err := s.Client(bg, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown client = %v, want ErrNotFound", err)
	}
}

func TestRegisterClientRedirectRules(t *testing.T) {
	long := "https://example.com/" + strings.Repeat("a", 2100)
	many := make([]string, 21)
	for i := range many {
		many[i] = fmt.Sprintf("https://example.com/%d", i)
	}
	cases := []struct {
		name string
		uris []string
		ok   bool
	}{
		{"https", []string{"https://claude.ai/api/mcp/auth_callback"}, true},
		{"custom scheme", []string{"cursor://anysphere.cursor-mcp/oauth/callback"}, true},
		{"loopback with a port", []string{"http://127.0.0.1:33418/callback", "http://localhost/cb"}, true},
		{"none", nil, false},
		{"relative", []string{"/callback"}, false},
		{"no scheme", []string{"example.com/cb"}, false},
		{"javascript", []string{"javascript:alert(1)"}, false},
		{"data", []string{"data:text/html,x"}, false},
		{"fragment", []string{"https://example.com/cb#x"}, false},
		{"too long", []string{long}, false},
		{"too many", many, false},
		{"empty entry", []string{"https://example.com/cb", ""}, false},
		{"https without a host", []string{"https:///cb"}, false},
		{"http without a host", []string{"http:///cb"}, false},
		{"https with only a port", []string{"https://:8443/cb"}, false},
	}
	for _, c := range cases {
		s, _, _ := newStore(t)
		_, err := s.RegisterClient(bg, "c", c.uris)
		if c.ok && err != nil || !c.ok && !errors.Is(err, ErrBadRedirect) {
			t.Errorf("%s: err = %v, want ok=%v", c.name, err, c.ok)
		}
	}
}

func TestRegisterClientCleansTheName(t *testing.T) {
	s, _, _ := newStore(t)
	uri := []string{"https://example.com/cb"}
	c, _ := s.RegisterClient(bg, "  Muse\x00\n Code\u202e  ", uri)
	if c.Name != "Muse Code" {
		t.Errorf("name = %q, want control characters dropped and spaces trimmed", c.Name)
	}
	if c, _ = s.RegisterClient(bg, "   ", uri); c.Name != "Unnamed assistant" {
		t.Errorf("blank name = %q", c.Name)
	}
	if c, _ = s.RegisterClient(bg, strings.Repeat("é", 300), uri); len([]rune(c.Name)) != 100 {
		t.Errorf("long name has %d runes, want 100", len([]rune(c.Name)))
	}
}

func TestRegisterClientCapsAtFiftyAfterCollectingGrantless(t *testing.T) {
	s, clk, d := newStore(t)
	uri := []string{"https://example.com/cb"}
	var first Client
	for i := range MaxClients {
		c, err := s.RegisterClient(bg, fmt.Sprintf("c%d", i), uri)
		if err != nil {
			t.Fatalf("client %d: %v", i, err)
		}
		if i == 0 {
			first = c
		}
	}
	if _, err := s.RegisterClient(bg, "one too many", uri); !errors.Is(err, ErrTooManyClients) {
		t.Fatalf("51st = %v, want ErrTooManyClients", err)
	}
	// a client that signed in is kept; the 49 grantless ones age out after 24 h
	g, err := s.CreateGrant(bg, first.ID, "g", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.IssueToken(bg, g.ID, KindRefresh, RefreshTTL); err != nil {
		t.Fatal(err)
	}
	clk.t = clk.t.Add(ClientGrace - time.Minute)
	if _, err := s.RegisterClient(bg, "too early", uri); !errors.Is(err, ErrTooManyClients) {
		t.Fatalf("before 24 h = %v, want ErrTooManyClients", err)
	}
	clk.t = clk.t.Add(time.Minute + time.Second)
	if _, err := s.RegisterClient(bg, "after", uri); err != nil {
		t.Fatalf("after 24 h: %v", err)
	}
	var n int
	d.QueryRow(`SELECT COUNT(*) FROM assistant_clients`).Scan(&n)
	if n != 2 {
		t.Fatalf("%d clients left, want the signed-in one and the new one", n)
	}
	if _, err := s.Client(bg, first.ID); err != nil {
		t.Fatalf("signed-in client was collected: %v", err)
	}
}

// connectAndRevoke is one assistant connecting (register, sign in, get tokens) and then being revoked.
func connectAndRevoke(t *testing.T, s *Store, name string) Client {
	t.Helper()
	c, err := s.RegisterClient(bg, name, []string{"https://example.com/cb"})
	if err != nil {
		t.Fatalf("register %s: %v", name, err)
	}
	g, err := s.CreateGrant(bg, c.ID, name, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.IssueToken(bg, g.ID, KindRefresh, RefreshTTL); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.RevokeGrant(bg, g.ID); !ok || err != nil {
		t.Fatalf("revoke = %v, %v", ok, err)
	}
	return c
}

func TestRegistrationSurvivesManyConnectAndRevokeCycles(t *testing.T) {
	s, clk, _ := newStore(t)
	for i := range 60 {
		connectAndRevoke(t, s, fmt.Sprintf("assistant %d", i))
		clk.t = clk.t.Add(time.Hour)
	}
}

func TestClientSweepKeepsLiveGrantsAndFreesRevokedOnes(t *testing.T) {
	s, clk, d := newStore(t)
	uri := []string{"https://example.com/cb"}
	revoked := connectAndRevoke(t, s, "revoked")
	live, _ := s.RegisterClient(bg, "live", uri)
	g, _ := s.CreateGrant(bg, live.ID, "live", nil)
	if _, _, err := s.IssueToken(bg, g.ID, KindRefresh, RefreshTTL); err != nil {
		t.Fatal(err)
	}
	clk.t = clk.t.Add(ClientGrace + time.Minute)
	if _, err := s.RegisterClient(bg, "new", uri); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Client(bg, live.ID); err != nil {
		t.Fatalf("a client with a live grant was collected: %v", err)
	}
	if _, err := s.Client(bg, revoked.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a client whose only grant was revoked = %v, want it collected", err)
	}
	var n int
	d.QueryRow(`SELECT COUNT(*) FROM assistant_grants`).Scan(&n)
	if n != 1 {
		t.Fatalf("%d grants left, want only the live one", n)
	}
}

func TestClientSweepWaitsOutTheGracePeriod(t *testing.T) {
	s, clk, _ := newStore(t)
	c := connectAndRevoke(t, s, "revoked")
	clk.t = clk.t.Add(ClientGrace - time.Minute)
	if _, err := s.RegisterClient(bg, "new", []string{"https://example.com/cb"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Client(bg, c.ID); err != nil {
		t.Fatalf("a client inside the grace period was collected: %v", err)
	}
}
