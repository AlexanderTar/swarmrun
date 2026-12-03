package oauth

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"
)

const verifier = "a-verifier-of-reasonable-length-0123456789-x"

// signedIn is a grant of write scope with an unspent code for verifier.
func signedIn(t *testing.T, s *Store) (g Grant, code string) {
	t.Helper()
	ctx := context.Background()
	g = mustGrant(t, s, "write")
	code, err := s.CreateCode(ctx, Code{GrantID: g.ID, ClientID: g.ClientID, RedirectURI: "https://claude.ai/cb", CodeChallenge: s256(verifier), Resource: mcpURL})
	if err != nil {
		t.Fatal(err)
	}
	return g, code
}

func TestExchangeCodeNeedsTheClientRedirectAndVerifierOfTheRequest(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name                     string
		client, redirect, verify string // "" keeps the right one
		ok                       bool
	}{
		{"all match", "", "", "", true},
		{"another client", "cli_other", "", "", false},
		{"another redirect", "", "https://evil.example/cb", "", false},
		{"another verifier", "", "", verifier + "y", false},
		{"verifier of the wrong alphabet", "", "", "not valid, with spaces and more than enough length to pass", false},
		{"verifier too short", "", "", "short", false},
	}
	for _, tc := range cases {
		s, _, _ := newStore(t)
		g, code := signedIn(t, s)
		pick := func(got, right string) string {
			if got == "" {
				return right
			}
			return got
		}
		pair, err := s.ExchangeCode(ctx, code, pick(tc.client, g.ClientID), pick(tc.redirect, "https://claude.ai/cb"), pick(tc.verify, verifier))
		if tc.ok != (err == nil) || !tc.ok && !errors.Is(err, ErrInvalidGrant) {
			t.Errorf("%s: err = %v", tc.name, err)
			continue
		}
		if tc.ok && !slices.Equal(pair.Scopes, []string{"read", "write"}) {
			t.Errorf("%s: scopes = %v", tc.name, pair.Scopes)
		}
		if _, err := s.ExchangeCode(ctx, code, g.ClientID, "https://claude.ai/cb", verifier); !errors.Is(err, ErrInvalidGrant) {
			t.Errorf("%s: the code worked after the attempt: %v", tc.name, err)
		}
	}
}

func TestRefreshRotatesReplaysInTheWindowAndRevokesOnReuse(t *testing.T) {
	ctx := context.Background()
	s, clk, d := newStore(t)
	g, code := signedIn(t, s)
	first, err := s.ExchangeCode(ctx, code, g.ClientID, "https://claude.ai/cb", verifier)
	if err != nil {
		t.Fatal(err)
	}

	second, err := s.Refresh(ctx, first.RefreshToken, g.ClientID)
	if err != nil || second.RefreshToken == first.RefreshToken || second.AccessToken == first.AccessToken {
		t.Fatalf("rotation = %+v, %v", second, err)
	}
	clk.t = clk.t.Add(RefreshGrace)
	if again, err := s.Refresh(ctx, first.RefreshToken, g.ClientID); err != nil || again.RefreshToken != second.RefreshToken {
		t.Fatalf("replay at the end of the window = %+v, %v; want %+v", again, err, second)
	}

	// a restarted daemon has no cache: the replay is refused and the grant survives
	restarted := New(d, clk.now)
	clk.t = clk.t.Add(-time.Second)
	if _, err := restarted.Refresh(ctx, first.RefreshToken, g.ClientID); !errors.Is(err, ErrInvalidGrant) {
		t.Fatalf("replay after a restart = %v", err)
	}
	if _, ok := s.Authenticate(ctx, second.AccessToken); !ok {
		t.Fatal("a replay inside the window revoked the grant")
	}

	clk.t = clk.t.Add(2 * time.Second)
	if _, err := s.Refresh(ctx, first.RefreshToken, g.ClientID); !errors.Is(err, ErrInvalidGrant) {
		t.Fatalf("reuse after the window = %v", err)
	}
	if _, ok := s.Authenticate(ctx, second.AccessToken); ok {
		t.Error("reuse left the grant alive")
	}
	if _, err := s.Refresh(ctx, second.RefreshToken, g.ClientID); !errors.Is(err, ErrInvalidGrant) {
		t.Errorf("refresh of a revoked grant = %v", err)
	}
}

func TestRefreshRefusesAnotherClientAnAccessTokenAndAnExpiredToken(t *testing.T) {
	ctx := context.Background()
	s, clk, _ := newStore(t)
	g, code := signedIn(t, s)
	pair, err := s.ExchangeCode(ctx, code, g.ClientID, "https://claude.ai/cb", verifier)
	if err != nil {
		t.Fatal(err)
	}
	for name, args := range map[string][2]string{
		"another client": {pair.RefreshToken, "cli_other"},
		"access token":   {pair.AccessToken, g.ClientID},
		"unknown token":  {"swr_unknown", g.ClientID},
	} {
		if _, err := s.Refresh(ctx, args[0], args[1]); !errors.Is(err, ErrInvalidGrant) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	if _, err := s.Refresh(ctx, pair.RefreshToken, g.ClientID); err != nil {
		t.Errorf("a refused attempt spent the token: %v", err)
	}
	clk.t = clk.t.Add(RefreshTTL + time.Second)
	if _, err := s.Refresh(ctx, pair.RefreshToken, g.ClientID); !errors.Is(err, ErrInvalidGrant) {
		t.Errorf("expired = %v", err)
	}
}
