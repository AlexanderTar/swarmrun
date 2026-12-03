package assistant

import (
	"context"
	"slices"

	"github.com/AlexanderTar/swarmrun/internal/attribution"
)

// Principal is the grant behind an in-process call: who the assistant is and
// what it may do. Only Dispatcher puts one in a context, so a request that
// carries one was made by the daemon on an assistant's behalf, never by a
// network client.
type Principal struct {
	GrantID    string
	ClientName string
	Scopes     []Scope
}

// Has reports whether the grant holds s. Never is held by no one.
func (p Principal) Has(s Scope) bool { return s != Never && slices.Contains(p.Scopes, s) }

type principalKey struct{}

// WithPrincipal returns ctx carrying p.
func WithPrincipal(ctx context.Context, p Principal) context.Context {
	ctx = attribution.With(ctx, attribution.Who{GrantID: p.GrantID, ClientName: p.ClientName})
	return context.WithValue(ctx, principalKey{}, p)
}

// PrincipalFrom is the principal ctx carries, if any.
func PrincipalFrom(ctx context.Context) (Principal, bool) {
	p, ok := ctx.Value(principalKey{}).(Principal)
	return p, ok
}
