<!--
Title: a Conventional Commit, since it becomes the squashed commit's subject.

  <type>(<optional scope>): <imperative summary, lower case, no period>

  type:  feat | fix | docs | refactor | perf | test | build | ci | chore | revert
  scope: the area touched, e.g. track, discover, daemon, poller, config, plugin
  breaking change: add `!` after the type/scope, e.g. `feat(config)!: ...`,
                   and explain the migration under "How".

  e.g. feat(discover): pick the PRs to track in a herdr popup
       fix(track): wait for the pane to be free before starting the agent
-->

## Problem

<!--
What is wrong or missing, and who it affects, as things stand before this PR.
Describe the problem, not the fix. Link the issue if there is one (Closes #123).
-->

## How

<!--
How this PR solves the problem: the approach and the decisions behind it,
not a file-by-file list. Mention the alternatives you discarded and why, and
anything the PR deliberately leaves out.
-->

## Validation

<!--
How you know it works: tests added, manual runs (isolated from your real
state, config and herdr), what was not verified.
-->

- [ ] `make lint test` passes
- [ ] README, `config.example.toml` and `docs/arch.md` updated, if behavior changed
