package runtime

import (
	"strings"
	"testing"

	"github.com/AlexanderTar/swarmrun/internal/items"
	"github.com/AlexanderTar/swarmrun/internal/workflow"
)

// A package with mixed proofs: the coder's brief names each unit's proof and reason, and the
// reviewer's brief points at the test value checklist and the render/check reasons.
func TestBriefShowsEachUnitsProof(t *testing.T) {
	t.Parallel()
	it := items.Item{Key: "TASK-1", Title: "Mixed", Brief: "do it", Units: []items.Unit{
		{Title: "Logic", Steps: []string{"write a test", "implement"}},
		{Title: "Layout", Steps: []string{"restyle the card"}, Proof: items.ProofRender, ProofReason: "pure layout"},
		{Title: "Docs", Steps: []string{"edit the page"}, Proof: items.ProofCheck, ProofReason: "docs only"},
	}}
	spec := workflow.Spec{Steps: workflow.Templates["tdd-reviewed"]}

	render := func(stepID, role string) string {
		in := BriefForStep(it, spec, stepID, 1, 0, nil)
		in.Key, in.Title, in.Name, in.Role, in.RootKey = it.Key, it.Title, "a", Role(role), it.Key
		got, err := RenderBrief(in)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}

	coder := render("build", "coder")
	for _, want := range []string{
		"1. Logic (proof: test)\n",
		"2. Layout (proof: render, pure layout)\n",
		"3. Docs (proof: check, docs only)\n",
	} {
		if !strings.Contains(coder, want) {
			t.Errorf("coder brief missing %q, got:\n%s", want, coder)
		}
	}

	reviewer := render("review", "reviewer")
	want := "Judge tests with the Test value checklist in `swarm-reviewer`; check each render/check reason."
	if !strings.Contains(reviewer, want) {
		t.Errorf("reviewer brief missing %q, got:\n%s", want, reviewer)
	}
}

// A task without units still tells its coder when its proof is render or check.
func TestBriefShowsTaskLevelProof(t *testing.T) {
	t.Parallel()
	it := items.Item{Key: "TASK-1", Title: "Layout", Brief: "do it", Steps: []string{"restyle the card"},
		Proof: items.ProofRender, ProofReason: "pure layout"}
	spec := workflow.Spec{Steps: workflow.Templates["tdd-reviewed"]}
	in := BriefForStep(it, spec, "build", 1, 0, nil)
	in.Key, in.Title, in.Name, in.Role, in.RootKey = it.Key, it.Title, "a", RoleCoder, it.Key
	got, err := RenderBrief(in)
	if err != nil {
		t.Fatal(err)
	}
	if want := "## Steps\n1. restyle the card\n\nProof: render, pure layout\n"; !strings.Contains(got, want) {
		t.Errorf("brief missing %q, got:\n%s", want, got)
	}
	plain := it
	plain.Proof, plain.ProofReason = "", ""
	in = BriefForStep(plain, spec, "build", 1, 0, nil)
	in.Key, in.Title, in.Name, in.Role, in.RootKey = it.Key, it.Title, "a", RoleCoder, it.Key
	if got, err = RenderBrief(in); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got, "Proof:") {
		t.Errorf("a test task needs no proof line, got:\n%s", got)
	}
}
