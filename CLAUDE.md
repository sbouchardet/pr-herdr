# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## What this is

A [herdr](https://herdr.dev) plugin (herdr TUI, manifest `herdr-plugin.toml`) that polls GitHub for PRs
associated with the user and reacts to changes. It either notifies, or prompts the agent running in
the herdr pane linked to the PR. It's written in Go and ships as one static binary, `pr-herdr`.

## Commands

Toolchain is pinned in `.tool-versions` (mise): Go and golangci-lint.

```sh
make build                     # static binary → dist/pr-herdr (version from git describe)
make test                      # go test -race ./...
make lint                      # golangci-lint (config: .golangci.yml)
make install                   # build + copy to ~/.local/bin (BIN_DIR=...)
go test ./internal/poller -run TestDryRunChangesNothing   # single test
```

Releases: pushing a `v*` tag runs `.github/workflows/release.yml` (tests, then GoReleaser with
`.goreleaser.yaml`). It publishes `pr-herdr_<os>_<arch>.tar.gz` for linux/darwin × amd64/arm64,
plus `checksums.txt`. Asset names carry **no version**, so `releases/latest/download/<asset>` is a
stable URL; keep it that way for the install script. Try it locally without publishing:
`mise exec goreleaser@2 -- goreleaser release --snapshot --clean` (it writes to `dist/`).

`install.sh` (POSIX sh, shellcheck-clean) installs a release: `VERSION`, `INSTALL_DIR` and
`UNINSTALL=1` are its only options, by the user's choice. It downloads with `gh release download`
when gh is logged in (required while the repo is private), else with curl, and verifies
`checksums.txt`. Uninstall must remove **everything** pr-herdr leaves: stop the daemon, unregister
the plugin (`herdr plugin uninstall`, else `unlink`), and delete the binary, the state dir, herdr's
plugin state dir and the config dir. Keep that list in sync when pr-herdr starts writing elsewhere.

For manual runs, isolate everything with env vars so the real state, config and herdr stay untouched:
`PR_HERDR_STATE_DIR` (state + daemon files), `HERDR_PLUGIN_CONFIG_DIR` (config.toml/.env),
`HERDR_SOCKET_PATH` (what `Ping` dials) and `HERDR_BIN_PATH` (the herdr CLI used for actions).
A fake herdr is a unix socket that answers `{"result":{"type":"pong"}}` plus a no-op script.

## Command semantics (agreed with the user; don't change without asking)

- `track` **fails** if the daemon isn't running. It also refuses non-OPEN PRs. A pane can track
  several PRs.
- `poll` asks the **daemon** for an immediate cycle. Without the daemon it only warns.
  `poll --dry-run` runs a read-only cycle in-process: no action runs and no state is saved.
- `untrack`, `list`, `events`, `doctor` and `version` work without the daemon.
- `daemon start|stop|status`. `daemon serve` and `action untrack` are hidden internals. There's
  deliberately no `daemon run` (it duplicates `poll`), no Ctrl+click/link handler (a pane may
  display other panes' PRs, so a click doesn't imply ownership), and no `completion` command.

## Repos (agreed with the user; don't change without asking)

- With `[[repos]]` configured, **only** PRs of the listed repos are followed; without any,
  every discovered PR is (notify-only). `track` works for any PR.
- A `[[repos]]` entry with a `workspace` gets **one tab per PR, opened automatically** when the PR is first
  seen, in its `session` (one daemon talks to every session through its socket). The tab opens in
  `cwd` and may start an `agent`. It's opened **once** (`Entry.Placed`): a closed tab isn't
  reopened, and hand-tracked PRs never get one. A PR whose session is down waits, notify-only.
  Tabs of merged/closed PRs stay open.
- **pr-herdr doesn't create worktrees or check out branches** (the user decided that's not its
  job, and herdr's own worktrees are one workspace each). Prompts tell the agent what to do.
- Per-event prompts live in rules: `[[repos.rules]]` are added to the global `[[rules]]` for
  that repo's PRs. There's no separate `[prompts]` table.

## Architecture

`cmd/pr-herdr` → `internal/cli` (cobra) wires everything. Data flow of one cycle
(`poller.Cycle`): GitHub search for discovery (filtered by `Config.Follows`) → fetch a snapshot
per PR (`github`, GraphQL, flattened) → `diff.Diff(old, new)` yields events → state saved →
`rules.Plan` turns each event into actions (`Config.RulesFor`: global + `[[repos.rules]]`) →
`rules.Executor` performs them through `notify` notifiers or the `herdr.Client` → `place` opens
tabs for new PRs of repos with a workspace.

- **Only the daemon runs real cycles.** That's why `poll` goes through it: two concurrent cycles
  would diff against the same old snapshot and fire duplicate events. `Plan` is pure, so dry-run
  prints exactly what the daemon would do.
- **Daemon** (`internal/daemon`): `start` re-execs the binary as `daemon serve` with `Setsid`. Go
  can't fork, and herdr `[[startup]]` hooks are one-shot and unsupervised. A flock on `daemon.lock`
  means one daemon per state dir. Control goes over `daemon.sock` in the state dir (newline JSON:
  status/poll/stop). "Running" means "the socket answers". Before every cycle the daemon pings
  herdr and **exits if herdr is gone**. Config is re-read every cycle.
- **Notifiers** (`internal/notify`): the `Notifier` interface plus a name → factory registry. A
  new output means implementing it and calling `Register` in `init()`. Users select notifiers by
  name (`[notify] notifiers`, or per rule). `herdr` is the only implementation so far.
  `prompt`/`run`/pane titles are *not* notifiers: they go through `herdr.Client`.
- **herdr access** goes through the CLI (`HERDR_BIN_PATH`, else PATH), as herdr's plugin docs
  recommend. The one exception is `Ping`, which dials the API socket directly (documented `ping`
  method). `herdrtest.Fake` is the shared test double. `Client.In(session)` targets another
  session by setting `HERDR_SOCKET_PATH` for the herdr CLI (`SessionSocket`); `""` is the
  daemon's own. Pane ids are per session, so state entries and actions carry `session`.
  Panes of a session that's down are never unlinked.
- **State** (`state.json`): key `owner/repo#N` → `{pane_id, session, source: manual|discovered,
  snapshot, pane_title, placed}`. Every write goes through `Store.Update` (flock + atomic rename), and GitHub calls
  stay outside the lock.
- **Diff rules**: the first snapshot is a baseline (no events). Reviews are diffed by id, comments by
  count. Non-OPEN PRs are dropped after their terminal event. Discovered, unlinked PRs are dropped
  when they leave the search results. Dead panes get unlinked, not untracked. Event kinds live in
  `diff.Kinds`: keep that list, `Diff`, README and `config.example.toml` in sync.
- **GitHub**: a GraphQL `NOT_FOUND` error means "PR gone" (`FetchPR` returns nil, nil), not a
  failure.
- **Config/dirs**: the token comes from `GITHUB_TOKEN` env, then `.env` in the config dir, then
  `gh auth token` (the normal path). The config dir is `HERDR_PLUGIN_CONFIG_DIR`, then
  `herdr plugin config-dir pr-herdr`; if herdr can't answer, the same path built with herdr's
  rule (`$XDG_CONFIG_HOME/herdr/plugins/config/pr-herdr`). The user wants herdr's answer, never
  a pr-herdr-specific path like `~/.config/pr-herdr`. The **state dir ignores `HERDR_PLUGIN_STATE_DIR`
  on purpose** (XDG `~/.local/state/pr-herdr`, or `PR_HERDR_STATE_DIR`). The reason: `track` runs
  in pane shells that lack the plugin env vars, and must share state with the daemon.
  `config.toml` parsing is strict: unknown keys are errors.

## Verified against a live herdr (0.9.5)

Verified: `ping`, `workspace list/create`, `tab create/rename`, `pane get`,
`pane report-metadata --title` (shows as the pane title), `agent start` and `agent prompt`
(the agent answered), and that the herdr CLI honors `HERDR_SOCKET_PATH`. herdr rejects agent
names outside `^[a-z][a-z0-9_-]{0,31}$` (`agentName`). The shapes of these commands' JSON
answers come from `herdr api schema --json`.

Still unverified: whether `notification show` is visible (it returns success), whether pane
shells get `HERDR_PANE_ID` and `HERDR_SESSION`, and a second *running* session (only a stopped
one was tried).
