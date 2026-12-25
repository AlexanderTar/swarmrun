package httpapi

import (
	"context"
	"math"
	"net/http"
	"strconv"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/AlexanderTar/swarmrun/internal/assistant"
	"github.com/AlexanderTar/swarmrun/internal/oauth"
)

// maxMCPBody caps a /assistant/mcp request body, enforced before it is read.
const maxMCPBody = 4 << 20

func (s *Server) assistantRoutes() []route {
	return []route{
		{"POST", mcpPath, authAssistant, s.assistantMCP},
		// stateless: the SDK answers these 405, after the token check
		{"GET", mcpPath, authAssistant, s.assistantMCP},
		{"DELETE", mcpPath, authAssistant, s.assistantMCP},
	}
}

type mcpPrincipalKey struct{}

// initAssistantMCP builds the dispatcher and the MCP handler. It runs once the
// mux has every route, because the dispatcher calls the mux in-process.
func (s *Server) initAssistantMCP() {
	d := &assistant.Dispatcher{Routes: s, Handler: s.mux, Version: s.Version}
	s.assistantMCPHandler = mcp.NewStreamableHTTPHandler(func(r *http.Request) *mcp.Server {
		p, _ := r.Context().Value(mcpPrincipalKey{}).(assistant.Principal)
		return d.MCPServer(p)
	}, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true, DisableLocalhostProtection: true, MaxRequestBodyBytes: maxMCPBody})
}

// assistantMCP is /assistant/mcp. It accepts only access tokens and PATs from
// internal/oauth: the daemon token, agent session tokens and board cookies are
// not credentials here and get the same 401 as a made-up token. The grant's
// scopes are read now, at request time, so a narrowed grant bites at once.
func (s *Server) assistantMCP(w http.ResponseWriter, r *http.Request) {
	ip := clientIP(r, RequestOrigin(r))
	if ok, wait := s.bearerLimiter.Allow(ip); !ok {
		w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(wait.Seconds()))))
		oauthErr(w, http.StatusTooManyRequests, "rate_limited", "Too many failed attempts. Try again later.")
		return
	}
	tok := bearer(r)
	if tok == "" { // discovering the resource, not a failed check
		s.unauthorizedBearer(w, r)
		return
	}
	p, ok := s.Grants.Authenticate(r.Context(), tok)
	if !ok {
		s.bearerLimiter.Fail(ip)
		s.unauthorizedBearer(w, r)
		return
	}
	s.bearerLimiter.Success(ip)
	r.Body = http.MaxBytesReader(w, r.Body, maxMCPBody)
	s.assistantMCPHandler.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), mcpPrincipalKey{}, principalOf(p))))
}

// principalOf is the dispatcher's view of an authenticated grant.
func principalOf(p oauth.Principal) assistant.Principal {
	name := p.ClientName
	if name == "" { // a personal access token has no client
		name = p.GrantName
	}
	scopes := make([]assistant.Scope, len(p.Scopes))
	for i, sc := range p.Scopes {
		scopes[i] = assistant.Scope(sc)
	}
	return assistant.Principal{GrantID: p.GrantID, ClientName: name, Scopes: scopes}
}
