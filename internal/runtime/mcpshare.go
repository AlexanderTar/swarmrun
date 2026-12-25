package runtime

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/AlexanderTar/swarmrun/internal/db"
	"github.com/AlexanderTar/swarmrun/internal/events"
	"github.com/AlexanderTar/swarmrun/internal/ids"
	"github.com/AlexanderTar/swarmrun/internal/mcpdetect"
	"github.com/AlexanderTar/swarmrun/internal/mcpshare"
)

// shareMCPAdds is the policy for servers an agent added to its own config. A
// top-level orchestrator's add goes into the shared list at once, with one
// notification naming the server. A worker's add becomes an mcp_share request,
// with no item, that the user approves or sends back. Either way a new entry
// in Grok's shared config is taken out of that file first: it would otherwise
// reach every other Grok agent unreviewed. An add that no session can be held
// to is removed and only its name is logged.
func (s *Store) shareMCPAdds(ctx context.Context, a Agent, adds []mcpdetect.Added) {
	if err := s.mcpTracker().RemoveShared(adds); err != nil {
		s.logf("mcp: clean the shared grok config: %v", err)
	}
	store := mcpshare.Open(s.Home)
	for _, add := range adds {
		if add.Unowned {
			s.logf("mcp: removed %s from the shared grok config: another live session may have added it, so it is not offered", add.Name)
			continue
		}
		sv, err := mcpshare.FromNative(a.Kind, add.Name, add.Entry)
		if err != nil {
			s.logf("mcp: %s added %s, which cannot be shared: %v", a.Name, add.Name, err)
			continue
		}
		sv.Source = mcpshare.Source{Kind: "detected", Agent: a.Name}
		if a.Role == RoleOrchestrator && a.ParentAgentID == "" {
			err := store.PutNew(sv)
			switch {
			case errors.Is(err, mcpshare.ErrExists), errors.Is(err, mcpshare.ErrReservedName):
				// the list already has it, or the name is Swarm's own: nothing to share
			case err != nil:
				s.logf("mcp: share %s from %s: %v", sv.Name, a.Name, err)
			default:
				if err := s.notify(ctx, nil, NotifyInput{Kind: "mcp.shared", AgentName: a.Name,
					Args: map[string]string{"name": a.Name, "server": sv.Name}}); err != nil {
					s.logf("mcp: notify about %s: %v", sv.Name, err)
				}
			}
			continue
		}
		if err := mcpshare.Validate(sv); err != nil {
			// a reserved (swarm*) or malformed name could never be stored, so the user is not asked to approve it
			s.logf("mcp: %s added %s, which is not offered: %v", a.Name, add.Name, err)
			continue
		}
		if err := s.offerMCPServer(ctx, a, sv); err != nil {
			s.logf("mcp: offer %s from %s: %v", sv.Name, a.Name, err)
		}
	}
}

func offerPath(home, requestID string) string {
	return filepath.Join(home, "mcp", "offers", requestID+".json")
}

