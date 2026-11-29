package runtime

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/AlexanderTar/swarmrun/internal/items"
	"github.com/AlexanderTar/swarmrun/internal/workflow"
)

const (
	incompleteSingle = `TDD evidence is incomplete: add the test command as "cmd", and on the failing run a "note" quoting the failure message.` + hintCopy
	incompleteUnit1  = `TDD evidence for unit 1 is incomplete: add the test command as "cmd", and on the failing run a "note" quoting the failure message.` + hintCopy
)

func setProofUnits(t *testing.T, s *Store, key string, units ...items.Unit) {
	t.Helper()
	b, err := json.Marshal(units)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.ExecContext(context.Background(), `UPDATE items SET units_json = ? WHERE key = ?`, string(b), key); err != nil {
		t.Fatal(err)
	}
}

func setTaskProof(t *testing.T, s *Store, key, proof, reason string) {
	t.Helper()
	if _, err := s.DB.ExecContext(context.Background(), `UPDATE items SET proof = ?, proof_reason = ? WHERE key = ?`,
		proof, reason, key); err != nil {
		t.Fatal(err)
	}
}

func complete(s *Store, ses Session, ev ...Verify) error {
	_, err := s.WriteCheckpoint(context.Background(), ses.ID, CheckpointInput{Kind: CompletedCkp, Summary: "done", Verification: ev})
	return err
}

func wantRefusal(t *testing.T, err error, want string) {
	t.Helper()
	if err == nil {
		t.Fatalf("completed was accepted, want %q", want)
	}
	if err.Error() != want {
		t.Fatalf("err = %q, want %q", err, want)
	}
}

// A red run must carry the command and a note quoting the failure; a green run needs the command.
func TestTDDGateNeedsCmdAndNote(t *testing.T) {
	t.Parallel()
	red := Verify{Cmd: "go test ./x", Phase: "red", OK: false, Note: "got 1, want 2"}
	green := Verify{Cmd: "go test ./x", Phase: "green", OK: true}
	cases := []struct {
		name string
		ev   []Verify
		want string // "" = accepted
	}{
		{"complete pair", []Verify{red, green}, ""},
		{"red without a note", []Verify{{Cmd: "go test ./x", Phase: "red", OK: false}, green}, incompleteSingle},
		{"red with a blank note", []Verify{{Cmd: "go test ./x", Phase: "red", OK: false, Note: "  "}, green}, incompleteSingle},
		{"red without cmd", []Verify{{Phase: "red", OK: false, Note: "got 1, want 2"}, green}, incompleteSingle},
		{"green without cmd", []Verify{red, {Phase: "green", OK: true}}, incompleteSingle},
		{"red with a blank cmd", []Verify{{Cmd: "  ", Phase: "red", OK: false, Note: "got 1, want 2"}, green}, incompleteSingle},
		{"green with a blank cmd", []Verify{red, {Cmd: " \t", Phase: "green", OK: true}}, incompleteSingle},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s, _, _ := newStore(t)
			_, ses, _ := buildOnly(t, s, workflow.GateTDD)
			err := complete(s, ses, c.ev...)
			if c.want == "" {
				if err != nil {
					t.Fatalf("a complete red/green pair was refused: %v", err)
				}
				return
			}
			wantRefusal(t, err, c.want)
		})
	}
}

func TestTDDGateIncompleteEvidenceNamesTheUnit(t *testing.T) {
	t.Parallel()
	s, _, _ := newStore(t)
	_, ses, _ := buildOnly(t, s, workflow.GateTDD)
	setItemUnits(t, s, "TASK-1", "one") // legacy unit: no proof, behaves as test
	err := complete(s, ses,
		Verify{Cmd: "go test ./x", Phase: "red", OK: false, Unit: 1},
		Verify{Cmd: "go test ./x", Phase: "green", OK: true, Unit: 1})
	wantRefusal(t, err, incompleteUnit1)
}

