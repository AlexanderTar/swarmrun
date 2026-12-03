# Remote access to Swarm

Reach the Swarm board from a phone anywhere through a personal Railway
relay, from the LAN through `swarm.local`, or locally as today. Hosted
assistants and other MCP clients can use the board
through the same relay; see "Connect an assistant".

## Deployment record (TASK-873)

- Relay domain: `relay-production-7911.up.railway.app` (project `Agent
  Swarm`, service `relay`, workspace **My Projects**).
- Tunnel URL: `wss://relay-production-7911.up.railway.app/_tunnel`
  (the value `scripts/relay-bootstrap.sh --tunnel-url` prints).
- Railway's client-IP header: **`X-Real-IP`**. Verified live: with the
  per-client login budget exhausted (5×401 then 429), a bad login
  carrying a spoofed `X-Real-IP: 1.2.3.4` still got 429, so the edge
  overwrote it with the real client IP; Railway's docs likewise list
  `X-Real-IP` (and not `X-Forwarded-For`) as the client-remote-IP
  header. The relay's first branch handles it.
- Icons: the `relay` service carries the Swarm icon
  (`apps/menubar/Resources/AppIconLayers/Composed-1024.png`); Railway's
  GraphQL has no project icon field, so the project has none. The
  project description is "Swarm remote access relay".

## Prereqs

- A personal Railway account with a workspace named **My Projects**. The
  deploy never touches any other workspace (in particular never Endurio).
- A workspace token at `~/.config/railway-personal/token` (used as
  `RAILWAY_API_TOKEN`). Only this token is ever used; a stored
  `railway login` session belonging to another account is ignored.
- The relay secret at `~/.swarm/run/tunnel.secret` (0600, `openssl rand
  -hex 32`). Created for you by the bootstrap when missing.
- Railway CLI and Docker (checked in pre-flight).

## Deploy the relay

```sh
scripts/relay-bootstrap.sh   # idempotent: project, service, secret, config, domain
make relay-deploy            # runs the bootstrap, then uploads and deploys
```

The project is named `Swarm` (workspace **My Projects**) with a
service named `relay` carrying the Swarm icon. The bootstrap finds
the project by name, so re-runs stay idempotent after the rename.

The bootstrap prints the `wss://…/_tunnel` URL at the end. Record the
domain and the client-IP header (see "Which client-IP header") in the
Deployment record above.

## Day-to-day use

One-time setup on the Mac (local only):

```sh
swarm auth set        # email + password (12+ chars); enables remote access
swarm tunnel enable --url 'wss://<domain>'   # base URL: no /_tunnel path
swarm lan enable      # optional: serve the LAN IP, advertise swarm.local
```

Status and doctor:

```sh
swarm auth status      # credential email + session count
swarm tunnel status    # state, URL, connected-since, reconnects
swarm lan status
swarm doctor           # includes tunnel and LAN rows
```

From the phone, open `https://<domain>`, log in with the email and
password, and use the board. Sign out from the header menu when done.
Remote sessions use an HttpOnly `swarm_session` cookie (Secure on
tunnel); cookie writes need a matching `Origin` header (CSRF guard).
After 5 bad logins per client per 15 minutes (20 per hour globally),
login answers 429 with `Retry-After`.

LAN: open `http://swarm.local:7777` (plain HTTP) from a device on the
same network while `swarm lan enable` is on.

## Connect an assistant

With the tunnel on and a login set (`swarm auth set`), the daemon serves a
remote MCP endpoint at `https://<domain>/assistant/mcp`. It is a different
endpoint from `/mcp`, which is the stdio shim's local-only route for the
agents Swarm starts and answers 404 off the Mac.

1. In the assistant's connector settings, add a remote MCP server with the
   URL `https://<domain>/assistant/mcp`. No client ID or secret is needed:
   the assistant finds the authorization server itself
   (`/.well-known/oauth-protected-resource/assistant/mcp`,
   `/.well-known/oauth-authorization-server`) and registers itself
   (`/oauth/register`, dynamic client registration).
2. The assistant sends you to `https://<domain>/oauth/authorize`. Sign in
   with the Swarm email and password if you aren't already, check the
   assistant's name and where it returns to, tick the permissions and
   choose Allow. Sign-in uses PKCE (S256 only) and the single-use code is
   good for 60 seconds.
3. The assistant now holds an access token (1 hour) and a refresh token (30
   days). It refreshes by itself; each refresh issues a new refresh token
   and replaces the old one, which stays valid for 60 seconds in case the
   reply was lost.

