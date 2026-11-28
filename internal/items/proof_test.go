package items_test

import (
	"testing"

	"github.com/AlexanderTar/swarmrun/internal/items"
	"github.com/AlexanderTar/swarmrun/internal/workflow"
)

// A unit's proof and reason survive create and a read back; a task without
// units keeps its task-level proof too.
func TestCreateStoresUnitAndTaskProof(t *testing.T) {
	s := newStore(t)
	e := mk(t, s, items.Epic, "", "E")
	st := mk(t, s, items.Story, e.Key, "S")
	orch := items.Orchestrator("agt_1", e.ID)

	made, err := s.Create(ctx, items.CreateInput{Type: items.Task, ParentKey: st.Key, Title: "Docs",
		Workflow: &workflow.Spec{Template: "tdd-reviewed"},
		Units: []items.Unit{
			{Title: "code", Steps: []string{"write a test"}},
			{Title: "docs", Steps: []string{"edit the page"}, Proof: items.ProofCheck, ProofReason: "docs only"},
		}}, orch)
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.Get(ctx, made.Key)
	if err != nil {
		t.Fatal(err)
	}
	if got.Units[0].EffectiveProof() != items.ProofTest {
		t.Fatalf("legacy unit proof = %q, want test", got.Units[0].EffectiveProof())
	}
	if u := got.Units[1]; u.Proof != items.ProofCheck || u.ProofReason != "docs only" {
		t.Fatalf("unit 2 = %+v, want check with reason %q", u, "docs only")
	}

	single, err := s.Create(ctx, items.CreateInput{Type: items.Task, ParentKey: st.Key, Title: "Look",
		Workflow: &workflow.Spec{Template: "tdd-reviewed"}, Steps: []string{"restyle the card"},
		Proof: items.ProofRender, ProofReason: "pure layout"}, orch)
	if err != nil {
		t.Fatal(err)
	}
	got, err = s.Get(ctx, single.Key)
	if err != nil {
		t.Fatal(err)
	}
	if got.Proof != items.ProofRender || got.ProofReason != "pure layout" {
		t.Fatalf("task proof = %q/%q, want render/%q", got.Proof, got.ProofReason, "pure layout")
	}
}

func TestCreateRefusesBadProof(t *testing.T) {
	s := newStore(t)
	e := mk(t, s, items.Epic, "", "E")
	st := mk(t, s, items.Story, e.Key, "S")
	orch := items.Orchestrator("agt_1", e.ID)
	wf := &workflow.Spec{Template: "tdd-reviewed"}
	cases := []struct {
		name string
		in   items.CreateInput
		want string
	}{
		{"unit render without reason", items.CreateInput{Units: []items.Unit{
			{Title: "ok", Steps: []string{"s"}},
			{Title: "look", Steps: []string{"s"}, Proof: items.ProofRender}}},
			"unit 2: proof render needs a proof_reason"},
		{"unit check without reason", items.CreateInput{Units: []items.Unit{
			{Title: "docs", Steps: []string{"s"}, Proof: items.ProofCheck, ProofReason: "  "}}},
			"unit 1: proof check needs a proof_reason"},
		{"unit unknown proof", items.CreateInput{Units: []items.Unit{
			{Title: "x", Steps: []string{"s"}, Proof: "vibes", ProofReason: "r"}}},
			"unit 1: proof must be one of test, render, check"},
		{"task render without reason", items.CreateInput{Steps: []string{"s"}, Proof: items.ProofRender},
			"proof render needs a proof_reason"},
		{"task unknown proof", items.CreateInput{Steps: []string{"s"}, Proof: "vibes"},
			"proof must be one of test, render, check"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in := c.in
			in.Type, in.ParentKey, in.Title, in.Workflow = items.Task, st.Key, "T-"+c.name, wf
			_, err := s.Create(ctx, in, orch)
			if err == nil || err.Error() != c.want {
				t.Fatalf("err = %v, want %q", err, c.want)
			}
		})
	}
}
