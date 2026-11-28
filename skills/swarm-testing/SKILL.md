---
name: swarm-testing
description: How Swarm agents write, judge and delete tests, and what proof a unit of work needs. Use together with the `swarm` skill when you are a coder, reviewer, ui_reviewer, debugger or mechanical agent and your work adds, changes, deletes or reviews tests, or when your kickoff names this skill.
---

# Testing with Swarm

Follow the `swarm` skill first; this adds to it. It holds the testing rules every builder and reviewer follows, whatever the agent kind. Your role skill says when to record evidence; this skill says what counts as a test and what counts as proof.

## What a test is for
A test calls the code the way its users do and checks an outcome they can see: return values, resulting state, messages sent outside the system. It changes only when behaviour changes on purpose. If a pure refactor that keeps every behaviour would break it, it tests the structure, not the behaviour.

## Never write these
- Tests that read source, Markdown, CSS or config as text and check it contains or omits words.
- Tests that a constant equals its own literals.
- Class-name or style-value checks standing in for a rendered layout.
- Asserts on calls to a collaborator you own.
- Tests with no assertion on an outcome.
- Scripted evals that write the answer they check.
- A new copy of a near-identical test. Extend the table test instead.

## Wiring guards
A guard fails only on real breakage: copies drifting apart, a missing file, a dangling reference, a broken registration. A test that fails on rewording, restyling or reformatting is not a guard. Keep a real guard; never write a new one that pins wording.

## Doubles
- At the store or database boundary, prefer an in-memory fake that holds state, and check the result, never the calls.
- Keep a real database only for tests whose subject is SQL, migrations, transactions or concurrency.
- Use mocks only for boundaries you don't own (mail, queues, third-party HTTP).

## A failing test must be real
It fails because the behaviour is missing, and the note you record quotes that failure message. A compile error, a missing import or a typo is not a red. A bug fix starts from a test that reproduces the bug at the public boundary.

## Tests of behaviour that already exists
A rewritten, folded or newly faked test proves itself by sabotage. Break the code under test on purpose, run the test and record the failure, then restore the code and record the pass. Never commit the sabotage.

## Calls that are the output
Asserting a callback a component emits, a command a builder produces or a message sent to a system you don't own checks behaviour, not implementation. That is fine.

## Meeting an existing pin
Delete it in its own commit with the reason in the message, unless it is a real wiring guard. Don't extend a pin to cover your change.

## Never cheat to green
Don't delete, skip, loosen or retry a test to make it pass. If a test looks wrong, say why and fix it in its own commit, or ask.

## Coverage
Coverage is not evidence of quality. Never add a test only to execute lines. When a gate needs coverage, write a behaviour test that would catch a real break.

## The mutation check
Before you finish, for each new test name the change to the code that would make it fail. If you can't name one, the test isn't pulling its weight: sharpen the assertion or drop it.

## Keep structure and behaviour apart
Tidy-up commits are separate from behaviour changes.

## Precedence over superpowers
`superpowers:test-driven-development` says no production code without a failing test first, and that exceptions go to your human partner. The user has approved the `render` and `check` proof types as standing exceptions, so a unit's declared proof wins. For `test` units both skills agree.

## Proof types
Each unit declares what proves it as `proof`, with a `proof_reason` for `render` and `check`. The daemon checks the evidence's shape; the reviewer judges it. A unit without `proof` is `test`.

| proof | used for | what you record | daemon gate |
|---|---|---|---|
| `test` (default) | behaviour: logic, APIs, data, bug fixes | a failing run, then a passing run, each with `cmd`; the failing run's `note` quotes the failure | red needs `cmd` and `note`, green needs `cmd` |
| `render` | visual work: layout, styling, motion, native UI | screenshots or browser/device test output from the committed sha, as an entry with the path | an entry with `phase: "render"` and a path in `note` |
| `check` | docs, copy, skill and prompt text, config, generated files | no new test; the existing guards (mirror sync, lint, evals, drift checks) pass in verify | none beyond verify |

Fix rounds follow the same split: a finding on a `render` or `check` unit is fixed with a new render or the passing check, not a new test.

## Keep, rewrite or delete
Ask in order; the first decisive answer wins.
1. Does it assert an outcome? No: delete.
2. Does it read source or file text to check the shape of production code? Delete; if it guards a real invariant, rewrite it to exercise the behaviour.
3. Would a refactor that keeps all behaviour break it (private helpers, call order on a collaborator you own, error strings, internal structs)? Rewrite through the public API; delete if covered elsewhere.
4. Does a double replace something you own that could run fast and deterministically? Rewrite with the real object or a fake.
5. Does it duplicate a lower-level test or cover trivial code (getters, constants, branch-free pass-through)? Delete.
6. Does it test several behaviours, or is it one of N near-copies? Split it, or merge into a table test.
7. Is it slow or flaky (sleeps, real network, more than about 100 ms)? Poll with a timeout or inject a clock; never leave it red.
8. Is it an e2e test? Keep only a top user journey or what lower levels can't see; push the rest down.
9. Does it fail when the behaviour it names is broken? Break the line by hand to see. If not, sharpen the assertion.

Keep it when it calls the public API, asserts outcomes, survives refactors, runs fast and deterministically, and its name states the behaviour.

## Examples
Go, a source-text pin, deleted. This test greps `checkpoint.go` for three identifier strings and fails when someone renames or inlines them, whatever the behaviour:
```go
func TestNoRawSpecReadsInCheckpoint(t *testing.T) {
	src, _ := os.ReadFile("checkpoint.go")
	for _, bad := range []string{"stepFor(it.Workflow", "findFixStepsFor(it.Workflow"} {
		if strings.Contains(string(src), bad) { t.Errorf("use engineSpec, not %q", bad) }
	}
}
```
Good: a test where the engine's spec comes from a low-token workflow, written through the checkpoint path, asserting the clamped retries and fix rounds the user sees. It fails when the engine reads the raw spec, and survives any rename.

TypeScript, a class-name pin standing in for layout:
```ts
it("stacks the row parts below sm", async () => {
  renderWithDaemon(<CheckpointList itemKey="TASK-101" agentNames={[]} />);
  const row = await screen.findByRole("button", { name: /Form renders/ });
  expect(row).toHaveClass("max-sm:flex-col", "max-sm:items-start");
});
```
Good: the same claim measured in a real browser at a phone viewport, where `jsdom` has no layout:
```ts
test("checkpoint rows stack below sm", async ({ page }) => {
  const [time, summary] = [row.locator("span").nth(0), row.locator("span").last()];
  const t = (await time.boundingBox())!, s = (await summary.boundingBox())!;
  expect(s.y).toBeGreaterThanOrEqual(t.y + t.height - 1);   // summary sits below the time
});
```

## Sources
Distilled from, and credited to: obra/superpowers; citypaul's `test-design-reviewer` and `mutation-testing` skills; mattpocock's `tdd`; addyosmani's Prove-It pattern; Kent Beck, Test Desiderata; *Software Engineering at Google*, chapters 11 to 14; Vladimir Khorikov, *Unit Testing Principles, Practices and Patterns*; and Anthropic's prompt guidance. The wording here is Swarm's own.
