// Package assistant is the in-process dispatcher hosted assistants call the
// board's HTTP handlers through, and the principal that rides along.
package assistant

// Scope is one permission a grant carries. The strings match internal/oauth's scopes.
type Scope string

const (
	Read    Scope = "read"
	Write   Scope = "write"
	Control Scope = "control"
	Approve Scope = "approve"
	Admin   Scope = "admin"
	// Never tags a route no assistant may call, whatever its scopes.
	Never Scope = "never"
)
