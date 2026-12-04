import type {
  Advice,
  AgentCatalogEntry,
  AgentEndpoint,
  AgentNode,
  ApiErrorBody,
  ApiErrorCode,
  ApproveBody,
  ArtifactResponse,
  BoardItemsParams,
  BoardItemsResponse,
  Checkpoint,
  ConfirmReposBody,
  CreateItemBody,
  CreateSpikeBody,
  CreateSpikeResponse,
  FlatItemsParams,
  Grant,
  Graph,
  GraphScope,
  Item,
  ItemDetail,
  ItemsResponse,
  PatchItemBody,
  Repo,
  ReposResponse,
  Request,
  Settings,
  StartOrchestratorBody,
} from "./types";

export class ApiError extends Error {
  readonly status: number;
  readonly code: ApiErrorCode;
  readonly reason: string | undefined;
  /** Seconds from a 429's Retry-After header. */
  readonly retryAfter: number | undefined;
  constructor(
    status: number,
    code: ApiErrorCode,
    message: string,
    reason?: string,
    retryAfter?: number,
  ) {
    super(message);
    this.name = "ApiError";
    this.status = status;
    this.code = code;
    this.reason = reason;
    this.retryAfter = retryAfter;
  }
}

// Contracts §2: clients show `reason ?? message`.
export function errorText(e: unknown): string {
  if (e instanceof ApiError) return e.reason ?? e.message;
  return e instanceof Error ? e.message : String(e);
}

async function toError(res: Response): Promise<ApiError> {
  try {
    const body = (await res.json()) as ApiErrorBody;
    const wait = Number(res.headers.get("Retry-After"));
    return new ApiError(
      res.status,
      body.error.code,
      body.error.message,
      body.error.reason,
      wait > 0 ? wait : undefined,
    );
  } catch {
    return new ApiError(res.status, "internal", res.statusText || `HTTP ${res.status}`);
  }
}

/** The error body of /oauth/*: `{error, error_description}`, or the relay's `{error:"offline", message}`. */
export class OAuthError extends Error {
  readonly status: number;
  readonly code: string;
  constructor(status: number, code: string, message: string) {
    super(message);
    this.name = "OAuthError";
    this.status = status;
    this.code = code;
  }
}

async function toOAuthError(res: Response): Promise<OAuthError> {
  try {
    const b = (await res.json()) as {
      error?: string;
      error_description?: string;
      message?: string;
    };
    return new OAuthError(
      res.status,
      b.error ?? "internal",
      b.error_description ?? b.message ?? res.statusText,
    );
  } catch {
    return new OAuthError(res.status, "internal", res.statusText || `HTTP ${res.status}`);
  }
}

/** What GET /oauth/authorize/info says about the asking assistant. */
export interface AuthorizeInfo {
  client_name: string;
  redirect_host: string;
  redirect_host_note: "" | "this-computer" | "your-device";
  scopes: string[];
}

const AUTHORIZE_PARAMS = [
  "client_id",
  "redirect_uri",
  "response_type",
  "code_challenge",
  "code_challenge_method",
  "resource",
] as const;
export type AuthorizeParams = Record<(typeof AUTHORIZE_PARAMS)[number] | "state", string>;

/** The OAuth parameters of an /oauth/authorize URL; anything missing is "" and the daemon refuses it. */
export function authorizeParams(search: string): AuthorizeParams {
  const q = new URLSearchParams(search);
  return Object.fromEntries(
    [...AUTHORIZE_PARAMS, "state"].map((k) => [k, q.get(k) ?? ""]),
  ) as AuthorizeParams;
}

function query(params: Record<string, string | number | undefined>): string {
  const s = new URLSearchParams();
  for (const [k, v] of Object.entries(params)) if (v !== undefined && v !== "") s.set(k, String(v));
  const t = s.toString();
  return t ? `?${t}` : "";
}

const enc = encodeURIComponent;
const via = { via: "board" as const };

