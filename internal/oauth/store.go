// Package oauth holds the assistant grants and tokens: OAuth sign-ins and
// personal access tokens, with their scopes, expiry and revocation. Tokens are
// 32 random bytes shown once; only their SHA-256 hash is stored.
package oauth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/AlexanderTar/swarmrun/internal/db"
	"github.com/AlexanderTar/swarmrun/internal/ids"
)

type TokenKind string

const (
	KindAccess  TokenKind = "access"
	KindRefresh TokenKind = "refresh"
	KindPAT     TokenKind = "pat"
)

const (
	DefaultPATTTL = 90 * 24 * time.Hour
	MaxPATTTL     = 365 * 24 * time.Hour
	// touchEvery is how often a busy token may write last_used_at.
	touchEvery = time.Minute
)

var tokenPrefix = map[TokenKind]string{KindAccess: "swa_", KindRefresh: "swr_", KindPAT: "swpat_"}

// Scopes in the order they are stored and shown. read is always granted.
var scopeOrder = []string{"read", "write", "control", "approve", "admin"}

var (
	ErrBadScope = errors.New("unknown scope")
	ErrTTL      = errors.New("expiry out of range")
	ErrNotFound = errors.New("grant not found")
)

// Grant is one assistant sign-in (Kind "oauth") or personal access token (Kind "pat").
type Grant struct {
	ID, ClientID, ClientName, Name, Kind string
	Scopes                               []string
	CreatedAt, LastUsedAt, ExpiresAt     time.Time // zero when never used / no expiry
	LastRedirectHost                     string
}

// Principal is who an access token or PAT stands for. Scopes come from the
// grant at lookup time, never from the token.
type Principal struct {
	GrantID, GrantName, ClientName string
	Scopes                         []string
	TokenKind                      TokenKind
}

type Store struct {
	db  *db.DB
	now func() time.Time
	// mu serialises refresh rotations and guards replay.
	mu     sync.Mutex
	replay map[string]replayEntry
}

func New(d *db.DB, now func() time.Time) *Store {
	return &Store{db: d, now: now, replay: map[string]replayEntry{}}
}

// Scopes lists every scope in the order they are shown.
func Scopes() []string { return slices.Clone(scopeOrder) }

// NormalizeScopes validates scopes, adds read, drops duplicates and puts them in canonical order.
func NormalizeScopes(in []string) ([]string, error) {
	for _, s := range in {
		if !slices.Contains(scopeOrder, s) {
			return nil, fmt.Errorf("%w %q", ErrBadScope, s)
		}
	}
	return slices.DeleteFunc(slices.Clone(scopeOrder), func(s string) bool {
		return s != "read" && !slices.Contains(in, s)
	}), nil
}

func newToken(kind TokenKind) (token, hash string, err error) { return newSecret(tokenPrefix[kind]) }

// newSecret is prefix plus 32 random bytes, and the hash that is stored of it.
func newSecret(prefix string) (secret, hash string, err error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", "", err
	}
	secret = prefix + base64.RawURLEncoding.EncodeToString(buf)
	return secret, hashToken(secret), nil
}

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func fromNull(ms sql.NullInt64) time.Time { return db.FromMillis(ms.Int64) }

// CreateGrant records an OAuth sign-in of a registered client.
func (s *Store) CreateGrant(ctx context.Context, clientID, name string, scopes []string) (Grant, error) {
	scopes, err := NormalizeScopes(scopes)
	if err != nil {
		return Grant{}, err
	}
	if err := s.sweepAbandoned(ctx); err != nil {
		return Grant{}, err
	}
	g := Grant{ID: ids.New("gnt"), ClientID: clientID, Name: name, Kind: "oauth", Scopes: scopes, CreatedAt: s.now()}
	_, err = s.db.ExecContext(ctx, `INSERT INTO assistant_grants(id, client_id, kind, name, scopes, created_at) VALUES (?, ?, 'oauth', ?, ?, ?)`,
		g.ID, clientID, name, strings.Join(scopes, " "), db.Millis(g.CreatedAt))
	return g, err
}

