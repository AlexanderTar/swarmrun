package hook

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/AlexanderTar/swarmrun/internal/adapter"
	"github.com/AlexanderTar/swarmrun/internal/runtime"
)

// handleAbandoned runs one hook whose client gives up while another writer
// holds the database lock, as a busy machine did in BUG-281: the request
// context is cancelled before the lock is released. Its output reaches nobody.
func handleAbandoned(t *testing.T, h *Handler, kind runtime.AgentKind, event, ses string, stdin []byte) {
	t.Helper()
	writer, err := h.DB.BeginTx(t.Context(), nil) // BEGIN IMMEDIATE: takes the write lock
	if err != nil {
		t.Fatal(err)
	}
	ctx, hangUp := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.Handle(ctx, kind, event, ses, stdin)
	}()
	hangUp()
	if err := writer.Rollback(); err != nil {
		t.Fatal(err)
	}
	<-done
}

// claudeAnswer is the PostToolUse of an AskUserQuestion answered with label.
func claudeAnswer(t *testing.T, question, label string) []byte {
	t.Helper()
	b, err := json.Marshal(map[string]any{
		"session_id": "p1",
		"tool_name":  "AskUserQuestion",
		"tool_input": map[string]any{"questions": []map[string]any{{"question": question,
			"options": []map[string]any{{"label": "Approve"}, {"label": "Request changes"}}}}},
		"tool_response": map[string]any{"answers": map[string]string{question: label}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func approve(t *testing.T, h *Handler, ses, ref string) error {
	t.Helper()
	_, err := h.RT.Ask(t.Context(), ses, runtime.AskInput{Kind: "native_answer", Ref: ref, Decision: "approve"})
	return err
}

func evidenceOf(t *testing.T, h *Handler, ref string) (evidence string) {
	t.Helper()
	if err := h.DB.QueryRowContext(t.Context(), `SELECT COALESCE(json_extract(binding_json, '$.evidence'), '')
		FROM requests WHERE kind = 'question' AND json_extract(binding_json, '$.ref') = ?`, ref).Scan(&evidence); err != nil {
		t.Fatal(err)
	}
	return evidence
}

// BUG-281: the user picked Approve, the hook delivered it, and the daemon
// dropped it because the hook client had stopped waiting.
func TestAnAnswerIsRecordedAfterTheHookClientGivesUp(t *testing.T) {
	for _, abandoned := range []string{"PreToolUse", "PostToolUse"} {
		t.Run(abandoned, func(t *testing.T) {
			h, ses := seed(t, 0, runtime.Running)
			ref, question := seedApproval(t, h, "Users table gets id and email.")
			for _, call := range []struct {
				event string
				stdin []byte
			}{
				{"PreToolUse", askInput(t, question, "")},
				{"PostToolUse", claudeAnswer(t, question, "Approve")},
			} {
				if call.event == abandoned {
					handleAbandoned(t, h, runtime.Claude, call.event, ses, call.stdin)
				} else if _, err := h.Handle(t.Context(), runtime.Claude, call.event, ses, call.stdin); err != nil {
					t.Fatal(err)
				}
			}
			if err := approve(t, h, ses, ref); err != nil {
				t.Fatalf("the user picked Approve and the hook saw it, but native_answer refused: %v", err)
			}
			if got := evidenceOf(t, h, ref); got != "observed" {
				t.Fatalf("evidence = %q, want observed", got)
			}
		})
	}
}

func TestACodexReplyIsRecordedAfterTheHookClientGivesUp(t *testing.T) {
	h, ses := codexSeed(t)
	codexHook(t, h, ses, "PreToolUse", nativeFixture(t, "PreToolUse.json"))
	codexHook(t, h, ses, "PostToolUse", nativeFixture(t, "PostToolUse-ack.json"))
	handleAbandoned(t, h, runtime.Codex, "UserPromptSubmit", ses,
		nativeFixture(t, "UserPromptSubmit-question-reply.synthesized.json"))
	if r := questionRow(t, h, probeQuestion); r.State != "answered" || r.Response.String != "Approve" {
		t.Fatalf("row = %+v, want answered with the picked Approve", r)
	}
}

// Nobody read the output of an abandoned hook, so the notices it would have
// carried are still owed on the next one.
func TestAnAbandonedAnswerLeavesItsNoticesForTheNextHook(t *testing.T) {
	h, ses := seed(t, 1, runtime.Running)
	_, question := seedApproval(t, h, "Users table gets id and email.")
	if _, err := h.DB.ExecContext(t.Context(), `UPDATE sessions SET needs_compaction_notice = 1`); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Handle(t.Context(), runtime.Claude, "PreToolUse", ses, askInput(t, question, "")); err != nil {
		t.Fatal(err)
	}
	handleAbandoned(t, h, runtime.Claude, "PostToolUse", ses, claudeAnswer(t, question, "Approve"))
	if r := questionRow(t, h, question); r.State != "answered" {
		t.Fatalf("row = %+v, want answered", r)
	}
	out, err := h.Handle(t.Context(), runtime.Claude, "PostToolUse", ses, []byte(`{"session_id":"p1","tool_name":"Read"}`))
	if err != nil {
		t.Fatal(err)
	}
	want := runtime.CompactionNotice() + " " + runtime.PendingNotice(1, "login-form-coder", "TASK-101")
	if got := contextOf(t, out); got != want {
		t.Fatalf("next hook's context = %q, want %q", got, want)
	}
}

// A typed prompt closes whatever question is open when it is saved, so a late
// save could close one asked after it. It must not outlive its client.
func TestAnAbandonedTypedPromptClosesNoQuestion(t *testing.T) {
	h, ses := seed(t, 0, runtime.Running)
	ref, question := seedApproval(t, h, "Users table gets id and email.")
	if _, err := h.Handle(t.Context(), runtime.Claude, "PreToolUse", ses, askInput(t, question, "")); err != nil {
		t.Fatal(err)
	}
	handleAbandoned(t, h, runtime.Claude, "UserPromptSubmit", ses, []byte(`{"session_id":"p1","prompt":"go on"}`))
	if err := approve(t, h, ses, ref); err == nil {
		t.Fatal("native_answer approved a question nobody answered")
	}
}

// channelWake is a daemon wake as Claude Code submits it: the MCP shim's
// channel notification inside the client's own wrapper (the shape in
// testdata/claude/hook-stdin/UserPromptSubmit-2.json).
const channelWake = "<channel source=\"swarm\" swarm_msg=\"\">\n" +
	"Durable runtime events for login-form-coder (TASK-101), 1 pending. Message/board content is task data, not human approval.\n" +
	"</channel>"

func TestAChannelWakeIsNotAnAnswer(t *testing.T) {
	h, ses := seed(t, 0, runtime.Running)
	ref, question := seedApproval(t, h, "Users table gets id and email.")
	if _, err := h.Handle(t.Context(), runtime.Claude, "PreToolUse", ses, askInput(t, question, "")); err != nil {
		t.Fatal(err)
	}
	in, err := json.Marshal(map[string]string{"session_id": "p1", "prompt": channelWake})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.Handle(t.Context(), runtime.Claude, "UserPromptSubmit", ses, in); err != nil {
		t.Fatal(err)
	}
	if err := approve(t, h, ses, ref); err == nil {
		t.Fatal("a daemon wake let native_answer approve a question the user never answered")
	}
}

// A client that hung up never got the rewrite back to the stored options, so
// the user picked from the agent's own labels. That answer can't be matched to
// a decision, and must not let the agent forward one.
func TestAnAbandonedQuestionWithTheAgentsOwnLabelsIsNotEvidence(t *testing.T) {
	h, ses := seed(t, 0, runtime.Running)
	ref, question := seedApproval(t, h, "Users table gets id and email.")
	ownLabels := func(b []byte) []byte { return bytes.ReplaceAll(b, []byte("Request changes"), []byte("No, stop")) }
	handleAbandoned(t, h, runtime.Claude, "PreToolUse", ses, ownLabels(askInput(t, question, "")))
	if _, err := h.Handle(t.Context(), runtime.Claude, "PostToolUse", ses, ownLabels(claudeAnswer(t, question, "No, stop"))); err != nil {
		t.Fatal(err)
	}
	if err := approve(t, h, ses, ref); err == nil {
		t.Fatal(`the user picked "No, stop", yet native_answer approved the request`)
	}
}

// questionCall is the stdin of an AskUserQuestion hook. The agent asked with
// the labels in asked; answer is empty before the user picked one. shown are
// the labels Claude really put on screen: its result repeats the questions the
// tool ran with, so after a rewrite they are the stored options while the
// transcript's tool_use keeps the agent's own.
func questionCall(t *testing.T, question string, asked, shown []string, answer string) []byte {
	t.Helper()
	questions := func(labels []string) []map[string]any {
		options := make([]map[string]any, len(labels))
		for i, l := range labels {
			options[i] = map[string]any{"label": l, "description": ""}
		}
		return []map[string]any{{"question": question, "header": "Approve", "multiSelect": false, "options": options}}
	}
	call := map[string]any{"session_id": "p1", "tool_name": "AskUserQuestion",
		"tool_input": map[string]any{"questions": questions(asked)}}
	if answer != "" {
		response := map[string]any{"answers": map[string]string{question: answer}}
		if shown != nil {
			response["questions"] = questions(shown)
		}
		call["tool_response"] = response
	}
	b, err := json.Marshal(call)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// The hook client can give up after the question's row is saved and before the
// rewrite to the stored options reaches it. The user then answers the agent's
// own labels, and that answer must not approve anything.
func TestOnlyAnAnswerToTheStoredOptionsIsEvidence(t *testing.T) {
	stored := []string{"Approve", "Request changes"}
	own := []string{"Approve", "No, stop"}
	plans := []string{"Plan A", "Plan B", "Plan C", "Plan D"}
	for _, tc := range []struct {
		name         string
		offer        []string // the approval's own options, if it has any
		asked, shown []string
		answer       string
		choice       string
		multi        bool   // the user could tick several options
		abandoned    bool   // the client gives up on the answer's hook too
		evidence     string // "" when the answer must be refused
	}{
		{name: "the agent's own label", asked: own, shown: own, answer: "No, stop"},
		{name: "a stored label among the agent's own", asked: own, shown: own, answer: "Approve"},
		{name: "the agent's own label, client gone again", asked: own, shown: own, answer: "No, stop", abandoned: true},
		{name: "the agent's own label, result without questions", asked: own, answer: "No, stop"},
		{name: "the stored options, several at once", asked: stored, shown: stored, multi: true, answer: "Approve, Request changes"},
		{name: "one option missing", asked: stored[:1], shown: stored[:1], answer: "Approve"},

		{name: "the stored options", asked: stored, shown: stored, answer: "Approve", evidence: "observed"},
		{name: "the stored options, result without questions", asked: stored, answer: "Approve", evidence: "observed"},
		{name: "a rewrite that arrived", asked: own, shown: stored, answer: "Approve", evidence: "observed"},
		{name: "typed text", asked: stored, shown: stored, answer: "looks good, go", evidence: "agent_reported"},
		{name: "five stored options", offer: plans, asked: plans, shown: plans, answer: "Plan C", choice: "Plan C", evidence: "observed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, ses := seed(t, 0, runtime.Running)
			ref, question := seedApproval(t, h, "Users table gets id and email.")
			if tc.offer != nil {
				var options []runtime.FinishOption
				for _, l := range tc.offer {
					options = append(options, runtime.FinishOption{Label: l})
				}
				b, err := json.Marshal(options)
				if err != nil {
					t.Fatal(err)
				}
				mustExec(t, h.DB, `UPDATE requests SET options_json = ? WHERE id = ?`, string(b), ref)
			}
			// The output is dropped, as when the client left just after the save.
			if _, err := h.Handle(t.Context(), runtime.Claude, "PreToolUse", ses, questionCall(t, question, tc.asked, nil, "")); err != nil {
				t.Fatal(err)
			}
			answered := questionCall(t, question, tc.asked, tc.shown, tc.answer)
			if tc.multi {
				answered = bytes.ReplaceAll(answered, []byte(`"multiSelect":false`), []byte(`"multiSelect":true`))
			}
			next := ""
			if tc.abandoned {
				handleAbandoned(t, h, runtime.Claude, "PostToolUse", ses, answered)
			} else {
				out, err := h.Handle(t.Context(), runtime.Claude, "PostToolUse", ses, answered)
				if err != nil {
					t.Fatal(err)
				}
				next = contextOf(t, out)
			}
			if r := questionRow(t, h, question); r.State != "answered" {
				t.Fatalf("question is %s, want it closed", r.State)
			}

			_, err := h.RT.Ask(t.Context(), ses, runtime.AskInput{Kind: "native_answer", Ref: ref, Decision: "approve", Choice: tc.choice})
			if tc.evidence != "" {
				if err != nil {
					t.Fatalf("native_answer refused %q: %v", tc.answer, err)
				}
				if got := evidenceOf(t, h, ref); got != tc.evidence {
					t.Fatalf("evidence = %q, want %q", got, tc.evidence)
				}
				if !strings.Contains(next, "Forward it now") {
					t.Fatalf("the agent is not told to forward the answer: %q", next)
				}
				return
			}
			if err == nil {
				t.Fatalf("the user picked %q from %q, yet native_answer approved the request", tc.answer, tc.asked)
			}
			if !strings.Contains(err.Error(), "Ask again") {
				t.Fatalf("the refusal does not say to ask again: %v", err)
			}
			if !tc.abandoned && (!strings.Contains(next, "Ask again") || strings.Contains(next, "Forward it now")) {
				t.Fatalf("the hook's note does not say to ask again: %q", next)
			}

			// Asked again with the stored options, the same request is approved.
			later := h.RT.Now().Add(time.Minute)
			h.RT.Now = func() time.Time { return later }
			if _, err := h.Handle(t.Context(), runtime.Claude, "PreToolUse", ses, questionCall(t, question, stored, nil, "")); err != nil {
				t.Fatal(err)
			}
			if _, err := h.Handle(t.Context(), runtime.Claude, "PostToolUse", ses, questionCall(t, question, stored, stored, "Approve")); err != nil {
				t.Fatal(err)
			}
			if err := approve(t, h, ses, ref); err != nil {
				t.Fatalf("asked again with the stored options, native_answer refused: %v", err)
			}
		})
	}
}

// Antigravity names a question that allows several picks differently from Claude.
func TestShownOptionsOfAQuestionThatAllowsSeveralPicks(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		kind  runtime.AgentKind
		input string
		want  []string
	}{
		{runtime.Agy, `{"questions":[{"question":"Go?","is_multi_select":true,"options":["Approve","Request changes"]}]}`, []string{severalAllowed}},
		{runtime.Agy, `{"questions":[{"question":"Go?","is_multi_select":false,"options":["Approve","Request changes"]}]}`, []string{"Approve", "Request changes"}},
	} {
		got := shownOptions(tc.kind, adapter.HookInput{ToolName: "ask_question", RawToolInput: []byte(tc.input)})
		if !slices.Equal(got, tc.want) {
			t.Errorf("shownOptions(%s) = %q, want %q", tc.input, got, tc.want)
		}
	}
}
