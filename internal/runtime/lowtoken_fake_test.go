package runtime

// Business-rule tests of the low-token rules on an in-memory fake of
// lowTokenRepo (see docs/test-doubles.md). They assert results only: effective
// values, override state, note counts and error codes. The DB-backed tests in
// lowtoken_test.go are the contract that storeLowTokenRepo matches this fake.

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	"github.com/AlexanderTar/swarmrun/internal/items"
)

var _ lowTokenRepo = (*fakeLowTokenRepo)(nil)

// fakeLowTokenRepo keeps agents in a map and records the notes it was given.
type fakeLowTokenRepo struct {
	agents map[string]Agent // by ID
	global bool
	notes  []lowTokenNote
}

func newFakeLowTokenRepo() *fakeLowTokenRepo { return &fakeLowTokenRepo{agents: map[string]Agent{}} }

func (f *fakeLowTokenRepo) add(id string, role Role, parent string, low *bool) Agent {
	a := Agent{ID: id, Name: id, Role: role, ParentAgentID: parent, State: AgentActive, Kind: Fake, LowToken: low}
	f.agents[id] = a
	return a
}
func (f *fakeLowTokenRepo) AgentByID(_ context.Context, id string) (Agent, error) {
	a, ok := f.agents[id]
	if !ok {
		return Agent{}, sql.ErrNoRows
	}
	return a, nil
}
func (f *fakeLowTokenRepo) AgentByName(ctx context.Context, name string) (Agent, error) {
	for _, a := range f.agents {
		if a.Name == name {
			return a, nil
		}
	}
	return Agent{}, sql.ErrNoRows
}
func (f *fakeLowTokenRepo) Descendants(_ context.Context, id string) ([]Agent, error) {
	var out []Agent
	frontier := []string{id}
	for len(frontier) > 0 {
		p := frontier[0]
		frontier = frontier[1:]
		for _, a := range f.agents {
			if a.ParentAgentID == p {
				out = append(out, a)
				frontier = append(frontier, a.ID)
			}
		}
	}
	return out, nil
}
func (f *fakeLowTokenRepo) LiveAgentIDs(context.Context) ([]string, error) {
	var out []string
	for id, a := range f.agents {
		if liveAgent(a) {
			out = append(out, id)
		}
	}
	return out, nil
}
func (f *fakeLowTokenRepo) GlobalLowToken(context.Context) (bool, error) { return f.global, nil }
func (f *fakeLowTokenRepo) SetOverride(_ context.Context, id string, on bool) error {
	a, ok := f.agents[id]
	if !ok {
		return nil // like the real UPDATE, an unknown id matches no row
	}
	a.LowToken = &on
	f.agents[id] = a
	return nil
}
func (f *fakeLowTokenRepo) SetGlobalClearingOverrides(_ context.Context, on bool) error {
	f.global = on
	for id, a := range f.agents {
		if a.Role == RoleOrchestrator && liveAgent(a) {
			a.LowToken = nil
			f.agents[id] = a
		}
	}
	return nil
}
func (f *fakeLowTokenRepo) Note(_ context.Context, notes []lowTokenNote) error {
	f.notes = append(f.notes, notes...)
	return nil
}
func (f *fakeLowTokenRepo) noteCount(id, prefix string) int {
	n := 0
	for _, x := range f.notes {
		if x.Agent.ID == id && strings.HasPrefix(x.Text, prefix) {
			n++
		}
	}
	return n
}