// IssueToken mints an access or refresh token for a live grant and returns it once.
func (s *Store) IssueToken(ctx context.Context, grantID string, kind TokenKind, ttl time.Duration) (string, time.Time, error) {
	if kind == KindPAT || tokenPrefix[kind] == "" || ttl <= 0 {
		return "", time.Time{}, errors.New("oauth: bad token kind or lifetime")
	}
	token, hash, err := newToken(kind)
	if err != nil {
		return "", time.Time{}, err
	}
	now := s.now()
	exp := now.Add(ttl)
	res, err := s.db.ExecContext(ctx, `INSERT INTO assistant_tokens(token_hash, grant_id, kind, created_at, expires_at)
		SELECT ?, id, ?, ?, ? FROM assistant_grants WHERE id = ? AND revoked_at IS NULL`,
		hash, string(kind), db.Millis(now), db.Millis(exp), grantID)
	if err != nil {
		return "", time.Time{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return "", time.Time{}, ErrNotFound
	}
	return token, exp, nil
}

// CreatePAT makes a grant with no client and its one token. ttl 0 means 90 days; the cap is one year.
func (s *Store) CreatePAT(ctx context.Context, name string, scopes []string, ttl time.Duration) (Grant, string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return Grant{}, "", errors.New("a name is required")
	}
	if ttl == 0 {
		ttl = DefaultPATTTL
	}
	if ttl < 0 || ttl > MaxPATTTL {
		return Grant{}, "", ErrTTL
	}
	scopes, err := NormalizeScopes(scopes)
	if err != nil {
		return Grant{}, "", err
	}
	token, hash, err := newToken(KindPAT)
	if err != nil {
		return Grant{}, "", err
	}
	now := s.now()
	g := Grant{ID: ids.New("gnt"), Name: name, Kind: "pat", Scopes: scopes, CreatedAt: now, ExpiresAt: now.Add(ttl)}
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO assistant_grants(id, kind, name, scopes, created_at, expires_at) VALUES (?, 'pat', ?, ?, ?, ?)`,
			g.ID, name, strings.Join(scopes, " "), db.Millis(now), db.Millis(g.ExpiresAt)); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO assistant_tokens(token_hash, grant_id, kind, created_at, expires_at) VALUES (?, ?, 'pat', ?, ?)`,
			hash, g.ID, db.Millis(now), db.Millis(g.ExpiresAt))
		return err
	})
	if err != nil {
		return Grant{}, "", err
	}
	return g, token, nil
}

// Authenticate resolves an access token or PAT to its grant's principal. A
// refresh token, an expired token or a revoked grant gives false. It records
// the grant's last use, at most once a minute.
func (s *Store) Authenticate(ctx context.Context, token string) (Principal, bool) {
	if !strings.HasPrefix(token, tokenPrefix[KindAccess]) && !strings.HasPrefix(token, tokenPrefix[KindPAT]) {
		return Principal{}, false
	}
	now := s.now()
	var p Principal
	var scopes, kind string
	err := s.db.QueryRowContext(ctx, `SELECT g.id, g.name, COALESCE(c.name, ''), g.scopes, t.kind
		FROM assistant_tokens t JOIN assistant_grants g ON g.id = t.grant_id
		LEFT JOIN assistant_clients c ON c.id = g.client_id
		WHERE t.token_hash = ? AND t.kind IN ('access', 'pat') AND t.expires_at > ? AND g.revoked_at IS NULL`,
		hashToken(token), db.Millis(now)).Scan(&p.GrantID, &p.GrantName, &p.ClientName, &scopes, &kind)
	if err != nil {
		return Principal{}, false
	}
	p.Scopes, p.TokenKind = strings.Fields(scopes), TokenKind(kind)
	s.db.ExecContext(ctx, `UPDATE assistant_grants SET last_used_at = ? WHERE id = ? AND (last_used_at IS NULL OR last_used_at <= ?)`,
		db.Millis(now), p.GrantID, db.Millis(now.Add(-touchEvery)))
	return p, true
}

