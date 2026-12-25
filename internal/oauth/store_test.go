package oauth

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/AlexanderTar/swarmrun/internal/db"
	"github.com/AlexanderTar/swarmrun/internal/db/dbtest"
	"github.com/AlexanderTar/swarmrun/internal/ids"
)

type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

func newStore(t *testing.T) (*Store, *clock, *db.DB) {
	t.Helper()
	d := dbtest.Open(t)
	c := &clock{t: time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)}
	return New(d, c.now), c, d
}

func addClient(t *testing.T, d *db.DB, id, name string) {
	t.Helper()
	if _, err := d.Exec(`INSERT INTO assistant_clients(id, name, redirect_uris_json, created_at) VALUES (?, ?, '[]', 0)`, id, name); err != nil {
		t.Fatal(err)
	}
}

func mustGrant(t *testing.T, s *Store, scopes ...string) Grant {
	t.Helper()
	clientID := ids.New("gnt") // any unique id will do for a client row
	addClient(t, s.db, clientID, "Client")
	g, err := s.CreateGrant(context.Background(), clientID, "grant", scopes)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func TestNormalizeScopesForcesReadDedupesAndOrders(t *testing.T) {
	cases := []struct {
		in      []string
		want    []string
		wantErr bool
	}{
		{nil, []string{"read"}, false},
		{[]string{"write"}, []string{"read", "write"}, false},
		{[]string{"control", "write", "read", "write"}, []string{"read", "write", "control"}, false},
		{[]string{"admin", "approve"}, []string{"read", "approve", "admin"}, false},
		{[]string{"write", "root"}, nil, true},
		{[]string{""}, nil, true},
	}
	for _, c := range cases {
		got, err := NormalizeScopes(c.in)
		if (err != nil) != c.wantErr || (!c.wantErr && !reflect.DeepEqual(got, c.want)) {
			t.Errorf("NormalizeScopes(%v) = %v, %v; want %v (err %v)", c.in, got, err, c.want, c.wantErr)
		}
		if c.wantErr && !errors.Is(err, ErrBadScope) {
			t.Errorf("NormalizeScopes(%v) error = %v, want ErrBadScope", c.in, err)
		}
	}
}

func TestIssuedTokensCarryPrefixAndStoreOnlyTheirHash(t *testing.T) {
	s, _, d := newStore(t)
	ctx := context.Background()
	g := mustGrant(t, s, "write")
	for kind, prefix := range map[TokenKind]string{KindAccess: "swa_", KindRefresh: "swr_"} {
		tok, _, err := s.IssueToken(ctx, g.ID, kind, time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(tok, prefix) || len(tok) != len(prefix)+43 { // 32 bytes, unpadded base64url
			t.Fatalf("%s token has the wrong shape (prefix %q, length %d)", kind, tok[:min(len(tok), 4)], len(tok))
		}
		sum := sha256.Sum256([]byte(tok))
		var n int
		d.QueryRow(`SELECT COUNT(*) FROM assistant_tokens WHERE token_hash = ? AND kind = ?`, hex.EncodeToString(sum[:]), string(kind)).Scan(&n)
		if n != 1 {
			t.Fatalf("%s token's SHA-256 hash is not what is stored", kind)
		}
		d.QueryRow(`SELECT COUNT(*) FROM assistant_tokens WHERE token_hash = ?`, tok).Scan(&n)
		if n != 0 {
			t.Fatalf("%s token stored in plaintext", kind)
		}
	}
	_, pat, err := s.CreatePAT(ctx, "ci", nil, 0)
	if err != nil || !strings.HasPrefix(pat, "swpat_") || len(pat) != len("swpat_")+43 {
		t.Fatalf("PAT shape: %d chars, %v", len(pat), err)
	}
}

func TestAuthenticateResolvesAccessAndPATButNotRefresh(t *testing.T) {
	s, _, _ := newStore(t)
	ctx := context.Background()
	g := mustGrant(t, s, "write", "control")
	access, _, _ := s.IssueToken(ctx, g.ID, KindAccess, time.Hour)
	refresh, _, _ := s.IssueToken(ctx, g.ID, KindRefresh, time.Hour)
	p, ok := s.Authenticate(ctx, access)
	if !ok || p.GrantID != g.ID || p.TokenKind != KindAccess || !reflect.DeepEqual(p.Scopes, []string{"read", "write", "control"}) {
		t.Fatalf("access token resolved to %+v, %v", p, ok)
	}
	if _, ok := s.Authenticate(ctx, refresh); ok {
		t.Fatal("a refresh token must not authenticate a request")
	}
	pg, pat, _ := s.CreatePAT(ctx, "ci", []string{"approve"}, 0)
	if p, ok := s.Authenticate(ctx, pat); !ok || p.GrantID != pg.ID || p.TokenKind != KindPAT || !reflect.DeepEqual(p.Scopes, []string{"read", "approve"}) {
		t.Fatalf("PAT resolved to %+v, %v", p, ok)
	}
	for _, bad := range []string{"", "swa_nope", access + "x", strings.ToUpper(access)} {
		if _, ok := s.Authenticate(ctx, bad); ok {
			t.Fatalf("token %q authenticated", bad[:min(len(bad), 6)])
		}
	}
}

func TestAccessTokenExpires(t *testing.T) {
	s, c, _ := newStore(t)
	ctx := context.Background()
	g := mustGrant(t, s)
	tok, exp, _ := s.IssueToken(ctx, g.ID, KindAccess, time.Hour)
	if !exp.Equal(c.t.Add(time.Hour)) {
		t.Fatalf("expires %v, want an hour from now", exp)
	}
	c.t = c.t.Add(time.Hour - time.Second)
	if _, ok := s.Authenticate(ctx, tok); !ok {
		t.Fatal("token refused before it expired")
	}
	c.t = c.t.Add(time.Second)
	if _, ok := s.Authenticate(ctx, tok); ok {
		t.Fatal("token accepted at its expiry")
	}
}

func TestPATExpiryDefaultsTo90DaysAndCapsAtOneYear(t *testing.T) {
	s, c, _ := newStore(t)
	ctx := context.Background()
	g, _, err := s.CreatePAT(ctx, "default", nil, 0)
	if err != nil || !g.ExpiresAt.Equal(c.t.Add(90*24*time.Hour)) {
		t.Fatalf("default expiry = %v, %v; want 90 days", g.ExpiresAt, err)
	}
	if g, _, err := s.CreatePAT(ctx, "max", nil, MaxPATTTL); err != nil || !g.ExpiresAt.Equal(c.t.Add(365*24*time.Hour)) {
		t.Fatalf("one year refused: %v, %v", g.ExpiresAt, err)
	}
	for _, ttl := range []time.Duration{MaxPATTTL + time.Second, -time.Hour} {
		if _, tok, err := s.CreatePAT(ctx, "bad", nil, ttl); !errors.Is(err, ErrTTL) || tok != "" {
			t.Fatalf("ttl %v: token %q, err %v; want ErrTTL and no token", ttl, tok, err)
		}
	}
	_, tok, _ := s.CreatePAT(ctx, "short", nil, time.Hour)
	c.t = c.t.Add(2 * time.Hour)
	if _, ok := s.Authenticate(ctx, tok); ok {
		t.Fatal("expired PAT accepted")
	}
}

func TestRevokeGrantKillsEveryTokenOfIt(t *testing.T) {
	s, _, _ := newStore(t)
	ctx := context.Background()
	g, other := mustGrant(t, s), mustGrant(t, s)
	a, _, _ := s.IssueToken(ctx, g.ID, KindAccess, time.Hour)
	otherTok, _, _ := s.IssueToken(ctx, other.ID, KindAccess, time.Hour)
	if ok, err := s.RevokeGrant(ctx, g.ID); !ok || err != nil {
		t.Fatalf("RevokeGrant = %v, %v", ok, err)
	}
	if _, ok := s.Authenticate(ctx, a); ok {
		t.Fatal("token of a revoked grant accepted")
	}
	if _, ok := s.Authenticate(ctx, otherTok); !ok {
		t.Fatal("revoking one grant revoked another")
	}
	if ok, _ := s.RevokeGrant(ctx, g.ID); ok {
		t.Fatal("revoking twice reported a change")
	}
	if ok, _ := s.RevokeGrant(ctx, "nope"); ok {
		t.Fatal("revoking an unknown grant reported a change")
	}
	gs, _ := s.ListGrants(ctx)
	if len(gs) != 1 || gs[0].ID != other.ID {
		t.Fatalf("ListGrants after revoke = %+v, want only the other grant", gs)
	}
}

func TestRevokeAllRevokesEveryGrant(t *testing.T) {
	s, clk, d := newStore(t)
	ctx := context.Background()
	g := mustGrant(t, s)
	a, _, _ := s.IssueToken(ctx, g.ID, KindAccess, time.Hour)
	_, pat, _ := s.CreatePAT(ctx, "ci", nil, 0)
	if err := RevokeAll(ctx, d, clk.now()); err != nil {
		t.Fatal(err)
	}
	for _, tok := range []string{a, pat} {
		if _, ok := s.Authenticate(ctx, tok); ok {
			t.Fatal("token accepted after RevokeAll")
		}
	}
	if gs, _ := s.ListGrants(ctx); len(gs) != 0 {
		t.Fatalf("ListGrants after RevokeAll = %+v", gs)
	}
}

func TestNarrowedGrantAppliesToAnAlreadyIssuedToken(t *testing.T) {
	s, _, _ := newStore(t)
	ctx := context.Background()
	g := mustGrant(t, s, "write", "control", "approve")
	tok, _, _ := s.IssueToken(ctx, g.ID, KindAccess, time.Hour)
	if err := s.UpdateScopes(ctx, g.ID, []string{"write"}); err != nil {
		t.Fatal(err)
	}
	p, ok := s.Authenticate(ctx, tok)
	if !ok || !reflect.DeepEqual(p.Scopes, []string{"read", "write"}) {
		t.Fatalf("after narrowing, scopes = %+v, %v; want read write", p, ok)
	}
	if err := s.UpdateScopes(ctx, g.ID, []string{"admin"}); err != nil {
		t.Fatal(err)
	}
	if p, _ := s.Authenticate(ctx, tok); !reflect.DeepEqual(p.Scopes, []string{"read", "admin"}) {
		t.Fatalf("after widening, scopes = %v", p.Scopes)
	}
	if err := s.UpdateScopes(ctx, g.ID, []string{"bogus"}); !errors.Is(err, ErrBadScope) {
		t.Fatalf("bogus scope: %v", err)
	}
	if err := s.UpdateScopes(ctx, "nope", []string{"write"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown grant: %v", err)
	}
	s.RevokeGrant(ctx, g.ID)
	if err := s.UpdateScopes(ctx, g.ID, []string{"write"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("revoked grant: %v", err)
	}
}

func TestLastUsedIsRecordedOncePerMinute(t *testing.T) {
	s, c, _ := newStore(t)
	ctx := context.Background()
	g := mustGrant(t, s)
	tok, _, _ := s.IssueToken(ctx, g.ID, KindAccess, time.Hour)
	lastUsed := func() time.Time {
		gs, err := s.ListGrants(ctx)
		if err != nil || len(gs) != 1 {
			t.Fatalf("ListGrants = %+v, %v", gs, err)
		}
		return gs[0].LastUsedAt
	}
	if !lastUsed().IsZero() {
		t.Fatal("a grant never used has a last-used time")
	}
	first := c.t
	s.Authenticate(ctx, tok)
	if !lastUsed().Equal(first) {
		t.Fatalf("last used = %v, want %v", lastUsed(), first)
	}
	c.t = first.Add(59 * time.Second)
	s.Authenticate(ctx, tok)
	if !lastUsed().Equal(first) {
		t.Fatalf("last used moved within the minute: %v", lastUsed())
	}
	c.t = first.Add(time.Minute)
	s.Authenticate(ctx, tok)
	if !lastUsed().Equal(c.t) {
		t.Fatalf("last used = %v, want %v after a minute", lastUsed(), c.t)
	}
}

func TestListGrantsReturnsClientNameHostAndPATExpiry(t *testing.T) {
	s, c, d := newStore(t)
	ctx := context.Background()
	addClient(t, d, "cli_1", "Muse")
	g, err := s.CreateGrant(ctx, "cli_1", "Muse", []string{"write"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetRedirectHost(ctx, g.ID, "muse.example.com"); err != nil {
		t.Fatal(err)
	}
	// a real sign-in has tokens; a grant without any is swept once its code is gone
	if _, _, err := s.IssueToken(ctx, g.ID, KindRefresh, RefreshTTL); err != nil {
		t.Fatal(err)
	}
	pg, _, _ := s.CreatePAT(ctx, "ci", nil, 0)
	gs, err := s.ListGrants(ctx)
	if err != nil || len(gs) != 2 {
		t.Fatalf("ListGrants = %+v, %v", gs, err)
	}
	byID := map[string]Grant{gs[0].ID: gs[0], gs[1].ID: gs[1]}
	oauth, pat := byID[g.ID], byID[pg.ID]
	if oauth.Kind != "oauth" || oauth.ClientName != "Muse" || oauth.LastRedirectHost != "muse.example.com" || !oauth.ExpiresAt.IsZero() ||
		!reflect.DeepEqual(oauth.Scopes, []string{"read", "write"}) {
		t.Fatalf("oauth grant = %+v", oauth)
	}
	if pat.Kind != "pat" || pat.Name != "ci" || !pat.ExpiresAt.Equal(c.t.Add(DefaultPATTTL)) {
		t.Fatalf("pat grant = %+v", pat)
	}
	c.t = c.t.Add(DefaultPATTTL + time.Second)
	if _, _, err := s.IssueToken(ctx, g.ID, KindRefresh, RefreshTTL); err != nil { // the assistant kept using its sign-in
		t.Fatal(err)
	}
	gs, _ = s.ListGrants(ctx)
	if len(gs) != 1 || gs[0].ID != g.ID {
		t.Fatalf("an expired PAT is still listed: %+v", gs)
	}
	if err := s.SetRedirectHost(ctx, "nope", "x"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("SetRedirectHost on unknown grant: %v", err)
	}
}

func TestLapsedOAuthGrantIsNotConnected(t *testing.T) {
	s, clk, _ := newStore(t)
	lapsed, live := mustGrant(t, s), mustGrant(t, s)
	for _, g := range []Grant{lapsed, live} {
		if _, _, err := s.IssueToken(bg, g.ID, KindRefresh, RefreshTTL); err != nil {
			t.Fatal(err)
		}
	}
	clk.t = clk.t.Add(RefreshTTL - time.Hour)
	if _, _, err := s.IssueToken(bg, live.ID, KindRefresh, RefreshTTL); err != nil { // the assistant came back in time
		t.Fatal(err)
	}
	if gs, _ := s.ListGrants(bg); len(gs) != 2 {
		t.Fatalf("before the refresh token lapses: %d grants listed, want 2", len(gs))
	}
	clk.t = clk.t.Add(2 * time.Hour)
	gs, err := s.ListGrants(bg)
	if err != nil || len(gs) != 1 || gs[0].ID != live.ID {
		t.Fatalf("ListGrants after 30 days unused = %+v, %v; want only the grant with a live token", gs, err)
	}
}

func TestLapsedOAuthGrantFreesItsClient(t *testing.T) {
	s, clk, _ := newStore(t)
	c, _ := s.RegisterClient(bg, "c", []string{"https://example.com/cb"})
	g, _ := s.CreateGrant(bg, c.ID, "g", nil)
	if _, _, err := s.IssueToken(bg, g.ID, KindRefresh, RefreshTTL); err != nil {
		t.Fatal(err)
	}
	clk.t = clk.t.Add(RefreshTTL + time.Hour)
	if _, err := s.RegisterClient(bg, "d", []string{"https://example.com/cb"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Client(bg, c.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("client of a lapsed grant = %v, want it collected", err)
	}
}
