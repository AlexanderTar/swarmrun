package oauth

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/AlexanderTar/swarmrun/internal/db"
	"github.com/AlexanderTar/swarmrun/internal/ids"
)

const (
	// MaxClients caps the registered clients. Registration is open to the internet.
	MaxClients = 50
	// ClientGrace is how long a client may stay registered without any sign-in.
	ClientGrace = 24 * time.Hour

	maxRedirectURIs = 20
	maxRedirectLen  = 2048
	maxClientName   = 100
)

var (
	ErrTooManyClients = errors.New("too many registered clients")
	ErrBadRedirect    = errors.New("bad redirect_uri")
)

// Client is a registered public OAuth client (RFC 7591).
type Client struct {
	ID, Name     string
	RedirectURIs []string
	CreatedAt    time.Time
}

// unsafeSchemes can't be a redirect target: a browser would run or render them.
var unsafeSchemes = []string{"javascript", "data", "vbscript", "file", "blob", "about"}

// validRedirectURIs accepts any absolute URI, custom schemes such as cursor://
// included, as long as it has no fragment, can't run script in a browser and,
// for http and https, names a host.
func validRedirectURIs(uris []string) error {
	if len(uris) == 0 || len(uris) > maxRedirectURIs {
		return ErrBadRedirect
	}
	for _, raw := range uris {
		u, err := url.Parse(raw)
		if err != nil || len(raw) > maxRedirectLen || u.Scheme == "" || strings.Contains(raw, "#") ||
			slices.Contains(unsafeSchemes, strings.ToLower(u.Scheme)) {
			return ErrBadRedirect
		}
		web := u.Scheme == "http" || u.Scheme == "https"
		if web && u.Hostname() == "" || u.Host == "" && u.Path == "" { // "https:///cb" and "cursor:" say nowhere
			return ErrBadRedirect
		}
	}
	return nil
}

// cleanName makes a client-chosen name safe to show on the consent screen:
// control and formatting characters go, whitespace collapses, 100 runes at most.
func cleanName(name string) string {
	name = strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		switch {
		case unicode.IsSpace(r):
			return ' '
		case unicode.IsControl(r), unicode.Is(unicode.Cf, r):
			return -1
		}
		return r
	}, name)), " ")
	if r := []rune(name); len(r) > maxClientName {
		name = string(r[:maxClientName])
	}
	if name == "" {
		return "Unnamed assistant"
	}
	return name
}

// RegisterClient stores a public client. Clients that never signed in and are
// older than ClientGrace are deleted first; ErrTooManyClients means the cap
// still holds after that.
func (s *Store) RegisterClient(ctx context.Context, name string, redirectURIs []string) (Client, error) {
	if err := validRedirectURIs(redirectURIs); err != nil {
		return Client{}, err
	}
	uris, _ := json.Marshal(redirectURIs)
	c := Client{ID: ids.New("cli"), Name: cleanName(name), RedirectURIs: slices.Clone(redirectURIs), CreatedAt: s.now()}
	err := s.db.Tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM assistant_clients WHERE created_at <= ?
			AND NOT EXISTS (SELECT 1 FROM assistant_grants g WHERE g.client_id = assistant_clients.id)`,
			db.Millis(c.CreatedAt.Add(-ClientGrace))); err != nil {
			return err
		}
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM assistant_clients`).Scan(&n); err != nil {
			return err
		}
		if n >= MaxClients {
			return ErrTooManyClients
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO assistant_clients(id, name, redirect_uris_json, created_at) VALUES (?, ?, ?, ?)`,
			c.ID, c.Name, string(uris), db.Millis(c.CreatedAt))
		return err
	})
	if err != nil {
		return Client{}, err
	}
	return c, nil
}

// Client returns a registered client, or ErrNotFound.
func (s *Store) Client(ctx context.Context, id string) (Client, error) {
	var c Client
	var uris string
	var created int64
	err := s.db.QueryRowContext(ctx, `SELECT id, name, redirect_uris_json, created_at FROM assistant_clients WHERE id = ?`, id).
		Scan(&c.ID, &c.Name, &uris, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return Client{}, ErrNotFound
	}
	if err != nil {
		return Client{}, err
	}
	c.CreatedAt = db.FromMillis(created)
	return c, json.Unmarshal([]byte(uris), &c.RedirectURIs)
}
