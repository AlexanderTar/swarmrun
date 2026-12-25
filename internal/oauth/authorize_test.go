package oauth

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"testing"
	"time"
)

const mcpURL = "https://r.example/assistant/mcp"

func s256(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func goodRequest(c Client, redirect string) AuthorizeRequest {
	return AuthorizeRequest{ClientID: c.ID, RedirectURI: redirect, ResponseType: "code",
		CodeChallenge: s256("a-verifier-of-reasonable-length-0123456789"), CodeChallengeMethod: "S256", Resource: mcpURL}
}

func TestCheckAuthorizeRedirectRules(t *testing.T) {
	s, _, _ := newStore(t)
	c, err := s.RegisterClient(context.Background(), "Cursor", []string{
		"https://claude.ai/api/mcp/auth_callback",
		"cursor://anysphere.cursor-mcp/oauth/callback",
		"http://127.0.0.1/cb",
		"http://localhost:9000/other?x=1",
	})
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name, redirect string
		want           error
	}{
		{"exact https", "https://claude.ai/api/mcp/auth_callback", nil},
		{"exact custom scheme", "cursor://anysphere.cursor-mcp/oauth/callback", nil},
		{"loopback ip on any port", "http://127.0.0.1:53211/cb", nil},
		{"loopback name on another port", "http://localhost:1/other?x=1", nil},
		{"https with a different path", "https://claude.ai/api/mcp/auth_callback/x", ErrRedirectMismatch},
		{"https with a port added", "https://claude.ai:444/api/mcp/auth_callback", ErrRedirectMismatch},
		{"http for an https registration", "http://claude.ai/api/mcp/auth_callback", ErrRedirectMismatch},
		{"another host", "https://evil.example/api/mcp/auth_callback", ErrRedirectMismatch},
		{"loopback with another path", "http://127.0.0.1:53211/evil", ErrRedirectMismatch},
		{"loopback name swapped for the ip", "http://127.0.0.1:9000/other?x=1", ErrRedirectMismatch},
		{"loopback with another query", "http://localhost:9000/other?x=2", ErrRedirectMismatch},
		{"loopback over https", "https://127.0.0.1:53211/cb", ErrRedirectMismatch},
		{"loopback with credentials", "http://u:p@127.0.0.1:53211/cb", ErrRedirectMismatch},
		{"loopback lookalike", "http://127.0.0.1.evil.example/cb", ErrRedirectMismatch},
		{"custom scheme with another path", "cursor://anysphere.cursor-mcp/evil", ErrRedirectMismatch},
		{"empty", "", ErrRedirectMismatch},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := s.CheckAuthorize(context.Background(), goodRequest(c, tc.redirect), mcpURL)
			if !errors.Is(err, tc.want) || (tc.want == nil && err != nil) {
				t.Fatalf("CheckAuthorize(%q) = %v, want %v", tc.redirect, err, tc.want)
			}
		})
	}
}

