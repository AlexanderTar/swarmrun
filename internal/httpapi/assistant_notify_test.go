package httpapi

import (
	"fmt"
	"strings"
	"testing"

	"github.com/AlexanderTar/swarmrun/internal/runtime"
)

type noticeRow struct {
	Title string `json:"title"`
	Body  string `json:"body"`
}

func noticesOf(t *testing.T, e *runtimeEnv) []noticeRow {
	t.Helper()
	code, body := e.api("GET", "/api/notifications", nil)
	if code != 200 {
		t.Fatalf("notifications = %d %s", code, body)
	}
	return decode[[]noticeRow](t, body)
}

func hasNotice(rows []noticeRow, title, body string) bool {
	for _, r := range rows {
		if r.Title == title && r.Body == body {
			return true
		}
	}
	return false
}

func TestRequestsResolvedByAnAssistantRaiseANotificationNamingIt(t *testing.T) {
	e, seed := assistantRequestEnv(t)
	_, tok := grantWith(t, e.env, "read", "write", "control", "approve")
	key := e.Seed.RootKey

	if out := callTool(t, e.env, tok, "swarm_requests", map[string]any{"op": "approve", "id": seed.ApprovalID,
		"section_sha256": seed.SectionHash, "comment": "Looks right, go ahead."}); out.IsError {
		t.Fatalf("approve = %+v", out)
	}
	if out := callTool(t, e.env, tok, "swarm_requests", map[string]any{"op": "request_changes", "id": seed.SecondApprovalID, "comment": "Reword the intro."}); out.IsError {
		t.Fatalf("request changes = %+v", out)
	}
	if out := callTool(t, e.env, tok, "swarm_requests", map[string]any{"op": "answer", "id": seed.QuestionID, "text": "Yes, keep it."}); out.IsError {
		t.Fatalf("answer = %+v", out)
	}
	got := noticesOf(t, e)
	for _, want := range []noticeRow{
		{"Approved by muse", fmt.Sprintf("%s: muse approved the section: “Looks right, go ahead.”", key)},
		{"Sent back by muse", fmt.Sprintf("%s: muse sent back the section: “Reword the intro.”", key)},
		{"Answered by muse", fmt.Sprintf("%s: muse answered: “Yes, keep it.”", key)},
	} {
		if !hasNotice(got, want.Title, want.Body) {
			t.Errorf("no notification %q / %q among %+v", want.Title, want.Body, got)
		}
	}
}

func TestRequestsResolvedOnTheBoardRaiseNoAssistantNotification(t *testing.T) {
	e, seed := assistantRequestEnv(t)
	if code, body := e.api("POST", "/api/requests/"+seed.QuestionID+"/answer", map[string]any{"text": "Yes."}); code != 200 {
		t.Fatalf("board answer = %d %s", code, body)
	}
	if code, body := e.api("POST", "/api/requests/"+seed.ApprovalID+"/approve", map[string]any{"section_sha256": seed.SectionHash, "comment": "ok"}); code != 200 {
		t.Fatalf("board approve = %d %s", code, body)
	}
	for _, n := range noticesOf(t, e) {
		if strings.Contains(n.Title, " by ") {
			t.Errorf("a board action raised %q / %q", n.Title, n.Body)
		}
	}
}

// Approving the repositories raises "Approved by" with the user's quoted words, so an assistant has
// to bring those words, as approve does; without them nothing is confirmed and no notice goes out.
func TestAssistantConfirmingReposNeedsTheUsersWordsAndQuotesThem(t *testing.T) {
	withOwnIPs(t, "192.168.1.20")
	e, seed := newConfirmServerWith(t, behindTheTunnel)
	_, tok := grantWith(t, e.env, "read", "control")
	args := map[string]any{"op": "confirm_repos", "id": seed.RequestID, "repos": []string{seed.RepoA}, "repos_version": 0}

	if out := callTool(t, e.env, tok, "swarm_requests", args); !out.IsError {
		t.Fatalf("confirm_repos without the user's words = %+v, want an error", out)
	}
	if rows := noticesOf(t, e); len(rows) != 0 {
		t.Fatalf("a refused confirm raised %+v", rows)
	}

	args["comment"] = "The user said: web only."
	if out := callTool(t, e.env, tok, "swarm_requests", args); out.IsError {
		t.Fatalf("confirm_repos with the user's words = %+v", out)
	}
	want := fmt.Sprintf("%s: muse approved the repositories: “The user said: web only.”", itemKeyOf(t, e, seed.RequestID))
	if got := noticesOf(t, e); !hasNotice(got, "Approved by muse", want) {
		t.Errorf("no notification %q among %+v", want, got)
	}
}

// Closing a spike raises "Closed by" naming the assistant.
func TestAssistantClosingASpikeRaisesAClosedByNotification(t *testing.T) {
	withOwnIPs(t, "192.168.1.20")
	e, _ := newRuntimeServerWith(t, behindTheTunnel)
	_, a, _, err := e.RT.StartSpike(bg, runtime.SpikeInput{Name: "Nothing", Intent: "feature", Kind: runtime.Fake, Model: "fake-1"})
	if err != nil {
		t.Fatal(err)
	}
	ses, err := e.RT.LatestSession(bg, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, in := range []runtime.CheckpointInput{{Kind: runtime.Accepted, Summary: "starting"},
		{Kind: runtime.CompletedCkp, Summary: "nothing to build", Resolution: "no_change"}} {
		if _, err := e.RT.WriteCheckpoint(bg, ses.ID, in); err != nil {
			t.Fatal(err)
		}
	}
	var reqID string
	if err := e.s.DB.QueryRowContext(bg, `SELECT id FROM requests WHERE kind = 'close_spike' AND state = 'open'`).Scan(&reqID); err != nil {
		t.Fatal(err)
	}
	_, tok := grantWith(t, e.env, "read", "approve")
	if out := callTool(t, e.env, tok, "swarm_requests", map[string]any{"op": "close_spike", "id": reqID}); out.IsError {
		t.Fatalf("close_spike = %+v", out)
	}
	want := fmt.Sprintf("%s: muse closed the spike.", itemKeyOf(t, e, reqID))
	if got := noticesOf(t, e); !hasNotice(got, "Closed by muse", want) {
		t.Errorf("no notification %q among %+v", want, got)
	}
}

// itemKeyOf is the key of the item a request belongs to.
func itemKeyOf(t *testing.T, e *runtimeEnv, requestID string) string {
	t.Helper()
	var key string
	if err := e.s.DB.QueryRowContext(bg, `SELECT i.key FROM requests r JOIN items i ON i.id = r.item_id WHERE r.id = ?`, requestID).Scan(&key); err != nil {
		t.Fatal(err)
	}
	return key
}
