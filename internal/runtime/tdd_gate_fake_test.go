package runtime

// Business-rule tests of the tdd gate on an in-memory fake of tddRepo (see
// docs/test-doubles.md). They assert results only: the refusal text, or
// acceptance. The DB-backed TDDGate tests in checkpoint_test.go and
// proof_gate_test.go are the contract that storeTDDRepo matches this fake.

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/AlexanderTar/swarmrun/internal/items"
	"github.com/AlexanderTar/swarmrun/internal/workflow"
)

var _ tddRepo = (*fakeTDDRepo)(nil)

// fakeTDDRepo keeps what the gate reads in plain slices. FixRoundFindings
// applies the rule the SQL does: the reviewers of the latest round before the
// current one, on the review step asked for.
type fakeTDDRepo struct {
	recorded []fakeRecorded // checkpoints the coder agent already wrote
	carried  []Verify       // evidence of earlier succeeded workflows
	spec     workflow.Spec
	reviews  []fakeReview
	// withdrawn is the reviews that stood when the run began and were
	// changed since; reviews holds what they say now.
	withdrawn []fakeReview
	stepStart time.Time // the agent's first run of the step; zero: the current run
}

type fakeRecorded struct {
	agentID string
	at      time.Time
	v       []Verify
}

type fakeReview struct {
	step     string
	round    int
	role     string // reviewer or ui_reviewer
	verdict  workflow.Verdict
	findings []workflow.Finding
}

func (f *fakeTDDRepo) PriorVerify(_ context.Context, agentID string, since time.Time) ([]Verify, error) {
	var out []Verify
	for _, r := range f.recorded {
		if r.agentID == agentID && !r.at.Before(since) {
			out = append(out, r.v...)
		}
	}
	return out, nil
}

func (f *fakeTDDRepo) CarriedEvidence(context.Context, string, string) ([]Verify, error) {
	return f.carried, nil
}

func (f *fakeTDDRepo) RunSpec(context.Context, items.Item, workflowRun) (workflow.Spec, error) {
	return f.spec, nil
}

func (f *fakeTDDRepo) StepStart(_ context.Context, run workflowRun, _ string) (time.Time, error) {
	if f.stepStart.IsZero() {
		return run.CreatedAt, nil
	}
	return f.stepStart, nil
}

func (f *fakeTDDRepo) FixRoundFindings(_ context.Context, run workflowRun, reviewStepID string) (reviewRound, error) {
	latest := 0
	for _, r := range f.reviews {
		if r.step == reviewStepID && r.round < run.Round {
			latest = max(latest, r.round)
		}
	}
	inRound := func(r fakeReview) bool { return r.step == reviewStepID && r.round == latest && latest > 0 }
	blocks := func(r fakeReview) bool {
		return inRound(r) && (r.verdict == workflow.VerdictChangesRequested || r.verdict == workflow.VerdictBlocked)
	}
	out := reviewRound{
		Blocking:  slices.ContainsFunc(f.reviews, blocks),
		Withdrawn: slices.ContainsFunc(f.withdrawn, blocks),
	}
	for _, r := range f.reviews {
		if inRound(r) {
			out.Findings = append(out.Findings, r.findings...)
		}
	}
	return out, nil
}

// CarryFromEarlier: no earlier agent's commits to inspect, so nothing is carried.
func (f *fakeTDDRepo) CarryFromEarlier(_ context.Context, _ workflowRun, _ Agent, _ CheckpointInput, _ []Verify, left []int, _ func(int) string) ([]int, error) {
	return left, nil
}

var (
	gateT0          = time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	buildThenReview = workflow.Spec{Steps: []workflow.Step{
		{ID: "build", Run: "coder", Gates: []workflow.Gate{workflow.GateTDD}},
		{ID: "review", Review: []string{"reviewer", "ui_reviewer"}, Of: "build", Loop: &workflow.Loop{Fix: "build"}},
	}}
)

func gRed(unit int) Verify {
	return Verify{Cmd: "go test ./x", Phase: "red", OK: false, Note: "got 1, want 2", Unit: unit}
}
func gGreen(unit int) Verify { return Verify{Cmd: "go test ./x", Phase: "green", OK: true, Unit: unit} }
func gRender(unit int) Verify {
	return Verify{Cmd: "web screenshot", Phase: "render", OK: true, Note: "shots/a.png", Unit: unit}
}

func gUnits(n int) []items.Unit {
	us := make([]items.Unit, n)
	for i := range us {
		us[i] = items.Unit{Title: "unit", Steps: []string{"do it"}}
	}
	return us
}

func missingUnits(list string) string {
	return `TDD evidence missing for unit(s) ` + list + `: record red then green with "unit": <n>.`
}

