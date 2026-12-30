// P9: the daemon-side workflow engine (spec B4). workflow.go owns a
// workflow task's whole lifecycle once an orchestrator starts it: start,
// advance (mapping DB rows -> internal/workflow.Next's pure Action and
// applying it), idempotent spawning, FIFO waiting, relays,
// escalation, resume and cancel. internal/workflow (the leaf DSL package)
// makes every scheduling decision; this file only ever executes the single
// Action it returns.
package runtime

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/AlexanderTar/swarmrun/internal/db"
	"github.com/AlexanderTar/swarmrun/internal/ids"
	"github.com/AlexanderTar/swarmrun/internal/items"
	"github.com/AlexanderTar/swarmrun/internal/workflow"
	"github.com/AlexanderTar/swarmrun/internal/worktree"
	sqlite "modernc.org/sqlite"
)

var errLostRace = errors.New("workflow transition lost race")

// WorkflowWorktree is one {worktree, mode} pair -- swarm_workflow start's own
// input (spec B7) and what workflows.worktrees_json stores.
type WorkflowWorktree struct {
	WorktreeID string `json:"worktree_id"`
	Mode       string `json:"mode"` // rw|ro
}

// StartWorkflowInput is Store.StartWorkflow's input (spec B4/B7).
type StartWorkflowInput struct {
	ItemKey              string
	Worktrees            []WorkflowWorktree
	Context              []string
	SessionID, RequestID string
}

// ResumeWorkflowInput is swarm_workflow op:"resume". Worktrees is only valid
// with Decision "retry": non-empty, it replaces the workflow's stored list.
type ResumeWorkflowInput struct {
	ItemKey, Decision, Note string
	Worktrees               []WorkflowWorktree
	SessionID, RequestID    string
}

// WorkflowRunView is one workflow_runs row the way swarm_workflow/swarm_read
// report it (spec B3/B7).
type WorkflowRunView struct {
	ID        string `json:"id,omitempty"`
	StepID    string `json:"step"`
	Role      string `json:"role"`
	AgentID   string `json:"agent_id,omitempty"`
	AgentName string `json:"agent"`
	State     string `json:"state"`
	// AgentSessionState is the bound agent's latest session state: State is
	// a binding state and stays 'active' while that agent is paused.
	AgentSessionState string             `json:"agent_session_state,omitempty"`
	Verdict           string             `json:"verdict"`
	SHA               string             `json:"sha"`
	Round             int                `json:"round"`
	AutoRetries       int                `json:"auto_retries,omitempty"`
	Findings          []workflow.Finding `json:"findings"`
	Error             string             `json:"error,omitempty"`
}

// WorkflowState is swarm_workflow's result shape (spec B7): the workflow's
// own row plus every run recorded so far.
type WorkflowState struct {
	ID, ItemKey, State, Escalation string
	Round, ExtraRounds             int
	Runs                           []WorkflowRunView
}

// wfRow is one workflows table row.
type wfRow struct {
	ID, ItemID, RootItemID, OwnerAgentID, State, Escalation, ContextJSON, WorktreesJSON string
	Round, ExtraRounds                                                                  int
	CreatedAt, UpdatedAt                                                                time.Time
}

// wfRunRow is one workflow_runs table row.
type wfRunRow struct {
	ID, WorkflowID, StepID, Role, AgentID, State, Verdict, SHA, ReviewWorktreeID string
	TreesJSON, FindingsJSON, Error                                               string
	ErrorFatal                                                                   bool
	Round, AutoRetries                                                           int
	CreatedAt                                                                    time.Time
	EndedAt                                                                      *time.Time
}

func (r wfRunRow) findings() []workflow.Finding {
	var out []workflow.Finding
	_ = json.Unmarshal([]byte(r.FindingsJSON), &out)
	return out
}

// runTree is one rw tree a workflow run recorded. Review rows also name the
// detached review worktree checked out at that sha. Order is repo name, then
// share order. A NULL trees_json is a row from before this list existed:
// sha and review_worktree_id are the whole record.
type runTree struct {
	WorktreeID       string `json:"worktree_id"`
	SHA              string `json:"sha"`
	ReviewWorktreeID string `json:"review_worktree_id,omitempty"`
}

func (r wfRunRow) trees() []runTree {
	if r.TreesJSON == "" {
		return nil
	}
	var out []runTree
	if err := json.Unmarshal([]byte(r.TreesJSON), &out); err != nil {
		return nil
	}
	return out
}

func (r wfRunRow) heads() []string {
	trees := r.trees()
	if len(trees) == 0 {
		return nil
	}
	out := make([]string, 0, len(trees))
	for _, tree := range trees {
		if tree.SHA != "" {
			out = append(out, tree.SHA)
		}
	}
	return out
}

// headsEqual reports whether two runs recorded the same heads.
func headsEqual(a, b wfRunRow) bool {
	return workflow.HeadsMatch(a.toRun(), b.toRun())
}

func (r wfRunRow) toRun() workflow.Run {
	return workflow.Run{StepID: r.StepID, Round: r.Round, Role: r.Role, State: workflow.RunState(r.State),
		Verdict: workflow.Verdict(r.Verdict), Findings: r.findings(), SHA: r.SHA, Heads: r.heads(), AutoRetries: r.AutoRetries, Error: r.Error, Fatal: r.ErrorFatal}
}

func (r wfRunRow) toView() WorkflowRunView {
	f := r.findings()
	if f == nil {
		f = []workflow.Finding{}
	}
	return WorkflowRunView{ID: r.ID, StepID: r.StepID, Role: r.Role, AgentID: r.AgentID, State: r.State,
		Verdict: r.Verdict, SHA: r.SHA, Round: r.Round, AutoRetries: r.AutoRetries, Findings: f, Error: r.Error}
}

// workflowLocks is the per-workflow mutex the engine holds across a whole
// advance call -- bookkeeping AND every side effect (Spawn/Retry/Worktree.*)
// it triggers -- so a second trigger firing while the first is still mid-way
// (e.g. a slot-release notification fired synchronously by the first call's
// own closeCompletedSiblings) can never read a half-applied state and
// double-spawn. Package-level, keyed by workflow id, mirrors
// internal/worktree's wtLocks for the identical reason: a lock scoped to one
// *Store only serializes callers sharing that exact value.
var workflowLocks sync.Map // workflow id -> *sync.Mutex

func lockForWorkflow(id string) *sync.Mutex {
	v, _ := workflowLocks.LoadOrStore(id, &sync.Mutex{})
	return v.(*sync.Mutex)
}

// dependenciesOpenErr is the existing §B7 "dependencies_open: <keys>" copy,
// reproduced here (internal/mcpserver's own copy is unreachable from this
// package) so StartWorkflow's validation error text matches swarm_items
// create's byte for byte.
func dependenciesOpenErr(keys []string) error {
	return &items.Error{Code: items.CodeBadRequest, Message: fmt.Sprintf("dependencies_open: %s", strings.Join(keys, ", "))}
}

// validateWorktrees is spec B4/B7 Start validation (fix round 2, finding 2):
// every {worktree, mode} pair must name a real worktree and a real mode. A
// bogus id used to sail through Start silently -- briefWorktrees and
// rwRepoCandidates both just skip an unknown id (sql.ErrNoRows) -- and only
// surface much later as a blank brief worktree header, or an "advance: no
// rw worktree to review" error deep inside the engine, instead of a clear
// refusal at Start time.
func (s *Store) validateWorktrees(ctx context.Context, wts []WorkflowWorktree) error {
	for _, w := range wts {
		if w.Mode != "rw" && w.Mode != "ro" {
			return &items.Error{Code: items.CodeBadRequest, Message: fmt.Sprintf(`worktree %s: mode must be "rw" or "ro".`, w.WorktreeID)}
		}
		var exists int
		err := s.DB.QueryRowContext(ctx, `SELECT 1 FROM worktrees WHERE id = ?`, w.WorktreeID).Scan(&exists)
		if errors.Is(err, sql.ErrNoRows) {
			return &items.Error{Code: items.CodeBadRequest, Message: fmt.Sprintf("worktree %s not found.", w.WorktreeID)}
		}
		if err != nil {
			return err
		}
		if _, err := s.liveWorktreePath(ctx, w.WorktreeID); err != nil {
			return err
		}
	}
	return nil
}

// liveWorktreePath returns id's recorded path once it is an active (or
// retained, BUG-60) worktree whose directory still exists. A brief must never
// name a path that isn't there (BUG-77): a removed tree keeps its row and path,
// so the row alone proves nothing.
func (s *Store) liveWorktreePath(ctx context.Context, id string) (string, error) {
	return s.checkWorktreePath(ctx, id, true)
}

// checkWorktreePath is liveWorktreePath, optionally without the state check:
// the brief only needs the directory to be there (a Share onto a non-active
// tree is logged, not fatal -- see spawnRunAgent).
func (s *Store) checkWorktreePath(ctx context.Context, id string, needActive bool) (string, error) {
	var path, state string
	if err := s.DB.QueryRowContext(ctx, `SELECT path, state FROM worktrees WHERE id = ?`, id).Scan(&path, &state); err != nil {
		return "", err
	}
	_, statErr := os.Lstat(path)
	if statErr != nil || (needActive && state != "active" && state != "retained") {
		return "", &items.Error{Code: items.CodeBadRequest,
			Message: fmt.Sprintf("worktree %s is gone (%s, state %s). Create a fresh one with swarm_worktree.", id, path, state)}
	}
	return path, nil
}

// callerOwnsRWWorktree reports whether wts names at least one 'rw' worktree
// that is currently active (or retained, BUG-60) and owned by ownerAgentID
// (spec B4's Start validation).
func (s *Store) callerOwnsRWWorktree(ctx context.Context, wts []WorkflowWorktree, ownerAgentID string) (bool, error) {
	for _, w := range wts {
		if w.Mode != "rw" {
			continue
		}
		var owner string
		err := s.DB.QueryRowContext(ctx, `SELECT owner_agent_id FROM worktrees WHERE id = ? AND state IN ('active', 'retained')`,
			w.WorktreeID).Scan(&owner)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return false, err
		}
		if owner == ownerAgentID {
			return true, nil
		}
	}
	return false, nil
}

// callerOwnsWorktree reports whether wts names at least one worktree
// that is currently active (or retained, BUG-60) and owned by ownerAgentID
// (stories accept mode "ro" or "rw").
func (s *Store) callerOwnsWorktree(ctx context.Context, wts []WorkflowWorktree, ownerAgentID string) (bool, error) {
	for _, w := range wts {
		var owner string
		err := s.DB.QueryRowContext(ctx, `SELECT owner_agent_id FROM worktrees WHERE id = ? AND state IN ('active', 'retained')`,
			w.WorktreeID).Scan(&owner)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return false, err
		}
		if owner == ownerAgentID {
			return true, nil
		}
	}
	return false, nil
}

// preflightBriefs renders the brief of every step the workflow can spawn, so
// an over-long one is refused at Start (BUG-55, BUG-79) rather than failing
// the run after the workflows row is committed -- or, worse, at a later
// step's spawn after the build finished. A later step's brief carries what
// the first one's doesn't (the reviewer's verdict contract and review-tree
// line, a Context pointer once an artifact is registered), so each is
// rendered with those stand-ins in place.
func (s *Store) preflightBriefs(ctx context.Context, orch Agent, it items.Item, wf wfRow) error {
	wf.OwnerAgentID = orch.ID
	spec, err := s.engineSpec(ctx, it, orch.ID)
	if err != nil {
		return err
	}
	for _, step := range spec.EffectiveSteps() {
		for _, role := range stepRoles(step) {
			brief, _, err := s.stepBrief(ctx, wf, it, wfRunRow{StepID: step.ID, Role: role, Round: 1})
			if err != nil {
				return err
			}
			if err := setBriefIdentity(&brief, it, role, it.RootKey, orch.Name); err != nil {
				return err
			}
			if len(brief.Context) == 0 {
				brief.Context = []string{"docs/design/artifact.md"}
			}
			if step.Run == "" && len(brief.Worktrees) == 0 {
				// The review tree doesn't exist yet; its line is about as long
				// as the build worktree's, with a "-N" suffix when the path was taken.
				for _, w := range wf.worktrees() {
					if w.Mode != "rw" {
						continue
					}
					wts, err := s.BriefWorktrees(ctx, []WorkflowWorktree{{WorktreeID: w.WorktreeID, Mode: "ro"}})
					if err != nil {
						return err
					}
					for _, bw := range wts {
						bw.Path += "-9"
						brief.Worktrees = append(brief.Worktrees, bw)
					}
				}
			}
			if _, err := RenderBrief(brief); err != nil {
				return &items.Error{Code: items.CodeBadRequest, Message: it.Key + ": " + err.Error()}
			}
		}
	}
	return nil
}

// stepRoles lists the roles whose kickoff a step can spawn: its run role, or each of its reviewers.
// preflightBriefs (at start) and CheckItemBriefs (when the text is written) both walk these.
func stepRoles(step workflow.Step) []string {
	if step.Run != "" {
		return []string{step.Run}
	}
	return step.Review
}

// setBriefIdentity fills the fields a kickoff takes from who it is for. Shared by preflightBriefs and
// CheckItemBriefs so the two measure the same header.
func setBriefIdentity(brief *BriefInput, it items.Item, role, rootKey, parent string) error {
	name, err := defaultName(Role(role), it.Title)
	if err != nil {
		return err
	}
	brief.Key, brief.Title, brief.Name, brief.Role = it.Key, it.Title, name, Role(role)
	brief.RootKey, brief.ParentName = rootKey, parent
	return nil
}

