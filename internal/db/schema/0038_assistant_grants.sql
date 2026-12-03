-- 0038_assistant_grants.sql: hosted assistants (docs: SPIKE-101 assistant MCP).
-- A grant is one sign-in of an assistant (client_id set) or one personal access
-- token (kind 'pat', no client). Its scopes live here, so narrowing a grant
-- applies to access tokens already issued. Tokens and codes are stored as
-- SHA-256 hashes only. Times are ms since the epoch like every other table.
CREATE TABLE assistant_clients (
  id                 TEXT PRIMARY KEY,
  name               TEXT NOT NULL,
  redirect_uris_json TEXT NOT NULL DEFAULT '[]',
  created_at         INTEGER NOT NULL
);
CREATE TABLE assistant_grants (
  id                 TEXT PRIMARY KEY,
  client_id          TEXT REFERENCES assistant_clients(id),
  kind               TEXT NOT NULL CHECK (kind IN ('oauth','pat')),
  name               TEXT NOT NULL,
  scopes             TEXT NOT NULL,          -- space-separated; 'read' is always present
  created_at         INTEGER NOT NULL,
  last_used_at       INTEGER,
  last_redirect_host TEXT NOT NULL DEFAULT '',
  expires_at         INTEGER,                -- personal access tokens only
  revoked_at         INTEGER
);
CREATE INDEX assistant_grants_active ON assistant_grants(revoked_at, created_at);
CREATE TABLE assistant_tokens (
  token_hash  TEXT PRIMARY KEY,
  grant_id    TEXT NOT NULL REFERENCES assistant_grants(id) ON DELETE CASCADE,
  kind        TEXT NOT NULL CHECK (kind IN ('access','refresh','pat')),
  created_at  INTEGER NOT NULL,
  expires_at  INTEGER NOT NULL,
  rotated_at  INTEGER,                       -- refresh tokens: when it was exchanged
  replaced_by TEXT                           -- refresh tokens: hash of its successor
);
CREATE INDEX assistant_tokens_grant ON assistant_tokens(grant_id);
CREATE TABLE oauth_codes (
  code_hash      TEXT PRIMARY KEY,
  client_id      TEXT NOT NULL REFERENCES assistant_clients(id),
  grant_id       TEXT NOT NULL REFERENCES assistant_grants(id) ON DELETE CASCADE,
  redirect_uri   TEXT NOT NULL,
  code_challenge TEXT NOT NULL,
  resource       TEXT NOT NULL,
  created_at     INTEGER NOT NULL,
  expires_at     INTEGER NOT NULL,
  used_at        INTEGER
);

-- requests.responded_via also allows 'assistant' (an answer given through the assistant MCP).
-- Same rebuild as 0020; messages.request_id and notifications.request_id point here.
CREATE TABLE requests_new (
  id              TEXT PRIMARY KEY,
  kind            TEXT NOT NULL CHECK (kind IN
                    ('question','prompt','blocker','confirm_repos','approve_section',
                     'approve_plan','approve_report','accept_epic','accept_fix','close_spike')),
  is_hitl         INTEGER NOT NULL DEFAULT 0,
  agent_id        TEXT REFERENCES agents(id),
  session_id      TEXT REFERENCES sessions(id),
  item_id         TEXT NOT NULL REFERENCES items(id),
  artifact_id     TEXT REFERENCES artifacts(id),
  section_id      TEXT,
  section_sha256  TEXT,
  prompt          TEXT NOT NULL CHECK (length(prompt) <= 2000),
  options_json    TEXT NOT NULL DEFAULT '[]',
  state           TEXT NOT NULL CHECK (state IN ('open','approved','changes_requested','answered','withdrawn','stale')),
  confirmed_json  TEXT,
  artifact_revision INTEGER,
  binding_json    TEXT,
  response_text   TEXT,
  responded_via   TEXT CHECK (responded_via IN ('menubar','board','cli','terminal','auto','assistant')),
  responded_at    INTEGER,
  created_at      INTEGER NOT NULL
);

INSERT INTO requests_new (
  id, kind, is_hitl, agent_id, session_id, item_id, artifact_id,
  section_id, section_sha256, prompt, options_json, state,
  confirmed_json, artifact_revision, binding_json, response_text,
  responded_via, responded_at, created_at
)
SELECT
  id, kind, is_hitl, agent_id, session_id, item_id, artifact_id,
  section_id, section_sha256, prompt, options_json, state,
  confirmed_json, artifact_revision, binding_json, response_text,
  responded_via, responded_at, created_at
FROM requests;

DROP TABLE requests;

ALTER TABLE requests_new RENAME TO requests;

CREATE INDEX requests_open ON requests(state, created_at);
CREATE INDEX requests_hitl_open ON requests(is_hitl, state, created_at);
