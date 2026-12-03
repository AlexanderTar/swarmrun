package assistant

import "github.com/modelcontextprotocol/go-sdk/mcp"

// MCPServer is the tool set one assistant sees over /assistant/mcp. It is
// built per request around the caller's principal, and every tool calls the
// board through d, so scopes are checked in one place.
func (d *Dispatcher) MCPServer(p Principal) *mcp.Server {
	return mcp.NewServer(&mcp.Implementation{Name: "swarm-assistant", Version: d.Version}, nil)
}