// CheckLiveWorkflowBriefs is the items.Store.CheckWorkflowBriefs hook: an update
// to the text a kickoff renders (brief, acceptance, units, verify) on an item
// whose workflow is live (running, or escalated: a "retry" resume spawns the
// steps again without a preflight) is refused when any step's kickoff, completed
// ones included since a fix round re-runs build, would no longer fit, so a late
// step (the review after a long build) can't fail to spawn (BUG-106). It is
// preflightBriefs on the patched item.
func (s *Store) CheckLiveWorkflowBriefs(ctx context.Context, tx *sql.Tx, it items.Item) error {
	if it.Workflow == nil {
		return nil
	}
	var wfID string
	err := tx.QueryRowContext(ctx, `SELECT id FROM workflows WHERE item_id = ? AND state IN ('running','escalated')
		ORDER BY created_at DESC LIMIT 1`, it.ID).Scan(&wfID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	wf, ok, err := s.workflowRowByID(ctx, wfID)
	if err != nil || !ok {
		return err
	}
	orch, err := s.agentByIDTx(ctx, tx, wf.OwnerAgentID)
	if err != nil {
		return err
	}
	return s.preflightBriefs(ctx, orch, it, wf)
}

// researchOnly reports whether every step of spec runs a researcher and none
// has a commit, tdd or verify gate: such a workflow writes only notes outside
// the repo and needs no worktree.
func researchOnly(spec *workflow.Spec) bool {
	if spec == nil {
		return false
	}
	steps := spec.EffectiveSteps()
	return len(steps) > 0 && !slices.ContainsFunc(steps, func(st workflow.Step) bool {
		return st.Run != "researcher" || slices.ContainsFunc(st.Gates, func(g workflow.Gate) bool {
			return g == workflow.GateCommit || g == workflow.GateTDD || g == workflow.GateVerify
		})
	})
}

// checkWorkflowWorktreeOwnership is the ownership rule a workflow's worktree
// list must meet, on start and on a resume retry that replaces it: a story
// needs a tree the caller owns, a task a read-write one, except that a
// research-only task may have none, or any the caller owns. verb opens the refusal ("Start"/"Resume").
func (s *Store) checkWorkflowWorktreeOwnership(ctx context.Context, it items.Item, wts []WorkflowWorktree, ownerID, verb string) error {
	if it.Type == items.Story {
		ok, err := s.callerOwnsWorktree(ctx, wts, ownerID)
		if err != nil {
			return err
		}
		if !ok {
			return &items.Error{Code: items.CodeBadRequest, Message: verb + " needs a worktree you own."}
		}
		return nil
	}
	if researchOnly(it.Workflow) {
		// Research notes go to $SWARM_HOME/research, not the repo, so no tree or a
		// read-only one will do. Each is shared with the researcher, so each must
		// be the caller's.
		for _, w := range wts {
			ok, err := s.callerOwnsWorktree(ctx, []WorkflowWorktree{w}, ownerID)
			if err != nil {
				return err
			}
			if !ok {
				return &items.Error{Code: items.CodeBadRequest,
					Message: fmt.Sprintf("%s needs worktrees you own; %s isn't yours.", verb, w.WorktreeID)}
			}
		}
		return nil
	}
	ok, err := s.callerOwnsRWWorktree(ctx, wts, ownerID)
	if err != nil {
		return err
	}
	if !ok {
		return &items.Error{Code: items.CodeBadRequest, Message: verb + " needs a read-write worktree you own."}
	}
	return nil
}

// StartWorkflow is swarm_workflow op:"start" (spec B4/B7): validates, inserts
// the workflows row (round 1, running) and calls advance.
func (s *Store) StartWorkflow(ctx context.Context, orch Agent, in StartWorkflowInput) (WorkflowState, error) {
	var st WorkflowState
	if hit, err := PeekIdempotent(ctx, s, in.SessionID, in.RequestID, &st); err != nil {
		return WorkflowState{}, err
	} else if hit {
		if st.ID != "" {
			if latest, ok, err := s.workflowStateByID(ctx, st.ID); err == nil && ok {
				return latest, nil
			}
		}
		return st, nil
	}

	it, err := s.Items.Get(ctx, in.ItemKey)
	if err != nil {
		return WorkflowState{}, err
	}
	if (it.Type != items.Task && it.Type != items.Story) || it.Workflow == nil {
		return WorkflowState{}, &items.Error{Code: items.CodeBadRequest, Message: fmt.Sprintf("%s has no workflow.", it.Key)}
	}
	if it.RootID != orch.RootItemID {
		return WorkflowState{}, &items.Error{Code: items.CodeBadRequest, Message: fmt.Sprintf("%s is outside your assignment.", it.Key)}
	}
	var existing int
	err = s.DB.QueryRowContext(ctx, `SELECT 1 FROM workflows WHERE item_id = ? AND state IN ('running','escalated') LIMIT 1`,
		it.ID).Scan(&existing)
	if err == nil {
		return WorkflowState{}, &items.Error{Code: items.CodeBadRequest, Message: fmt.Sprintf("%s already has a running workflow.", it.Key)}
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return WorkflowState{}, err
	}
	if len(it.BlockedBy) > 0 {
		return WorkflowState{}, dependenciesOpenErr(it.BlockedBy)
	}
	if err := s.validateWorktrees(ctx, in.Worktrees); err != nil {
		return WorkflowState{}, err
	}
	if err := s.checkWorkflowWorktreeOwnership(ctx, it, in.Worktrees, orch.ID, "Start"); err != nil {
		return WorkflowState{}, err
	}

	wtJSON, err := json.Marshal(in.Worktrees)
	if err != nil {
		return WorkflowState{}, err
	}
	ctxJSON, err := json.Marshal(in.Context)
	if err != nil {
		return WorkflowState{}, err
	}
	if err := s.preflightBriefs(ctx, orch, it, wfRow{ContextJSON: string(ctxJSON), WorktreesJSON: string(wtJSON)}); err != nil {
		return WorkflowState{}, err
	}

	wfID := ids.New("wf")
	now := s.now()
	ran, err := IdemTx(ctx, s, in.SessionID, in.RequestID, "swarm_workflow", &st, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO workflows
			(id, item_id, root_item_id, owner_agent_id, state, round, extra_rounds, context_json, worktrees_json, created_at, updated_at)
			VALUES (?, ?, ?, ?, 'running', 1, 0, ?, ?, ?, ?)`,
			wfID, it.ID, it.RootID, orch.ID, string(ctxJSON), string(wtJSON), db.Millis(now), db.Millis(now))
		if err != nil {
			return err
		}
		st = WorkflowState{
			ID:          wfID,
			ItemKey:     it.Key,
			State:       "running",
			Round:       1,
			ExtraRounds: 0,
			Runs:        []WorkflowRunView{},
		}
		return nil
	})
	if err != nil {
		return WorkflowState{}, workflowsOneLiveErr(err, it.Key)
	}
	if !ran {
		if st.ID != "" {
			if latest, ok, err := s.workflowStateByID(ctx, st.ID); err == nil && ok {
				return latest, nil
			}
		}
		return st, nil
	}

	// The workflows row is already committed -- a caller ctx that gets
	// cancelled right as this runs (e.g. the MCP call's own deadline) must
	// not abort mid-spawn and leave the committed start with no advance
	// having ever run against it; context.WithoutCancel lets it finish
	// (fix round 2, finding 2's "run post-commit advances under
	// context.WithoutCancel"). An advance error here doesn't fail the
	// already-committed Start either (minor cleanup item): the workflow
	// exists and is 'running', so recoverWorkflows' stall scan will pick
	// it up within stallThreshold regardless.
	if err := s.advance(context.WithoutCancel(ctx), wfID); err != nil {
		s.logf("start workflow: advance %s: %v", wfID, err)
	}
	st, _, err = s.workflowStateByID(ctx, wfID)
	if err != nil {
		return WorkflowState{}, err
	}
	if in.RequestID != "" {
		if body, berr := json.Marshal(st); berr == nil {
			_, _ = s.DB.ExecContext(ctx, `UPDATE idempotency SET result_json = ? WHERE caller = ? AND request_id = ?`,
				string(body), in.SessionID, in.RequestID)
		}
	}
	return st, nil
}

// sqliteConstraintUnique is the extended result code the modernc.org/sqlite
// driver reports for a UNIQUE violation (SQLITE_CONSTRAINT_UNIQUE): the
// driver's *Error.Code carries it, e.g. "constraint failed: UNIQUE
// constraint failed: workflows.item_id (2067)" -- confirmed empirically
// against the repo's own driver build, not assumed from the index's name.
// modernc.org/sqlite/lib defines the same constant, but importing lib here
// for one number isn't worth it.
const sqliteConstraintUnique = 2067

// workflowsOneLiveErr maps a workflows_one_live unique-index violation to
// StartWorkflow's own friendly "already has a running workflow" refusal --
// the advisory pre-check (StartWorkflow's own `existing` SELECT) only
// prevents the common, non-concurrent case; two concurrent Starts for the
// same item can both pass it and race the INSERT, and only one wins against
// this actual DB-level guarantee (0012_workflows.sql's own UNIQUE partial
// index). Two paths map, either is enough: the driver's own typed error
// with this exact extended code (robust against message rewording), or the
// driver's exact sentence including the code, pinned by
// TestWorkflowsOneLiveErrMapsConstraintText. A bare column-name substring
// without the code -- wrapped or confabulated text that never touched the
// unique index -- passes through unchanged, as does nil.
func workflowsOneLiveErr(err error, itemKey string) error {
	if err == nil {
		return nil
	}
	var sqlErr *sqlite.Error
	typed := errors.As(err, &sqlErr) &&
		sqlErr.Code() == sqliteConstraintUnique &&
		strings.Contains(sqlErr.Error(), "workflows.item_id")
	pinned := strings.Contains(err.Error(), "UNIQUE constraint failed: workflows.item_id (2067)")
	if typed || pinned {
		return &items.Error{Code: items.CodeBadRequest, Message: fmt.Sprintf("%s already has a running workflow.", itemKey)}
	}
	return err
}

// WorkflowFor returns itemKey's latest workflow (any state) and its runs
// (spec B3/B7), or ok=false if it has never had one.
func (s *Store) WorkflowFor(ctx context.Context, itemKey string) (WorkflowState, bool, error) {
	it, err := s.Items.Get(ctx, itemKey)
	if err != nil {
		return WorkflowState{}, false, err
	}
	row, ok, err := s.latestWorkflowRow(ctx, it.ID)
	if err != nil || !ok {
		return WorkflowState{}, ok, err
	}
	st, err := s.workflowStateFromRow(ctx, row, it.Key)
	return st, true, err
}

// StepForAgent queries workflow_runs for the agent's latest run.
// If found, format as step_id if round <= 1, or fmt.Sprintf("%s r%d", step_id, round) if round > 1.
// Returns (step, true, nil). If not found, returns ("", false, nil).
func (s *Store) StepForAgent(ctx context.Context, agentID string) (string, bool, error) {
	var stepID string
	var round int
	err := s.DB.QueryRowContext(ctx, `SELECT step_id, round FROM workflow_runs WHERE agent_id = ? ORDER BY created_at DESC LIMIT 1`, agentID).Scan(&stepID, &round)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	if round > 1 {
		return fmt.Sprintf("%s r%d", stepID, round), true, nil
	}
	return stepID, true, nil
}

// wfRowColumns is the column list latestWorkflowRow and workflowRowByID both
// select from workflows -- they differed only in their WHERE/ORDER clause,
// never the columns or scan logic (fix round 2 minor cleanup: deduped via
// scanWfRow below).
const wfRowColumns = `id, item_id, root_item_id, owner_agent_id, state, round, extra_rounds,
	COALESCE(escalation, ''), COALESCE(context_json, '[]'), worktrees_json, created_at, updated_at`

func scanWfRow(row *sql.Row) (wfRow, bool, error) {
	var r wfRow
	var created, updated int64
	err := row.Scan(&r.ID, &r.ItemID, &r.RootItemID, &r.OwnerAgentID, &r.State, &r.Round, &r.ExtraRounds,
		&r.Escalation, &r.ContextJSON, &r.WorktreesJSON, &created, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return wfRow{}, false, nil
	}
	if err != nil {
		return wfRow{}, false, err
	}
	r.CreatedAt, r.UpdatedAt = db.FromMillis(created), db.FromMillis(updated)
	return r, true, nil
}

func (s *Store) latestWorkflowRow(ctx context.Context, itemID string) (wfRow, bool, error) {
	return scanWfRow(s.DB.QueryRowContext(ctx,
		`SELECT `+wfRowColumns+` FROM workflows WHERE item_id = ? ORDER BY created_at DESC LIMIT 1`, itemID))
}

func (s *Store) workflowRowByID(ctx context.Context, workflowID string) (wfRow, bool, error) {
	return scanWfRow(s.DB.QueryRowContext(ctx, `SELECT `+wfRowColumns+` FROM workflows WHERE id = ?`, workflowID))
}

func (r wfRow) worktrees() []WorkflowWorktree {
	var out []WorkflowWorktree
	_ = json.Unmarshal([]byte(r.WorktreesJSON), &out)
	return out
}

func (r wfRow) contextLines() []string {
	var out []string
	_ = json.Unmarshal([]byte(r.ContextJSON), &out)
	return out
}

func (s *Store) loadWorkflowRuns(ctx context.Context, workflowID string) ([]wfRunRow, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT id, step_id, round, role, COALESCE(agent_id, ''), state,
		COALESCE(verdict, ''), COALESCE(findings_json, '[]'), COALESCE(review_worktree_id, ''), COALESCE(sha, ''),
		COALESCE(trees_json, ''), auto_retries, created_at, ended_at, COALESCE(error, ''), error_fatal
		FROM workflow_runs WHERE workflow_id = ? ORDER BY round, step_id, role`, workflowID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []wfRunRow
	for rows.Next() {
		var r wfRunRow
		var created int64
		var ended sql.NullInt64
		if err := rows.Scan(&r.ID, &r.StepID, &r.Round, &r.Role, &r.AgentID, &r.State, &r.Verdict, &r.FindingsJSON,
			&r.ReviewWorktreeID, &r.SHA, &r.TreesJSON, &r.AutoRetries, &created, &ended, &r.Error, &r.ErrorFatal); err != nil {
			return nil, err
		}
		r.WorkflowID = workflowID
		r.CreatedAt = db.FromMillis(created)
		if ended.Valid {
			t := db.FromMillis(ended.Int64)
			r.EndedAt = &t
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func toWorkflowRuns(rows []wfRunRow) []workflow.Run {
	out := make([]workflow.Run, len(rows))
	for i, r := range rows {
		out[i] = r.toRun()
	}
	return out
}

func (s *Store) workflowStateFromRow(ctx context.Context, row wfRow, itemKey string) (WorkflowState, error) {
	runs, err := s.loadWorkflowRuns(ctx, row.ID)
	if err != nil {
		return WorkflowState{}, err
	}
	views := make([]WorkflowRunView, len(runs))
	for i, r := range runs {
		v := r.toView()
		if v.AgentID != "" {
			if a, err := s.agentByID(ctx, v.AgentID); err == nil {
				v.AgentName = a.Name
			}
			if ses, err := s.LatestSession(ctx, v.AgentID); err == nil {
				v.AgentSessionState = string(ses.State)
			}
		}
		views[i] = v
	}
	return WorkflowState{ID: row.ID, ItemKey: itemKey, State: row.State, Escalation: row.Escalation,
		Round: row.Round, ExtraRounds: row.ExtraRounds, Runs: views}, nil
}

func (s *Store) workflowStateByID(ctx context.Context, workflowID string) (WorkflowState, bool, error) {
	row, ok, err := s.workflowRowByID(ctx, workflowID)
	if err != nil || !ok {
		return WorkflowState{}, ok, err
	}
	var itemKey string
	if err := s.DB.QueryRowContext(ctx, `SELECT key FROM items WHERE id = ?`, row.ItemID).Scan(&itemKey); err != nil {
		return WorkflowState{}, false, err
	}
	st, err := s.workflowStateFromRow(ctx, row, itemKey)
	return st, true, err
}

// stepFor is defined in checkpoint.go (P8) and reused here unchanged.

// advance is Store.advance (spec B4): under a per-workflow mutex, read
// runs, call workflow.Next and apply the single Action it returns, then try
// to fill any run still waiting (a spawn that errored and was put back, or
// one this call's own Spawn action just inserted).
// It is a no-op once the workflow is no longer 'running' (already resolved,
// or gone).
//
// It never waits for an agent it starts: the launches begin once the lock is
// released, so one that fails at once can advance the workflow again.
func (s *Store) advance(ctx context.Context, workflowID string) error {
	var launches []*launch
	err := s.advanceLocked(ctx, workflowID, func(l *launch) { launches = append(launches, l) })
	for _, l := range launches {
		s.launchInBackground(ctx, l)
	}
	return err
}

// advanceLocked is advance's body. Each agent it adds or retries is handed to
// start, its session committed and its run already naming it.
func (s *Store) advanceLocked(ctx context.Context, workflowID string, start func(*launch)) error {
	lock := lockForWorkflow(workflowID)
	lock.Lock()
	defer lock.Unlock()

	wf, ok, err := s.workflowRowByID(ctx, workflowID)
	if err != nil || !ok || wf.State != "running" {
		return err
	}
	it, err := s.itemByIDForEngine(ctx, wf.ItemID)
	if err != nil {
		return err
	}
	if it.Workflow == nil {
		return fmt.Errorf("advance: %s lost its workflow_json", it.Key)
	}
	runs, err := s.loadWorkflowRuns(ctx, wf.ID)
	if err != nil {
		return err
	}
	runs, err = s.healStrandedActiveRuns(ctx, runs)
	if err != nil {
		return err
	}

	spec, err := s.engineSpec(ctx, it, wf.OwnerAgentID)
	if err != nil {
		return err
	}
	action := workflow.Next(spec, toWorkflowRuns(runs), wf.Round, wf.ExtraRounds)
	if action.Kind != workflow.ActionWait {
		// Every applied action -- including a Spawn that only inserted a
		// 'waiting' row -- touches updated_at, so recoverWorkflows' 30s
		// stall scan (below) never mistakes real, recent progress for a
		// stuck workflow.
		if _, err := s.DB.ExecContext(ctx, `UPDATE workflows SET updated_at = ? WHERE id = ?`,
			db.Millis(s.now()), wf.ID); err != nil {
			return err
		}
	}
	switch action.Kind {
	case workflow.ActionSpawn:
		if err := s.applySpawn(ctx, wf, it, action); err != nil {
			return err
		}
	case workflow.ActionRetryFix:
		if err := s.applyRetryFix(ctx, wf, it, action, start); err != nil {
			return err
		}
	case workflow.ActionAutoRetry:
		if err := s.applyAutoRetry(ctx, wf, action, runs, start); err != nil {
			return err
		}
	case workflow.ActionSucceed:
		if err := s.applySucceed(ctx, wf, it, action, runs); err != nil {
			return err
		}
	case workflow.ActionEscalate:
		if err := s.applyEscalate(ctx, wf, it, action, runs); err != nil {
			return err
		}
	case workflow.ActionWait:
		// Nothing to do: some run for the current step is still
		// waiting/active. Fall through to the waiting-run fill pass below
		// anyway -- it may be exactly what Wait is waiting on.
	}
	if err := s.fillWaitingRuns(ctx, wf.ID, start); err != nil {
		return err
	}
	// A deterministic spawn refusal escalates on this same advance, not on
	// the next trigger (BUG-55): Next turns a fatal failed run into Escalate.
	runs, err = s.loadWorkflowRuns(ctx, wf.ID)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(runs, func(r wfRunRow) bool { return r.State == string(workflow.RunStateFailed) && r.ErrorFatal }) {
		if a := workflow.Next(spec, toWorkflowRuns(runs), wf.Round, wf.ExtraRounds); a.Kind == workflow.ActionEscalate {
			return s.applyEscalate(ctx, wf, it, a, runs)
		}
	}
	return nil
}

// advanceInBackground advances the workflows in order, for a caller that must
// not wait: advance does git work and takes the workflow's lock. A request answers first; the reconcile tick has every other
// agent to look after. advance's per-workflow lock and guarded claims keep it
// exactly-once against every other trigger, and if the daemon dies before it
// ran, recoverWorkflows picks the workflow up from its rows.
func (s *Store) advanceInBackground(ctx context.Context, workflowIDs ...string) {
	if len(workflowIDs) == 0 {
		return
	}
	ctx = context.WithoutCancel(ctx)
	s.advances.Add(1)
	s.go_(func() {
		defer s.advances.Add(-1)
		for _, id := range workflowIDs {
			if err := s.advance(ctx, id); err != nil {
				s.logf("advance %s: %v", id, err)
			}
		}
	})
}

// WaitAdvances blocks until no background advance is running. The daemon calls
// it on shutdown, within its grace period, before the database closes. It polls
// because an advance may start another while it waits, which a WaitGroup forbids.
func (s *Store) WaitAdvances() {
	for s.advances.Load() > 0 {
		time.Sleep(10 * time.Millisecond)
	}
}

// advanceRunning reports that some goroutine is inside advance for workflowID.
func advanceRunning(workflowID string) bool {
	lock := lockForWorkflow(workflowID)
	if !lock.TryLock() {
		return true
	}
	lock.Unlock()
	return false
}

// healStrandedActiveRuns marks an 'active' run 'failed' or 'cancelled' when
// its own agent's latest session is no longer live (Opus review, fix round
// 2, finding 1): a startup failure via watchStartup->failSession, a direct
// swarm_control cancel, or a daemon crash between applyAutoRetry's own
// 'active' claim and its Retry() call all leave the run 'active' with a dead
// session and nothing left to ever advance it -- Next just Waits forever on
// it, and recoverWorkflows' stall scan used to skip any workflow with an
// active run at all, stranded or not. Only a session state that actually
// signals a crash heals it (Failed/Crashed -> failed matches AutoRetry's own
// budget; Cancelled -> cancelled matches Next's immediate escalate for a
// cancelled run); Interrupted (a deliberate pause past its deadline, finding
// 6) and Paused are left untouched, neither is a crash.
func (s *Store) healStrandedActiveRuns(ctx context.Context, runs []wfRunRow) ([]wfRunRow, error) {
	for i := range runs {
		r := &runs[i]
		if r.State != string(workflow.RunStateActive) || r.AgentID == "" {
			continue
		}
		ses, err := s.LatestSession(ctx, r.AgentID)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				continue // no session recorded yet -- a genuine race, not a stranding
			}
			return nil, err
		}
		if ses.State.Live() {
			continue
		}
		var newState string
		switch ses.State {
		case Cancelled:
			newState = string(workflow.RunStateCancelled)
		case Failed, Crashed:
			newState = string(workflow.RunStateFailed)
		case Completed:
			// RetryFix claims the next round before closing the previous
			// session. A crash in that gap leaves this older completed
			// session attached to an active run that never started.
			if !ses.StartedAt.Before(r.CreatedAt) {
				continue
			}
			newState = string(workflow.RunStateFailed)
		default:
			continue
		}
		res, err := s.DB.ExecContext(ctx, `UPDATE workflow_runs SET state = ?, ended_at = ? WHERE id = ? AND state = 'active'`,
			newState, db.Millis(s.now()), r.ID)
		if err != nil {
			return nil, err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			r.State = newState
		}
	}
	return runs, nil
}

// itemByIDForEngine is items.Store.GetTx's read, addressed by id instead of
// key (the engine only ever has the item id off a workflows row).
func (s *Store) itemByIDForEngine(ctx context.Context, itemID string) (items.Item, error) {
	var key string
	if err := s.DB.QueryRowContext(ctx, `SELECT key FROM items WHERE id = ?`, itemID).Scan(&key); err != nil {
		return items.Item{}, err
	}
	return s.Items.Get(ctx, key)
}

// insertWaitingRun inserts a fresh (workflow_id, step_id, round, role) row as
// 'waiting' (no agent yet), reporting whether it was actually inserted:
// ON CONFLICT DO NOTHING against the same UNIQUE key is what makes a
// duplicate advance's Spawn action a no-op (Review Focus 2).
func (s *Store) insertWaitingRun(ctx context.Context, workflowID, stepID string, round int, role, sha string) (bool, error) {
	res, err := s.DB.ExecContext(ctx, `INSERT INTO workflow_runs
		(id, workflow_id, step_id, round, role, state, sha, created_at)
		VALUES (?, ?, ?, ?, ?, 'waiting', NULLIF(?, ''), ?)
		ON CONFLICT(workflow_id, step_id, round, role) DO NOTHING`,
		ids.New("wfr"), workflowID, stepID, round, role, sha, db.Millis(s.now()))
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// applySpawn applies a Spawn action (spec B4): inserts the new run row(s) as
// 'waiting' (idempotent), and for a review step also creates one review
// worktree per rw tree, a set the parallel reviewers share. Actually starting an agent
// is fillWaitingRuns' job, called once by advance after every action.
func (s *Store) applySpawn(ctx context.Context, wf wfRow, it items.Item, action workflow.Action) error {
	spec, err := s.engineSpec(ctx, it, wf.OwnerAgentID)
	if err != nil {
		return err
	}
	step, ok := stepFor(&spec, action.StepID)
	if !ok {
		return fmt.Errorf("advance: workflow step %q not found on %s", action.StepID, it.Key)
	}
	if step.Run != "" {
		return s.tx(ctx, func(tx *sql.Tx) error {
			res, err := tx.ExecContext(ctx, `INSERT INTO workflow_runs
				(id, workflow_id, step_id, round, role, state, created_at)
				VALUES (?, ?, ?, ?, ?, 'waiting', ?)
				ON CONFLICT(workflow_id, step_id, round, role) DO NOTHING`,
				ids.New("wfr"), wf.ID, action.StepID, action.Round, step.Run, db.Millis(s.now()))
			if err != nil {
				return err
			}
			// A Ready item only moves to in_progress once the step's agent has
			// accepted (items.acceptedSince), which WriteCheckpoint does. Trying
			// here is a guaranteed deny that tryTransition would log.
			if n, _ := res.RowsAffected(); n > 0 && it.Status != items.Ready {
				return s.tryTransition(ctx, tx, it.Key, items.InProgress)
			}
			return nil
		})
	}

	for _, role := range action.Roles {
		if _, err := s.insertWaitingRun(ctx, wf.ID, action.StepID, action.Round, role, action.SHA); err != nil {
			return err
		}
	}
	if action.SHA == "" {
		// The reviewed step declared no commit gate (e.g. design-reviewed's
		// designer step, gated on artifact:design instead) -- there is no
		// git sha to check out a review worktree at, and none is needed:
		// the reviewer reads the registered design/research artifact
		// (spec B6 Context), not a worktree. Leave review_worktree_id
		// unset; spawnRunAgent already treats that as "nothing to share".
		return nil
	}
	// One review tree per rw tree the build recorded, shared by every role
	// at (step, round). A row written before that list existed (no JSON)
	// still gets the single tree in review_worktree_id.
	sources, err := s.sourceTrees(ctx, wf.ID, step.Of, action.Round)
	if err != nil {
		return err
	}
	if len(sources) > 0 {
		pending, err := s.rolesMissingReviewTrees(ctx, wf.ID, action.StepID, action.Round, sources)
		if err != nil {
			return err
		}
		if len(pending) == 0 {
			return nil
		}
		trees, err := s.ensureReviewTrees(ctx, wf, action.StepID, action.Round, sources)
		if err != nil {
			return err
		}
		return s.storeReviewTrees(ctx, wf.ID, action.StepID, action.Round, trees)
	}
	// Attach the shared review worktree to every row at (step, round) that
	// doesn't have one yet -- not just whichever roles THIS call happened
	// to insert (fix round 2, finding 3): a crash between insertWaitingRun
	// committing a role's row and this attach step used to leave every
	// PRE-EXISTING role's row permanently without one on replay, since
	// newRoles was empty (every row already existed) and this whole block
	// was skipped entirely -- the reviewer(s) would then spawn with no
	// worktree at all.
	pending, err := s.reviewRolesMissingWorktree(ctx, wf.ID, action.StepID, action.Round)
	if err != nil {
		return err
	}
	if len(pending) == 0 {
		return nil // every role at (step, round) already has one
	}
	wtID, err := s.reviewWorktreeFor(ctx, wf, action.StepID, action.Round, action.SHA)
	if err != nil {
		return err
	}
	for _, role := range pending {
		if _, err := s.DB.ExecContext(ctx, `UPDATE workflow_runs SET review_worktree_id = ?
			WHERE workflow_id = ? AND step_id = ? AND round = ? AND role = ?`,
			wtID, wf.ID, action.StepID, action.Round, role); err != nil {
			return err
		}
	}
	return nil
}

// reviewRolesMissingWorktree returns the roles among (workflowID, stepID,
// round)'s rows that don't have a review_worktree_id yet.
func (s *Store) reviewRolesMissingWorktree(ctx context.Context, workflowID, stepID string, round int) ([]string, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT role FROM workflow_runs
		WHERE workflow_id = ? AND step_id = ? AND round = ? AND review_worktree_id IS NULL`,
		workflowID, stepID, round)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var r string
		if err := rows.Scan(&r); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// repoCandidate is one rw worktree's repo, for picking which repo a review
// worktree reviews when a task spans more than one (first by repo name,
// matching commitGate's own tie-break in checkpoint.go).
type repoCandidate struct{ id, path, name string }

func (s *Store) rwRepoCandidates(ctx context.Context, wts []WorkflowWorktree) ([]repoCandidate, error) {
	var out []repoCandidate
	for _, w := range wts {
		if w.Mode != "rw" {
			continue
		}
		var c repoCandidate
		err := s.DB.QueryRowContext(ctx, `SELECT r.id, r.path, r.name FROM worktrees wt
			JOIN repos r ON r.id = wt.repo_id WHERE wt.id = ?`, w.WorktreeID).Scan(&c.id, &c.path, &c.name)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].name < out[j].name })
	return out, nil
}

// reviewWorktreeFor returns the one review worktree id shared by every
// reviewer of (stepID, round): reused if a sibling reviewer's row already
// has an active one (a removed tree is never reused), else created fresh at sha, owned by the workflow's orchestrator.
func (s *Store) reviewWorktreeFor(ctx context.Context, wf wfRow, stepID string, round int, sha string) (string, error) {
	var existing string
	err := s.DB.QueryRowContext(ctx, `SELECT r.review_worktree_id FROM workflow_runs r
		JOIN worktrees w ON w.id = r.review_worktree_id AND w.state = 'active'
		WHERE r.workflow_id = ? AND r.step_id = ? AND r.round = ? LIMIT 1`,
		wf.ID, stepID, round).Scan(&existing)
	if err == nil && existing != "" {
		if _, lerr := s.liveWorktreePath(ctx, existing); lerr == nil {
			return existing, nil
		}
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	cands, err := s.rwRepoCandidates(ctx, wf.worktrees())
	if err != nil {
		return "", err
	}
	if len(cands) == 0 {
		return "", fmt.Errorf("advance: no rw worktree to review for step %q", stepID)
	}
	repo := cands[0]
	wt, err := s.Worktree.Review(ctx, worktree.CreateInput{RepoID: repo.id, RepoPath: repo.path,
		OwnerAgentID: wf.OwnerAgentID, RootItemID: wf.RootItemID}, sha)
	if err != nil {
		return "", err
	}
	return wt.ID, nil
}

// sourceTrees is every tree the reviewed step recorded on its latest
// completed run at or before round. A review that retries in a later round
// still reads the build that finished earlier (Next's latestRunsFor). Empty
// means that row was written before the list existed: sha alone is the whole
// record.
func (s *Store) sourceTrees(ctx context.Context, workflowID, ofStep string, round int) ([]runTree, error) {
	if ofStep == "" {
		return nil, nil
	}
	var raw string
	err := s.DB.QueryRowContext(ctx, `SELECT COALESCE(trees_json, '') FROM workflow_runs
		WHERE workflow_id = ? AND step_id = ? AND round <= ? AND state = 'completed'
		ORDER BY round DESC, created_at LIMIT 1`, workflowID, ofStep, round).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []runTree
	for _, tree := range (wfRunRow{TreesJSON: raw}).trees() {
		if tree.WorktreeID == "" || tree.SHA == "" {
			continue
		}
		out = append(out, runTree{WorktreeID: tree.WorktreeID, SHA: tree.SHA})
	}
	return out, nil
}

// rolesMissingReviewTrees reports roles at (step, round) that do not yet have
// a live review worktree for every source. A role whose row lists one is not
// pending, so a replay does not create a second checkout.
func (s *Store) rolesMissingReviewTrees(ctx context.Context, workflowID, stepID string, round int, sources []runTree) ([]string, error) {
	runs, err := s.loadWorkflowRuns(ctx, workflowID)
	if err != nil {
		return nil, err
	}
	var pending []string
	for _, run := range runs {
		if run.StepID != stepID || run.Round != round {
			continue
		}
		if !s.reviewTreesReady(ctx, run, sources) {
			pending = append(pending, run.Role)
		}
	}
	return pending, nil
}

func (s *Store) reviewTreesReady(ctx context.Context, run wfRunRow, sources []runTree) bool {
	have := map[string]string{}
	for _, tree := range run.trees() {
		if tree.ReviewWorktreeID != "" {
			have[tree.WorktreeID] = tree.ReviewWorktreeID
		}
	}
	for _, src := range sources {
		if !s.reusableReview(ctx, have[src.WorktreeID], src.SHA) {
			return false
		}
	}
	return len(sources) > 0
}

// ensureReviewTrees returns sources with a live review worktree id each.
// It reuses one this step already recorded, and otherwise creates a new
// checkout, storing that id before it tries the next source. A detached
// tree this step did not record is left alone: an orchestrator's own review
// checkout, or another workflow's, is not this step's to remove.
func (s *Store) ensureReviewTrees(ctx context.Context, wf wfRow, stepID string, round int, sources []runTree) ([]runTree, error) {
	runs, err := s.loadWorkflowRuns(ctx, wf.ID)
	if err != nil {
		return nil, err
	}
	recorded := map[string]string{}
	for _, run := range runs {
		if run.StepID != stepID || run.Round != round {
			continue
		}
		for _, tree := range run.trees() {
			if tree.ReviewWorktreeID != "" {
				recorded[tree.WorktreeID] = tree.ReviewWorktreeID
			}
		}
	}
	out := make([]runTree, len(sources))
	for i, src := range sources {
		out[i] = runTree{WorktreeID: src.WorktreeID, SHA: src.SHA}
		if id := recorded[src.WorktreeID]; s.reusableReview(ctx, id, src.SHA) {
			out[i].ReviewWorktreeID = id
		}
	}
	for i, src := range sources {
		if out[i].ReviewWorktreeID != "" {
			continue
		}
		var repoID, repoPath string
		err := s.DB.QueryRowContext(ctx, `SELECT r.id, r.path FROM worktrees wt
			JOIN repos r ON r.id = wt.repo_id WHERE wt.id = ?`, src.WorktreeID).Scan(&repoID, &repoPath)
		if err != nil {
			return nil, err
		}
		wt, err := s.Worktree.Review(ctx, worktree.CreateInput{RepoID: repoID, RepoPath: repoPath,
			OwnerAgentID: wf.OwnerAgentID, RootItemID: wf.RootItemID}, src.SHA)
		if err != nil {
			return nil, err
		}
		out[i].ReviewWorktreeID = wt.ID
		// Record this checkout before the next one is attempted. Later
		// sources already on the row stay in the list, and review_worktree_id
		// stays the first tree even when this one is not.
		if err := s.storeReviewTrees(ctx, wf.ID, stepID, round, out); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (s *Store) reusableReview(ctx context.Context, id, sha string) bool {
	if id == "" || sha == "" {
		return false
	}
	if _, err := s.liveWorktreePath(ctx, id); err != nil {
		return false
	}
	var detached string
	if err := s.DB.QueryRowContext(ctx, `SELECT COALESCE(detached_sha, '') FROM worktrees WHERE id = ?`, id).Scan(&detached); err != nil {
		return false
	}
	return detached == sha
}

// storeReviewTrees writes the shared review set onto every row at (step,
// round). review_worktree_id stays the first tree in the list, even when the
// tree just created is a later one. A list whose first tree has no checkout
// yet keeps the column as it is and still records the rest.
func (s *Store) storeReviewTrees(ctx context.Context, workflowID, stepID string, round int, trees []runTree) error {
	if len(trees) == 0 {
		return fmt.Errorf("advance: review step %q has no review tree", stepID)
	}
	raw, err := json.Marshal(trees)
	if err != nil {
		return err
	}
	first := trees[0].ReviewWorktreeID
	if first == "" {
		_, err = s.DB.ExecContext(ctx, `UPDATE workflow_runs SET trees_json = ?
			WHERE workflow_id = ? AND step_id = ? AND round = ?`,
			string(raw), workflowID, stepID, round)
		return err
	}
	_, err = s.DB.ExecContext(ctx, `UPDATE workflow_runs SET review_worktree_id = ?, trees_json = ?
		WHERE workflow_id = ? AND step_id = ? AND round = ?`,
		first, string(raw), workflowID, stepID, round)
	return err
}

func reviewTreeIDs(run wfRunRow) []string {
	var ids []string
	seen := map[string]bool{}
	for _, tree := range run.trees() {
		id := tree.ReviewWorktreeID
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		ids = append(ids, id)
	}
	if len(ids) == 0 && run.ReviewWorktreeID != "" {
		ids = append(ids, run.ReviewWorktreeID)
	}
	return ids
}

// oldestWaitingRun returns workflowID's oldest 'waiting' run, or ok=false if
// none.
func (s *Store) oldestWaitingRun(ctx context.Context, workflowID string) (wfRunRow, bool, error) {
	runs, err := s.loadWorkflowRuns(ctx, workflowID)
	if err != nil {
		return wfRunRow{}, false, err
	}
	var best *wfRunRow
	for i := range runs {
		if runs[i].State != string(workflow.RunStateWaiting) {
			continue
		}
		if best == nil || runs[i].CreatedAt.Before(best.CreatedAt) {
			best = &runs[i]
		}
	}
	if best == nil {
		return wfRunRow{}, false, nil
	}
	return *best, true, nil
}

// isSpawnRefusal reports a deterministic Spawn validation refusal (an over-long
// brief, or any other bad_request): retrying the same spawn cannot succeed.
func isSpawnRefusal(err error) bool {
	var ie *items.Error
	return err.Error() == ErrBriefTooLong || (errors.As(err, &ie) && ie.Code == items.CodeBadRequest)
}

// fillWaitingRuns spawns every one of workflowID's waiting runs, oldest
// first. There is no per-owner budget: a spawned agent the global
// max_concurrent_agents pool can't fit yet waits in the global queue
// (spec 2026-09-27-single-agent-limit-live). spawnRunAgent claims its row
// (state waiting -> active) right after Spawn returns an agent, before any
// further side effect, so a concurrent fill can't double-spawn the same row
// and a later Share failure can't strand a live agent with no row pointing
// at it. A Spawn error itself marks the row 'failed' instead of leaving it
// 'waiting' for the stall scan to retry forever; see spawnRunAgent.
func (s *Store) fillWaitingRuns(ctx context.Context, workflowID string, start func(*launch)) error {
	wf, ok, err := s.workflowRowByID(ctx, workflowID)
	if err != nil || !ok {
		return err
	}
	it, err := s.itemByIDForEngine(ctx, wf.ItemID)
	if err != nil {
		return err
	}
	for {
		run, ok, err := s.oldestWaitingRun(ctx, workflowID)
		if err != nil || !ok {
			return err
		}
		spawned, err := s.spawnRunAgent(ctx, wf, it, run, start)
		if err != nil {
			return err
		}
		if !spawned {
			return nil // a concurrent call claimed the row; its advance owns it
		}
	}
}

// spawnRunAgent spawns run's step agent (build or review) and, on success,
// claims the row (agent_id + state -> active). It reports spawned=false,
// nil error when another caller already claimed the row first.
// artifactContextLines is spec B6's Context addition: paths of design/
// research artifacts registered on itemID itself and on the items it
// depends on (registerArtifactAsDaemon, P8, is what writes these rows) --
// how a build step finds the design a designer step already produced.
func (s *Store) artifactContextLines(ctx context.Context, itemID string) ([]string, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT DISTINCT path FROM artifacts
		WHERE kind IN ('design', 'research') AND (item_id = ?
			OR item_id IN (SELECT blocked_by_id FROM item_deps WHERE item_id = ?))
		ORDER BY path`, itemID, itemID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var path string
		if err := rows.Scan(&path); err != nil {
			return nil, err
		}
		out = append(out, path)
	}
	return out, rows.Err()
}

// roundFindingLines renders the latest fix-round findings as brief Context
// lines for a build step at round > 1. Two paths reach it through stepBrief:
// nextRoundBrief, when the same builder starts its next round (applyRetryFix
// also sends it the findings as a message), and a fresh spawn after
// ResumeWorkflow bumped the round, whose first brief is the only place it can
// see them. Reuses the tdd gate's lookup (findFixStepsFor/fixRoundFindings):
// the latest review round before this run, not exactly round-1, so a cancelled
// build in between does not hide the findings.
func (s *Store) roundFindingLines(ctx context.Context, workflowID string, spec *workflow.Spec, buildStepID string, round int) ([]string, error) {
	var findings []workflow.Finding
	for _, fixStep := range findFixStepsFor(spec, buildStepID) {
		if err := s.tx(ctx, func(tx *sql.Tx) error {
			review, ferr := s.fixRoundFindings(ctx, tx, workflowRun{WorkflowID: workflowID, Round: round}, fixStep.ID)
			findings = append(findings, review.Findings...)
			return ferr
		}); err != nil {
			return nil, err
		}
	}
	if len(findings) == 0 {
		return nil, nil
	}
	return []string{"Previous round's review findings:\n" + renderFindings(findings)}, nil
}

// gateDirLines names the directory a step's artifact gate checks, resolved
// from SWARM_HOME, so the agent never has to guess a ~/.swarm path. stepBrief
// appends them to the Workflow section.
func (s *Store) gateDirLines(it items.Item, step workflow.Step) []string {
	var out []string
	for _, g := range step.Gates {
		switch g {
		case workflow.GateArtifactNotes:
			out = append(out, fmt.Sprintf("Write your research notes under %s/ (e.g. %s.md) and list the file in artifacts; a path elsewhere, such as specs/, fails the notes gate.",
				filepath.Join(s.Home, "research", it.RootKey), filepath.Join(s.Home, "research", it.RootKey, it.Key)))
		case workflow.GateArtifactDesign:
			out = append(out, fmt.Sprintf("Write your design file under %s/ and list the file in artifacts.",
				filepath.Join(s.Home, "designs", it.RootKey)))
		}
	}
	return out
}

// stepBrief builds the brief spawnRunAgent hands Spawn for run (identity
// fields are Spawn's), plus the worktrees a run step shares: the rw ones, and in
// a research-only workflow the ro ones too (BUG-236). StartWorkflow's
// preflight calls it too, so the two can't drift.
func (s *Store) stepBrief(ctx context.Context, wf wfRow, it items.Item, run wfRunRow) (BriefInput, []WorkflowWorktree, error) {
	spec, err := s.engineSpec(ctx, it, wf.OwnerAgentID)
	if err != nil {
		return BriefInput{}, nil, err
	}
	step, ok := stepFor(&spec, run.StepID)
	if !ok {
		return BriefInput{}, nil, fmt.Errorf("advance: workflow step %q not found on %s", run.StepID, it.Key)
	}
	artifactLines, err := s.artifactContextLines(ctx, it.ID)
	if err != nil {
		return BriefInput{}, nil, err
	}
	ctxLines := append(append([]string{}, wf.contextLines()...), artifactLines...)
	if step.Run != "" && run.Round > 1 {
		findingLines, err := s.roundFindingLines(ctx, wf.ID, &spec, run.StepID, run.Round)
		if err != nil {
			return BriefInput{}, nil, err
		}
		ctxLines = append(ctxLines, findingLines...)
	}
	brief := BriefForStep(it, spec, run.StepID, run.Round, wf.ExtraRounds, ctxLines)
	// The gate-dir lines go in the Workflow section: RenderBrief truncates
	// Context to fit the cap but never Workflow.
	if lines := s.gateDirLines(it, step); len(lines) > 0 && brief.Workflow != "" {
		brief.Workflow += "\n" + strings.Join(lines, "\n")
	}

	var shared []WorkflowWorktree
	if step.Run != "" {
		for _, w := range wf.worktrees() {
			if w.Mode == "rw" || researchOnly(it.Workflow) {
				shared = append(shared, w)
			}
		}
		wts, err := s.BriefWorktrees(ctx, shared)
		if err != nil {
			return BriefInput{}, nil, err
		}
		brief.Worktrees = wts
	} else if trees := run.trees(); len(trees) > 0 && trees[0].ReviewWorktreeID != "" {
		var list []WorkflowWorktree
		var src []runTree
		for _, tree := range trees {
			if tree.ReviewWorktreeID == "" {
				continue
			}
			list = append(list, WorkflowWorktree{WorktreeID: tree.ReviewWorktreeID, Mode: "ro"})
			src = append(src, tree)
		}
		wts, err := s.BriefWorktrees(ctx, list)
		if err != nil {
			return BriefInput{}, nil, err
		}
		for i := range wts {
			if base, ok := s.sourceBase(ctx, src[i].WorktreeID, wts[i].HeadSHA7); ok {
				wts[i].BaseSHA7 = base
			}
		}
		brief.Worktrees = wts
	} else if run.ReviewWorktreeID != "" {
		wts, err := s.BriefWorktrees(ctx, []WorkflowWorktree{{WorktreeID: run.ReviewWorktreeID, Mode: "ro"}})
		if err != nil {
			return BriefInput{}, nil, err
		}
		// The review tree's own base_sha is the reviewed HEAD (Review
		// stores BaseSHA=head); the honest base is the rw worktree's, in
		// the same repo. Only a base differing from the head is shown.
		// A row with no tree list still has just this one tree.
		if base, ok := s.rwBaseForReview(ctx, wf, run.ReviewWorktreeID); ok {
			for i := range wts {
				wts[i].BaseSHA7 = base
			}
		}
		brief.Worktrees = wts
	} else if it.Type == items.Story {
		wts, err := s.BriefWorktrees(ctx, wf.worktrees())
		if err != nil {
			return BriefInput{}, nil, err
		}
		brief.Worktrees = wts
	}
	return brief, shared, nil
}

// failWaitingRun marks a still-waiting run failed with err (fatal when the
// refusal is deterministic), reporting handled=true so a sibling waiting row
// still gets its own spawn attempt.
func (s *Store) failWaitingRun(ctx context.Context, run wfRunRow, err error) (bool, error) {
	res, uerr := s.DB.ExecContext(ctx, `UPDATE workflow_runs SET state = 'failed', ended_at = ?, error = ?, error_fatal = ?
		WHERE id = ? AND state = 'waiting'`, db.Millis(s.now()), err.Error(), isSpawnRefusal(err), run.ID)
	if uerr != nil {
		return false, uerr
	}
	n, rerr := res.RowsAffected()
	return n > 0, rerr
}

func (s *Store) spawnRunAgent(ctx context.Context, wf wfRow, it items.Item, run wfRunRow, start func(*launch)) (bool, error) {
	spec, err := s.engineSpec(ctx, it, wf.OwnerAgentID)
	if err != nil {
		return false, err
	}
	step, ok := stepFor(&spec, run.StepID)
	if !ok {
		return false, fmt.Errorf("advance: workflow step %q not found on %s", run.StepID, it.Key)
	}
	// A retried review run keeps its review trees; a dead one is swapped on
	// its own, and the live siblings stay. A row that never stored its list
	// (the daemon died after inserting it) reads the sources from the
	// reviewed step. The single review_worktree_id is only for a build row
	// that has no list either.
	if step.Run == "" && run.SHA != "" {
		sources := sourceOnly(run.trees())
		if len(sources) == 0 {
			sources, err = s.sourceTrees(ctx, wf.ID, step.Of, run.Round)
			if err != nil {
				return false, err
			}
		}
		if len(sources) > 0 {
			trees, err := s.ensureReviewTrees(ctx, wf, run.StepID, run.Round, sources)
			if err != nil {
				return false, err
			}
			raw, err := json.Marshal(trees)
			if err != nil {
				return false, err
			}
			if string(raw) != run.TreesJSON || run.ReviewWorktreeID != trees[0].ReviewWorktreeID {
				if err := s.storeReviewTrees(ctx, wf.ID, run.StepID, run.Round, trees); err != nil {
					return false, err
				}
			}
			run.TreesJSON = string(raw)
			run.ReviewWorktreeID = trees[0].ReviewWorktreeID
		} else {
			stale := run.ReviewWorktreeID
			if _, lerr := s.liveWorktreePath(ctx, stale); stale == "" || lerr != nil {
				wtID, err := s.reviewWorktreeFor(ctx, wf, run.StepID, run.Round, run.SHA)
				if err != nil {
					return false, err
				}
				if _, err := s.DB.ExecContext(ctx, `UPDATE workflow_runs SET review_worktree_id = ?
				WHERE workflow_id = ? AND step_id = ? AND round = ?
				AND (review_worktree_id IS NULL OR review_worktree_id = ?)`,
					wtID, wf.ID, run.StepID, run.Round, stale); err != nil {
					return false, err
				}
				run.ReviewWorktreeID = wtID
			}
		}
	}
	brief, shared, err := s.stepBrief(ctx, wf, it, run)
	if err != nil {
		// A named worktree that's gone is a deterministic refusal, like an
		// over-long brief: fail the run so the engine escalates it.
		var ie *items.Error
		if errors.As(err, &ie) && ie.Code == items.CodeBadRequest {
			s.logf("advance: brief %s/%s round %d: %v", run.StepID, run.Role, run.Round, err)
			return s.failWaitingRun(ctx, run, err)
		}
		return false, err
	}

	a, _, err := s.spawn(ctx, SpawnInput{ItemKey: it.Key, Role: Role(run.Role), ParentAgentID: wf.OwnerAgentID,
		Brief: brief}, start)
	if err != nil {
		// Opus review, fix round 2, finding 2: Spawn can return an error
		// AFTER already committing the agent row and its assignment
		// message (agents.go's own startSession/watchStartup failure path
		// -- the agent row exists, but Spawn has no id left to hand back on
		// that path). There is no id here to record, so the row can't be
		// reunited with that orphaned agent; but leaving it 'waiting' would
		// make the stall scan retry Spawn on it every 30s forever, each
		// attempt creating one more orphan. Mark it 'failed' instead (no
		// agent_id): the next advance's Next() sees a failed run with no
		// agent and, via applyAutoRetry's existing AgentID=="" branch,
		// bumps auto_retries and puts it back to 'waiting' -- genuinely
		// counted this time, so repeated failures escalate rather than
		// spawning forever. Reported as spawned=true (not an error): this
		// row is handled, and a sibling waiting row (a parallel reviewer)
		// must still get its own spawn attempt.
		s.logf("advance: spawn %s/%s round %d: %v", run.StepID, run.Role, run.Round, err)
		return s.failWaitingRun(ctx, run, err)
	}

	// Claim the row right away -- before Share -- so a Share error, a
	// crash, or a cancelled ctx between here and the claim below can never
	// leave a live, running agent with no row pointing at it (finding 2):
	// the stall scan would otherwise see this row still 'waiting' and
	// spawn a second builder alongside the first, live one.
	res, err := s.DB.ExecContext(ctx, `UPDATE workflow_runs SET agent_id = ?, state = 'active'
		WHERE id = ? AND state = 'waiting'`, a.ID, run.ID)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	if n == 0 {
		// The row was claimed by a concurrent call between the read and
		// here -- stop this pass; a fresh advance already owns it.
		return false, nil
	}

	for _, w := range shared {
		if err := s.Worktree.Share(ctx, w.WorktreeID, a.ID, w.Mode); err != nil {
			// Logged, not failed (finding 2): the row is already claimed
			// and the agent is already running -- a worktree it can't
			// reach is a lesser failure than stranding or duplicating the
			// whole run over it.
			s.logf("advance: share %s with %s: %v", w.WorktreeID, a.Name, err)
		}
	}
	if step.Run == "" {
		for _, id := range reviewTreeIDs(run) {
			if err := s.Worktree.Share(ctx, id, a.ID, "ro"); err != nil {
				s.logf("advance: share %s with %s: %v", id, a.Name, err)
			}
		}
	}
	// BUG-23: the brief cap collapsed Context (resume notes, previous
	// round's findings) to a pointer; deliver the full lines instead.
	if strings.Contains(a.Brief, contextTruncated) {
		if err := s.deliverNote(ctx, a.ID, contextNote(brief.Context)); err != nil {
			return true, err
		}
	}

	return true, nil

}

// applyRetryFix applies a RetryFix action (spec B4): bumps workflows.round
// (guarded by the pre-bump round, so a duplicate advance is a no-op),
// inserts the retried build step's new-round run row, moves the task back
// InReview -> InProgress, retries the SAME builder agent with the rendered
// findings as an assignment update, and releases+removes the finished
// round's review worktree(s).
func (s *Store) applyRetryFix(ctx context.Context, wf wfRow, it items.Item, action workflow.Action, start func(*launch)) error {
	spec, err := s.engineSpec(ctx, it, wf.OwnerAgentID)
	if err != nil {
		return err
	}
	step, ok := stepFor(&spec, action.StepID)
	if !ok {
		return fmt.Errorf("advance: workflow step %q not found on %s", action.StepID, it.Key)
	}
	prevAgentID, err := s.runAgentIDAt(ctx, wf.ID, action.StepID, wf.Round)
	if err != nil {
		return err
	}
	var prev Agent
	if prevAgentID != "" {
		prev, err = s.agentByID(ctx, prevAgentID)
		if err != nil {
			if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			prevAgentID = ""
		}
	}
	// The builder keeps its agent row, so its stored brief is rebuilt from the
	// item as it is now (BUG-295). A failure never holds the round back: the
	// builder keeps the old brief and is told to read the item.
	note := renderFindings(action.Findings)
	var brief, briefContext string
	if prevAgentID != "" {
		brief, briefContext, err = s.nextRoundBrief(ctx, wf, it, action, step.Run, prev)
		if err != nil {
			s.logf("applyRetryFix: rebuild brief of %s for round %d: %v", prev.Name, action.Round, err)
			note += fmt.Sprintf("\n\nThis is round %d. Your brief is still an earlier round's: read the current units and verify list with swarm_read %s.",
				action.Round, it.Key)
		}
	}
	if briefContext != "" && len(action.Findings) > 0 {
		note = "" // the context carries the findings already
	}
	// The round and its already-bound run are one durable transition. A
	// crash cannot expose a new round with a missing or unowned builder, nor
	// one whose builder still holds the previous round's brief.
	inserted := false
	err = s.tx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE workflows SET round = ?, updated_at = ? WHERE id = ? AND round = ?`,
			action.Round, db.Millis(s.now()), wf.ID, wf.Round)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return nil
		}
		state := "active"
		if prevAgentID == "" {
			state = "waiting"
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO workflow_runs
			(id, workflow_id, step_id, round, role, agent_id, state, created_at)
			VALUES (?, ?, ?, ?, ?, NULLIF(?, ''), ?, ?)`,
			ids.New("wfr"), wf.ID, action.StepID, action.Round, step.Run, prevAgentID, state, db.Millis(s.now()))
		if err != nil {
			return err
		}
		if brief != "" {
			if err := s.replaceBrief(ctx, tx, prev, brief, briefContext); err != nil {
				return err
			}
		}
		inserted = true
		return s.tryTransition(ctx, tx, it.Key, items.InProgress)
	})
	if err != nil {
		return err
	}
	if !inserted {
		return nil
	}
	if prevAgentID != "" {
		// USER DIRECTIVE: never spawn a fresh builder while the old
		// one's session is still live. Close it out ourselves first --
		// the same way the daemon already ends a completed session
		// (resolveAlive's killCompletedAfter path: kill the pane, mark
		// the session terminal) -- so Retry can act on it immediately.
		// No fallback to a fresh spawn here: once closed, Retry must
		// succeed (an error now is a real failure, not a timing gap).
		if err := s.closeSessionForRetry(ctx, prev); err != nil {
			s.logf("applyRetryFix: closeSessionForRetry %s: %v", prev.Name, err)
			return err
		}
		if _, err := s.retry(ctx, prev.Name, note, "", "", start); err != nil {
			// The session is already closed (retryable); this is a
			// genuine Retry failure (a fallback preflight, or the
			// retried attempt's own startSession failing to start),
			// not the "still live" case above. Leaving the round's row
			// silently 'waiting' would violate the directive just the
			// same as the removed fallback did: fillWaitingRuns'
			// generic path doesn't know this row was ever meant for
			// prevAgentID and would spawn an unrelated fresh agent for
			// it on the very next advance. Mark it 'failed' instead --
			// same pattern applyAutoRetry's own Retry-failure fallback
			// uses -- so Next's ordinary crash handling (AutoRetry
			// while budget remains, then Escalate) owns it instead.
			if _, uerr := s.DB.ExecContext(ctx, `UPDATE workflow_runs SET state = 'failed', ended_at = ?
					WHERE workflow_id = ? AND step_id = ? AND round = ? AND role = ? AND state = 'active'`,
				db.Millis(s.now()), wf.ID, action.StepID, action.Round, step.Run); uerr != nil {
				return uerr
			}
			s.logf("advance: retry fix %s: %v", prev.Name, err)
		}
	}

	// wf.Round (the pre-bump round, captured before the UPDATE above) is the
	// finished round whose review(s) triggered this retry.
	for _, fixStep := range findFixStepsFor(&spec, action.StepID) {
		if err := s.removeReviewWorktrees(ctx, wf, fixStep.ID, wf.Round); err != nil {
			s.logf("advance: remove review worktree for %s round %d: %v", fixStep.ID, wf.Round, err)
		}
	}
	return nil
}

