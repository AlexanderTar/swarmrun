package workflow

import (
	"reflect"
	"testing"
)

// A package with two repositories records both heads. A review that still
// has the old second head is stale even when the first head, the one stored
// in SHA, did not change.
func TestNextChangedSecondHeadIsStale(t *testing.T) {
	td := resolveT(t, "tdd-reviewed")
	const first, oldSecond, newSecond = "aaaaaaa", "bbbbbbb", "ccccccc"
	build := Run{StepID: "build", Round: 1, Role: "coder", State: RunStateCompleted,
		SHA: first, Heads: []string{first, newSecond}}
	review := Run{StepID: "review", Round: 1, Role: "reviewer", State: RunStateCompleted,
		Verdict: VerdictPass, SHA: first, Heads: []string{first, oldSecond}}
	got := Next(td, []Run{build, review}, 1, 0)
	want := Action{Kind: ActionEscalate, Reason: "reviewer reviewed bbbbbbb, but build is now at ccccccc"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Next() = %+v, want %+v", got, want)
	}
}