/** GET /api/auth/me: "local" is this Mac (Bearer token); any other origin signs in with a session cookie. */
export interface Session {
  origin: string;
  authenticated: boolean;
  email?: string;
}

export interface ApiOptions {
  base?: string;
  fetchFn?: typeof fetch;
  onUnauthenticated?: () => void;
}

export function createApi({
  base = "",
  fetchFn = (...a) => fetch(...a),
  onUnauthenticated,
}: ApiOptions = {}) {
  let token: Promise<string> | null = null;
  let me: Promise<Session> | null = null;

  function session(): Promise<Session> {
    me ??= (async () => {
      const res = await fetchFn(`${base}/api/auth/me`, { credentials: "same-origin" });
      if (!res.ok) throw await toError(res);
      return (await res.json()) as Session;
    })().catch((e: unknown) => {
      me = null;
      throw e;
    });
    return me;
  }

  const isCookieMode = async () => (await session()).origin !== "local";

  // Cookie mode only: a session that expired or was revoked sends the board back to Login.
  async function unauthorized(): Promise<void> {
    if (await isCookieMode().catch(() => false)) onUnauthenticated?.();
  }

  async function post(path: string, body?: unknown): Promise<void> {
    const res = await fetchFn(`${base}${path}`, {
      method: "POST",
      credentials: "same-origin",
      headers: body === undefined ? {} : { "Content-Type": "application/json" },
      body: body === undefined ? undefined : JSON.stringify(body),
    });
    me = null;
    if (!res.ok) throw await toError(res);
  }

  function getToken(): Promise<string> {
    token ??= (async () => {
      const res = await fetchFn(`${base}/api/bootstrap`);
      if (!res.ok) throw await toError(res);
      return ((await res.json()) as { token: string }).token;
    })().catch((e: unknown) => {
      token = null;
      throw e;
    });
    return token;
  }

  async function authHeaders(): Promise<Record<string, string>> {
    return (await isCookieMode()) ? {} : { Authorization: `Bearer ${await getToken()}` };
  }

  async function call<T>(
    method: string,
    path: string,
    body?: unknown,
    retried = false,
  ): Promise<T> {
    const headers = await authHeaders();
    if (body !== undefined) headers["Content-Type"] = "application/json";
    const res = await fetchFn(`${base}${path}`, {
      method,
      headers,
      credentials: "same-origin",
      body: body === undefined ? undefined : JSON.stringify(body),
    });
    if (res.status === 401) {
      if (await isCookieMode()) onUnauthenticated?.();
      else if (!retried) {
        token = null;
        return call<T>(method, path, body, true);
      }
    }
    if (!res.ok) throw await toError(res);
    if (res.status === 202 || res.status === 204) return undefined as T;
    return (await res.json()) as T;
  }

  // /oauth/authorize/* answers in OAuth's error shape and wants the session cookie, never the
  // board's Bearer token. A dropped connection reads as the daemon being offline.
  async function oauth<T>(path: string, init?: RequestInit): Promise<T> {
    const res = await fetchFn(`${base}${path}`, { credentials: "same-origin", ...init }).catch(
      () => {
        throw new OAuthError(0, "offline", "Swarm is offline");
      },
    );
    if (!res.ok) throw await toOAuthError(res);
    return (await res.json()) as T;
  }

  return {
    authHeaders,
    session,
    authorizeDecision: (p: AuthorizeParams, allow: boolean, scopes: string[]) =>
      oauth<{ redirect: string }>("/oauth/authorize/decision", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ ...p, allow, scopes }),
      }),
    authorizeInfo: (p: AuthorizeParams) =>
      oauth<AuthorizeInfo>(
        `/oauth/authorize/info${query(Object.fromEntries(AUTHORIZE_PARAMS.map((k) => [k, p[k]])))}`,
      ),
    unauthorized,
    login: (email: string, password: string) => post("/api/auth/login", { email, password }),
    logout: () => post("/api/auth/logout"),
    items: () => call<ItemsResponse>("GET", "/api/items?view=flat"),
    flatItems: (p: FlatItemsParams = {}) =>
      call<ItemsResponse>(
        "GET",
        `/api/items${query({ view: "flat", type: p.type, q: p.q, match: p.match, limit: p.limit })}`,
      ),
    boardItems: (p: BoardItemsParams = {}) =>
      call<BoardItemsResponse>(
        "GET",
        `/api/items${query({ view: "board", limit: p.limit ?? 30, q: p.q, type: p.type, status: p.status, cursor: p.cursor })}`,
      ),
    item: (key: string) => call<ItemDetail>("GET", `/api/items/${enc(key)}`),
    createItem: (b: CreateItemBody) => call<Item>("POST", "/api/items", b),
    patchItem: (key: string, b: PatchItemBody) => call<Item>("PATCH", `/api/items/${enc(key)}`, b),
    addDep: (key: string, blockedBy: string) =>
      call<void>("POST", `/api/items/${enc(key)}/deps`, { blocked_by: blockedBy }),
    graph: (key: string, scope: GraphScope, hops: number) =>
      call<Graph>(
        "GET",
        `/api/items/${enc(key)}/graph${query({ scope, hops: scope === "neighbourhood" ? hops : undefined })}`,
      ),
    checkpoints: (key: string, limit = 50) =>
      call<Checkpoint[]>("GET", `/api/items/${enc(key)}/checkpoints${query({ limit })}`),
    startOrchestrator: (key: string, b: StartOrchestratorBody) =>
      call<AgentNode & { attachments_failed?: boolean }>(
        "POST",
        `/api/items/${enc(key)}/orchestrator`,
        b,
      ),
    createSpike: (b: CreateSpikeBody) => call<CreateSpikeResponse>("POST", "/api/spikes", b),
    agents: (state: "active" | "all" = "active") =>
      call<AgentNode[]>("GET", `/api/agents${query({ state })}`),
    agentAction: (name: string, action: AgentEndpoint, body?: object) =>
      call<unknown>("POST", `/api/agents/${enc(name)}/${action}`, body ?? {}),
    advice: (name: string) => call<Advice[]>("GET", `/api/agents/${enc(name)}/advice`),
    requests: () => call<Request[]>("GET", "/api/requests?state=open"),
    approve: (id: string, b: ApproveBody) =>
      call<Request>("POST", `/api/requests/${enc(id)}/approve`, { ...b, ...via }),
    requestChanges: (id: string, comment: string) =>
      call<Request>("POST", `/api/requests/${enc(id)}/request-changes`, { comment, ...via }),
    confirmRepos: (id: string, b: ConfirmReposBody) =>
      call<Request>("POST", `/api/requests/${enc(id)}/confirm-repos`, { ...b, ...via }),
    closeSpike: (id: string) =>
      call<Request>("POST", `/api/requests/${enc(id)}/close-spike`, { ...via }),
    artifact: (id: string, o: { revision?: number; section?: string } = {}) =>
      call<ArtifactResponse>(
        "GET",
        `/api/artifacts/${enc(id)}${query({ revision: o.revision, section: o.section })}`,
      ),
    grants: () => call<{ grants: Grant[] }>("GET", "/api/auth/grants").then((r) => r.grants),
    patchGrant: (id: string, scopes: string[]) =>
      call<{ id: string; scopes: string[] }>("PATCH", `/api/auth/grants/${enc(id)}`, { scopes }),
    revokeGrant: (id: string) => call<void>("DELETE", `/api/auth/grants/${enc(id)}`),
    settings: () => call<Settings>("GET", "/api/settings"),
    catalog: () => call<AgentCatalogEntry[]>("GET", "/api/catalog"),
    repos: (q = "") => call<ReposResponse>("GET", `/api/repos${query({ q })}`),
    addRepo: (path: string) => call<Repo>("POST", "/api/repos", { path }),
    rescanRepos: () => call<{ found: number; missing: number }>("POST", "/api/repos/rescan", {}),
  };
}

export type Api = ReturnType<typeof createApi>;