func TestCheckAuthorizeRequiresS256PKCEAndTheResource(t *testing.T) {
	s, _, _ := newStore(t)
	c, err := s.RegisterClient(context.Background(), "Claude", []string{"https://claude.ai/cb"})
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name   string
		mutate func(*AuthorizeRequest)
		want   error
	}{
		{"valid", func(*AuthorizeRequest) {}, nil},
		{"unknown client", func(r *AuthorizeRequest) { r.ClientID = "cli_nope" }, ErrUnknownClient},
		{"missing challenge", func(r *AuthorizeRequest) { r.CodeChallenge = "" }, ErrInvalidRequest},
		{"missing method (plain by default)", func(r *AuthorizeRequest) { r.CodeChallengeMethod = "" }, ErrInvalidRequest},
		{"plain method", func(r *AuthorizeRequest) { r.CodeChallengeMethod = "plain" }, ErrInvalidRequest},
		{"challenge too short", func(r *AuthorizeRequest) { r.CodeChallenge = "abc" }, ErrInvalidRequest},
		{"challenge not base64url", func(r *AuthorizeRequest) { r.CodeChallenge = "!" + s256("x")[1:] }, ErrInvalidRequest},
		{"implicit flow", func(r *AuthorizeRequest) { r.ResponseType = "token" }, ErrInvalidRequest},
		{"missing resource", func(r *AuthorizeRequest) { r.Resource = "" }, ErrInvalidRequest},
		{"another resource", func(r *AuthorizeRequest) { r.Resource = "https://other.example/mcp" }, ErrInvalidRequest},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := goodRequest(c, "https://claude.ai/cb")
			tc.mutate(&req)
			got, err := s.CheckAuthorize(context.Background(), req, mcpURL)
			if tc.want == nil && (err != nil || got.Name != "Claude") || tc.want != nil && !errors.Is(err, tc.want) {
				t.Fatalf("CheckAuthorize = %+v, %v; want %v", got, err, tc.want)
			}
		})
	}
}

func TestRedirectHostNamesWhereTheUserGoesBack(t *testing.T) {
	cases := []struct{ uri, label, note string }{
		{"https://claude.ai/api/mcp/auth_callback", "claude.ai", ""},
		{"https://claude.ai:8443/cb?x=1", "claude.ai", ""},
		{"http://127.0.0.1:53211/cb", "localhost", "this-computer"},
		{"http://localhost/cb", "localhost", "this-computer"},
		{"cursor://anysphere.cursor-mcp/oauth/callback", "cursor://", "your-device"},
	}
	for _, tc := range cases {
		if label, note := RedirectHost(tc.uri); label != tc.label || note != tc.note {
			t.Errorf("RedirectHost(%q) = %q, %q; want %q, %q", tc.uri, label, note, tc.label, tc.note)
		}
	}
}

func TestCodeIsOneTimeAndLivesSixtySeconds(t *testing.T) {
	s, clk, d := newStore(t)
	ctx := context.Background()
	g := mustGrant(t, s, "read", "write")
	var clientID string
	if err := d.QueryRow(`SELECT client_id FROM assistant_grants WHERE id = ?`, g.ID).Scan(&clientID); err != nil {
		t.Fatal(err)
	}
	want := Code{GrantID: g.ID, ClientID: clientID, RedirectURI: "https://claude.ai/cb", CodeChallenge: s256("v"), Resource: mcpURL}
	mint := func() string {
		code, err := s.CreateCode(ctx, want)
		if err != nil || code == "" {
			t.Fatalf("CreateCode = %q, %v", code, err)
		}
		return code
	}

	code := mint()
	if got, err := s.ConsumeCode(ctx, code); err != nil || got != want {
		t.Fatalf("first use = %+v, %v; want %+v", got, err, want)
	}
	if _, err := s.ConsumeCode(ctx, code); !errors.Is(err, ErrBadCode) {
		t.Errorf("second use = %v, want ErrBadCode", err)
	}

	code = mint()
	clk.t = clk.t.Add(CodeTTL - time.Second)
	if _, err := s.ConsumeCode(ctx, code); err != nil {
		t.Errorf("just inside the window = %v", err)
	}
	code = mint()
	clk.t = clk.t.Add(CodeTTL + time.Second)
	if _, err := s.ConsumeCode(ctx, code); !errors.Is(err, ErrBadCode) {
		t.Errorf("after the window = %v, want ErrBadCode", err)
	}

	code = mint()
	if _, err := s.RevokeGrant(ctx, g.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ConsumeCode(ctx, code); !errors.Is(err, ErrBadCode) {
		t.Errorf("code of a revoked grant = %v, want ErrBadCode", err)
	}
	if _, err := s.ConsumeCode(ctx, "not-a-code"); !errors.Is(err, ErrBadCode) {
		t.Errorf("unknown code = %v, want ErrBadCode", err)
	}
}
