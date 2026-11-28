package runtime

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/AlexanderTar/swarmrun/internal/items"
)

// lowTokenRepo is everything the low-token rules read or write. The production
// adapter is storeLowTokenRepo (lowtoken_store.go); tests of the rules use an
// in-memory fake and the DB-backed tests are the adapter's contract.
type lowTokenRepo interface {
	AgentByID(ctx context.Context, id string) (Agent, error)
	AgentByName(ctx context.Context, name string) (Agent, error) // sql.ErrNoRows when unknown
	Descendants(ctx context.Context, id string) ([]Agent, error)
	LiveAgentIDs(ctx context.Context) ([]string, error)
	GlobalLowToken(ctx context.Context) (bool, error)
	SetOverride(ctx context.Context, agentID string, on bool) error
	SetGlobalClearingOverrides(ctx context.Context, on bool) error // atomic: default plus every live override
	Note(ctx context.Context, notes []lowTokenNote) error          // atomic: messages plus agent_changed events
}

// lowTokenNote is one live note for one agent.
type lowTokenNote struct {
	Agent Agent
	Text  string
}

// LowTokenFor is the effective low-token value for a: the nearest orchestrator
// (a itself included) with a non-NULL override wins, else the global default.
// It is resolved at read time and never copied onto children.
func (s *Store) LowTokenFor(ctx context.Context, a Agent) (bool, error) {
	return lowTokenFor(ctx, storeLowTokenRepo{s}, a)
}

func lowTokenFor(ctx context.Context, r lowTokenRepo, a Agent) (bool, error) {
	cur := a
	for i := 0; i < 32; i++ {
		if cur.Role == RoleOrchestrator && cur.LowToken != nil {
			return *cur.LowToken, nil
		}
		if cur.ParentAgentID == "" {
			break
		}
		p, err := r.AgentByID(ctx, cur.ParentAgentID)
		if err != nil {
			return false, err
		}
		cur = p
	}
	on, err := r.GlobalLowToken(ctx)
	if err != nil {
		return false, nil // fail open to "off"
	}
	return on, nil
}

// LowTokenOffNote is the live note sent when low-token mode turns off.
const LowTokenOffNote = "Low-token mode is now off. Follow your skills as written."

// LowTokenOnNote is the live note sent when low-token mode turns on, for an
// agent of the given role and kind.
func LowTokenOnNote(role Role, kind string) string {
	return "Low-token mode is now on for your orchestrator.\n\n" + LowTokenBlock(role, kind)
}

func liveAgent(a Agent) bool { return a.State == AgentActive || a.State == AgentQueued }

// lowTokenSnapshot maps each live agent in as to its effective low-token value.
func lowTokenSnapshot(ctx context.Context, r lowTokenRepo, as []Agent) (map[string]bool, error) {
	out := make(map[string]bool, len(as))
	for _, a := range as {
		if !liveAgent(a) {
			continue
		}
		v, err := lowTokenFor(ctx, r, a)
		if err != nil {
			return nil, err
		}
		out[a.ID] = v
	}
	return out, nil
}

// noteLowTokenChanges notes each live agent in as whose effective value differs
// from before, and returns how many it noted.
func noteLowTokenChanges(ctx context.Context, r lowTokenRepo, as []Agent, before map[string]bool) (int, error) {
	after, err := lowTokenSnapshot(ctx, r, as)
	if err != nil {
		return 0, err
	}
	var notes []lowTokenNote
	for _, a := range as {
		now, live := after[a.ID]
		if !live || now == before[a.ID] {
			continue
		}
		text := LowTokenOffNote
		if now {
			text = LowTokenOnNote(a.Role, string(a.Kind))
		}
		notes = append(notes, lowTokenNote{Agent: a, Text: text})
	}
	if err := r.Note(ctx, notes); err != nil {
		return 0, err
	}
	return len(notes), nil
}

// SetLowToken sets an orchestrator's override and notes the live agents in its
// subtree whose effective value changed. It returns how many it noted.
func (s *Store) SetLowToken(ctx context.Context, name string, on bool) (int, error) {
	return setLowToken(ctx, storeLowTokenRepo{s}, name, on)
}

func setLowToken(ctx context.Context, r lowTokenRepo, name string, on bool) (int, error) {
	orch, err := r.AgentByName(ctx, name)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, &items.Error{Code: items.CodeNotFound, Message: fmt.Sprintf("Unknown agent %s.", name)}
	}
	if err != nil {
		return 0, err
	}
	if orch.Role != RoleOrchestrator {
		return 0, &items.Error{Code: items.CodeBadRequest, Message: name + " is not an orchestrator."}
	}
	if !liveAgent(orch) {
		return 0, &items.Error{Code: items.CodeBadRequest, Message: name + " has finished."}
	}
	desc, err := r.Descendants(ctx, orch.ID)
	if err != nil {
		return 0, err
	}
	as := append([]Agent{orch}, desc...)
	before, err := lowTokenSnapshot(ctx, r, as)
	if err != nil {
		return 0, err
	}
	if err := r.SetOverride(ctx, orch.ID, on); err != nil {
		return 0, err
	}
	return noteLowTokenChanges(ctx, r, reloadAgents(ctx, r, as), before)
}

// SetLowTokenAll sets the global default, clears every live orchestrator's
// override, and notes the live agents whose effective value changed.
func (s *Store) SetLowTokenAll(ctx context.Context, on bool) (int, error) {
	return setLowTokenAll(ctx, storeLowTokenRepo{s}, on)
}

func setLowTokenAll(ctx context.Context, r lowTokenRepo, on bool) (int, error) {
	ids, err := r.LiveAgentIDs(ctx)
	if err != nil {
		return 0, err
	}
	as := make([]Agent, 0, len(ids))
	for _, id := range ids {
		a, err := r.AgentByID(ctx, id)
		if err != nil {
			return 0, err
		}
		as = append(as, a)
	}
	before, err := lowTokenSnapshot(ctx, r, as)
	if err != nil {
		return 0, err
	}
	if err := r.SetGlobalClearingOverrides(ctx, on); err != nil {
		return 0, err
	}
	return noteLowTokenChanges(ctx, r, reloadAgents(ctx, r, as), before)
}

// reloadAgents re-reads as so the post-change snapshot sees the new overrides.
func reloadAgents(ctx context.Context, r lowTokenRepo, as []Agent) []Agent {
	out := make([]Agent, 0, len(as))
	for _, a := range as {
		if fresh, err := r.AgentByID(ctx, a.ID); err == nil {
			a = fresh
		}
		out = append(out, a)
	}
	return out
}

// noteLowTokenOn enqueues the on-note for a, for a start path that has no
// kickoff to carry the guidance block (muse resume).
func (s *Store) noteLowTokenOn(ctx context.Context, a Agent) error {
	payload, err := json.Marshal(map[string]string{"note": LowTokenOnNote(a.Role, string(a.Kind))})
	if err != nil {
		return err
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		_, err := s.enqueue(ctx, tx, Message{Kind: "assignment_update", Origin: "daemon",
			ToAgentID: a.ID, RootItemID: a.RootItemID, ItemID: a.ItemID, Payload: payload})
		return err
	})
}