// nextRoundBrief renders builder a's brief for action's round the way a fresh
// spawn would, under a's own name and parent. contextText is the full Context as an
// update when the cap cut it out of the brief, else "". Text the user added at a
// restart or handoff survives because appendTaskDescription also adds it to the
// item's description. The exception: when that write failed (it is logged), the
// text is only in the stored brief, and this rebuild drops it.
func (s *Store) nextRoundBrief(ctx context.Context, wf wfRow, it items.Item, action workflow.Action, role string, a Agent) (brief, contextText string, err error) {
	in, _, err := s.stepBrief(ctx, wf, it, wfRunRow{StepID: action.StepID, Role: role, Round: action.Round})
	if err != nil {
		return "", "", err
	}
	parent := ""
	if a.ParentAgentID != "" {
		p, err := s.agentByID(ctx, a.ParentAgentID)
		if err != nil {
			return "", "", err
		}
		parent = p.Name
	}
	if err := setBriefIdentity(&in, it, role, it.RootKey, parent); err != nil {
		return "", "", err
	}
	in.Name = a.Name
	if brief, err = RenderBrief(in); err != nil {
		return "", "", err
	}
	if strings.Contains(brief, contextTruncated) {
		contextText = contextNote(in.Context)
	}
	return brief, contextText, nil
}

