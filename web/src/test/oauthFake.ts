import { vi } from "vitest";

/** What GET /oauth/authorize/info answers (internal/httpapi/oauth_authorize.go). */
export interface FakeInfo {
  client_name: string;
  redirect_host: string;
  redirect_host_note: "" | "this-computer" | "your-device";
  scopes: string[];
}

export const CLAUDE: FakeInfo = {
  client_name: "Claude",
  redirect_host: "claude.ai",
  redirect_host_note: "",
  scopes: ["read", "write", "control"],
};

export const AUTHORIZE_QUERY = new URLSearchParams({
  client_id: "client-1",
  redirect_uri: "https://claude.ai/api/mcp/auth_callback",
  response_type: "code",
  code_challenge: "challenge-abc",
  code_challenge_method: "S256",
  resource: "https://board.example/assistant/mcp",
  state: "state-xyz",
}).toString();

export const ALLOWED = "https://claude.ai/api/mcp/auth_callback?code=swc_1&state=state-xyz";
export const DENIED = "https://claude.ai/api/mcp/auth_callback?error=access_denied&state=state-xyz";

export interface Call {
  method: string;
  path: string;
  query: URLSearchParams;
  body: unknown;
}

/**
 * A stateful stand-in for the daemon's /api/auth/* and /oauth/authorize/* routes. It holds the
 * session, so tests read what happened (calls, who is signed in) instead of mock internals.
 */
export function fakeOAuth(
  o: {
    signedIn?: boolean;
    /** "local" is this Mac: /api/auth/me then says authenticated without any cookie. */
    origin?: string;
    info?: FakeInfo | { status: number; body: unknown };
    decision?: (body: Record<string, unknown>) => Response | Promise<Response>;
  } = {},
) {
  const s = { signedIn: o.signedIn ?? true, email: "me@example.com", calls: [] as Call[] };
  const json = (body: unknown, status = 200) =>
    new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
  const fetchFn = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = new URL(String(input), "http://board.test");
    const method = init?.method ?? "GET";
    const body = typeof init?.body === "string" ? (JSON.parse(init.body) as unknown) : undefined;
    s.calls.push({ method, path: url.pathname, query: url.searchParams, body });
    switch (`${method} ${url.pathname}`) {
      case "GET /api/auth/me":
        if (o.origin === "local") return json({ origin: "local", authenticated: true });
        return json({
          origin: "tunnel",
          authenticated: s.signedIn,
          ...(s.signedIn && { email: s.email }),
        });
      case "POST /api/auth/login":
        s.signedIn = true;
        return new Response(null, { status: 204 });
      case "GET /oauth/authorize/info": {
        const i = o.info ?? CLAUDE;
        return "status" in i ? json(i.body, i.status) : json(i);
      }
      case "POST /oauth/authorize/decision":
        if (!s.signedIn)
          return json(
            { error: "login_required", error_description: "Sign in to Swarm first." },
            401,
          );
        return (
          o.decision?.(body as Record<string, unknown>) ??
          json({ redirect: (body as { allow: boolean }).allow ? ALLOWED : DENIED })
        );
    }
    return json({ error: { code: "not_found", message: "no" } }, 404);
  });
  return {
    fetchFn: fetchFn as unknown as typeof fetch,
    state: s,
    calls: (method: string, path: string) =>
      s.calls.filter((c) => c.method === method && c.path === path),
    /** The session ran out between loading the card and pressing Allow. */
    expire: () => {
      s.signedIn = false;
    },
  };
}

export const oauthError = (status: number, error: string, error_description = "x") => ({
  status,
  body: { error, error_description },
});
