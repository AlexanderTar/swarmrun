package oauth

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/AlexanderTar/swarmrun/internal/db"
)

const (
	AccessTTL  = time.Hour
	RefreshTTL = 30 * 24 * time.Hour
	// RefreshGrace is how long after a rotation the old refresh token still
	// answers with the new pair, for a client that retries after a lost reply.
	RefreshGrace = 60 * time.Second
)

// ErrInvalidGrant is every reason a code or refresh token can't be exchanged:
// RFC 6749's invalid_grant.
var ErrInvalidGrant = errors.New("invalid grant")

// TokenPair is what /oauth/token answers with.
type TokenPair struct {
	AccessToken, RefreshToken string
	ExpiresAt                 time.Time // of the access token
	Scopes                    []string
}

type replayEntry struct {
	pair  TokenPair
	until time.Time
}

// pkceVerifier is the RFC 7636 code_verifier alphabet and length.
var pkceVerifier = regexp.MustCompile(`^[A-Za-z0-9._~-]{43,128}$`)

func verifierMatches(challenge, verifier string) bool {
	if !pkceVerifier.MatchString(verifier) {
		return false
	}
	sum := sha256.Sum256([]byte(verifier))
	return subtle.ConstantTimeCompare([]byte(challenge), []byte(base64.RawURLEncoding.EncodeToString(sum[:]))) == 1
}

// issuePair mints a fresh access and refresh token for a live grant.
func (s *Store) issuePair(ctx context.Context, grantID string) (TokenPair, error) {
	access, exp, err := s.IssueToken(ctx, grantID, KindAccess, AccessTTL)
	if err == nil {
		var refresh string
		if refresh, _, err = s.IssueToken(ctx, grantID, KindRefresh, RefreshTTL); err == nil {
			var scopes string
			err = s.db.QueryRowContext(ctx, `SELECT scopes FROM assistant_grants WHERE id = ?`, grantID).Scan(&scopes)
			return TokenPair{AccessToken: access, RefreshToken: refresh, ExpiresAt: exp, Scopes: strings.Fields(scopes)}, err
		}
	}
	if errors.Is(err, ErrNotFound) { // the grant was revoked meanwhile
		return TokenPair{}, ErrInvalidGrant
	}
	return TokenPair{}, err
}

// ExchangeCode turns an authorization code into tokens. The code is spent by
// the attempt, right or wrong, so a guessed verifier gets one try. Presenting
// a code that was already used revokes the grant it opened (RFC 6749 4.1.2).
func (s *Store) ExchangeCode(ctx context.Context, code, clientID, redirectURI, verifier string) (TokenPair, error) {
	c, err := s.ConsumeCode(ctx, code)
	switch {
	case errors.Is(err, ErrCodeReused):
		_, err = s.RevokeGrant(ctx, c.GrantID)
		if err == nil {
			err = ErrInvalidGrant
		}
		return TokenPair{}, err
	case errors.Is(err, ErrBadCode):
		return TokenPair{}, ErrInvalidGrant
	case err != nil:
		return TokenPair{}, err
	}
	if c.ClientID != clientID || c.RedirectURI != redirectURI || !verifierMatches(c.CodeChallenge, verifier) {
		return TokenPair{}, ErrInvalidGrant
	}
	// the host is only shown in the connected list, so a failure to store it must
	// never spend the code without returning the tokens
	host, _ := RedirectHost(c.RedirectURI)
	_ = s.SetRedirectHost(ctx, c.GrantID, host)
	return s.issuePair(ctx, c.GrantID)
}

// Refresh rotates a refresh token: the old one is spent and a new pair issued,
// each starting a fresh 30 days. For RefreshGrace after the rotation the old
// token answers with the same pair, kept in memory only because tokens are
// stored as hashes; after a restart that replay is refused but the grant is
// left alone. Presenting it after the grace is reuse, and revokes the grant.
func (s *Store) Refresh(ctx context.Context, refreshToken, clientID string) (TokenPair, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	for h, e := range s.replay {
		if now.After(e.until) {
			delete(s.replay, h)
		}
	}
	hash := hashToken(refreshToken)
	var grantID, grantClient string
	var exp int64
	var rotated, revoked sql.NullInt64
	err := s.db.QueryRowContext(ctx, `SELECT t.grant_id, COALESCE(g.client_id, ''), t.expires_at, t.rotated_at, g.revoked_at
		FROM assistant_tokens t JOIN assistant_grants g ON g.id = t.grant_id WHERE t.token_hash = ? AND t.kind = 'refresh'`, hash).
		Scan(&grantID, &grantClient, &exp, &rotated, &revoked)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return TokenPair{}, ErrInvalidGrant
	case err != nil:
		return TokenPair{}, err
	case revoked.Valid || grantClient != clientID || exp <= db.Millis(now):
		return TokenPair{}, ErrInvalidGrant
	case rotated.Valid && now.Sub(fromNull(rotated)) <= RefreshGrace:
		if e, ok := s.replay[hash]; ok {
			return e.pair, nil
		}
		return TokenPair{}, ErrInvalidGrant
	case rotated.Valid:
		_, err := s.RevokeGrant(ctx, grantID)
		if err == nil {
			err = ErrInvalidGrant
		}
		return TokenPair{}, err
	}
	pair, err := s.issuePair(ctx, grantID)
	if err != nil {
		return TokenPair{}, err
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE assistant_tokens SET rotated_at = ?, replaced_by = ? WHERE token_hash = ? AND rotated_at IS NULL`,
		db.Millis(now), hashToken(pair.RefreshToken), hash); err != nil {
		return TokenPair{}, err
	}
	s.replay[hash] = replayEntry{pair: pair, until: now.Add(RefreshGrace)}
	return pair, nil
}
