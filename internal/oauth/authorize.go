package oauth

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/AlexanderTar/swarmrun/internal/db"
)

// CodeTTL is how long an authorization code can be exchanged.
const CodeTTL = 60 * time.Second

var (
	ErrUnknownClient    = errors.New("unknown client")
	ErrRedirectMismatch = errors.New("redirect_uri does not match a registered one")
	ErrInvalidRequest   = errors.New("invalid authorization request")
	ErrBadCode          = errors.New("invalid or expired authorization code")
	// ErrCodeReused is a code presented a second time. It is an ErrBadCode too.
	ErrCodeReused = fmt.Errorf("%w: already used", ErrBadCode)
)

// AuthorizeRequest is what a client sends to /oauth/authorize.
type AuthorizeRequest struct {
	ClientID, RedirectURI, ResponseType, CodeChallenge, CodeChallengeMethod, Resource string
}

// pkceChallenge is an S256 challenge: 32 hashed bytes in unpadded base64url.
var pkceChallenge = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)

// CheckAuthorize validates an authorization request and returns its client.
// The client and redirect are checked first: only a request that passes both
// may ever be answered with a redirect. mcpURL is the one resource this
// server protects.
func (s *Store) CheckAuthorize(ctx context.Context, req AuthorizeRequest, mcpURL string) (Client, error) {
	c, err := s.Client(ctx, req.ClientID)
	if errors.Is(err, ErrNotFound) {
		return Client{}, ErrUnknownClient
	}
	if err != nil {
		return Client{}, err
	}
	if !redirectMatches(c.RedirectURIs, req.RedirectURI) {
		return Client{}, ErrRedirectMismatch
	}
	switch {
	case req.ResponseType != "code":
		return Client{}, fmt.Errorf("%w: response_type must be code", ErrInvalidRequest)
	case req.CodeChallengeMethod != "S256" || !pkceChallenge.MatchString(req.CodeChallenge):
		return Client{}, fmt.Errorf("%w: PKCE with code_challenge_method S256 is required", ErrInvalidRequest)
	case req.Resource != mcpURL:
		return Client{}, fmt.Errorf("%w: resource must be %s", ErrInvalidRequest, mcpURL)
	}
	return c, nil
}

func isLoopbackHost(h string) bool { return h == "localhost" || h == "127.0.0.1" }

// redirectMatches is an exact match against the registered list, except that a
// registered http loopback URI (localhost or 127.0.0.1) also matches the same
// host, path and query on any port (RFC 8252 section 7.3).
func redirectMatches(registered []string, got string) bool {
	if got != "" && slices.Contains(registered, got) {
		return true
	}
	g, err := url.Parse(got)
	if err != nil || g.Scheme != "http" || g.User != nil || strings.Contains(got, "#") || !isLoopbackHost(g.Hostname()) {
		return false
	}
	return slices.ContainsFunc(registered, func(raw string) bool {
		u, err := url.Parse(raw)
		return err == nil && u.Scheme == "http" && u.User == nil && u.Hostname() == g.Hostname() &&
			u.EscapedPath() == g.EscapedPath() && u.RawQuery == g.RawQuery
	})
}

// RedirectHost is how the consent screen names where the user goes back to:
// the hostname of an https URI, "localhost" for a loopback app, and the scheme
// for a custom-scheme app. note is "this-computer" or "your-device" for the
// last two. Never a path, query or port.
func RedirectHost(uri string) (label, note string) {
	u, err := url.Parse(uri)
	switch {
	case err != nil:
		return "", ""
	case u.Scheme == "http" && isLoopbackHost(u.Hostname()):
		return "localhost", "this-computer"
	case u.Scheme == "https" || u.Scheme == "http":
		return u.Hostname(), ""
	}
	return u.Scheme + "://", "your-device"
}

// Code is what an authorization code stands for.
type Code struct{ GrantID, ClientID, RedirectURI, CodeChallenge, Resource string }

// CreateCode mints a one-time code for c, valid for CodeTTL, and returns it once.
func (s *Store) CreateCode(ctx context.Context, c Code) (string, error) {
	code, hash, err := newSecret("swc_")
	if err != nil {
		return "", err
	}
	now := s.now()
	_, err = s.db.ExecContext(ctx, `INSERT INTO oauth_codes(code_hash, client_id, grant_id, redirect_uri, code_challenge, resource, created_at, expires_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		hash, c.ClientID, c.GrantID, c.RedirectURI, c.CodeChallenge, c.Resource, db.Millis(now), db.Millis(now.Add(CodeTTL)))
	return code, err
}

// ConsumeCode redeems a code once. An unknown or expired code, or one of a
// revoked grant, is ErrBadCode. A code that was already used is ErrCodeReused,
// with its grant id in the returned Code, so the caller can revoke what the
// first use issued.
func (s *Store) ConsumeCode(ctx context.Context, code string) (Code, error) {
	var c Code
	hash, now := hashToken(code), db.Millis(s.now())
	err := s.db.Tx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE oauth_codes SET used_at = ? WHERE code_hash = ? AND used_at IS NULL AND expires_at > ?
			AND grant_id IN (SELECT id FROM assistant_grants WHERE revoked_at IS NULL)`, now, hash, now)
		if err != nil {
			return err
		}
		var used sql.NullInt64
		err = tx.QueryRowContext(ctx, `SELECT grant_id, client_id, redirect_uri, code_challenge, resource, used_at FROM oauth_codes WHERE code_hash = ?`, hash).
			Scan(&c.GrantID, &c.ClientID, &c.RedirectURI, &c.CodeChallenge, &c.Resource, &used)
		switch n, _ := res.RowsAffected(); {
		case errors.Is(err, sql.ErrNoRows):
			return ErrBadCode
		case err != nil:
			return err
		case n == 0 && used.Valid:
			return ErrCodeReused
		case n == 0:
			return ErrBadCode
		}
		return nil
	})
	if errors.Is(err, ErrCodeReused) {
		return c, err
	}
	if err != nil {
		return Code{}, err
	}
	return c, nil
}

// DefaultScopes are the permissions the consent screen ticks at first.
func DefaultScopes() []string { return []string{"read", "write", "control"} }
