package runtime

import (
	"context"
	"database/sql"
	"encoding/json"
)

// storeLowTokenRepo is the production lowTokenRepo: the SQL the rules ran
// inline before the interface existed. lowtoken_test.go is its contract.
type storeLowTokenRepo struct{ s *Store }

func (r storeLowTokenRepo) AgentByID(ctx context.Context, id string) (Agent, error) {
	return r.s.agentByID(ctx, id)
}

func (r storeLowTokenRepo) AgentByName(ctx context.Context, name string) (Agent, error) {
	return r.s.Agent(ctx, name)
}

func (r storeLowTokenRepo) Descendants(ctx context.Context, id string) ([]Agent, error) {
	return r.s.descendantAgents(ctx, id)
}

func (r storeLowTokenRepo) LiveAgentIDs(ctx context.Context) ([]string, error) {
	return r.s.queryIDs(ctx, `SELECT id FROM agents WHERE state IN ('active', 'queued')`)
}

func (r storeLowTokenRepo) GlobalLowToken(ctx context.Context) (bool, error) {
	cfg, err := r.s.Settings.Get(ctx)
	return cfg.LowTokenMode, err
}

func (r storeLowTokenRepo) SetOverride(ctx context.Context, agentID string, on bool) error {
	_, err := r.s.DB.ExecContext(ctx, `UPDATE agents SET low_token = ? WHERE id = ?`, on, agentID)
	return err
}

func (r storeLowTokenRepo) SetGlobalClearingOverrides(ctx context.Context, on bool) error {
	return r.s.tx(ctx, func(tx *sql.Tx) error {
		if err := r.s.Settings.SetLowTokenModeTx(ctx, tx, on); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE agents SET low_token = NULL
			WHERE role = 'orchestrator' AND state IN ('active', 'queued')`)
		return err
	})
}

func (r storeLowTokenRepo) Note(ctx context.Context, notes []lowTokenNote) error {
	return r.s.tx(ctx, func(tx *sql.Tx) error {
		for _, n := range notes {
			payload, err := json.Marshal(map[string]string{"note": n.Text})
			if err != nil {
				return err
			}
			a := n.Agent
			if _, err := r.s.enqueue(ctx, tx, Message{Kind: "assignment_update", Origin: "daemon",
				ToAgentID: a.ID, RootItemID: a.RootItemID, ItemID: a.ItemID, Payload: payload}); err != nil {
				return err
			}
			if err := r.s.publishAgentChanged(ctx, tx, a.Name, a.RootItemID); err != nil {
				return err
			}
		}
		return nil
	})
}