// replaceBrief stores a's new brief and, when given, enqueues the context it
// points to. Copies of the old brief and context a never acknowledged are
// retired, or its next session would be sent both versions.
func (s *Store) replaceBrief(ctx context.Context, tx *sql.Tx, a Agent, brief, contextText string) error {
	if _, err := tx.ExecContext(ctx, `UPDATE agents SET brief = ? WHERE id = ?`, brief, a.ID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE messages SET state = 'acked', acked_at = ?
		WHERE to_agent_id = ? AND state <> 'acked' AND (kind = 'assignment'
			OR kind = 'assignment_update' AND json_extract(payload_json, '$.note') LIKE ? || '%')`,
		db.Millis(s.now()), a.ID, contextNotePrefix); err != nil {
		return err
	}
	if contextText == "" {
		return nil
	}
	return s.enqueueNote(ctx, tx, a, contextText)
}

// closeSessionForRetry ends a's current session synchronously if it's still
// live -- the user directive: a fix round must never spawn a fresh builder
// while the old one's session is still live. Mirrors resolveAlive's own
// killCompletedAfter path (kill the pane, mark the session terminal) rather
// than waiting for reconcile's own tick to get there asynchronously, so
// Retry (which requires a retryableStates session) can act immediately. A
// no-op when the session is already terminal.
func (s *Store) closeSessionForRetry(ctx context.Context, a Agent) error {
	ses, err := s.LatestSession(ctx, a.ID)
	if err != nil {
		return err
	}
	if !ses.State.Live() {
		return nil
	}
	if err := s.Tmux.Kill(ctx, ses.TmuxName); err != nil {
		return err
	}
	return s.SetSessionState(ctx, ses.ID, Completed)
}

// runAgentIDAt returns (workflowID, stepID)'s agent_id at exactly round, or
// "" if that (step, round) has no row -- a RetryFix retries the SAME
// builder agent at its just-finished round, it never spawns a new one.
func (s *Store) runAgentIDAt(ctx context.Context, workflowID, stepID string, round int) (string, error) {
	var id string
	err := s.DB.QueryRowContext(ctx, `SELECT COALESCE(agent_id, '') FROM workflow_runs
		WHERE workflow_id = ? AND step_id = ? AND round = ?`, workflowID, stepID, round).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}

// removeReviewWorktrees releases every reviewer's reservation and removes
// the (deduplicated) review worktree(s) recorded on (workflowID, stepID,
// round)'s runs. trees_json names every tree; a row written before that
// column names only review_worktree_id.
func (s *Store) removeReviewWorktrees(ctx context.Context, wf wfRow, stepID string, round int) error {
	rows, err := s.DB.QueryContext(ctx, `SELECT COALESCE(review_worktree_id, ''), COALESCE(agent_id, ''), state,
		COALESCE(trees_json, '') FROM workflow_runs
		WHERE workflow_id = ? AND step_id = ? AND round = ?`, wf.ID, stepID, round)
	if err != nil {
		return err
	}
	var found []struct{ wt, agent string }
	runActive := map[string]bool{} // agent -> its run here has not reported
	for rows.Next() {
		var col, agent, state, trees string
		if err := rows.Scan(&col, &agent, &state, &trees); err != nil {
			rows.Close()
			return err
		}
		runActive[agent] = state == string(workflow.RunStateActive)
		for _, id := range reviewTreeIDs(wfRunRow{ReviewWorktreeID: col, TreesJSON: trees}) {
			found = append(found, struct{ wt, agent string }{id, agent})
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	rows.Close()
	// A tree an agent still running its review holds stays: releasing its lease
	// and removing the directory would pull the files out from under it. A
	// reviewer that already reported keeps its session open but no longer reads.
	held := map[string]bool{}
	for _, r := range found {
		if r.agent == "" || !runActive[r.agent] {
			continue
		}
		if ses, err := s.LatestSession(ctx, r.agent); err == nil && ses.State.Live() {
			held[r.wt] = true
		}
	}
	kept := found[:0]
	for _, r := range found {
		if !held[r.wt] {
			kept = append(kept, r)
		}
	}
	return s.releaseAndRemove(ctx, wf, kept)
}

func (s *Store) releaseAndRemove(ctx context.Context, wf wfRow, found []struct{ wt, agent string }) error {
	seen := map[string]bool{}
	for _, r := range found {
		if r.agent != "" {
			if err := s.Worktree.Release(ctx, r.wt, r.agent); err != nil {
				return err
			}
		}
		if seen[r.wt] {
			continue
		}
		seen[r.wt] = true
		if err := s.ReleaseStaleReservations(ctx, r.wt); err != nil {
			return err
		}
		if _, err := s.Worktree.Remove(ctx, r.wt, wf.OwnerAgentID); err != nil {
			// A dirty/unmerged review worktree is retained by design
			// (worktree.Remove's own §12.2 policy); log, don't fail the
			// action that already committed.
			s.logf("advance: remove review worktree %s: %v", r.wt, err)
		}
	}
	return nil
}

// renderFindings is spec B4's Retry note: every reviewer's findings,
// grouped by reviewer, as "[severity] file:line summary" (action.Findings
// already arrives grouped and sorted -- internal/workflow's own
// mergeFindings).
func renderFindings(findings []workflow.Finding) string {
	if len(findings) == 0 {
		return "Changes requested; see the workflow's checkpoints for detail."
	}
	var b strings.Builder
	last := ""
	for _, f := range findings {
		if f.Reviewer != last {
			if last != "" {
				b.WriteString("\n")
			}
			fmt.Fprintf(&b, "%s:\n", f.Reviewer)
			last = f.Reviewer
		}
		loc := f.File
		if f.Line > 0 {
			loc = fmt.Sprintf("%s:%d", f.File, f.Line)
		}
		fmt.Fprintf(&b, "[%s] %s %s\n", f.Severity, loc, f.Summary)
	}
	return strings.TrimRight(b.String(), "\n")
}

// applyAutoRetry applies an AutoRetry action (spec B4): retries the crashed
// run's SAME agent with a resume note, bumping auto_retries -- guarded by
// the run still being 'failed', so a duplicate advance is a no-op. If the
// run never got an agent id in the first place (a prior spawn attempt
// errored before Spawn returned one), it goes back to 'waiting' instead so
// the next fillWaitingRuns pass spawns it fresh.
func (s *Store) applyAutoRetry(ctx context.Context, wf wfRow, action workflow.Action, runs []wfRunRow, start func(*launch)) error {
	if action.Run == nil {
		return nil
	}
	var row *wfRunRow
	for i := range runs {
		r := runs[i]
		if r.StepID == action.Run.StepID && r.Round == action.Run.Round && r.Role == action.Run.Role {
			row = &runs[i]
			break
		}
	}
	if row == nil || row.State != string(workflow.RunStateFailed) {
		return nil
	}
	if row.AgentID == "" {
		res, err := s.DB.ExecContext(ctx, `UPDATE workflow_runs SET state = 'waiting', auto_retries = auto_retries + 1, error = NULL, error_fatal = 0
			WHERE id = ? AND state = 'failed'`, row.ID)
		if err != nil {
			return err
		}
		_, err = res.RowsAffected()
		return err
	}
	a, err := s.agentByID(ctx, row.AgentID)
	if err != nil {
		return err
	}
	res, err := s.DB.ExecContext(ctx, `UPDATE workflow_runs SET state = 'active', auto_retries = auto_retries + 1
		WHERE id = ? AND state = 'failed'`, row.ID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil
	}
	sessionState := "failed"
	if ses, err := s.LatestSession(ctx, a.ID); err == nil {
		sessionState = string(ses.State)
	}
	note := fmt.Sprintf("Your previous session ended without finishing (%s). Resume from your last checkpoint.", sessionState)
	if _, err := s.retry(ctx, a.Name, note, "", "", start); err != nil {
		// The row is already claimed 'active' above (the idempotency guard
		// against a concurrent duplicate advance); a Retry() failure here
		// (fallback preflight, missing adapter -- the tmux duplicate-session
		// cause is closed by WriteCheckpoint's own pane kill, but Retry()
		// can still fail for other reasons) must not leave it stuck there
		// with no live session and nothing to resolveDead/recoverWorkflows
		// it -- fall back to 'failed' (auto_retries already incremented) so
		// the next advance either retries again or, once the budget is
		// spent, escalates instead of hanging forever.
		if _, uerr := s.DB.ExecContext(ctx, `UPDATE workflow_runs SET state = 'failed' WHERE id = ?`, row.ID); uerr != nil {
			return uerr
		}
		s.logf("advance: auto-retry %s: %v", a.Name, err)
	}
	return nil
}

// runViews is one workflow_succeeded relay payload's "runs" field (spec B4).
func runViews(rows []wfRunRow) []map[string]any {
	out := make([]map[string]any, len(rows))
	for i, r := range rows {
		out[i] = map[string]any{"step": r.StepID, "round": r.Round, "role": r.Role, "agent": r.AgentID, "state": r.State}
		if r.Verdict != "" {
			out[i]["verdict"] = r.Verdict
		}
	}
	return out
}

// lastFindings collects every finding recorded at the highest round among
// runs -- the "most recent findings" a workflow_escalated relay reports.
func lastFindings(runs []wfRunRow) []workflow.Finding {
	maxRound := 0
	for _, r := range runs {
		if r.Round > maxRound {
			maxRound = r.Round
		}
	}
	var out []workflow.Finding
	for _, r := range runs {
		if r.Round == maxRound {
			out = append(out, r.findings()...)
		}
	}
	return out
}

// applySucceed applies a Succeed action (spec B4): flips the workflow
// 'running' -> 'succeeded' (guarded, so a duplicate advance relays nothing
// a first call already sent -- Review Focus 5), moves the task to Done as
// the daemon, relays workflow_succeeded to the owner, and removes every
// review worktree.
func (s *Store) applySucceed(ctx context.Context, wf wfRow, it items.Item, action workflow.Action, runs []wfRunRow) error {
	var relayed bool
	err := s.tx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE workflows SET state = 'succeeded', updated_at = ? WHERE id = ? AND state = 'running'`,
			db.Millis(s.now()), wf.ID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return nil
		}
		if _, err := s.Items.TransitionTx(ctx, tx, it.Key, items.Done, items.Daemon()); err != nil {
			var ie *items.Error
			if !(errors.As(err, &ie) && ie.Code == items.CodeTransitionDenied) {
				return err
			}
			s.logf("advance: %s stayed put moving to Done: %v", it.Key, err)
		}
		payload, err := json.Marshal(map[string]any{"event": "workflow_succeeded", "item": it.Key,
			"sha": action.SHA, "rounds": wf.Round, "runs": runViews(runs)})
		if err != nil {
			return err
		}
		if _, err := s.enqueue(ctx, tx, Message{Kind: "relay", Origin: "daemon", ToAgentID: wf.OwnerAgentID,
			RootItemID: wf.RootItemID, ItemID: it.ID, Payload: payload}); err != nil {
			return err
		}
		relayed = true
		return nil
	})
	if err != nil || !relayed {
		return err
	}
	return s.removeAllReviewWorktrees(ctx, wf, runs)
}

