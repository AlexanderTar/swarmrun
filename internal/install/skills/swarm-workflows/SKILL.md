---
name: swarm-workflows
description: The Swarm workflow DSL reference for orchestrators — templates, gates, engine behaviour, authoring guidance, and the role assignment table so a plan never leaves a role to be guessed. Use together with the `swarm` skill when your kickoff names this skill, or when writing a plan's task workflows.
---

# Assign workflows in every plan

A plan assigns every task's role through its `workflow`. The orchestrator starts that workflow with `swarm_workflow start`; the daemon runs the steps, review, fix rounds and completion gates. A task with no workflow is a legacy item, not a valid new plan task. `role_hint` is optional in a tree and, when supplied, must match the resolved workflow's first run role. Never infer a role from a title.

## DSL by item level

A task has `workflow: {"template":"tdd-reviewed"}` or explicit `workflow.steps`. Each workflow step has an `id` and exactly one of `run` (one worker role) or `review` (one or more reviewer roles). A review step may name `of` and `loop: {"fix":"build","max_rounds":3,"on_exhausted":"escalate"}`. `of` and `fix` refer to an earlier run step. `max_rounds` is 1–5, and `retries` is 0–2. The daemon resolves templates before storing the item and uses the first run role for `role_hint`.

Task `steps` are the execution script for one unit. For a package, use `units: [{"title":"...","steps":["..."]}]` instead; never set both. Each unit gets its proof evidence (red and green for `test` units) and one commit, executed sequentially by the same coder. A unit declares `proof` (`test` by default, or `render`/`check` with a reason the reviewer checks) following `swarm-testing`; never plan a test that pins wording, classes, source or constants, and extend an existing table test for a new case. `verify` lists package commands. A single unit needs a `solo` reason. Story workflows use only `after_tasks`, for example `{"after_tasks":{"id":"review","review":["reviewer"]}}`. Epic and bug workflows use only `integration`, for example `{"integration":{"verify":["go test ./..."],"final_review":["reviewer"]}}`. A story review and root integration occur after their children finish.

Gates on run steps are `tdd`, `commit`, `verify`, `artifact:design` and `artifact:notes`. `tdd` requires a failing test result before a passing one in the same round, with a unit number for package units. When a fresh agent replaces an earlier one on the same step, a unit the earlier agent already proved carries over only if the daemon can tie it to a commit: the worktree HEAD is recorded with each unit-tagged green, and the unit's commit must be a plain commit the earlier agent made while active: that recorded HEAD itself when it was made between the unit's red and its green (red, commit, green, in separate checkpoints), otherwise the first commit after it on the new sha's first-parent history (red, green, commit), with no later-round commit editing a file that commit changed, and the new agent recording nothing for that unit. Two units the earlier agent proved at the same worktree HEAD (greens recorded before a single commit) are ambiguous, so neither carries. This is file-level change detection: a fresh agent editing a file a carried unit's commit touched, even for another unit, needs new red then green for that unit or an orchestrator waiver. Any unit the agent touches again needs its own red then green. `commit` requires a clean worktree at the checkpoint SHA; `verify` requires passing evidence for each declared command. Artifact gates require the respective design or research file. A reviewer's `changes_requested` verdict retries the named fix step within the round budget; exhaustion escalates to the orchestrator for `swarm_workflow resume` with an explicit decision. `resume` with `retry` may also pass `worktrees` (same shape and ownership rules as `start`) to replace the workflow's stored worktrees when one was removed since the start; a retry without them is refused while a stored worktree is gone, and `accept` or `fail` refuse `worktrees`. Cancelling a step's agent with `swarm_control cancel` escalates the workflow immediately (no waiting for the stall scan); `resume` with `retry`, or `swarm_control retry` on that cancelled or failed step agent (it goes through the workflow with your `note`), restarts the step on a fresh agent in a new round and keeps the earlier rounds' run rows. `swarm_control retry` on a live step agent is refused: cancel it first. `swarm_workflow` also provides `start`, `advance` and `cancel`; repeated `advance` is safe.

## Choose the workflow

| Work in the package | Workflow and roles |
|---|---|
| Backend, library or CLI behavior | `tdd-reviewed`: coder → reviewer |
| Any web or native UI code (visual units are `render`; behaviour units stay `test`) | `ui-tdd-reviewed`: coder → reviewer + ui_reviewer |
| New screen, flow or component design | `design-reviewed`: designer → ui_reviewer; block the build package on it |
| Reproducible defect (the debugger diagnoses and reports; the coder fixes with TDD) | `debug`: debugger → coder → reviewer |
| Rename, config, docs, generated files or vendoring | `mechanical`: mechanical; use explicit review steps for license or provenance checks |
| Open question or evidence gathering | `research`: researcher; it writes notes outside the repo, so `swarm_workflow start` needs no worktree for it (every step a researcher, none with a commit, tdd or verify gate), even on a repo with no commits |
| Security-sensitive change | Own package with `solo: "security"`, `tdd-reviewed` and `max_rounds: 4`; name the security focus in context |

A plan's workflow may be explicit, such as `{"steps":[{"id":"change","run":"mechanical","gates":["commit","verify"]},{"id":"review","review":["reviewer"],"of":"change","loop":{"fix":"change","max_rounds":3,"on_exhausted":"escalate"}}]}`. Use this when a template does not fit. Validate the level and reviewer roles before registration.

## Worked package

This example is a complete plan block. The task has three related test units and one docs unit with a `check` proof (its reason is shown at plan approval), one coder assignment and one review after all four commits.

```swarm-tree
{"root":{"type":"epic","title":"Reliable uploads","brief":"Keep retries safe","acceptance":["Uploads recover"],"workflow":{"integration":{"verify":["go test ./..."],"final_review":["reviewer"]}}},
 "children":[{"ref":"s-upload","type":"story","title":"Upload reliability","brief":"Finish the upload slice","acceptance":["Retries work"],"workflow":{"after_tasks":{"id":"review","review":["reviewer"]}},"children":[
  {"ref":"t-upload","type":"task","title":"Make uploads retry safely","brief":"Persist attempts and recover interrupted uploads","acceptance":["Attempts are idempotent","Recovery succeeds"],"repos":["swarmrun"],"workflow":{"template":"tdd-reviewed"},"units":[
   {"title":"Attempt model","steps":["Write a failing attempt persistence test; record red for unit 1","Implement attempt storage; record green","Commit unit 1"]},
   {"title":"Retry behavior","steps":["Write a failing retry test; record red for unit 2","Implement idempotent retry; record green","Commit unit 2"]},
   {"title":"Recovery","steps":["Write a failing recovery test; record red for unit 3","Implement recovery; record green","Commit unit 3"]},
   {"title":"Retry docs","steps":["Update the retry section of the uploads page; the docs drift check passes in verify","Commit unit 4"],"proof":"check","proof_reason":"docs only; the docs drift check in verify covers it"}],"verify":["go test ./internal/upload/..."]}]}],"deps":[]}
```

Plan registration returns errors for missing or invalid workflows and warnings for split TDD tasks, missing test steps and weak batching. Resolve or explain each warning before requesting approval: fix the plan, or record the intentional exception in `solo`. A `render` unit in a workflow with no `ui_reviewer` warns, and a `render` or `check` proof without `proof_reason` is an error. Registration also returns `exemptions`, one line per non-test unit with its reason; copy them into the approval brief.
