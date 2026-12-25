// Package attribution carries who is behind a call that a hosted assistant
// makes on the user's behalf. It is a leaf so the item, event and runtime
// stores can read it from a context without importing the assistant package.
package attribution

import "context"

// Via is the via value of everything an assistant does.
const Via = "assistant"

// Who is the assistant grant behind a context. ClientName is the OAuth client's
// name, or the token's name for a personal access token.
type Who struct {
	GrantID    string
	ClientName string
}

type key struct{}

// With returns ctx marked as made by w.
func With(ctx context.Context, w Who) context.Context { return context.WithValue(ctx, key{}, w) }

// From is the assistant behind ctx, if any. Board and agent callers have none.
func From(ctx context.Context) (Who, bool) {
	w, ok := ctx.Value(key{}).(Who)
	return w, ok
}

// Actor kinds for a call that is not an assistant's.
const (
	ActorUser  = "user"
	ActorAgent = "agent"
)

// Actor is who made a call when no assistant did: the user (board, menubar or CLI) or an agent.
// A context with neither is the daemon's own work, and its events name no actor.
type Actor struct {
	Kind string
	Name string // the agent's name; empty for the user
}

type actorKey struct{}

// WithActor returns ctx marked as made by a.
func WithActor(ctx context.Context, a Actor) context.Context {
	return context.WithValue(ctx, actorKey{}, a)
}

// ActorFrom is the user or agent behind ctx, if one was recorded.
func ActorFrom(ctx context.Context) (Actor, bool) {
	a, ok := ctx.Value(actorKey{}).(Actor)
	return a, ok
}