// applyEscalate applies an Escalate action (spec B4): flips the workflow
// 'running' -> 'escalated' (guarded the same way applySucceed's is),
// relays workflow_escalated and raises the workflow.escalated notification.
func (s *Store) applyEscalate(ctx context.Context, wf wfRow, it items.Item, action workflow.Action, runs []wfRunRow) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE workflows SET state = 'escalated', escalation = ?, updated_at = ?
			WHERE id = ? AND state = 'running'`, action.Reason, db.Millis(s.now()), wf.ID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return nil
		}
		// A failed retry can exhaust the budget while its agent row still
		// says active. Such a child blocks descendant checks and worktree
		// reclaim even though it has no running session.
		if _, err := tx.ExecContext(ctx, `UPDATE agents SET state = 'finished', finished_at = ?
			WHERE state = 'active' AND id IN
			(SELECT agent_id FROM workflow_runs WHERE workflow_id = ? AND state = 'failed' AND agent_id IS NOT NULL)
			AND NOT EXISTS (SELECT 1 FROM sessions se WHERE se.agent_id = agents.id
				AND se.state IN ('spawning','running','pause_requested','quiescing','stopping'))`,
			db.Millis(s.now()), wf.ID); err != nil {
			return err
		}
		// A retired child must give up every shared worktree reservation in
		// the same transaction as its agent state change. Reclaim excludes
		// another agent's unreleased reservation even after that agent ends.
		if _, err := tx.ExecContext(ctx, `UPDATE worktree_reservations SET released_at = ?
			WHERE released_at IS NULL AND agent_id IN (
				SELECT a.id FROM agents a JOIN workflow_runs r ON r.agent_id = a.id
				WHERE r.workflow_id = ? AND r.state = 'failed' AND a.state = 'finished'
				AND NOT EXISTS (SELECT 1 FROM sessions se WHERE se.agent_id = a.id
					AND se.state IN ('spawning','running','pause_requested','quiescing','stopping')))`,
			db.Millis(s.now()), wf.ID); err != nil {
			return err
		}
		payload, err := json.Marshal(map[string]any{"event": "workflow_escalated", "item": it.Key,
			"reason": action.Reason, "round": wf.Round, "last_findings": lastFindings(runs)})
		if err != nil {
			return err
		}
		if _, err := s.enqueue(ctx, tx, Message{Kind: "relay", Origin: "daemon", ToAgentID: wf.OwnerAgentID,
			RootItemID: wf.RootItemID, ItemID: it.ID, Payload: payload}); err != nil {
			return err
		}
		return s.notify(ctx, tx, NotifyInput{Kind: "workflow.escalated", ItemKey: it.Key,
			Args: map[string]string{"KEY": it.Key, "reason": action.Reason}})
	})
}

// OnStoryReadyForReview is the items.Store.StoryReadyForReview hook: every task
// of a story is Done and the story has an after_tasks review workflow. The daemon relays
// story_ready_for_review to the orchestrator (spec B8).
func (s *Store) OnStoryReadyForReview(ctx context.Context, tx *sql.Tx, story items.Item) error {
	var runningOrSucceeded int
	err := tx.QueryRowContext(ctx, `SELECT 1 FROM workflows WHERE item_id = ? AND state IN ('running', 'succeeded') LIMIT 1`, story.ID).Scan(&runningOrSucceeded)
	if err == nil {
		return nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}

	var alreadyRelayed int
	err = tx.QueryRowContext(ctx, `SELECT 1 FROM messages WHERE kind = 'relay' AND item_id = ?
		AND json_extract(payload_json, '$.event') = 'story_ready_for_review'
		AND created_at >= COALESCE((SELECT MAX(created_at) FROM workflows WHERE item_id = ?), 0) LIMIT 1`,
		story.ID, story.ID).Scan(&alreadyRelayed)
	if err == nil {
		return nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}

	var orchID string
	err = tx.QueryRowContext(ctx, `SELECT id FROM agents WHERE root_item_id = ? AND role = 'orchestrator' AND state = 'active'
		ORDER BY created_at DESC LIMIT 1`, story.RootID).Scan(&orchID)
	if errors.Is(err, sql.ErrNoRows) {
		err = tx.QueryRowContext(ctx, `SELECT id FROM agents WHERE root_item_id = ? AND role = 'orchestrator'
			ORDER BY created_at DESC LIMIT 1`, story.RootID).Scan(&orchID)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}

	payload, err := json.Marshal(map[string]any{
		"event": "story_ready_for_review",
		"story": story.Key,
		"item":  story.Key,
	})
	if err != nil {
		return err
	}
	_, err = s.enqueue(ctx, tx, Message{
		Kind:       "relay",
		Origin:     "daemon",
		ToAgentID:  orchID,
		RootItemID: story.RootID,
		ItemID:     story.ID,
		Payload:    payload,
	})
	return err
}

// advanceWaitingForOwner triggers advance for every 'running' workflow
// owned by ownerAgentID that has at least one 'waiting' run (spec B4
// Triggers: any child of the owner finishing re-triggers advance, which
// retries a 'waiting' row a failed spawn left behind; oldest first), fix
// round 2, finding 7: a slot freeing here must go to whichever sibling
// workflow has been waiting longest, not whichever one this DISTINCT
// happened to list first.
func (s *Store) advanceWaitingForOwner(ctx context.Context, ownerAgentID string) error {
	ids, err := s.queryIDs(ctx, `SELECT w.id FROM workflows w
		JOIN workflow_runs r ON r.workflow_id = w.id
		WHERE w.owner_agent_id = ? AND w.state = 'running' AND r.state = 'waiting'
		GROUP BY w.id ORDER BY MIN(r.created_at)`, ownerAgentID)
	if err != nil {
		return err
	}
	var free []string
	for _, id := range ids {
		if advanceRunning(id) {
			// Its own turn, or the workflows after it would wait for its launch.
			s.advanceInBackground(ctx, id)
			continue
		}
		free = append(free, id)
	}
	s.advanceInBackground(ctx, free...)
	return nil
}

// stallThreshold is spec B4's crash-recovery window (see recoverWorkflows).
const stallThreshold = 30 * time.Second

// recoverWorkflows is the reconcile loop's stall-recovery scan (spec B4):
// every 'running' workflow that has at least one run recorded, none of
// which is 'waiting' or 'active' (nothing left for it to be doing), and
// whose own updated_at is older than stallThreshold gets a fresh advance --
// the daemon-restart gap between a checkpoint's commit and the advance()
// call that should have followed it.
func (s *Store) recoverWorkflows(ctx context.Context) error {
	// Only 'active' excludes -- not 'waiting' too (fix round 1, finding 6):
	// a workflow with an active run is genuinely in flight (its own
	// checkpoint/crash trigger will advance it), but a 'waiting' row with
	// nothing active is exactly the stranded case this scan exists to
	// catch -- e.g. the slot-release trigger that should have picked it up
	// never fired (its owner's last other child finished before this
	// workflow's own run went 'waiting', so no later slot ever freed).
	//
	// The exclusion itself narrowed further in fix round 2 (finding 1): an
	// 'active' run only means "genuinely in flight" while its own agent's
	// session is actually still live. A stranded active run (dead session,
	// nothing left to trigger it) used to hide its whole workflow from this
	// scan forever; now only a LIVE session's active run does. advance()'s
	// own healStrandedActiveRuns call (run under this same scan's advance,
	// right below) is what actually resolves a stranded run once this scan
	// stops excluding its workflow.
	ids, err := s.queryIDs(ctx, `SELECT w.id FROM workflows w
		WHERE w.state = 'running' AND w.updated_at < ?
			AND EXISTS (SELECT 1 FROM workflow_runs r WHERE r.workflow_id = w.id)
			AND NOT EXISTS (
				SELECT 1 FROM workflow_runs r
				JOIN sessions se ON se.agent_id = r.agent_id
				WHERE r.workflow_id = w.id AND r.state = 'active'
					AND se.id = (SELECT id FROM sessions WHERE agent_id = r.agent_id ORDER BY attempt DESC LIMIT 1)
					AND se.state IN ('spawning','running','pause_requested','quiescing','stopping'))`,
		db.Millis(s.now().Add(-stallThreshold)))
	if err != nil {
		return err
	}
	// A workflow whose advance is running is not stalled.
	s.advanceInBackground(ctx, slices.DeleteFunc(ids, advanceRunning)...)
	return nil
}

// BriefWorktrees resolves wts (worktree id + mode) into the BriefWorktree
// header lines Spawn's brief renders (spec B6: "fixes today's never-
// populated brief worktree header").
func (s *Store) BriefWorktrees(ctx context.Context, wts []WorkflowWorktree) ([]BriefWorktree, error) {
	out := make([]BriefWorktree, 0, len(wts))
	for _, w := range wts {
		id, err := s.ResolveWorktreeRef(ctx, w.WorktreeID)
		if err != nil {
			return nil, err
		}
		if _, err := s.checkWorktreePath(ctx, id, false); err != nil {
			return nil, err
		}
		var repo, path, branch, base, detached string
		err = s.DB.QueryRowContext(ctx, `SELECT r.name, wt.path, COALESCE(wt.branch, ''), COALESCE(wt.base_sha, ''),
			COALESCE(wt.detached_sha, '')
			FROM worktrees wt JOIN repos r ON r.id = wt.repo_id WHERE wt.id = ?`, id).Scan(&repo, &path, &branch, &base, &detached)
		if err != nil {
			return nil, err
		}
		head := detached
		if head == "" {
			head = base
		}
		out = append(out, BriefWorktree{Repo: repo, Path: path, Branch: branch, BaseSHA7: workflow.SHA7(base),
			HeadSHA7: workflow.SHA7(head), Mode: w.Mode})
	}
	return out, nil
}

// sourceBase is the base of the rw worktree a review tree was checked out
// from, when it differs from the reviewed head. The review tree's own base
// is that head.
func (s *Store) sourceBase(ctx context.Context, sourceID, head7 string) (string, bool) {
	var base string
	if err := s.DB.QueryRowContext(ctx, `SELECT COALESCE(base_sha, '') FROM worktrees WHERE id = ?`, sourceID).Scan(&base); err != nil || base == "" {
		return "", false
	}
	if b7 := workflow.SHA7(base); b7 != head7 {
		return b7, true
	}
	return "", false
}

func sourceOnly(trees []runTree) []runTree {
	out := make([]runTree, 0, len(trees))
	for _, tree := range trees {
		if tree.WorktreeID == "" || tree.SHA == "" {
			continue
		}
		out = append(out, runTree{WorktreeID: tree.WorktreeID, SHA: tree.SHA})
	}
	return out
}

// rwBaseForReview returns the base_sha7 of the workflow's rw worktree in
// the same repo as the review tree, when it is known and differs from the
// reviewed HEAD. A review tree's own base_sha is always its HEAD (Review
// stores BaseSHA=head so sweeps can rely on it), so without this lookup the
// brief would print the head as its own base.
func (s *Store) rwBaseForReview(ctx context.Context, wf wfRow, reviewWTID string) (string, bool) {
	var repoID, detached, base string
	if err := s.DB.QueryRowContext(ctx, `SELECT repo_id, COALESCE(detached_sha, ''), COALESCE(base_sha, '')
		FROM worktrees WHERE id = ?`, reviewWTID).Scan(&repoID, &detached, &base); err != nil {
		return "", false
	}
	head := detached
	if head == "" {
		head = base
	}
	head7 := workflow.SHA7(head)
	for _, w := range wf.worktrees() {
		if w.Mode != "rw" {
			continue
		}
		var rwRepo, rwBase string
		if err := s.DB.QueryRowContext(ctx, `SELECT repo_id, COALESCE(base_sha, '') FROM worktrees WHERE id = ?`,
			w.WorktreeID).Scan(&rwRepo, &rwBase); err != nil || rwRepo != repoID || rwBase == "" {
			continue
		}
		if b7 := workflow.SHA7(rwBase); b7 != head7 {
			return b7, true
		}
	}
	return "", false
}

// stepRunOf reports the workflow, and the state and round of agentID's latest
// workflow run, or ok=false when the agent is not a workflow step agent.
func (s *Store) stepRunOf(ctx context.Context, agentID string) (wf wfRow, runState string, runRound int, ok bool, err error) {
	var workflowID string
	err = s.DB.QueryRowContext(ctx, `SELECT r.workflow_id, r.state, r.round FROM workflow_runs r
		JOIN workflows w ON w.id = r.workflow_id WHERE r.agent_id = ?
		ORDER BY w.created_at DESC, r.round DESC, r.created_at DESC LIMIT 1`, agentID).Scan(&workflowID, &runState, &runRound)
	if errors.Is(err, sql.ErrNoRows) {
		return wfRow{}, "", 0, false, nil
	}
	if err != nil {
		return wfRow{}, "", 0, false, err
	}
	wf, ok, err = s.workflowRowByID(ctx, workflowID)
	return wf, runState, runRound, ok, err
}

// stepRetryTarget reports the workflow whose escalation agent a's own
// cancelled or failed run caused, i.e. the case retryThroughWorkflow restarts.
func (s *Store) stepRetryTarget(ctx context.Context, a Agent) (wfRow, bool, error) {
	wf, runState, runRound, isStep, err := s.stepRunOf(ctx, a.ID)
	if err != nil || !isStep {
		return wfRow{}, false, err
	}
	// The run must be in the workflow's current round: an agent from an earlier
	// round was already restarted, and retrying it would grant a further round.
	if wf.State != "escalated" || runRound != wf.Round ||
		(runState != string(workflow.RunStateCancelled) && runState != string(workflow.RunStateFailed)) {
		return wfRow{}, false, nil
	}
	return wf, true, nil
}

// StepRetryable reports whether swarm_control retry on a would restart its
// workflow step, so the board offers Retry for a cancelled step agent only
// when the Store would accept it.
func (s *Store) StepRetryable(ctx context.Context, a Agent) bool {
	_, ok, err := s.stepRetryTarget(ctx, a)
	return err == nil && ok
}

// retryThroughWorkflow is swarm_control retry for a workflow step agent whose
// own cancelled or failed run escalated its workflow (BUG-173, BUG-174). A
// bare Retry would leave a live agent with no active run row for its
// checkpoints to land on, so the retry is a workflow resume (decision retry,
// the note carried into the restarted step's brief): the engine claims the
// run and starts the step. ok=false means this agent isn't in that state and
// the caller falls through to the ordinary retry rules.
func (s *Store) retryThroughWorkflow(ctx context.Context, a Agent, note string) (Agent, bool, error) {
	wf, ok, err := s.stepRetryTarget(ctx, a)
	if err != nil || !ok {
		return Agent{}, false, err
	}
	owner, err := s.agentByID(ctx, wf.OwnerAgentID)
	if err != nil {
		return Agent{}, false, err
	}
	var itemKey string
	if err := s.DB.QueryRowContext(ctx, `SELECT key FROM items WHERE id = ?`, wf.ItemID).Scan(&itemKey); err != nil {
		return Agent{}, false, err
	}
	if _, err := s.ResumeWorkflow(ctx, owner, ResumeWorkflowInput{ItemKey: itemKey, Decision: "retry", Note: note}); err != nil {
		return Agent{}, true, err
	}
	// The restarted step runs on a fresh agent in the new round; report it.
	var stepID, role, newID string
	if err := s.DB.QueryRowContext(ctx, `SELECT step_id, role FROM workflow_runs WHERE workflow_id = ? AND agent_id = ?
		ORDER BY round DESC LIMIT 1`, wf.ID, a.ID).Scan(&stepID, &role); err != nil {
		return a, true, nil
	}
	if err := s.DB.QueryRowContext(ctx, `SELECT COALESCE(agent_id, '') FROM workflow_runs
		WHERE workflow_id = ? AND step_id = ? AND role = ? ORDER BY round DESC, created_at DESC LIMIT 1`, wf.ID, stepID, role).Scan(&newID); err != nil || newID == "" {
		return a, true, nil
	}
	if restarted, err := s.agentByID(ctx, newID); err == nil {
		return restarted, true, nil
	}
	return a, true, nil
}

// retryRefusal is the 409 swarm_control retry gives an agent that can't be
// retried, naming the next step to take instead of a bare state complaint.
func (s *Store) retryRefusal(ctx context.Context, a Agent, ses Session) error {
	wf, _, _, isStep, _ := s.stepRunOf(ctx, a.ID)
	var msg string
	switch {
	case ses.State == Paused:
		msg = fmt.Sprintf("%s is paused. Resume it with swarm_control resume; retry only restarts an agent that has ended.", a.Name)
	case ses.State.Live() && isStep:
		msg = fmt.Sprintf("%s is a running workflow step. Cancel it first (swarm_control cancel), which escalates its workflow; "+
			"then retry it (swarm_control retry) or use swarm_workflow resume with decision retry to restart the step.", a.Name)
	case ses.State.Live():
		msg = fmt.Sprintf("%s is still running. Cancel it first (swarm_control cancel); retry only restarts an agent that has ended.", a.Name)
	case isStep && wf.State == "escalated":
		msg = fmt.Sprintf("%s is from an earlier round of its workflow; a newer agent already runs or ran that step. "+
			"Check swarm_workflow status, then use swarm_workflow resume with decision retry to restart the step.", a.Name)
	case isStep && (wf.State == "cancelled" || wf.State == "failed" || wf.State == "succeeded"):
		msg = fmt.Sprintf("%s's workflow is %s, so there is nothing to restart. Begin again with swarm_workflow start, "+
			"or spawn a replacement with swarm_spawn.", a.Name, wf.State)
	case isStep:
		msg = fmt.Sprintf("%s's workflow isn't waiting on it (workflow state: %s). Check swarm_workflow status; "+
			"once it is escalated, swarm_control retry or swarm_workflow resume with decision retry restarts the step.", a.Name, wf.State)
	case ses.State == Cancelled:
		msg = fmt.Sprintf("%s was cancelled and can't be retried. Spawn a replacement with swarm_spawn.", a.Name)
	default:
		return &items.Error{Code: items.CodeConflict, Message: notRetryable}
	}
	return &items.Error{Code: items.CodeConflict, Message: msg}
}

// notWaitingOnYou is spec B7's resume-refusal copy.
func notWaitingOnYou(key, state string) error {
	return &items.Error{Code: items.CodeConflict, Message: fmt.Sprintf("%s's workflow isn't waiting on you (state: %s).", key, state)}
}

// resumeBumpsRound answers "does this resume need the round bumped, or is
// one more extraRounds enough?" by asking the planner itself, rather than
// reimplementing its pinnedFrom priority by hand (Opus review, fix round 2,
// finding 5: the hand-rolled version matched changes_requested before
// checking for a failed/cancelled run, so a mixed case -- one parallel
// reviewer requested changes while another crashed and exhausted its
// retries -- granted only extra_rounds and immediately re-escalated on the
// same crash forever; Next's own failure-handling loop runs before verdict
// evaluation, so extra_rounds alone can never un-escalate a crash). If
// granting one more extra round still escalates -- whatever the reason,
// verdict-exhausted is the only shape extra_rounds alone actually fixes --
// the round itself must bump too, so Next sees a clean round with no row
// yet and spawns the fix step fresh rather than retrying evidence that
// isn't trustworthy anymore (a crashed run, or a stale review row).
func resumeBumpsRound(spec workflow.Spec, runs []wfRunRow, round, extraRounds int) bool {
	return workflow.Next(spec, toWorkflowRuns(runs), round, extraRounds+1).Kind == workflow.ActionEscalate
}

// cancelRoundAgents ends every agent still running a run of round, right after
// a round bump. The runs are the old round's, read before the bump; Cancel's own
// advance only sees the new round, and the resume's advance heals the cancelled
// sessions' runs.
func (s *Store) cancelRoundAgents(ctx context.Context, runs []wfRunRow, round int) {
	for _, r := range runs {
		if r.Round != round || r.State != string(workflow.RunStateActive) || r.AgentID == "" {
			continue
		}
		a, err := s.agentByID(ctx, r.AgentID)
		if err != nil {
			s.logf("resume: cancel %s run agent %s: %v", r.StepID, r.AgentID, err)
			continue
		}
		if _, err := s.Cancel(ctx, a.Name, "", ""); err != nil {
			s.logf("resume: cancel %s: %v", a.Name, err)
		}
	}
}

// sameRoundReviewerRestart reports the one run a resume can restart in place:
// the only failed or cancelled run in the round belongs to a parallel review
// step, every sibling reviewer is active or has passed, and the failed run
// reviewed the build's current heads. Anything else (a sibling asking for
// changes, a changed head, a second failure) needs the round bump.
func sameRoundReviewerRestart(spec workflow.Spec, runs []wfRunRow, round int) (wfRunRow, bool) {
	var bad []wfRunRow
	for _, r := range runs {
		if r.Round == round && (r.State == string(workflow.RunStateFailed) || r.State == string(workflow.RunStateCancelled)) {
			bad = append(bad, r)
		}
	}
	if len(bad) != 1 || bad[0].SHA == "" {
		return wfRunRow{}, false
	}
	run := bad[0]
	var step workflow.Step
	for _, st := range spec.EffectiveSteps() {
		if st.ID == run.StepID {
			step = st
		}
	}
	if len(step.Review) < 2 {
		return wfRunRow{}, false
	}
	var built wfRunRow
	builtRound := 0
	for _, r := range runs {
		if r.StepID == step.Of && r.State == string(workflow.RunStateCompleted) && r.Round <= round && r.Round >= builtRound {
			built, builtRound = r, r.Round
		}
	}
	if !headsEqual(run, built) {
		return wfRunRow{}, false
	}
	siblings := 0
	for _, r := range runs {
		if r.StepID != run.StepID || r.Round != round || r.ID == run.ID {
			continue
		}
		okState := r.State == string(workflow.RunStateActive) || r.State == string(workflow.RunStateCompleted)
		blocking := r.Verdict == string(workflow.VerdictChangesRequested) || r.Verdict == string(workflow.VerdictBlocked)
		if !okState || blocking || !headsEqual(r, built) {
			return wfRunRow{}, false
		}
		siblings++
	}
	return run, siblings == len(step.Review)-1
}

// resumeRetryFixNeedsFreshBuilder reports whether granting one more extra
// round hands the fix step back to a builder whose latest session already
// finished (completed, failed, crashed, cancelled). Reviving that agent would
// keep its old agent/model and ignore current role overrides and settings, so
// the resume bumps the round instead and the engine spawns a fresh builder
// (BUG-178). A builder with a live session keeps it: applyRetryFix closes and
// retries it as in any fix round.
func (s *Store) resumeRetryFixNeedsFreshBuilder(ctx context.Context, spec workflow.Spec, runs []wfRunRow, wf wfRow) (bool, error) {
	act := workflow.Next(spec, toWorkflowRuns(runs), wf.Round, wf.ExtraRounds+1)
	if act.Kind != workflow.ActionRetryFix {
		return false, nil
	}
	agentID, err := s.runAgentIDAt(ctx, wf.ID, act.StepID, wf.Round)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && agentID == "") {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	ses, err := s.LatestSession(ctx, agentID)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return slices.Contains([]SessionState{Completed, Failed, Crashed, Cancelled}, ses.State), nil
}

// appendWorkflowContext appends line to workflowID's own workflows.
// context_json (fix round 2, finding 4): the same Context lines StartWorkflow
// populates from swarm_workflow start's own input, and spawnRunAgent already
// folds into every brief it renders -- reused here so a resume's note
// reaches whichever agent advance() spawns fresh right after, not just an
// existing one deliverNote can message.
func (s *Store) appendWorkflowContext(ctx context.Context, workflowID, line string) error {
	row, ok, err := s.workflowRowByID(ctx, workflowID)
	if err != nil || !ok {
		return err
	}
	raw, err := json.Marshal(append(row.contextLines(), line))
	if err != nil {
		return err
	}
	_, err = s.DB.ExecContext(ctx, `UPDATE workflows SET context_json = ? WHERE id = ?`, string(raw), workflowID)
	return err
}

// deliverNote sends note to agentID as an assignment_update -- the same
// message shape Retry's own note delivery uses (agents.go), reused here so
// a resume's orchestrator note reaches whichever agent advance() just
// spawned or retried, on top of any findings note that spawn/retry already
// sent (spec B7: "note appended to the findings").
func (s *Store) deliverNote(ctx context.Context, agentID, note string) error {
	a, err := s.agentByID(ctx, agentID)
	if err != nil {
		return err
	}
	return s.tx(ctx, func(tx *sql.Tx) error { return s.enqueueNote(ctx, tx, a, note) })
}

// enqueueNote is deliverNote inside the caller's transaction.
func (s *Store) enqueueNote(ctx context.Context, tx *sql.Tx, a Agent, note string) error {
	payload, err := json.Marshal(map[string]string{"note": note})
	if err != nil {
		return err
	}
	// enqueue owns seq/wake_class/priority/state/created_at itself (fix
	// round 2, finding 9): this used to hand-roll the exact same INSERT
	// Retry's own note delivery did (agents.go), a second copy of the same
	// message shape.
	_, err = s.enqueue(ctx, tx, Message{Kind: "assignment_update", Origin: "daemon",
		ToAgentID: a.ID, RootItemID: a.RootItemID, ItemID: a.ItemID, Payload: payload})
	return err
}

// redeliverContext sends a the full context its brief points to once more,
// when the last copy is used up (acknowledged, or delivered as often as a
// message is): a new session never saw it (BUG-270). A copy still on its way
// is left alone, and the first session has none yet (spawnRunAgent sends it).
func (s *Store) redeliverContext(ctx context.Context, a Agent) error {
	if !strings.Contains(a.Brief, contextTruncated) {
		return nil
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		var payload string
		var used bool
		err := tx.QueryRowContext(ctx, `SELECT payload_json, state = 'acked' OR (state = 'delivered' AND delivery_count >= ?)
			FROM messages WHERE to_agent_id = ? AND kind = 'assignment_update'
			AND json_extract(payload_json, '$.note') LIKE ? || '%' ORDER BY seq DESC LIMIT 1`,
			maxFullDeliveries, a.ID, contextNotePrefix).Scan(&payload, &used)
		if errors.Is(err, sql.ErrNoRows) || err == nil && !used {
			return nil
		}
		if err != nil {
			return err
		}
		_, err = s.enqueue(ctx, tx, Message{Kind: "assignment_update", Origin: "daemon",
			ToAgentID: a.ID, RootItemID: a.RootItemID, ItemID: a.ItemID, Payload: json.RawMessage(payload)})
		return err
	})
}

// ResumeWorkflow is swarm_workflow op:"resume" (spec B7). orch is the
// calling orchestrator: the item must be in its root, and when a retry passes
// worktrees they replace the stored list after the same validation and
// ownership checks Start runs. A retry without worktrees is refused when a
// stored tree is gone.
func (s *Store) ResumeWorkflow(ctx context.Context, orch Agent, in ResumeWorkflowInput) (WorkflowState, error) {
	itemKey, decision, note, sessionID, requestID := in.ItemKey, in.Decision, in.Note, in.SessionID, in.RequestID
	var st WorkflowState
	if hit, err := PeekIdempotent(ctx, s, sessionID, requestID, &st); err != nil {
		return WorkflowState{}, err
	} else if hit {
		if st.ID != "" {
			if latest, ok, err := s.workflowStateByID(ctx, st.ID); err == nil && ok {
				return latest, nil
			}
		}
		return st, nil
	}

	it, err := s.Items.Get(ctx, itemKey)
	if err != nil {
		return WorkflowState{}, err
	}
	// Fix round 2, finding 8: only the workflow's own owner's root ever
	// sees it escalated to them in their inbox relay in the first place, so
	// this was never reachable in practice -- but nothing actually enforced
	// it, the same way StartWorkflow's own root check does. Same refusal
	// copy shape.
	if it.RootID != orch.RootItemID {
		return WorkflowState{}, &items.Error{Code: items.CodeBadRequest, Message: fmt.Sprintf("%s is outside your assignment.", it.Key)}
	}
	wf, ok, err := s.latestWorkflowRow(ctx, it.ID)
	if err != nil {
		return WorkflowState{}, err
	}
	if !ok || wf.State != "escalated" {
		state := "none"
		if ok {
			state = wf.State
		}
		return WorkflowState{}, notWaitingOnYou(it.Key, state)
	}

	// A retry may replace the stored worktree list (same shape, validation and
	// ownership as start): a tree removed since the workflow started would
	// otherwise brief every later step on a dead path. Anything else is refused.
	var newWTJSON any
	if len(in.Worktrees) > 0 {
		if decision != "retry" {
			return WorkflowState{}, &items.Error{Code: items.CodeBadRequest,
				Message: `worktrees are only valid with decision "retry".`}
		}
		if err := s.validateWorktrees(ctx, in.Worktrees); err != nil {
			return WorkflowState{}, err
		}
		if err := s.checkWorkflowWorktreeOwnership(ctx, it, in.Worktrees, orch.ID, "Resume"); err != nil {
			return WorkflowState{}, err
		}
		raw, err := json.Marshal(in.Worktrees)
		if err != nil {
			return WorkflowState{}, err
		}
		wf.WorktreesJSON = string(raw)
		if err := s.preflightBriefs(ctx, orch, it, wf); err != nil {
			return WorkflowState{}, err
		}
		newWTJSON = wf.WorktreesJSON
	} else if decision == "retry" {
		// Nothing replaces the stored list, so every tree in it must still be
		// there: refuse now, naming it, rather than re-escalate on the next step.
		// Only the directory matters, as in BriefWorktrees (a non-active tree
		// that is still on disk briefs fine).
		for _, w := range wf.worktrees() {
			if _, err := s.checkWorktreePath(ctx, w.WorktreeID, false); err != nil {
				if errors.Is(err, sql.ErrNoRows) {
					return WorkflowState{}, &items.Error{Code: items.CodeBadRequest,
						Message: fmt.Sprintf("worktree %s is gone (no record). Pass worktrees to replace the workflow's worktrees.", w.WorktreeID)}
				}
				var ie *items.Error
				if errors.As(err, &ie) {
					return WorkflowState{}, &items.Error{Code: items.CodeBadRequest,
						Message: ie.Message + " Pass worktrees to replace the workflow's worktrees."}
				}
				return WorkflowState{}, err
			}
		}
	}

	var resumeSpec workflow.Spec
	if it.Workflow != nil {
		if resumeSpec, err = s.engineSpec(ctx, it, wf.OwnerAgentID); err != nil {
			return WorkflowState{}, err
		}
	}
	var bumped, restarted bool
	var restart wfRunRow
	var oldRuns []wfRunRow
	extra := 1
	if decision == "retry" {
		runs, err := s.loadWorkflowRuns(ctx, wf.ID)
		if err != nil {
			return WorkflowState{}, err
		}
		if it.Workflow != nil {
			// One missing parallel reviewer at an unchanged sha restarts in place:
			// the round, its other reviewers and their review worktree stay.
			if restart, restarted = sameRoundReviewerRestart(resumeSpec, runs, wf.Round); restarted {
				extra = 0
			} else {
				bumped = resumeBumpsRound(resumeSpec, runs, wf.Round, wf.ExtraRounds)
				if !bumped {
					if bumped, err = s.resumeRetryFixNeedsFreshBuilder(ctx, resumeSpec, runs, wf); err != nil {
						return WorkflowState{}, err
					}
				}
			}
		}
		oldRuns = runs
	}
	ran, err := IdemTx(ctx, s, sessionID, requestID, "swarm_workflow", &st, func(tx *sql.Tx) error {
		switch decision {
		case "retry":
			newRound := wf.Round
			if bumped {
				newRound++
			}
			// Fix round 2, finding 8: guarded on state='escalated', the same as
			// StartWorkflow's own insert and applySucceed/applyEscalate's own
			// guarded flips -- a concurrent resume (or a fresh escalation
			// racing this one) must not double-apply.
			res, err := tx.ExecContext(ctx, `UPDATE workflows SET state = 'running', round = ?,
				extra_rounds = extra_rounds + ?, escalation = NULL, worktrees_json = COALESCE(?, worktrees_json),
				updated_at = ? WHERE id = ? AND state = 'escalated'`,
				newRound, extra, newWTJSON, db.Millis(s.now()), wf.ID)
			if err != nil {
				return err
			}
			if n, _ := res.RowsAffected(); n == 0 {
				return errLostRace
			}
			if restarted {
				// Back to 'waiting' with its sha and review worktree kept: the
				// advance below spawns a fresh agent for the role in the same tree.
				if _, err := tx.ExecContext(ctx, `UPDATE workflow_runs SET state = 'waiting', agent_id = NULL,
					auto_retries = 0, error = NULL, error_fatal = 0, ended_at = NULL
					WHERE id = ? AND state IN ('failed', 'cancelled')`, restart.ID); err != nil {
					return err
				}
			}
			// Persist the note into workflows.context_json BEFORE advance runs
			if note != "" {
				raw, err := json.Marshal(append(wf.contextLines(), note))
				if err != nil {
					return err
				}
				if _, err := tx.ExecContext(ctx, `UPDATE workflows SET context_json = ? WHERE id = ?`, string(raw), wf.ID); err != nil {
					return err
				}
			}
			st = WorkflowState{
				ID:          wf.ID,
				ItemKey:     it.Key,
				State:       "running",
				Round:       newRound,
				ExtraRounds: wf.ExtraRounds + extra,
			}
			return nil

		case "accept":
			res, err := tx.ExecContext(ctx, `UPDATE workflows SET state = 'succeeded', updated_at = ?
				WHERE id = ? AND state = 'escalated'`, db.Millis(s.now()), wf.ID)
			if err != nil {
				return err
			}
			if n, _ := res.RowsAffected(); n == 0 {
				return errLostRace
			}
			if _, err := s.Items.TransitionTx(ctx, tx, it.Key, items.Done, items.Daemon()); err != nil {
				return err
			}
			st = WorkflowState{
				ID:          wf.ID,
				ItemKey:     it.Key,
				State:       "succeeded",
				Round:       wf.Round,
				ExtraRounds: wf.ExtraRounds,
			}
			return nil

		case "fail":
			res, err := tx.ExecContext(ctx, `UPDATE workflows SET state = 'failed', updated_at = ?
				WHERE id = ? AND state = 'escalated'`, db.Millis(s.now()), wf.ID)
			if err != nil {
				return err
			}
			if n, _ := res.RowsAffected(); n == 0 {
				return errLostRace
			}
			if err := s.tryTransition(ctx, tx, it.Key, items.Ready); err != nil {
				return err
			}
			st = WorkflowState{
				ID:          wf.ID,
				ItemKey:     it.Key,
				State:       "failed",
				Round:       wf.Round,
				ExtraRounds: wf.ExtraRounds,
			}
			return nil

		default:
			return &items.Error{Code: items.CodeBadRequest,
				Message: `decision must be "retry", "accept" or "fail".`}
		}
	})
	if errors.Is(err, errLostRace) {
		st, _, err := s.workflowStateByID(ctx, wf.ID)
		if err != nil {
			return WorkflowState{}, err
		}
		if requestID != "" {
			if raw, err := json.Marshal(st); err == nil {
				_ = s.tx(ctx, func(tx *sql.Tx) error {
					_, err := tx.ExecContext(ctx, `INSERT INTO idempotency (caller, request_id, tool, result_json, created_at)
						VALUES (?, ?, 'swarm_workflow', ?, ?)
						ON CONFLICT(caller, request_id) DO UPDATE SET result_json = excluded.result_json`,
						sessionID, requestID, string(raw), db.Millis(s.now()))
					return err
				})
			}
		}
		return st, nil
	}
	if err != nil {
		return WorkflowState{}, err
	}
	if !ran {
		if st.ID != "" {
			if latest, ok, err := s.workflowStateByID(ctx, st.ID); err == nil && ok {
				return latest, nil
			}
		}
		return st, nil
	}

	switch decision {
	case "retry":
		if bumped {
			// The old round ends here: stop its still-running agents before the
			// advance and the worktree removal below, so none keeps reading a
			// review worktree the bump removes. Only after the guarded flip won,
			// so a lost race or an idempotent replay cancels nothing.
			s.cancelRoundAgents(ctx, oldRuns, wf.Round)
		}
		if err := s.advance(context.WithoutCancel(ctx), wf.ID); err != nil {
			return WorkflowState{}, err
		}
		if bumped {
			// The bump skips applyRetryFix, which is what normally releases the
			// finished round's review worktrees.
			for _, st := range resumeSpec.EffectiveSteps() {
				if len(st.Review) == 0 {
					continue
				}
				if err := s.removeReviewWorktrees(ctx, wf, st.ID, wf.Round); err != nil {
					s.logf("resume: remove review worktree for %s round %d: %v", st.ID, wf.Round, err)
				}
			}
		}
		if note != "" && !bumped && !restarted {
			var activeAgentID string
			err := s.DB.QueryRowContext(ctx, `SELECT COALESCE(agent_id, '') FROM workflow_runs
				WHERE workflow_id = ? AND state = 'active' ORDER BY round DESC, created_at DESC LIMIT 1`, wf.ID).
				Scan(&activeAgentID)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return WorkflowState{}, err
			}
			if activeAgentID != "" {
				if err := s.deliverNote(ctx, activeAgentID, note); err != nil {
					return WorkflowState{}, err
				}
			}
		}
	case "accept", "fail":
		runs, err := s.loadWorkflowRuns(ctx, wf.ID)
		if err != nil {
			return WorkflowState{}, err
		}
		if err := s.removeAllReviewWorktrees(ctx, wf, runs); err != nil {
			return WorkflowState{}, err
		}
	}

	st, _, err = s.workflowStateByID(ctx, wf.ID)
	if err != nil {
		return WorkflowState{}, err
	}
	if requestID != "" {
		if body, berr := json.Marshal(st); berr == nil {
			_, _ = s.DB.ExecContext(ctx, `UPDATE idempotency SET result_json = ? WHERE caller = ? AND request_id = ?`,
				string(body), sessionID, requestID)
		}
	}
	return st, nil
}

// removeAllReviewWorktrees releases+removes every review worktree recorded
// on runs -- the same {wt, agent} collection applySucceed and CancelWorkflow
// each built inline (dedupe, fix round 2 minor cleanup); also now reused by
// ResumeWorkflow's accept/fail decisions, which never released a still-
// outstanding review worktree at all.
func (s *Store) removeAllReviewWorktrees(ctx context.Context, wf wfRow, runs []wfRunRow) error {
	found := make([]struct{ wt, agent string }, 0, len(runs))
	for _, r := range runs {
		for _, id := range reviewTreeIDs(r) {
			found = append(found, struct{ wt, agent string }{id, r.AgentID})
		}
	}
	return s.releaseAndRemove(ctx, wf, found)
}

// CancelWorkflow is swarm_workflow op:"cancel" (spec B7): cancels every
// active run's agent, marks the workflow cancelled, moves the task back to
// Ready, and removes any review worktree.
func (s *Store) CancelWorkflow(ctx context.Context, orch Agent, itemKey, sessionID, requestID string) (WorkflowState, error) {
	var st WorkflowState
	if hit, err := PeekIdempotent(ctx, s, sessionID, requestID, &st); err != nil {
		return WorkflowState{}, err
	} else if hit {
		if st.ID != "" {
			if latest, ok, err := s.workflowStateByID(ctx, st.ID); err == nil && ok {
				return latest, nil
			}
		}
		return st, nil
	}

	it, err := s.Items.Get(ctx, itemKey)
	if err != nil {
		return WorkflowState{}, err
	}
	// Fix round 2, finding 8: same root check as ResumeWorkflow/
	// StartWorkflow, same refusal copy shape.
	if it.RootID != orch.RootItemID {
		return WorkflowState{}, &items.Error{Code: items.CodeBadRequest, Message: fmt.Sprintf("%s is outside your assignment.", it.Key)}
	}
	wf, ok, err := s.latestWorkflowRow(ctx, it.ID)
	if err != nil {
		return WorkflowState{}, err
	}
	if !ok || (wf.State != "running" && wf.State != "escalated") {
		state := "none"
		if ok {
			state = wf.State
		}
		return WorkflowState{}, notWaitingOnYou(it.Key, state)
	}

	// Fix round 2, finding 8: held across the whole cancel (state flip,
	// agent cancels, run cancels) -- the same lock advance()/fillWaitingRuns
	// hold, so a slot freed mid-cancel (cancelling one active run's agent
	// can itself free the owner's budget) can never let a LATER trigger
	// (advanceWaitingForOwner, the stall scan) spawn a fresh run for this
	// workflow while it's still being torn down; it just blocks until this
	// whole call finishes, by which point state is already 'cancelled' and
	// advance() no-ops immediately. s.Cancel (agents.go) never itself calls
	// s.advance, so holding this lock across it is not reentrant.
	lock := lockForWorkflow(wf.ID)
	lock.Lock()
	defer lock.Unlock()

	runs, err := s.loadWorkflowRuns(ctx, wf.ID)
	if err != nil {
		return WorkflowState{}, err
	}

	ran, err := IdemTx(ctx, s, sessionID, requestID, "swarm_workflow", &st, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE workflows SET state = 'cancelled', updated_at = ?
			WHERE id = ? AND state IN ('running', 'escalated')`, db.Millis(s.now()), wf.ID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return errLostRace
		}
		if _, err := tx.ExecContext(ctx, `UPDATE workflow_runs SET state = 'cancelled', ended_at = ?
			WHERE workflow_id = ? AND state IN ('active', 'waiting')`, db.Millis(s.now()), wf.ID); err != nil {
			return err
		}
		if err := s.tryTransition(ctx, tx, it.Key, items.Ready); err != nil {
			return err
		}
		st = WorkflowState{
			ID:          wf.ID,
			ItemKey:     it.Key,
			State:       "cancelled",
			Round:       wf.Round,
			ExtraRounds: wf.ExtraRounds,
		}
		return nil
	})
	if errors.Is(err, errLostRace) {
		st, _, err := s.workflowStateByID(ctx, wf.ID)
		if err != nil {
			return WorkflowState{}, err
		}
		if requestID != "" {
			if raw, err := json.Marshal(st); err == nil {
				_ = s.tx(ctx, func(tx *sql.Tx) error {
					_, err := tx.ExecContext(ctx, `INSERT INTO idempotency (caller, request_id, tool, result_json, created_at)
						VALUES (?, ?, 'swarm_workflow', ?, ?)
						ON CONFLICT(caller, request_id) DO UPDATE SET result_json = excluded.result_json`,
						sessionID, requestID, string(raw), db.Millis(s.now()))
					return err
				})
			}
		}
		return st, nil
	}
	if err != nil {
		return WorkflowState{}, err
	}
	if !ran {
		if st.ID != "" {
			if latest, ok, err := s.workflowStateByID(ctx, st.ID); err == nil && ok {
				return latest, nil
			}
		}
		return st, nil
	}

	for _, r := range runs {
		if r.State != "active" || r.AgentID == "" {
			continue
		}
		a, err := s.agentByID(ctx, r.AgentID)
		if err != nil {
			continue
		}
		// "" not requestID: that's swarm_workflow cancel's own idempotency
		// key for this WHOLE call (P10's MCP wrapper). Reusing it per agent
		// would make Cancel's own PeekIdempotent replay the first agent's
		// result for every agent after it -- the second parallel reviewer
		// would never actually be cancelled.
		if _, err := s.Cancel(ctx, a.Name, "", ""); err != nil {
			s.logf("cancel workflow: cancel agent %s: %v", a.Name, err)
		}
	}

	if err := s.removeAllReviewWorktrees(ctx, wf, runs); err != nil {
		return WorkflowState{}, err
	}

	st, _, err = s.workflowStateByID(ctx, wf.ID)
	if err != nil {
		return WorkflowState{}, err
	}
	if requestID != "" {
		if body, berr := json.Marshal(st); berr == nil {
			_, _ = s.DB.ExecContext(ctx, `UPDATE idempotency SET result_json = ? WHERE caller = ? AND request_id = ?`,
				string(body), sessionID, requestID)
		}
	}
	return st, nil
}