Permissions are scopes. `read`, `write` and `control` are ticked by default;
`approve` and `admin` are not.

| Scope | Lets the assistant |
|---|---|
| `read` | see items, agents, requests, artifacts, notifications, usage and settings |
| `write` | create items, edit their text and priority, promote, block and unblock them, edit dependencies, mark notifications read, refresh the catalog and usage |
| `control` | start orchestrators and spikes, pause, resume, cancel, retry, hand off and acknowledge agents, turn low-token mode on or off, answer plain questions, confirm repos, cancel or reopen items |
| `approve` | approve or send back specs, plans and reports, answer finish questions, close spikes, finish an item as done (including `resolved_by`), abandon unmerged work |
| `admin` | change settings, register repos, read agent terminal panes |

The assistant gets typed tools for everyday work (`swarm_items_list`,
`swarm_item_create` and others) and `swarm_api` for any other board route its
scopes allow. Local-only routes, and `/api/events`, `/api/auth/*`, `/oauth/*`,
`/.well-known/*` and `/assistant/*`, are never open to an assistant through
`swarm_api`. Items and their activity record which assistant acted.

### Personal access tokens

For a script or an assistant that can't sign in, make a personal access
token on this Mac. It is printed once, expires in 90 days unless `--expires`
says otherwise (at most 1 year), and goes in the `Authorization: Bearer`
header of `https://<domain>/assistant/mcp`:

```sh
swarm auth tokens create --name ci --scopes read,write,control --expires 90d
swarm auth tokens list      # connected assistants and tokens, last use, expiry
swarm auth tokens revoke <id>
```

Tokens can only be created on this Mac, not from the phone.

### Revoke an assistant

- On the board: Account menu, Connected assistants. Revoke one assistant, or
  change what it may do (a narrower scope applies on its very next call).
- On this Mac: `swarm auth tokens revoke <id>` (ids come from `swarm auth
  tokens list`).
- Everything at once: `swarm auth logout-all`, or changing the password with
  `swarm auth set`, ends every web session and revokes every assistant and
  token.

A revoked assistant's next call gets 401 and its refresh token stops working.
It has to be connected again from its own settings.

### When Swarm is offline

If the Mac is asleep or the daemon isn't connected, the relay answers
`/assistant/*`, `/oauth/*` and `/.well-known/*` with `503`, a
`Retry-After: 30` header and the body
`{"error":"offline","message":"Swarm is offline"}`. Every other path gets
the HTML "Swarm is offline" page. Assistants should retry after the pause;
their grants are kept.

Teardown:

```sh
swarm tunnel disable
swarm lan disable
swarm auth logout-all   # revoke every remote session and every assistant grant
```

## Which client-IP header Railway sets

The relay picks the caller IP as `X-Real-IP`, else the right-most
`X-Forwarded-For` hop, else the peer. Live against this deployment the
winner is **`X-Real-IP`** (see the Deployment record above for the
experiment). If Railway ever stops sending it, remote access still works
(peer fallback) but per-client rate limiting degrades to the global cap;
file a task for a coder, since relay header handling is Go code.

## Troubleshooting

- `Swarm is offline` page on `/` (or the JSON 503 on `/assistant/mcp`): the
  Mac daemon is not connected. Check `swarm tunnel status` on the Mac and
  reconnect.
- `401` on `/_tunnel`: the daemon's `~/.swarm/run/tunnel.secret`
  differs from the service's `RELAY_SECRET`. Re-run the bootstrap
  (it re-syncs the variable) and `swarm tunnel disable && swarm
  tunnel enable`.
- `curl https://<domain>/healthz` must return 200 even with no tunnel;
  otherwise check `railway logs --service relay` and the service build
  settings (Dockerfile `relay/Dockerfile`, `/healthz` check, as the
  bootstrap applies from `relay/railway.json`).
- Local-only routes (`/api/bootstrap`, `/mcp`, `/hook/*`, `/api/tunnel`,
  `/api/lan`, …) answer 404 off the Mac by design, and the daemon token is
  refused when presented remotely. Assistants use `/assistant/mcp` with
  their own tokens instead.
- An assistant gets `401` on `/assistant/mcp`: its grant was revoked, its
  access token expired and it didn't refresh, or the token is not one Swarm
  issued (the daemon token, an agent token and the board cookie don't work
  there). Connect it again, or check `swarm auth tokens list`.
- Until credentials exist (`swarm auth set`), remote callers get 503
  telling them to run `swarm auth set` on the Mac.
