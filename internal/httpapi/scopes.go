package httpapi

import "github.com/AlexanderTar/swarmrun/internal/assistant"

const (
	read    = assistant.Read
	write   = assistant.Write
	control = assistant.Control
	approve = assistant.Approve
	admin   = assistant.Admin
	never   = assistant.Never
)

// routeScopes tags every route with the one scope an assistant needs to call
// it, or never. Keys are "METHOD pattern", as registered on the mux. A route
// missing here fails TestEveryRouteCarriesAScope, so a new route cannot ship
// untagged. PATCH /api/items/{key} and POST /api/requests/{id}/answer are
// tagged with their base scope; the body can require more (see assistant.go).
var routeScopes = map[string]assistant.Scope{
	"GET /api/health": read,

	"GET /api/items":                           read,
	"GET /api/items/{key}":                     read,
	"GET /api/items/{key}/graph":               read,
	"GET /api/items/{key}/checkpoints":         read,
	"GET /api/state":                           read,
	"GET /api/agents":                          read,
	"GET /api/agents/{name}/advice":            read,
	"GET /api/requests":                        read,
	"GET /api/artifacts/{id}":                  read,
	"GET /api/notifications":                   read,
	"GET /api/usage":                           read,
	"GET /api/catalog":                         read,
	"GET /api/repos":                           read,
	"GET /api/settings":                        read,
	"POST /api/items":                          write,
	"PATCH /api/items/{key}":                   write,
	"POST /api/items/{key}/deps":               write,
	"DELETE /api/items/{key}/deps/{blockedBy}": write,
	"POST /api/notifications/read-all":         write,
	"POST /api/notifications/{id}/read":        write,
	"POST /api/catalog/refresh":                write,
	"POST /api/usage/refresh":                  write,

	"POST /api/spikes":                      control,
	"POST /api/items/{key}/orchestrator":    control,
	"POST /api/agents/{name}/pause":         control,
	"POST /api/agents/{name}/resume":        control,
	"POST /api/agents/{name}/cancel":        control,
	"POST /api/agents/{name}/ack":           control,
	"POST /api/agents/{name}/retry":         control,
	"POST /api/agents/{name}/handoff":       control,
	"POST /api/agents/{name}/low-token":     control,
	"POST /api/pause-all":                   control,
	"POST /api/resume-all":                  control,
	"POST /api/low-token":                   control,
	"POST /api/requests/{id}/answer":        control,
	"POST /api/requests/{id}/confirm-repos": control,

	"POST /api/requests/{id}/approve":         approve,
	"POST /api/requests/{id}/request-changes": approve,
	"POST /api/requests/{id}/close-spike":     approve,

	"PUT /api/settings":           admin,
	"PATCH /api/settings":         admin,
	"POST /api/repos":             admin,
	"POST /api/repos/rescan":      admin,
	"GET /api/agents/{name}/pane": admin,

	// local-only routes
	"GET /api/bootstrap":                      never,
	"GET /mcp":                                never,
	"POST /mcp":                               never,
	"DELETE /mcp":                             never,
	"POST /hook/{agent}/{event}":              never,
	"GET /api/sessions/self/wake":             never,
	"GET /api/sessions/workspaces":            never,
	"GET /api/agents/{name}/replacement":      never,
	"POST /api/agents/{name}/terminal":        never,
	"POST /api/agents/{name}/terminal-opened": never,
	"POST /api/dev/seed":                      never,
	"GET /api/bugs":                           never,
	"GET /api/bugs/{id}":                      never,
	"POST /api/bugs/{id}/issue":               never,
	"POST /api/mcp/offers":                    never,
	"GET /api/kb/search":                      never,
	"GET /api/kb/status":                      never,
	"GET /api/kb/{slug...}":                   never,
	"GET /api/tunnel":                         never,
	"PUT /api/tunnel":                         never,
	"GET /api/lan":                            never,
	"PUT /api/lan":                            never,
	"GET /api/auth/credentials":               never,
	"PUT /api/auth/credentials":               never,
	"DELETE /api/auth/sessions":               never,

	// off limits to assistants whatever they hold
	"GET /api/events":                                         never,
	"POST /api/auth/login":                                    never,
	"POST /api/auth/logout":                                   never,
	"GET /api/auth/me":                                        never,
	"GET /api/auth/grants":                                    never,
	"POST /api/auth/grants":                                   never,
	"PATCH /api/auth/grants/{id}":                             never,
	"DELETE /api/auth/grants/{id}":                            never,
	"GET /.well-known/oauth-authorization-server":             never,
	"GET /.well-known/oauth-protected-resource":               never,
	"GET /.well-known/oauth-protected-resource/assistant/mcp": never,
	"POST /oauth/register":                                    never,
	"GET /oauth/authorize":                                    never,
	"GET /oauth/authorize/info":                               never,
	"POST /oauth/authorize/decision":                          never,
	"POST /oauth/token":                                       never,
	"POST /assistant/mcp":                                     never,
	"GET /assistant/mcp":                                      never,
	"DELETE /assistant/mcp":                                   never,
}

// routeScope is the tag of rt; ok is false for a route nobody tagged.
func routeScope(rt route) (assistant.Scope, bool) {
	sc, ok := routeScopes[rt.method+" "+rt.pattern]
	return sc, ok
}
