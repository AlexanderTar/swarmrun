# Vendored skills

Third-party skill content we ship as-is (or lightly trimmed), each under its
own upstream license. Every directory here carries the upstream `LICENSE` (or
`LICENSE.md`) file plus a `VENDORED.md` recording the exact source commit and
every change we made. See spec A2 for the full rationale.

| Skill | Source | License | Used by |
|---|---|---|---|
| web-design-guidelines | vercel-labs/agent-skills + vercel-labs/web-interface-guidelines | MIT | swarm-ui-reviewer |
| building-components | vercel/components.build | Apache-2.0 | swarm-ui-reviewer, swarm-designer |
| ui-ux-pro-max | nextlevelbuilder/ui-ux-pro-max-skill, tag v2.13.0 | MIT | swarm-ui-reviewer, swarm-designer |
| expo-native-ui | expo/skills | MIT (650 Industries) | swarm-ui-reviewer, swarm-designer |
| expo-design-system | expo/skills | MIT (650 Industries) | swarm-designer |
| vercel-react-native-skills | vercel-labs/agent-skills | MIT | swarm-ui-reviewer, swarm-designer |
| mobile-ios-design | wshobson/agents | MIT (Seth Hobson) | swarm-ui-reviewer, swarm-designer |
| mobile-android-design | wshobson/agents | MIT (Seth Hobson) | swarm-ui-reviewer, swarm-designer |
| ponytail | DietrichGebert repo, commit e3ba2aa | MIT (DietrichGebert) | swarm-coder, swarm-mechanical |
| ponytail-review | DietrichGebert repo | MIT | swarm-reviewer |
| ponytail-debt | DietrichGebert repo | MIT | swarm-orchestrator (integration pass) |
| graphify | Graphify-Labs/graphify, graphifyy 0.9.71 | Apache-2.0 | swarm rule 9b, all roles |

Every modification to an upstream file, however small, is listed in that
skill's own `VENDORED.md` under `Changes`. `internal/install/skills_test.go`
enforces that each of the 12 directories above has a license file and a
`VENDORED.md`, and bans a short list of leftover upstream strings anywhere
under this tree.

## Keeping them current

Each `VENDORED.md` carries one `- Pin:` line per upstream source (a git repo and commit, or a
PyPI release and wheel hash) and a `- Patches:` line. Swarm's edits to the upstream text live as
patches in `vendor-patches/<skill>/*.patch` at the repo root, outside the embedded tree, and are
applied in file-name order. Never edit a vendored file without a patch.

- `scripts/vendor-check.sh --verify [skill...]` rebuilds each skill from its pins plus patches
  and diffs the result against `skills/vendor/<skill>` (VENDORED.md aside).
- `scripts/vendor-check.sh --diff <skill>` prints the edits no patch covers yet; save the output
  as the next `vendor-patches/<skill>/NNNN-<what>.patch`.
- `scripts/vendor-check.sh --refresh [skill...]` moves each pin whose upstream path (or PyPI
  release) changed: it re-copies the source, re-applies the patches, rewrites the pin and the
  date, and for graphify also bumps the CLI version in `internal/install/graphify.go` and the
  docs and tests that name it. A skill whose patch no longer applies is left as it was and
  reported as `patch-failed <skill> <patch>`; fix the patch by hand, then run `--verify`.
- A `- Exclude: <path>` line in `VENDORED.md` drops upstream files we don't ship (for example a
  test suite) without a patch that would break whenever upstream edits them.
