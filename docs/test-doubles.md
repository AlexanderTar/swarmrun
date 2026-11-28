# Test doubles: in-memory stand-ins for the store

Most runtime tests open a real migrated SQLite file (`newStore` in
`internal/runtime/agents_test.go`). That is right for SQL, and wasteful for a
business rule that only reads and writes a few rows. A rule that is a plain Go
decision over data it reads from the store can sit behind a small interface
with two implementations: the production adapter (today's SQL) and a map-based
fake used by tests.

Two areas use the pattern today:

| Area | Interface | Adapter | Fake | Rules |
| --- | --- | --- | --- | --- |
| Low-token mode | `lowTokenRepo` in `internal/runtime/lowtoken.go` (8 methods) | `storeLowTokenRepo` in `lowtoken_store.go` | `fakeLowTokenRepo` in `lowtoken_fake_test.go` | `lowTokenFor`, `setLowToken`, `setLowTokenAll` |
| TDD gate | `tddRepo` in `internal/runtime/checkpoint.go` (5 methods) | `storeTDDRepo` in `tdd_store.go` | `fakeTDDRepo` in `tdd_gate_fake_test.go` | `tddGateRules` |

## When to use the fake and when to keep the database

Use the fake for **business rules**: which agent is notified, which unit still
needs evidence, which refusal text comes back. The test sets up a handful of
map entries, calls the rule function with the fake, and checks the result.

Keep the database for what the fake cannot honestly reproduce:

- the SQL itself (joins, `COALESCE`, JSON functions, ordering, limits);
- migrations and constraints (foreign keys, unique indexes, triggers);
- transactions and atomicity (`TestSetLowTokenAllIsAtomic` makes the second
  write fail and checks the first rolled back);
- concurrency, and anything that needs real git, tmux or the filesystem.

The existing DB-backed tests of an area stay. They are the **adapter
contract**: they run the same rule through `Store` and the real SQL, so a
fake that drifts from the SQL shows up as a DB test failing on the same
assertion. Do not delete a DB test because a fake test covers the same case.

## The rule: fake-backed tests check results, never calls

A fake-backed test asserts what a user or caller can observe: the effective
value, the override that ended up stored, how many notes each agent got, the
error code and message, the refusal text, acceptance. It never asserts that a
method was called, how often, or in what order. A test that asserts calls
passes when the rule is wrong and fails when the code is refactored.

The fake records only what the production store would persist (notes
enqueued, overrides written), so reading that state back is a result.

## Adding an area

1. Find the rule: a function whose decisions depend on a few store reads and
   writes. Move the decisions into a function that takes the interface
   (`func setLowToken(ctx, r lowTokenRepo, ...)`); the `Store` method becomes a
   one-line wrapper that builds the adapter.
2. Define the **smallest** interface the rule calls. Group writes that must be
   atomic into one method (`SetGlobalClearingOverrides`, `Note`), so the
   adapter keeps the transaction and the fake stays a plain map update.
3. Write the adapter as `storeXRepo` with today's SQL, unchanged. Do not change
   queries while extracting.
4. Write the fake in a `_test.go` file next to the tests, with
   `var _ xRepo = (*fakeXRepo)(nil)` so a new method breaks the build.
5. Port the business-rule cases to the fake. Keep the DB tests.
6. Prove both sides catch a real bug: break one rule in the **rule code** (not
   the fake), run the fake-backed tests and the DB tests, and see both fail on
   the same case. Restore it. Record both failure messages in the commit or
   checkpoint.

## Adding a method to an existing area

1. Add the method to the interface, with a comment on what it returns and when
   it errors.
2. Implement it in the adapter with the SQL the rule needs.
3. Implement it in the fake, applying the same rule the SQL applies (for
   example `fakeTDDRepo.FixRoundFindings` returns the findings of the latest
   review round before the current one, like the `MAX(round)` subquery).
4. Add a DB-backed test that exercises the method through `Store`. If the fake
   and the SQL disagree, the pair of tests tells you which one is wrong.

## Measured example

The ported cases, run as `go test -race -count=1` on a prebuilt test binary, on
the 2026-11-28 `epic-74-standins` branch. The DB column is the sum of the
`--- PASS` times of the DB-backed tests that cover the same cases (23 tdd gate
tests, 5 low-token tests); the fake column is the new fake-backed tests (one
table of 31 cases for the tdd gate, 4 tests for low-token). Run under the shared slow-suite lock, but the
machine was busy with other agents, so the DB numbers swing with load:

| Area | Run | `uptime` load (1 min) | DB tests | Fake tests |
| --- | --- | --- | --- | --- |
| tdd gate | first, `go test -v` | 103 falling to 41 | 7.88 s | under 10 ms |
| tdd gate | prebuilt binary, run 1 | 62 | 35.25 s | under 10 ms |
| tdd gate | prebuilt binary, run 2 | 246 | 86.61 s | under 10 ms |
| low-token | prebuilt binary, run 1 | 62 | 14.70 s | under 10 ms |
| low-token | prebuilt binary, run 2 | 246 | 5.86 s | under 10 ms |

Read the table as: each DB test opens a migrated SQLite file and costs about
0.2 s on a quiet machine and many times that under load, while the fake
tests cost nothing measurable and do not slow down under load. The exact
ratio is not stable on this machine; the order of magnitude is. The fake
tests do not replace the DB tests, so the saving is on the cases you would
otherwise add to the DB suite, not on the existing ones.

Not ported, on purpose: the git-based carry tests (`tdd_replacement_test.go`,
about 0.5 to 1 s each), because the rule there is the git inspection itself.
`fakeTDDRepo.CarryFromEarlier` returns its input, so the fake never asserts
anything about carrying from an earlier agent's commits.
