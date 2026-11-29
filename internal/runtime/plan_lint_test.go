package runtime

import (
	"context"
	"encoding/json"
	"github.com/AlexanderTar/swarmrun/internal/workflow"
	"os"
	"strings"
	"testing"
)

func lintFixture() Tree {
	return Tree{Root: TreeNode{Type: "epic", Title: "Epic"}, Children: []TreeNode{{Ref: "s", Type: "story", Title: "Story", Children: []TreeNode{{Ref: "t", Type: "task", Title: "Implement upload", Workflow: &workflow.Spec{Template: "tdd-reviewed"}, Steps: []string{"Write failing test", "Implement upload"}, Verify: []string{"go test ./..."}, Solo: "one focused change"}}}}}
}
func lintErrors(t *testing.T, tree Tree, want string) {
	t.Helper()
	errs, _ := lintTree(tree)
	if len(errs) == 0 || !strings.Contains(errs[0].Error(), want) {
		t.Fatalf("errors=%v, want %q", errs, want)
	}
}
func TestTreeRequiresWorkflow(t *testing.T) {
	t.Parallel()
	tree := lintFixture()
	tree.Children[0].Children[0].Workflow = nil
	lintErrors(t, tree, "Task t has no workflow. Plans assign every role: pick a template or write steps.")
}
func TestTreeRejectsRoleHintMismatch(t *testing.T) {
	t.Parallel()
	tree := lintFixture()
	tree.Children[0].Children[0].RoleHint = "debugger"
	lintErrors(t, tree, "Task t role_hint debugger doesn't match its workflow (coder).")
}
func TestTreeRejectsReviewTasks(t *testing.T) {
	t.Parallel()
	tree := lintFixture()
	tree.Children[0].Children[0].Title = "Review upload"
	lintErrors(t, tree, "Task t is a review task.")
}
func TestTreeRequiresStepsAndVerifyForTDDTasks(t *testing.T) {
	t.Parallel()
	tree := lintFixture()
	tree.Children[0].Children[0].Steps = nil
	tree.Children[0].Children[0].Verify = nil
	lintErrors(t, tree, "Task t needs steps and verify commands (its workflow has a tdd gate).")
}
func TestTreeWarnsOnSplitTDDTitles(t *testing.T) {
	t.Parallel()
	for _, title := range []string{"Write failing test for upload", "Add a failing test", "RED upload", "GREEN upload", "Make upload pass", "Fix review findings", "Address review notes", "Review upload"} {
		tree := lintFixture()
		tree.Children[0].Children[0].Title = title
		_, w := lintTree(tree)
		if len(w) == 0 || !strings.Contains(strings.Join(w, " "), "Looks like a TDD phase") {
			t.Errorf("%q warnings=%v", title, w)
		}
	}
	tree := lintFixture()
	tree.Children[0].Children[0].Title = "Add retry to failing uploads"
	_, w := lintTree(tree)
	if strings.Contains(strings.Join(w, " "), "Looks like a TDD phase") {
		t.Fatalf("false positive: %v", w)
	}
}
func TestTreeWarnsOnUnbatchedTasks(t *testing.T) {
	t.Parallel()
	tree := lintFixture()
	tree.Children[0].Children[0].Solo = ""
	_, w := lintTree(tree)
	if !strings.Contains(strings.Join(w, " "), "Task t is a single unit. Batch it with related units (3–5 per task) or say why it stands alone in `solo`.") {
		t.Fatalf("warnings=%v", w)
	}
}
func TestTreeRejectsBothStepsAndUnits(t *testing.T) {
	t.Parallel()
	tree := lintFixture()
	tree.Children[0].Children[0].Units = []TreeUnit{{Title: "one", Steps: []string{"test"}}}
	lintErrors(t, tree, "Task t has both steps and units; use one.")
}
func TestTreeRejectsMoreThanEightUnits(t *testing.T) {
	t.Parallel()
	tree := lintFixture()
	tree.Children[0].Children[0].Steps = nil
	for i := 0; i < 9; i++ {
		tree.Children[0].Children[0].Units = append(tree.Children[0].Children[0].Units, TreeUnit{Title: "unit", Steps: []string{"test"}})
	}
	lintErrors(t, tree, "Task t has 9 units (max 8).")
}
func TestTreeRejectsReviewerRoleOnStory(t *testing.T) {
	t.Parallel()
	tree := lintFixture()
	tree.Children[0].Workflow = &workflow.Spec{AfterTasks: &workflow.Step{ID: "review", Review: []string{"coder"}}}
	lintErrors(t, tree, "can't review")
}
func TestTreeWarnsOnNoTestStep(t *testing.T) {
	t.Parallel()
	tree := lintFixture()
	tree.Children[0].Children[0].Steps = []string{"Implement upload"}
	_, w := lintTree(tree)
	if !strings.Contains(strings.Join(w, " "), "test") {
		t.Fatalf("warnings=%v", w)
	}
}
func TestTreeWarnsOnMoreThanFiveUnits(t *testing.T) {
	t.Parallel()
	tree := lintFixture()
	tree.Children[0].Children[0].Steps = nil
	for i := 0; i < 6; i++ {
		tree.Children[0].Children[0].Units = append(tree.Children[0].Children[0].Units, TreeUnit{Title: "unit", Steps: []string{"Write test"}})
	}
	_, w := lintTree(tree)
	if !strings.Contains(strings.Join(w, " "), "Task t has 6 units; split above 5 unless they're same-shape edits.") {
		t.Fatalf("warnings=%v", w)
	}
}
func TestTreeWarnsOnAllSingleUnitStory(t *testing.T) {
	t.Parallel()
	tree := lintFixture()
	for i := 0; i < 2; i++ {
		n := tree.Children[0].Children[0]
		n.Ref = string(rune('u' + i))
		tree.Children[0].Children = append(tree.Children[0].Children, n)
	}
	_, w := lintTree(tree)
	if !strings.Contains(strings.Join(w, " "), "Story s has 3 single-unit tasks; they look batchable.") {
		t.Fatalf("warnings=%v", w)
	}
}