// engineSpec is the workflow spec the engine acts on: it.Workflow, clamped
// when the owning orchestrator's effective low-token mode is on. It is read
// each time, so a mid-flight toggle takes effect on the next advance. Every
// engine read of the spec goes through here.
func (s *Store) engineSpec(ctx context.Context, it items.Item, ownerAgentID string) (workflow.Spec, error) {
	if it.Workflow == nil {
		return workflow.Spec{}, fmt.Errorf("engine: %s has no workflow", it.Key)
	}
	owner, err := s.agentByID(ctx, ownerAgentID)
	if err != nil {
		return workflow.Spec{}, err
	}
	on, err := s.LowTokenFor(ctx, owner)
	if err != nil {
		return workflow.Spec{}, err
	}
	if on {
		return workflow.ClampLowToken(*it.Workflow), nil
	}
	return *it.Workflow, nil
}

// runSpec is engineSpec for the owner recorded on run's workflow row.
func (s *Store) runSpec(ctx context.Context, it items.Item, run workflowRun) (workflow.Spec, error) {
	wf, ok, err := s.workflowRowByID(ctx, run.WorkflowID)
	if err != nil {
		return workflow.Spec{}, err
	}
	if !ok {
		return workflow.Spec{}, fmt.Errorf("engine: workflow %s not found", run.WorkflowID)
	}
	return s.engineSpec(ctx, it, wf.OwnerAgentID)
}

// finalReviewRoles is the integration's final-review roles for it, clamped
// like the rest of the spec.
func (s *Store) finalReviewRoles(ctx context.Context, it items.Item, ownerAgentID string) ([]string, error) {
	if it.Workflow == nil || it.Workflow.Integration == nil {
		return nil, nil
	}
	spec, err := s.engineSpec(ctx, it, ownerAgentID)
	if err != nil {
		return nil, err
	}
	return spec.Integration.FinalReview, nil
}
