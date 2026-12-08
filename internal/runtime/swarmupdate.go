package runtime

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/AlexanderTar/swarmrun/internal/db"
	"github.com/AlexanderTar/swarmrun/internal/events"
	"github.com/AlexanderTar/swarmrun/internal/ids"
)

// ErrSwarmUpdateDeclined is EnsureSwarmUpdateRequest's answer for a sha the user already sent back.
var ErrSwarmUpdateDeclined = errors.New("the user declined this Swarm update")

// CloseSwarmUpdateRequests withdraws the open swarm_update request: the checkout caught up with
// origin/main some other way, so there is nothing left to approve.
func (s *Store) CloseSwarmUpdateRequests(ctx context.Context) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT id FROM requests WHERE kind = ? AND state = 'open'`, string(KindSwarmUpdate))
		if err != nil {
			return err
		}
		var open []string
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return err
			}
			open = append(open, id)
		}
		if err := rows.Close(); err != nil {
			return err
		}
		for _, id := range open {
			if err := s.closeRequestTx(ctx, tx, id); err != nil {
				return err
			}
		}
		return nil
	})
}

// EnsureSwarmUpdateRequest keeps one open swarm_update request, with no item, for the Swarm
// build on origin/main at sha: it opens the request, or rewrites the open one for a newer sha.
// A sha the user already sent back gets ErrSwarmUpdateDeclined: a "no" holds until main moves on.
// The request's binding carries the sha the user is approving.
func (s *Store) EnsureSwarmUpdateRequest(ctx context.Context, sha, subject string) (string, error) {
	short := sha
	if len(short) > 7 {
		short = short[:7]
	}
	prompt := fmt.Sprintf("A newer Swarm is on origin/main: %s %s. Approve to build and install it. The daemon restarts for a few seconds; running agents keep going.", short, subject)
	binding, err := json.Marshal(map[string]string{"sha": sha, "subject": subject})
	if err != nil {
		return "", err
	}
	var id string
	err = s.tx(ctx, func(tx *sql.Tx) error {
		var declined int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM requests WHERE kind = ? AND state = 'changes_requested'
			AND json_extract(binding_json, '$.sha') = ?`, string(KindSwarmUpdate), sha).Scan(&declined); err != nil {
			return err
		}
		if declined > 0 {
			return ErrSwarmUpdateDeclined
		}
		err := tx.QueryRowContext(ctx, `SELECT id FROM requests WHERE kind = ? AND state = 'open' ORDER BY created_at LIMIT 1`, string(KindSwarmUpdate)).Scan(&id)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			id = ids.New("req")
			if _, err := tx.ExecContext(ctx, `INSERT INTO requests (id, kind, is_hitl, item_id, prompt, options_json, state, binding_json, created_at)
				VALUES (?, ?, 0, NULL, ?, '[]', 'open', ?, ?)`, id, string(KindSwarmUpdate), prompt, string(binding), db.Millis(s.Now())); err != nil {
				return err
			}
		case err != nil:
			return err
		default:
			if _, err := tx.ExecContext(ctx, `UPDATE requests SET prompt = ?, binding_json = ? WHERE id = ?`, prompt, string(binding), id); err != nil {
				return err
			}
		}
		w, err := s.RequestWireTx(ctx, tx, id)
		if err != nil {
			return err
		}
		_, err = s.Events.Append(ctx, tx, events.RequestOpened, w)
		return err
	})
	return id, err
}
