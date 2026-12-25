package httpapi

import (
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/oauthex"
)

// TestGoSDKClientCompletesDiscoveryAndRegistration runs the MCP go-sdk's own
// OAuth client helpers, the code a real MCP client uses, against the server:
// the 401 pointer, protected-resource metadata, authorization-server metadata
// and dynamic registration. The helpers check the issuer, the resource and the
// endpoint URLs themselves, so a metadata mismatch fails here.
func TestGoSDKClientCompletesDiscoveryAndRegistration(t *testing.T) {
	ft := &fakeTunnel{}
	e := oauthEnv(t, true, func(d *Deps) { d.Tunnel = ft })
	// the SDK accepts http only on loopback, so the "tunnel" is this test server itself
	ft.st = TunnelStatus{Enabled: true, State: "connected", PublicURL: e.srv.URL}
	ctx := t.Context()
	client := e.srv.Client()

	rec := httptest.NewRecorder()
	e.s.unauthorizedBearer(rec, remoteReq(OriginTunnel, "POST", "/assistant/mcp", ""))
	challenges, err := oauthex.ParseWWWAuthenticate(rec.Header().Values("WWW-Authenticate"))
	if err != nil || len(challenges) != 1 || challenges[0].Scheme != "bearer" {
		t.Fatalf("challenges = %+v, %v", challenges, err)
	}

	resource := e.srv.URL + "/assistant/mcp"
	prm, err := oauthex.GetProtectedResourceMetadata(ctx, challenges[0].Params["resource_metadata"], resource, client)
	if err != nil {
		t.Fatalf("protected resource metadata: %v", err)
	}
	if !slices.Equal(prm.AuthorizationServers, []string{e.srv.URL}) {
		t.Fatalf("authorization_servers = %v", prm.AuthorizationServers)
	}
	// the root path serves the same document, for clients that probe it first
	if _, err := oauthex.GetProtectedResourceMetadata(ctx, e.srv.URL+"/.well-known/oauth-protected-resource", resource, client); err != nil {
		t.Fatalf("root protected resource metadata: %v", err)
	}

	asm, err := oauthex.GetAuthServerMeta(ctx, prm.AuthorizationServers[0]+"/.well-known/oauth-authorization-server", prm.AuthorizationServers[0], client)
	if err != nil || asm == nil {
		t.Fatalf("authorization server metadata: %v, %v", asm, err)
	}
	if !slices.Equal(asm.CodeChallengeMethodsSupported, []string{"S256"}) || asm.RegistrationEndpoint == "" {
		t.Fatalf("metadata = %+v", asm)
	}

	uris := []string{"https://grok.com/connectors-oauth-exchange-code/", "cursor://anysphere.cursor-mcp/oauth/callback", "http://127.0.0.1:33418/callback"}
	reg, err := oauthex.RegisterClient(ctx, asm.RegistrationEndpoint, &oauthex.ClientRegistrationMetadata{
		RedirectURIs: uris, ClientName: "SDK conformance", TokenEndpointAuthMethod: "none",
		GrantTypes: []string{"authorization_code", "refresh_token"}, ResponseTypes: []string{"code"},
	}, client)
	if err != nil {
		t.Fatalf("register: %v", err)
	}
	stored, err := e.s.Grants.Client(bg, reg.ClientID)
	if err != nil || !slices.Equal(stored.RedirectURIs, uris) || stored.Name != "SDK conformance" {
		t.Fatalf("stored client = %+v, %v", stored, err)
	}
}