func TestTDDGateHonoursUnitProof(t *testing.T) {
	t.Parallel()
	units := []items.Unit{
		{Title: "logic", Steps: []string{"write a test"}},
		{Title: "layout", Steps: []string{"restyle"}, Proof: items.ProofRender, ProofReason: "pure layout"},
		{Title: "docs", Steps: []string{"edit"}, Proof: items.ProofCheck, ProofReason: "docs only"},
	}
	red := Verify{Cmd: "go test ./x", Phase: "red", OK: false, Note: "got 1, want 2", Unit: 1}
	green := Verify{Cmd: "go test ./x", Phase: "green", OK: true, Unit: 1}
	render := Verify{Cmd: "web screenshot", Phase: "render", OK: true, Note: "~/.swarm/screenshots/TASK-1/card.png", Unit: 2}

	t.Run("test pair, render entry and nothing for the check unit", func(t *testing.T) {
		s, _, _ := newStore(t)
		_, ses, _ := buildOnly(t, s, workflow.GateTDD)
		setProofUnits(t, s, "TASK-1", units...)
		if err := complete(s, ses, red, green, render); err != nil {
			t.Fatalf("test + render evidence should satisfy [test, render, check]: %v", err)
		}
	})
	t.Run("render unit without a render entry", func(t *testing.T) {
		s, _, _ := newStore(t)
		_, ses, _ := buildOnly(t, s, workflow.GateTDD)
		setProofUnits(t, s, "TASK-1", units...)
		err := complete(s, ses, red, green)
		wantRefusal(t, err, `Render evidence missing for unit(s) 2: record {phase: "render", ok: true, unit: <n>, note: "<path of the screenshot or output>"}.`+hintCopy)
	})
	t.Run("render entry with no path", func(t *testing.T) {
		s, _, _ := newStore(t)
		_, ses, _ := buildOnly(t, s, workflow.GateTDD)
		setProofUnits(t, s, "TASK-1", units...)
		bare := render
		bare.Note = ""
		err := complete(s, ses, red, green, bare)
		wantRefusal(t, err, `Render evidence missing for unit(s) 2: record {phase: "render", ok: true, unit: <n>, note: "<path of the screenshot or output>"}.`+hintCopy)
	})
	t.Run("a test unit still needs its pair", func(t *testing.T) {
		s, _, _ := newStore(t)
		_, ses, _ := buildOnly(t, s, workflow.GateTDD)
		setProofUnits(t, s, "TASK-1", units...)
		err := complete(s, ses, render)
		wantRefusal(t, err, `TDD evidence missing for unit(s) 1: record red then green with "unit": <n>.`+hintCopy)
	})
}

func TestTDDGateTaskLevelProof(t *testing.T) {
	t.Parallel()
	t.Run("check needs no evidence", func(t *testing.T) {
		s, _, _ := newStore(t)
		_, ses, _ := buildOnly(t, s, workflow.GateTDD)
		setTaskProof(t, s, "TASK-1", items.ProofCheck, "skill text only")
		if err := complete(s, ses); err != nil {
			t.Fatalf("a check task needs no TDD evidence: %v", err)
		}
	})
	t.Run("render needs a render entry", func(t *testing.T) {
		s, _, _ := newStore(t)
		_, ses, _ := buildOnly(t, s, workflow.GateTDD)
		setTaskProof(t, s, "TASK-1", items.ProofRender, "pure layout")
		wantRefusal(t, complete(s, ses),
			`Render evidence missing: record {phase: "render", ok: true, note: "<path of the screenshot or output>"}.`+hintCopy)
		if err := complete(s, ses, Verify{Cmd: "web screenshot", Phase: "render", OK: true, Note: "shots/a.png"}); err != nil {
			t.Fatalf("a render entry should satisfy a render task: %v", err)
		}
	})
	t.Run("tdd_exempt still skips the gate", func(t *testing.T) {
		s, _, _ := newStore(t)
		_, ses, _ := buildOnly(t, s, workflow.GateTDD)
		setTaskProof(t, s, "TASK-1", items.ProofRender, "pure layout")
		if _, err := s.DB.ExecContext(context.Background(), `UPDATE items SET tdd_exempt = 'docs' WHERE key = 'TASK-1'`); err != nil {
			t.Fatal(err)
		}
		if err := complete(s, ses); err != nil {
			t.Fatalf("an exempt task needs no evidence: %v", err)
		}
	})
}

