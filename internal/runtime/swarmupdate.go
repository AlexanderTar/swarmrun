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

// EnsureSwarmUpdateRequest keeps one open swarm_update request, with no item, for the Swarm
// build on origin/main at sha: it opens the request, or rewrites the open one for a newer sha.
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
