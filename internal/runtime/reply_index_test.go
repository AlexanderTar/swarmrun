package runtime

import (
	"context"
	"strings"
	"testing"
)

// The reply lookups run every reconcile tick over every old acked question, so
// they must search messages by index. Scanned, they cost questions x messages
// and held the daemon at about one core (BUG-195).
func TestReplyLookupsUseAnIndex(t *testing.T) {
	t.Parallel()
	s, _, _ := newStore(t)
	for name, query := range map[string]string{
		"unanswered questions": unansweredQuestionsSQL,
		"capacity candidates":  capacityCandidatesSQL,
		"budget candidates":    budgetCandidatesSQL,
	} {
		rows, err := s.DB.QueryContext(context.Background(), "EXPLAIN QUERY PLAN "+query,
			make([]any, strings.Count(query, "?"))...)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		for rows.Next() {
			var id, parent, unused int
			var detail string
			if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
				t.Fatal(err)
			}
			// `a` is the reply row looked up once per question.
			if detail == "SCAN a" || strings.HasPrefix(detail, "SCAN a ") {
				t.Errorf("%s scans every message per question: %s", name, detail)
			}
		}
		rows.Close()
	}
}