// A fix round whose heavy findings name only render or check units needs no red.
func TestTDDGateFixRoundByProof(t *testing.T) {
	t.Parallel()
	setup := func(t *testing.T, findings []workflow.Finding) (*Store, Session) {
		s, _, _ := newStore(t)
		ctx := context.Background()
		orch, coder, ses := worker(t, s)
		setItemWorkflow(t, s, "TASK-1", workflow.Spec{Steps: []workflow.Step{
			{ID: "build", Run: "coder", Gates: []workflow.Gate{workflow.GateTDD}},
			{ID: "review", Review: []string{"reviewer"}, Of: "build", Loop: &workflow.Loop{Fix: "build"}},
		}})
		setProofUnits(t, s, "TASK-1",
			items.Unit{Title: "logic", Steps: []string{"write a test"}},
			items.Unit{Title: "layout", Steps: []string{"restyle"}, Proof: items.ProofRender, ProofReason: "pure layout"},
			items.Unit{Title: "docs", Steps: []string{"edit"}, Proof: items.ProofCheck, ProofReason: "docs only"})
		it, err := s.Items.Get(ctx, "TASK-1")
		if err != nil {
			t.Fatal(err)
		}
		workflowID, _ := seedWorkflowRun(t, s, it.ID, orch.RootItemID, orch.ID, coder.ID, "build", "coder", 2)
		seedReviewFindingsAs(t, s, workflowID, "review", 1, "reviewer", "changes_requested", findings)
		return s, ses
	}

	t.Run("findings on render and check units need no red", func(t *testing.T) {
		s, ses := setup(t, []workflow.Finding{
			{Severity: "major", File: "card.css", Summary: "misaligned", Unit: 2},
			{Severity: "major", File: "docs.md", Summary: "stale", Unit: 3}})
		if err := complete(s, ses); err != nil {
			t.Fatalf("a fix round on render/check units only needs no red: %v", err)
		}
	})
	t.Run("a finding on the test unit still needs its pair", func(t *testing.T) {
		s, ses := setup(t, []workflow.Finding{
			{Severity: "major", File: "a.go", Summary: "bug", Unit: 1},
			{Severity: "major", File: "card.css", Summary: "misaligned", Unit: 2}})
		wantRefusal(t, complete(s, ses), `TDD evidence missing for unit(s) 1: record red then green with "unit": <n>.`+hintCopy)
	})
	// A finding naming a unit the task doesn't have is refused like any unit with no
	// evidence; it must never index past the units.
	t.Run("a finding on a unit past the last one is refused, not a crash", func(t *testing.T) {
		s, ses := setup(t, []workflow.Finding{{Severity: "major", File: "a.go", Summary: "bug", Unit: 7}})
		wantRefusal(t, complete(s, ses), `TDD evidence missing for unit(s) 7: record red then green with "unit": <n>.`+hintCopy)
	})
	t.Run("a finding on a negative unit is refused, not a crash", func(t *testing.T) {
		s, ses := setup(t, []workflow.Finding{{Severity: "major", File: "a.go", Summary: "bug", Unit: -1}})
		if err := complete(s, ses); err == nil {
			t.Fatal("a finding on unit -1 needs evidence, completed was accepted")
		}
	})
}

// A render entry's note must carry a path to the screenshot or output: a
// description alone is no evidence anyone can open.
func TestTDDGateRenderNoteNeedsAPath(t *testing.T) {
	t.Parallel()
	units := []items.Unit{
		{Title: "logic", Steps: []string{"write a test"}},
		{Title: "layout", Steps: []string{"restyle"}, Proof: items.ProofRender, ProofReason: "pure layout"},
	}
	red := Verify{Cmd: "go test ./x", Phase: "red", OK: false, Note: "got 1, want 2", Unit: 1}
	green := Verify{Cmd: "go test ./x", Phase: "green", OK: true, Unit: 1}
	render := func(note string) Verify {
		return Verify{Cmd: "web screenshot", Phase: "render", OK: true, Note: note, Unit: 2}
	}

	t.Run("a description is refused naming the path", func(t *testing.T) {
		s, _, _ := newStore(t)
		_, ses, _ := buildOnly(t, s, workflow.GateTDD)
		setProofUnits(t, s, "TASK-1", units...)
		err := complete(s, ses, red, green, render("looks fine on the device"))
		wantRefusal(t, err, `Render evidence for unit(s) 2 has no path: put the path of the screenshot or output in "note", not a description.`+hintCopy)
	})
	// A version number or a scale factor has a dot but is no file name.
	for _, note := range []string{"v1.2", "scaled 1.5x on the device", "looks right at 2.0"} {
		t.Run("refuses "+note, func(t *testing.T) {
			s, _, _ := newStore(t)
			_, ses, _ := buildOnly(t, s, workflow.GateTDD)
			setProofUnits(t, s, "TASK-1", units...)
			err := complete(s, ses, red, green, render(note))
			wantRefusal(t, err, `Render evidence for unit(s) 2 has no path: put the path of the screenshot or output in "note", not a description.`+hintCopy)
		})
	}
	for _, note := range []string{"shots/card.png", "~/.swarm/screenshots/TASK-1/card.png", "card.png (zoomed on the title)"} {
		t.Run("accepts "+note, func(t *testing.T) {
			s, _, _ := newStore(t)
			_, ses, _ := buildOnly(t, s, workflow.GateTDD)
			setProofUnits(t, s, "TASK-1", units...)
			if err := complete(s, ses, red, green, render(note)); err != nil {
				t.Fatalf("a note with a path should pass: %v", err)
			}
		})
	}
	t.Run("task-level render", func(t *testing.T) {
		s, _, _ := newStore(t)
		_, ses, _ := buildOnly(t, s, workflow.GateTDD)
		setTaskProof(t, s, "TASK-1", items.ProofRender, "pure layout")
		err := complete(s, ses, Verify{Cmd: "web screenshot", Phase: "render", OK: true, Note: "it renders correctly"})
		wantRefusal(t, err, `Render evidence has no path: put the path of the screenshot or output in "note", not a description.`+hintCopy)
	})
}