func TestLowTokenRuleFor(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	on, off := true, false
	cases := []struct {
		name      string
		global    bool
		root, mid *bool
		want      bool
		probe     string
	}{
		{"global off, no override", false, nil, nil, false, "root"},
		{"global on", true, nil, nil, true, "root"},
		{"override 0 with global on", true, &off, nil, false, "root"},
		{"worker under override-1 orchestrator", false, &on, nil, true, "worker"},
		{"nested override 0 under root override 1: its worker", false, &on, &off, false, "nestedWorker"},
		{"nested follows root override", false, &on, nil, true, "nestedWorker"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFakeLowTokenRepo()
			f.global = c.global
			f.add("root", RoleOrchestrator, "", c.root)
			f.add("worker", RoleCoder, "root", nil)
			f.add("nested", RoleOrchestrator, "root", c.mid)
			f.add("nestedWorker", RoleCoder, "nested", nil)
			got, err := lowTokenFor(ctx, f, f.agents[c.probe])
			if err != nil || got != c.want {
				t.Fatalf("lowTokenFor = %v, %v; want %v", got, err, c.want)
			}
		})
	}
}

func TestLowTokenRuleNotifiesChangedOnly(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFakeLowTokenRepo()
	off := false
	orch := f.add("orch", RoleOrchestrator, "", nil)
	w := f.add("w", RoleCoder, "orch", nil)
	nested := f.add("nested", RoleOrchestrator, "orch", &off)
	nestedW := f.add("nestedW", RoleCoder, "nested", nil)
	n, err := setLowToken(ctx, f, orch.Name, true)
	if err != nil || n != 2 {
		t.Fatalf("notified = %d, %v; want 2 (orchestrator and its worker)", n, err)
	}
	for id, want := range map[string]int{orch.ID: 1, w.ID: 1, nested.ID: 0, nestedW.ID: 0} {
		if got := f.noteCount(id, "Low-token mode is now on"); got != want {
			t.Fatalf("agent %s: on-notes = %d, want %d", id, got, want)
		}
	}
	if got := f.agents[orch.ID].LowToken; got == nil || !*got {
		t.Fatalf("override = %v, want true", got)
	}
	if n, err = setLowToken(ctx, f, orch.Name, false); err != nil || n != 2 {
		t.Fatalf("off: notified = %d, %v; want 2", n, err)
	}
	if got := f.noteCount(w.ID, "Low-token mode is now off"); got != 1 {
		t.Fatalf("off-notes = %d, want 1", got)
	}
}

func TestLowTokenRuleRejectsWorkerAndFinished(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFakeLowTokenRepo()
	orch := f.add("orch", RoleOrchestrator, "", nil)
	w := f.add("w", RoleCoder, "orch", nil)
	check := func(name, msg string) {
		t.Helper()
		_, err := setLowToken(ctx, f, name, true)
		var ie *items.Error
		if !errors.As(err, &ie) || ie.Code != items.CodeBadRequest || ie.Message != msg {
			t.Fatalf("setLowToken(%s) = %v, want bad_request %q", name, err, msg)
		}
	}
	check(w.Name, w.Name+" is not an orchestrator.")
	orch.State = AgentFinished
	f.agents[orch.ID] = orch
	check(orch.Name, orch.Name+" has finished.")
	_, err := setLowToken(ctx, f, "nope", true)
	var ie *items.Error
	if !errors.As(err, &ie) || ie.Code != items.CodeNotFound || !strings.Contains(ie.Message, "nope") {
		t.Fatalf("unknown agent err = %v", err)
	}
}

func TestLowTokenRuleAllClearsOverrides(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFakeLowTokenRepo()
	off, on := false, true
	orch := f.add("orch", RoleOrchestrator, "", &off)
	w := f.add("w", RoleCoder, "orch", nil)
	other := f.add("other", RoleOrchestrator, "orch", &on)
	n, err := setLowTokenAll(ctx, f, true)
	if err != nil || n != 2 {
		t.Fatalf("notified = %d, %v; want 2", n, err)
	}
	if !f.global {
		t.Fatal("global flag not set")
	}
	for _, id := range []string{orch.ID, other.ID} {
		if f.agents[id].LowToken != nil {
			t.Fatalf("%s override not cleared", id)
		}
	}
	if f.noteCount(orch.ID, "Low-token mode is now on") != 1 || f.noteCount(w.ID, "Low-token mode is now on") != 1 ||
		f.noteCount(other.ID, "Low-token mode is now on") != 0 {
		t.Fatal("notes went to the wrong agents")
	}
}
