package items

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"slices"
	"strings"
)

// CompactFilter selects rows for a paged compact listing. With no Status, only
// open top-level items come back (not done, not cancelled, no parent); a Status
// or a Root drops those defaults. Q is the board's key/title substring.
type CompactFilter struct {
	Status Status
	Type   Type
	Root   string // key of a top-level item: its whole tree, itself included
	Q      string
	Cursor string
	Limit  int // 0 means CompactDefaultLimit; above CompactMaxLimit is clamped
}

const (
	CompactDefaultLimit = 50
	CompactMaxLimit     = 200
)

// CompactRow is one item without its text: enough to pick what to open.
type CompactRow struct {
	Key          string
	Type         Type
	Title        string
	Status       Status
	Priority     int
	UpdatedAt    int64 // ms since the epoch
	OpenRequests int
}

// CompactPage is one page, newest update first. NextCursor is "" on the last page.
type CompactPage struct {
	Rows       []CompactRow
	NextCursor string
}

type compactCursor struct {
	U  int64  `json:"u"`
	ID string `json:"id"`
}

// ListCompact pages items by updated_at descending, id ascending. The limit is
// applied in SQL, so a 10 MB board never loads past the page.
func (s *Store) ListCompact(ctx context.Context, f CompactFilter) (CompactPage, error) {
	if f.Type != "" && !slices.Contains([]Type{Epic, Story, Task, Bug, Spike, Chore}, f.Type) {
		return CompactPage{}, errf(CodeBadRequest, "Unknown item type %q.", f.Type)
	}
	if f.Status != "" && !slices.Contains(allStatuses, f.Status) {
		return CompactPage{}, errf(CodeBadRequest, "Unknown status %q.", f.Status)
	}
	limit := min(f.Limit, CompactMaxLimit)
	if limit < 0 {
		return CompactPage{}, errf(CodeBadRequest, "limit must be a positive number.")
	}
	if limit == 0 {
		limit = CompactDefaultLimit
	}
	where := []string{"i.archived_at IS NULL"}
	var args []any
	if f.Type != "" {
		where, args = append(where, "i.type = ?"), append(args, f.Type)
	}
	switch {
	case f.Status != "":
		where, args = append(where, "i.status = ?"), append(args, f.Status)
	case f.Root == "":
		where = append(where, "i.status NOT IN ('done', 'cancelled')")
	}
	if f.Root != "" {
		where, args = append(where, "r.key = ?"), append(args, f.Root)
	} else {
		where = append(where, "i.parent_id IS NULL")
	}
	where = append(where, boardPreds("i", BoardFilter{Q: f.Q}, &args)...)
	if f.Cursor != "" {
		raw, err := base64.RawURLEncoding.DecodeString(f.Cursor)
		var c compactCursor
		if err != nil || json.Unmarshal(raw, &c) != nil || c.ID == "" {
			return CompactPage{}, errf(CodeBadRequest, "cursor is invalid.")
		}
		where = append(where, "(i.updated_at < ? OR (i.updated_at = ? AND i.id > ?))")
		args = append(args, c.U, c.U, c.ID)
	}
	args = append(args, limit+1) // one extra row says whether another page follows
	rows, err := s.DB.QueryContext(ctx, `SELECT i.id, i.key, i.type, i.title, i.status, i.priority, i.updated_at,
		(SELECT COUNT(*) FROM requests q WHERE q.item_id = i.id AND q.state = 'open')
		FROM items i JOIN items r ON r.id = i.root_id
		WHERE `+strings.Join(where, " AND ")+` ORDER BY i.updated_at DESC, i.id ASC LIMIT ?`, args...)
	if err != nil {
		return CompactPage{}, err
	}
	defer rows.Close()
	var page CompactPage
	var lastID string
	for rows.Next() {
		var r CompactRow
		var id string
		if err := rows.Scan(&id, &r.Key, &r.Type, &r.Title, &r.Status, &r.Priority, &r.UpdatedAt, &r.OpenRequests); err != nil {
			return CompactPage{}, err
		}
		if len(page.Rows) == limit {
			raw, _ := json.Marshal(compactCursor{U: page.Rows[limit-1].UpdatedAt, ID: lastID})
			page.NextCursor = base64.RawURLEncoding.EncodeToString(raw)
			break
		}
		page.Rows, lastID = append(page.Rows, r), id
	}
	if err := rows.Err(); err != nil {
		return CompactPage{}, err
	}
	if page.Rows == nil {
		page.Rows = []CompactRow{}
	}
	return page, nil
}
