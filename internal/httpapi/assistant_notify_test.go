package httpapi

import (
	"fmt"
	"strings"
	"testing"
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