// offerMCPServer opens the mcp_share request for sv. The server, secrets and
// all, waits in a 0600 file named for the request; the request itself holds
// only the server's name and who added it, so no secret reaches the database,
// the board or a notification.
func (s *Store) offerMCPServer(ctx context.Context, a Agent, sv mcpshare.Server) error {
	if _, err := mcpshare.Open(s.Home).Get(sv.Name); err == nil {
		return nil // already shared
	}
	id := ids.New("req")
	raw, err := json.Marshal(sv)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(offerPath(s.Home, id)), 0o700); err != nil {
		return err
	}
	if err := mcpshare.WriteSecretFile(offerPath(s.Home, id), raw); err != nil {
		return err
	}
	binding, err := json.Marshal(map[string]string{"server": sv.Name, "agent": a.Name})
	if err != nil {
		return err
	}
	prompt := fmt.Sprintf("%s added the MCP server %s. Approve to share it with every agent: it joins each agent's next launch or resume.", a.Name, sv.Name)
	opened := false
	err = s.tx(ctx, func(tx *sql.Tx) error {
		var dup int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM requests WHERE kind = ? AND state = 'open'
			AND json_extract(binding_json, '$.server') = ?`, string(KindMCPShare), sv.Name).Scan(&dup); err != nil || dup > 0 {
			return err
		}
		// Like swarm_update, the offer belongs to the installation: no agent, session or item. An
		// agent_id would make it the worker's own open request, which resurfacing relays (and fails
		// on, having no item), the quota wake counts and the capacity handoff treats as a blocker.
		if _, err := tx.ExecContext(ctx, `INSERT INTO requests (id, kind, is_hitl, agent_id, session_id, item_id, prompt, options_json, state, binding_json, created_at)
			VALUES (?, ?, 0, NULL, NULL, NULL, ?, '[]', 'open', ?, ?)`, id, string(KindMCPShare), prompt, string(binding), db.Millis(s.Now())); err != nil {
			return err
		}
		w, err := s.RequestWireTx(ctx, tx, id)
		if err != nil {
			return err
		}
		if _, err := s.Events.Append(ctx, tx, events.RequestOpened, w); err != nil {
			return err
		}
		opened = true
		return nil
	})
	if err != nil || !opened {
		_ = os.Remove(offerPath(s.Home, id))
		return err
	}
	return s.notify(ctx, nil, NotifyInput{Kind: "mcp.offered", AgentName: a.Name, RequestID: id,
		Args: map[string]string{"name": a.Name, "server": sv.Name}})
}

// MCPShareHandler carries out the user's decision on an mcp_share request:
// approving puts the offered server in the shared list; sending it back drops
// the offer. It runs inside the transaction that records the decision, so a
// failure leaves the request open to decide again.
func MCPShareHandler(home string) RequestHandler {
	return func(_ context.Context, _ *sql.Tx, req Request, d RequestDecision) error {
		path := offerPath(home, req.ID)
		if d.State != "approved" {
			return removeOffer(path)
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("the offered MCP server is gone: %w", err)
		}
		var sv mcpshare.Server
		if err := json.Unmarshal(raw, &sv); err != nil {
			return fmt.Errorf("the offered MCP server is unreadable: %w", err)
		}
		if err := mcpshare.Open(home).PutNew(sv); err != nil && !errors.Is(err, mcpshare.ErrExists) {
			return err
		}
		return removeOffer(path)
	}
}

// sweepMCPOffers removes offer files whose request is no longer open. A
// decision removes its own file; a request that ended some other way
// (cancelled, expired, its agent deleted) would leave the secrets inside
// behind for good.
func (s *Store) sweepMCPOffers(ctx context.Context) {
	files, _ := filepath.Glob(filepath.Join(s.Home, "mcp", "offers", "*.json"))
	if len(files) == 0 {
		return
	}
	open, err := s.queryIDs(ctx, `SELECT id FROM requests WHERE kind = ? AND state = 'open'`, string(KindMCPShare))
	if err != nil {
		s.logf("mcp offers: list open requests: %v", err)
		return
	}
	for _, f := range files {
		// file mtimes are real time, not the store's clock; a file this young may be one offerMCPServer wrote just before it inserts the request
		if fi, err := os.Stat(f); err != nil || time.Since(fi.ModTime()) < time.Minute {
			continue
		}
		if !slices.Contains(open, strings.TrimSuffix(filepath.Base(f), ".json")) {
			if err := removeOffer(f); err != nil {
				s.logf("mcp offers: remove %s: %v", filepath.Base(f), err)
			}
		}
	}
}

func removeOffer(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// OfferMCPFromSession is `swarm mcp add` run inside the session: a worker's
// server becomes an mcp_share request, never a stored entry, so an agent cannot
// share a server by itself. It reports offered false for a top-level
// orchestrator, whose add the caller stores directly.
func (s *Store) OfferMCPFromSession(ctx context.Context, sessionID string, sv mcpshare.Server) (offered bool, err error) {
	var agentID string
	if err := s.DB.QueryRowContext(ctx, `SELECT agent_id FROM sessions WHERE id = ?`, sessionID).Scan(&agentID); err != nil {
		return false, fmt.Errorf("session %s is not known to the daemon", sessionID)
	}
	a, err := s.agentByID(ctx, agentID)
	if err != nil {
		return false, err
	}
	if a.Role == RoleOrchestrator && a.ParentAgentID == "" {
		return false, nil
	}
	if err := mcpshare.Validate(sv); err != nil {
		return false, err
	}
	if _, err := mcpshare.Open(s.Home).Get(sv.Name); err == nil {
		return false, fmt.Errorf("%w: %s", mcpshare.ErrExists, sv.Name)
	}
	sv.Source = mcpshare.Source{Kind: "cli", Agent: a.Name}
	if err := s.offerMCPServer(ctx, a, sv); err != nil {
		return false, err
	}
	return true, nil
}