// liveGrant is the SQL condition (on assistant_grants g, two ? for now in ms)
// for a grant that still connects an assistant: not revoked, a PAT not past
// its expiry, and an OAuth sign-in that has not lapsed. A sign-in has lapsed
// when it holds tokens and none is unexpired; its 30-day refresh token is the
// last to go. One with no tokens yet is mid sign-in (see sweepAbandoned).
const liveGrant = `g.revoked_at IS NULL AND (g.expires_at IS NULL OR g.expires_at > ?)
	AND (g.kind != 'oauth' OR NOT EXISTS (SELECT 1 FROM assistant_tokens t WHERE t.grant_id = g.id)
		OR EXISTS (SELECT 1 FROM assistant_tokens t WHERE t.grant_id = g.id AND t.expires_at > ?))`

// ListGrants returns the live grants, oldest first: not revoked, and for a PAT not expired.
func (s *Store) ListGrants(ctx context.Context) ([]Grant, error) {
	if err := s.sweepAbandoned(ctx); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT g.id, COALESCE(g.client_id, ''), COALESCE(c.name, ''), g.name, g.kind, g.scopes,
			g.created_at, g.last_used_at, g.expires_at, g.last_redirect_host
		FROM assistant_grants g LEFT JOIN assistant_clients c ON c.id = g.client_id
		WHERE g.revoked_at IS NULL AND (g.expires_at IS NULL OR g.expires_at > ?)
		ORDER BY g.created_at, g.id`, db.Millis(s.now()))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Grant
	for rows.Next() {
		var g Grant
		var scopes string
		var created int64
		var used, exp sql.NullInt64
		if err := rows.Scan(&g.ID, &g.ClientID, &g.ClientName, &g.Name, &g.Kind, &scopes, &created, &used, &exp, &g.LastRedirectHost); err != nil {
			return nil, err
		}
		g.Scopes, g.CreatedAt, g.LastUsedAt, g.ExpiresAt = strings.Fields(scopes), db.FromMillis(created), fromNull(used), fromNull(exp)
		out = append(out, g)
	}
	return out, rows.Err()
}

// sweepAbandoned deletes OAuth grants that never got a token: a sign-in that was
// allowed but whose code expired unexchanged. A grant younger than CodeTTL is
// left alone, since its code may not exist yet.
func (s *Store) sweepAbandoned(ctx context.Context) error {
	now := s.now()
	_, err := s.db.ExecContext(ctx, `DELETE FROM assistant_grants WHERE kind = 'oauth' AND created_at <= ?
		AND NOT EXISTS (SELECT 1 FROM assistant_tokens t WHERE t.grant_id = assistant_grants.id)
		AND NOT EXISTS (SELECT 1 FROM oauth_codes c WHERE c.grant_id = assistant_grants.id AND c.used_at IS NULL AND c.expires_at > ?)`,
		db.Millis(now.Add(-CodeTTL)), db.Millis(now))
	return err
}

// UpdateScopes replaces a live grant's scopes; tokens already issued see them on their next use.
func (s *Store) UpdateScopes(ctx context.Context, id string, scopes []string) error {
	scopes, err := NormalizeScopes(scopes)
	if err != nil {
		return err
	}
	return s.updateLive(ctx, `UPDATE assistant_grants SET scopes = ? WHERE id = ? AND revoked_at IS NULL`, strings.Join(scopes, " "), id)
}

// SetRedirectHost records the host the grant's client last sent the user back to.
func (s *Store) SetRedirectHost(ctx context.Context, id, host string) error {
	return s.updateLive(ctx, `UPDATE assistant_grants SET last_redirect_host = ? WHERE id = ? AND revoked_at IS NULL`, host, id)
}

func (s *Store) updateLive(ctx context.Context, query string, args ...any) error {
	res, err := s.db.ExecContext(ctx, query, args...)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// RevokeGrant ends a grant and every token of it. It reports whether a live grant was revoked.
func (s *Store) RevokeGrant(ctx context.Context, id string) (bool, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE assistant_grants SET revoked_at = ? WHERE id = ? AND revoked_at IS NULL`, db.Millis(s.now()), id)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// RevokeAll revokes every live grant through any executor, so a caller can do it inside its own transaction.
func RevokeAll(ctx context.Context, x interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, now time.Time) error {
	_, err := x.ExecContext(ctx, `UPDATE assistant_grants SET revoked_at = ? WHERE revoked_at IS NULL`, db.Millis(now))
	return err
}