func TestTDDGateRules(t *testing.T) {
	t.Parallel()
	major := func(unit int) workflow.Finding {
		return workflow.Finding{Severity: "major", File: "a.go", Summary: "fix it", Unit: unit}
	}
	mixedUnits := []items.Unit{{Title: "logic", Steps: []string{"t"}},
		{Title: "layout", Steps: []string{"r"}, Proof: items.ProofRender, ProofReason: "pure layout"},
		{Title: "docs", Steps: []string{"e"}, Proof: items.ProofCheck, ProofReason: "docs only"}}
	cases := []struct {
		name    string
		item    items.Item
		round   int
		spec    *workflow.Spec // default buildThenReview
		prior   []Verify       // recorded earlier in this round
		stale   []Verify       // recorded before this round began
		carried []Verify
		reviews []fakeReview
		// withdrawn is what reviews said when this round began, if it changed.
		withdrawn []fakeReview
		laterRun  bool     // stale was recorded in this agent's earlier round of the step
		ev        []Verify // this checkpoint
		want      string   // "" = accepted
	}{
		{name: "green only", ev: []Verify{gGreen(0)}, want: tddMissingCopy},
		{name: "red then green in one checkpoint", ev: []Verify{gRed(0), gGreen(0)}},
		{name: "red recorded earlier, green now", prior: []Verify{gRed(0)}, ev: []Verify{gGreen(0)}},
		{name: "green before red", ev: []Verify{gGreen(0), gRed(0)}, want: tddMissingCopy},
		{name: "red without a note", ev: []Verify{{Cmd: "go test ./x", Phase: "red"}, gGreen(0)},
			want: `TDD evidence is incomplete: add the test command as "cmd", and on the failing run a "note" quoting the failure message.`},
		{name: "tagged pairs on a task without units count", ev: []Verify{gRed(1), gRed(2), gGreen(1), gGreen(2)}},
		{name: "a tagged green needs a red of its own tag on a task without units", ev: []Verify{gRed(1), gGreen(2)}, want: tddMissingCopy},
		{name: "exempt task needs nothing", item: items.Item{TddExempt: "docs"}},
		{name: "check task needs nothing", item: items.Item{Proof: items.ProofCheck}},
		{name: "render task needs a render entry", item: items.Item{Proof: items.ProofRender},
			want: `Render evidence missing: record {phase: "render", ok: true, note: "<path of the screenshot or output>"}.`},
		{name: "render task with a render entry", item: items.Item{Proof: items.ProofRender}, ev: []Verify{gRender(0)}},

		{name: "unit 2 still missing", item: items.Item{Units: gUnits(2)}, prior: []Verify{gRed(1), gGreen(1)}, want: missingUnits("2")},
		{name: "both units covered across checkpoints", item: items.Item{Units: gUnits(2)}, prior: []Verify{gRed(1), gGreen(1)}, ev: []Verify{gRed(2), gGreen(2)}},
		{name: "unit evidence is not interchangeable", item: items.Item{Units: gUnits(2)}, ev: []Verify{gRed(1), gGreen(1), gRed(1), gGreen(1)}, want: missingUnits("2")},
		{name: "mixed proofs: test pair, render entry, nothing for the check unit", item: items.Item{Units: mixedUnits}, ev: []Verify{gRed(1), gGreen(1), gRender(2)}},
		{name: "mixed proofs: render unit without a render entry", item: items.Item{Units: mixedUnits}, ev: []Verify{gRed(1), gGreen(1)},
			want: `Render evidence missing for unit(s) 2: record {phase: "render", ok: true, unit: <n>, note: "<path of the screenshot or output>"}.`},
		{name: "mixed proofs: the test unit still needs its pair", item: items.Item{Units: mixedUnits}, ev: []Verify{gRender(2)}, want: missingUnits("1")},
		{name: "evidence from before this round is ignored", stale: []Verify{gRed(0), gGreen(0)}, want: tddMissingCopy},
		{name: "units proven in an earlier succeeded workflow are carried", item: items.Item{Units: gUnits(2)},
			carried: []Verify{gRed(1), gGreen(1)}, ev: []Verify{gRed(2), gGreen(2)}},
		{name: "every unit carried needs nothing", item: items.Item{Units: gUnits(2)}, carried: []Verify{gRed(1), gGreen(1), gRed(2), gGreen(2)}},

		{name: "fix round needs only the named unit", item: items.Item{Units: gUnits(3)}, round: 2,
			reviews: []fakeReview{{"review", 1, "reviewer", workflow.VerdictChangesRequested, []workflow.Finding{major(2)}}},
			ev:      []Verify{gRed(2), gGreen(2)}},
		{name: "fix round without the named unit's pair", item: items.Item{Units: gUnits(3)}, round: 2,
			reviews: []fakeReview{{"review", 1, "reviewer", workflow.VerdictChangesRequested, []workflow.Finding{major(2)}}},
			ev:      []Verify{gRed(1), gGreen(1)}, want: missingUnits("2")},
		{name: "package-wide finding needs one pair anywhere", round: 2,
			reviews: []fakeReview{{"review", 1, "reviewer", workflow.VerdictChangesRequested, []workflow.Finding{major(0)}}},
			want:    tddMissingCopy},
		{name: "package-wide finding satisfied by a pair", round: 2,
			reviews: []fakeReview{{"review", 1, "reviewer", workflow.VerdictChangesRequested, []workflow.Finding{major(0)}}},
			ev:      []Verify{gRed(0), gGreen(0)}},
		{name: "blocked with no findings still needs a pair", round: 2,
			reviews: []fakeReview{{"review", 1, "reviewer", workflow.VerdictBlocked, nil}}, want: tddMissingCopy},
		{name: "unit-tagged finding on a task without units is package-wide", round: 2,
			reviews: []fakeReview{{"review", 1, "reviewer", workflow.VerdictChangesRequested, []workflow.Finding{major(2)}}},
			want:    tddMissingCopy},
		{name: "a finding on a unit the item doesn't have is package-wide", item: items.Item{Units: gUnits(2)}, round: 2,
			reviews: []fakeReview{{"review", 1, "reviewer", workflow.VerdictChangesRequested, []workflow.Finding{major(4)}}},
			ev:      []Verify{gRed(1), gGreen(1)}},
		{name: "a finding on a unit the item doesn't have still needs a pair", item: items.Item{Units: gUnits(2)}, round: 2,
			reviews: []fakeReview{{"review", 1, "reviewer", workflow.VerdictChangesRequested, []workflow.Finding{major(4)}}},
			want:    tddMissingCopy},
		{name: "a missing unit next to a real one leaves the real one required", item: items.Item{Units: gUnits(2)}, round: 2,
			reviews: []fakeReview{{"review", 1, "reviewer", workflow.VerdictChangesRequested, []workflow.Finding{major(-1), major(2)}}},
			ev:      []Verify{gRed(1), gGreen(1)}, want: missingUnits("2")},
		{name: "only minor and nit findings need no pair", item: items.Item{Units: gUnits(2)}, round: 2,
			reviews: []fakeReview{{"review", 1, "reviewer", workflow.VerdictChangesRequested, []workflow.Finding{
				{Severity: "minor", Summary: "m", Unit: 1}, {Severity: "nit", Summary: "n", Unit: 2}}}}},
		{name: "a pass-only review round is not a fix round", item: items.Item{Units: gUnits(2)}, round: 2,
			reviews: []fakeReview{{"review", 1, "reviewer", workflow.VerdictPass, []workflow.Finding{{Severity: "minor", Summary: "nit", Unit: 1}}}},
			prior:   []Verify{gRed(1), gGreen(1)}, want: missingUnits("2")},
		{name: "a verdict lowered to pass after the round began asks for nothing", item: items.Item{Units: gUnits(3)}, round: 2,
			withdrawn: []fakeReview{{"review", 1, "reviewer", workflow.VerdictChangesRequested, []workflow.Finding{major(2)}}},
			reviews:   []fakeReview{{"review", 1, "reviewer", workflow.VerdictPass, []workflow.Finding{{Severity: "minor", Summary: "m", Unit: 2}}}}},
		{name: "a verdict withdrawn with no findings left asks for nothing", item: items.Item{Units: gUnits(3)}, round: 2,
			withdrawn: []fakeReview{{"review", 1, "reviewer", workflow.VerdictBlocked, nil}},
			reviews:   []fakeReview{{"review", 1, "reviewer", workflow.VerdictPass, nil}}},
		{name: "one reviewer's withdrawal keeps the other's finding", item: items.Item{Units: gUnits(3)}, round: 2,
			withdrawn: []fakeReview{{"review", 1, "ui_reviewer", workflow.VerdictChangesRequested, []workflow.Finding{major(2)}}},
			reviews: []fakeReview{
				{"review", 1, "reviewer", workflow.VerdictChangesRequested, []workflow.Finding{major(3)}},
				{"review", 1, "ui_reviewer", workflow.VerdictPass, nil}},
			want: missingUnits("3")},
		{name: "a later round that needs every unit keeps this agent's earlier evidence", item: items.Item{Units: gUnits(3)}, round: 2, laterRun: true,
			stale: []Verify{gRed(1), gGreen(1)}, ev: []Verify{gRed(2), gGreen(2)}, want: missingUnits("3")},
		{name: "a fix round needs a new pair for a unit proven in an earlier round", item: items.Item{Units: gUnits(2)}, round: 2, laterRun: true,
			stale:   []Verify{gRed(1), gGreen(1), gRed(2), gGreen(2)},
			reviews: []fakeReview{{"review", 1, "reviewer", workflow.VerdictChangesRequested, []workflow.Finding{major(2)}}}, want: missingUnits("2")},
		{name: "findings of both reviewer roles merge", item: items.Item{Units: gUnits(2)}, round: 2,
			reviews: []fakeReview{
				{"review", 1, "reviewer", workflow.VerdictChangesRequested, []workflow.Finding{major(1)}},
				{"review", 1, "ui_reviewer", workflow.VerdictPass, []workflow.Finding{major(2)}}},
			prior: []Verify{gRed(1), gGreen(1)}, want: missingUnits("2")},
		{name: "another step's review is not this step's fix brief", item: items.Item{Units: gUnits(2)}, round: 2,
			spec: &workflow.Spec{Steps: []workflow.Step{
				{ID: "design", Run: "designer"},
				{ID: "review-design", Review: []string{"ui_reviewer"}, Of: "design", Loop: &workflow.Loop{Fix: "design"}},
				{ID: "build", Run: "coder", Gates: []workflow.Gate{workflow.GateTDD}},
				{ID: "review-build", Review: []string{"reviewer"}, Of: "build", Loop: &workflow.Loop{Fix: "build"}}}},
			reviews: []fakeReview{{"review-design", 1, "ui_reviewer", workflow.VerdictChangesRequested, []workflow.Finding{major(1)}}},
			prior:   []Verify{gRed(1), gGreen(1)}, want: missingUnits("2")},
		{name: "findings merge across two review steps of one build step", item: items.Item{Units: gUnits(2)}, round: 2,
			spec: &workflow.Spec{Steps: []workflow.Step{
				{ID: "build", Run: "coder", Gates: []workflow.Gate{workflow.GateTDD}},
				{ID: "review-a", Review: []string{"reviewer"}, Of: "build", Loop: &workflow.Loop{Fix: "build"}},
				{ID: "review-b", Review: []string{"ui_reviewer"}, Of: "build", Loop: &workflow.Loop{Fix: "build"}}}},
			reviews: []fakeReview{
				{"review-a", 1, "reviewer", workflow.VerdictChangesRequested, []workflow.Finding{major(1)}},
				{"review-b", 1, "ui_reviewer", workflow.VerdictChangesRequested, []workflow.Finding{major(2)}}},
			ev: []Verify{gRed(1), gGreen(1)}, want: missingUnits("2")},
		{name: "fix round on render and check units needs no red", item: items.Item{Units: mixedUnits}, round: 2,
			reviews: []fakeReview{{"review", 1, "reviewer", workflow.VerdictChangesRequested, []workflow.Finding{major(2), major(3)}}}},
		{name: "fix round on the test unit still needs its pair", item: items.Item{Units: mixedUnits}, round: 2,
			reviews: []fakeReview{{"review", 1, "reviewer", workflow.VerdictChangesRequested, []workflow.Finding{major(1), major(2)}}},
			want:    missingUnits("1")},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := &fakeTDDRepo{spec: buildThenReview, carried: c.carried, reviews: c.reviews, withdrawn: c.withdrawn}
			if c.laterRun {
				f.stepStart = gateT0.Add(-time.Minute)
			}
			if c.spec != nil {
				f.spec = *c.spec
			}
			if len(c.stale) > 0 {
				f.recorded = append(f.recorded, fakeRecorded{"coder", gateT0.Add(-time.Second), c.stale})
			}
			if len(c.prior) > 0 {
				f.recorded = append(f.recorded, fakeRecorded{"coder", gateT0.Add(time.Second), c.prior})
			}
			round := c.round
			if round == 0 {
				round = 1
			}
			run := workflowRun{WorkflowID: "wf", StepID: "build", Role: "coder", Round: round, CreatedAt: gateT0}
			err := tddGateRules(context.Background(), f, c.item, run, Agent{ID: "coder"}, CheckpointInput{Verification: c.ev})
			if c.want == "" {
				if err != nil {
					t.Fatalf("gate refused: %v", err)
				}
				return
			}
			if err == nil || !strings.HasPrefix(err.Error(), c.want) {
				t.Fatalf("err = %v, want %q", err, c.want)
			}
		})
	}
}
