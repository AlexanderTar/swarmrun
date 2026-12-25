-- 0042_request_kinds.sql: two Needs-you request kinds that belong to no item.
-- 'swarm_update' (a newer Swarm is on origin/main) and 'mcp_share' (a worker
-- added an MCP server that could be shared with every agent) are about the
-- installation, not about work on the board, so requests.item_id may be NULL
-- for those two kinds and only those: a CHECK keeps it required for every other.
-- Same rebuild as 0038; messages.request_id and notifications.request_id point here.
CREATE TABLE requests_new (
  id              TEXT PRIMARY KEY,
  kind            TEXT NOT NULL CHECK (kind IN
                    ('question','prompt','blocker','confirm_repos','approve_section',
                     'approve_plan','approve_report','accept_epic','accept_fix','close_spike',
                     'swarm_update','mcp_share')),
  is_hitl         INTEGER NOT NULL DEFAULT 0,
  agent_id        TEXT REFERENCES agents(id),
  session_id      TEXT REFERENCES sessions(id),
  item_id         TEXT REFERENCES items(id),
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
  created_at      INTEGER NOT NULL,
  CHECK (item_id IS NOT NULL OR kind IN ('swarm_update','mcp_share'))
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