func TestTreeCapitalizesNodeTypeInWorkflowError(t *testing.T) {
	t.Parallel()
	tree := lintFixture()
	tree.Children[0].Workflow = &workflow.Spec{AfterTasks: &workflow.Step{ID: "review", Review: []string{"coder"}}}
	errs, _ := lintTree(tree)
	if len(errs) == 0 || !strings.HasPrefix(errs[0].Error(), "Story s workflow:") {
		t.Fatalf("errors=%v, want prefix %q", errs, "Story s workflow:")
	}
}

func TestTreeIgnoresRootInlineChildren(t *testing.T) {
	t.Parallel()
	tree := lintFixture()
	tree.Root.Children = []TreeNode{{Ref: "phantom", Type: "task", Title: "Phantom"}}
	// A real violation in tree.Children must still be reported: without it
	// this test would pass vacuously if traversal broke entirely.
	tree.Children[0].Children[0].Workflow = nil
	errs, _ := lintTree(tree)
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "Task t has no workflow") {
		t.Fatalf("errors=%v, want exactly the real Task t violation", errs)
	}
}

func TestPlanWarningsPersistPerRevision(t *testing.T) {
	t.Parallel()
	s, _, _ := newStore(t)
	ctx := context.Background()
	_, a, _, err := s.StartSpike(ctx, SpikeInput{Name: "Warnings", Intent: "feature", Kind: Fake, Model: "fake-1"})
	if err != nil {
		t.Fatal(err)
	}
	ses, err := s.LatestSession(ctx, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	tree := lintFixture()
	tree.Children[0].Children[0].Solo = ""
	body := planMarkdown(t, tree)
	path := writeFile(t, body)
	first, err := s.RegisterArtifact(ctx, ses.ID, "register", "SPIKE-1", "plan", path, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(first.Warnings) == 0 {
		t.Fatal("registration must return warnings")
	}
	art, _, err := s.ArtifactMarkdown(ctx, first.ArtifactID, 1, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(art.Warnings) == 0 {
		t.Fatal("revision 1 warnings missing")
	}
	tree.Children[0].Children[0].Solo = "isolated"
	if err := os.WriteFile(path, []byte(planMarkdown(t, tree)), 0600); err != nil {
		t.Fatal(err)
	}
	second, err := s.RegisterArtifact(ctx, ses.ID, "revise", "SPIKE-1", "plan", path, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(second.Warnings) != 0 {
		t.Fatalf("revision 2 warnings=%v", second.Warnings)
	}
	old, _, _ := s.ArtifactMarkdown(ctx, first.ArtifactID, 1, "")
	head, _, _ := s.ArtifactMarkdown(ctx, first.ArtifactID, 2, "")
	if len(old.Warnings) == 0 || len(head.Warnings) != 0 {
		t.Fatalf("old=%v head=%v", old.Warnings, head.Warnings)
	}
}
func planMarkdown(t *testing.T, tree Tree) string {
	t.Helper()
	b, err := json.Marshal(tree)
	if err != nil {
		t.Fatal(err)
	}
	return "## Work breakdown\n```swarm-tree\n" + string(b) + "\n```\n"
}

func TestTreeWarnsWhenOneUnitLacksTestStep(t *testing.T) {
	t.Parallel()
	tree := lintFixture()
	task := &tree.Children[0].Children[0]
	task.Steps = nil
	task.Units = []TreeUnit{{Title: "first", Steps: []string{"Write test"}}, {Title: "second", Steps: []string{"Implement feature"}}}
	_, w := lintTree(tree)
	if !strings.Contains(strings.Join(w, " "), "unit 2") {
		t.Fatalf("warnings=%v", w)
	}
}

func strp(s string) *string { return &s }

func TestTreeRejectsFreeTextTddExempt(t *testing.T) {
	t.Parallel()
	tree := lintFixture()
	tree.Children[0].Children[0].TddExempt = strp("any free text")
	lintErrors(t, tree, "Task t: tdd_exempt must be one of docs, config, mechanical-rename, spike-research.")
}

func TestTreeRejectsEmptyTddExempt(t *testing.T) {
	t.Parallel()
	tree := lintFixture()
	tree.Children[0].Children[0].TddExempt = strp("")
	lintErrors(t, tree, "Task t: tdd_exempt must be one of docs, config, mechanical-rename, spike-research.")
}

func TestTreeAcceptsKnownTddExempt(t *testing.T) {
	t.Parallel()
	tree := lintFixture()
	tree.Children[0].Children[0].TddExempt = strp("docs")
	tree.Children[0].Children[0].Workflow = &workflow.Spec{Template: "tdd-reviewed"}
	errs, _ := lintTree(tree)
	for _, e := range errs {
		if strings.Contains(e.Error(), "tdd_exempt") {
			t.Fatalf("unexpected tdd_exempt error: %v", e)
		}
	}
}

func TestTreeRejectsTddExemptOnStory(t *testing.T) {
	t.Parallel()
	tree := lintFixture()
	tree.Children[0].TddExempt = strp("docs")
	lintErrors(t, tree, "Story s: Only tasks can be TDD-exempt.")
}

func TestRegisterPlanRefusesFreeTextTddExempt(t *testing.T) {
	t.Parallel()
	s, _, _ := newStore(t)
	ctx := context.Background()
	seedRepo(t, s, "chat")
	key, a, _, err := s.StartSpike(ctx, SpikeInput{Name: "Bad exempt", Intent: "feature", Kind: Fake, Model: "fake-1"})
	if err != nil {
		t.Fatal(err)
	}
	ses, _ := s.LatestSession(ctx, a.ID)
	body := strings.Replace(planBody, `"tdd_exempt":null`, `"tdd_exempt":"any free text"`, 1)
	_, err = s.RegisterArtifact(ctx, ses.ID, "register", key, "plan", writeFile(t, body), "")
	if err == nil || !strings.Contains(err.Error(), "Task t1: tdd_exempt must be one of") {
		t.Fatalf("err = %v", err)
	}
}

func TestTreeRejectsEmptyNodeTitle(t *testing.T) {
	t.Parallel()
	tree := lintFixture()
	tree.Children[0].Children[0].Title = "  "
	lintErrors(t, tree, "Task t: Title must be 1–200 characters.")
}

func TestTreeRejectsOverlongNodeTitle(t *testing.T) {
	t.Parallel()
	tree := lintFixture()
	tree.Children[0].Title = strings.Repeat("x", 201)
	lintErrors(t, tree, "Story s: Title must be 1–200 characters.")
}

func TestTreeRejectsBadRootTitle(t *testing.T) {
	t.Parallel()
	tree := lintFixture()
	tree.Root.Title = ""
	lintErrors(t, tree, "Epic: Title must be 1–200 characters.")
}

func TestTreeAcceptsTitleOfExactly200Characters(t *testing.T) {
	t.Parallel()
	tree := lintFixture()
	tree.Children[0].Title = strings.Repeat("é", 200)
	if errs, _ := lintTree(tree); len(errs) != 0 {
		t.Fatalf("errors=%v", errs)
	}
}

func TestRegisterPlanRefusesOverlongTitle(t *testing.T) {
	t.Parallel()
	s, _, _ := newStore(t)
	ctx := context.Background()
	seedRepo(t, s, "chat")
	key, a, _, err := s.StartSpike(ctx, SpikeInput{Name: "Long title", Intent: "feature", Kind: Fake, Model: "fake-1"})
	if err != nil {
		t.Fatal(err)
	}
	ses, _ := s.LatestSession(ctx, a.ID)
	body := strings.Replace(planBody, `"Session cookie"`, `"`+strings.Repeat("x", 201)+`"`, 1)
	_, err = s.RegisterArtifact(ctx, ses.ID, "register", key, "plan", writeFile(t, body), "")
	if err == nil || !strings.Contains(err.Error(), "Task t1: Title must be 1–200 characters.") {
		t.Fatalf("err = %v", err)
	}
}

// A check or render unit declares why it has no failing test, so the "no step mentioning a test"
// warning applies only to test units.
func TestTreeNoTestStepWarningOnlyForTestUnits(t *testing.T) {
	t.Parallel()
	tree := lintFixture()
	task := &tree.Children[0].Children[0]
	task.Steps = nil
	task.Units = []TreeUnit{
		{Title: "logic", Steps: []string{"Write test", "Implement"}},
		{Title: "docs", Steps: []string{"Edit the page"}, Proof: "check", ProofReason: "docs only"},
		{Title: "layout", Steps: []string{"Restyle the card"}, Proof: "render", ProofReason: "pure layout"},
		{Title: "legacy", Steps: []string{"Implement feature"}},
	}
	_, w := lintTree(tree)
	got := strings.Join(w, " | ")
	if !strings.Contains(got, "unit 4 has no step mentioning a test") {
		t.Fatalf("the legacy (test) unit must keep the warning: %v", w)
	}
	for _, unit := range []string{"unit 2 has no step", "unit 3 has no step"} {
		if strings.Contains(got, unit) {
			t.Fatalf("a check or render unit must not get the no-test warning (%q): %v", unit, w)
		}
	}
}

func TestTreeNoTestStepWarningSkippedForTaskLevelProof(t *testing.T) {
	t.Parallel()
	tree := lintFixture()
	task := &tree.Children[0].Children[0]
	task.Steps = []string{"Edit the page"}
	task.Proof, task.ProofReason = "check", "docs only"
	_, w := lintTree(tree)
	if strings.Contains(strings.Join(w, " "), "no step mentioning a test") {
		t.Fatalf("a check task must not get the no-test warning: %v", w)
	}
}

func TestTreeRequiresProofReason(t *testing.T) {
	t.Parallel()
	for _, proof := range []string{"render", "check"} {
		tree := lintFixture()
		task := &tree.Children[0].Children[0]
		task.Steps = nil
		task.Units = []TreeUnit{{Title: "ok", Steps: []string{"Write test"}}, {Title: "x", Steps: []string{"Do it"}, Proof: proof}}
		lintErrors(t, tree, "Task t unit 2: proof "+proof+" needs a proof_reason")
	}
	tree := lintFixture()
	tree.Children[0].Children[0].Proof = "render"
	lintErrors(t, tree, "Task t: proof render needs a proof_reason")
	tree = lintFixture()
	tree.Children[0].Children[0].Proof, tree.Children[0].Children[0].ProofReason = "vibes", "r"
	lintErrors(t, tree, "Task t: proof must be one of test, render, check")
}

func TestTreeWarnsRenderUnitWithoutUIReviewer(t *testing.T) {
	t.Parallel()
	render := []TreeUnit{{Title: "logic", Steps: []string{"Write test"}},
		{Title: "layout", Steps: []string{"Restyle"}, Proof: "render", ProofReason: "pure layout"}}
	tree := lintFixture()
	tree.Children[0].Children[0].Steps, tree.Children[0].Children[0].Units = nil, render
	_, w := lintTree(tree)
	if !strings.Contains(strings.Join(w, " "), "unit 2 is proof render but the workflow has no ui_reviewer") {
		t.Fatalf("warnings=%v", w)
	}

	tree.Children[0].Children[0].Workflow = &workflow.Spec{Template: "ui-tdd-reviewed"}
	_, w = lintTree(tree)
	if strings.Contains(strings.Join(w, " "), "no ui_reviewer") {
		t.Fatalf("a workflow with a ui_reviewer needs no warning: %v", w)
	}
}

func TestRegisterPlanListsExemptions(t *testing.T) {
	t.Parallel()
	s, _, _ := newStore(t)
	ctx := context.Background()
	_, a, _, err := s.StartSpike(ctx, SpikeInput{Name: "Exemptions", Intent: "feature", Kind: Fake, Model: "fake-1"})
	if err != nil {
		t.Fatal(err)
	}
	ses, err := s.LatestSession(ctx, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	tree := lintFixture()
	task := &tree.Children[0].Children[0]
	task.Steps = nil
	task.Units = []TreeUnit{
		{Title: "logic", Steps: []string{"Write test", "Implement"}},
		{Title: "docs", Steps: []string{"Edit the page"}, Proof: "check", ProofReason: "docs only"},
		{Title: "layout", Steps: []string{"Restyle"}, Proof: "render", ProofReason: "pure layout"},
	}
	res, err := s.RegisterArtifact(ctx, ses.ID, "register", "SPIKE-1", "plan", writeFile(t, planMarkdown(t, tree)), "")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"Task t unit 2 (check): docs only", "Task t unit 3 (render): pure layout"}
	if strings.Join(res.Exemptions, "|") != strings.Join(want, "|") {
		t.Fatalf("exemptions = %q, want %q", res.Exemptions, want)
	}
}

// The user's plan approval prompt lists every non-test unit with its reason, so
// the exemptions are approved by the person who sees them, not only the planner.
func TestApprovePlanPromptListsExemptions(t *testing.T) {
	t.Parallel()
	s, _, _ := newStore(t)
	ctx := context.Background()
	key, a, _, err := s.StartSpike(ctx, SpikeInput{Name: "Exemptions", Intent: "feature", Kind: Fake, Model: "fake-1"})
	if err != nil {
		t.Fatal(err)
	}
	ses, err := s.LatestSession(ctx, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.RegisterArtifact(ctx, ses.ID, "register", key, "spec", writeFile(t, "# Spec\n\n## Context\n\nx\n"), ""); err != nil {
		t.Fatal(err)
	}
	tree := lintFixture()
	task := &tree.Children[0].Children[0]
	task.Steps = nil
	task.Units = []TreeUnit{
		{Title: "logic", Steps: []string{"Write test", "Implement"}},
		{Title: "docs", Steps: []string{"Edit the page"}, Proof: "check", ProofReason: "docs only"},
		{Title: "layout", Steps: []string{"Restyle"}, Proof: "render", ProofReason: "pure layout"},
	}
	plan, err := s.RegisterArtifact(ctx, ses.ID, "register", key, "plan", writeFile(t, planMarkdown(t, tree)), "")
	if err != nil {
		t.Fatal(err)
	}
	req, err := s.Ask(ctx, ses.ID, AskInput{Kind: "approval", ArtifactID: plan.ArtifactID, Prompt: "Ship the plan."})
	if err != nil {
		t.Fatal(err)
	}
	q := req.NativePrompt.Question
	for _, want := range []string{"Task t unit 2 (check): docs only", "Task t unit 3 (render): pure layout"} {
		if !strings.Contains(q, want) {
			t.Fatalf("the approval prompt must list %q, got:\n%s", want, q)
		}
	}
}
