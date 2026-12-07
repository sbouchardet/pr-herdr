# Architecture

How pr-herdr is built, and why. What each command does for users is in the
[README](../README.md).

## One poll cycle

`cmd/pr-herdr` → `internal/cli` (cobra) wires everything. One cycle
(`poller.Cycle`):

1. GitHub searches discover PRs (`[discover] queries`), filtered to the repos in
   `[[repos]]` (`Config.Follows`).
2. A snapshot of every tracked PR is fetched (`github`, GraphQL, flattened).
3. `diff.Diff(old, new)` turns snapshot changes into events, and the state is saved.
4. `rules.Plan` turns each event into actions: global `[[rules]]` plus the PR's
   `[[repos.rules]]` (`Config.RulesFor`).
5. `rules.Executor` performs them through notifiers or the herdr client.
6. `place` opens a tab for new PRs of repos with a `workspace`.

## Decisions

### Only the daemon runs real cycles

Two concurrent cycles would diff against the same old snapshot and fire every
event twice. So `poll` asks the daemon for a cycle instead of running one, and
`poll --dry-run` runs a read-only cycle (nothing saved, no action). `Plan` is pure,
so a dry run prints exactly what the daemon would do.

### The daemon

- `daemon start` re-execs the binary as `daemon serve` with `Setsid`: Go can't
  fork, and herdr `[[startup]]` hooks are one-shot and unsupervised.
- A flock on `daemon.lock` allows one daemon per state dir. It's controlled
  over `daemon.sock` (newline JSON: status, poll, stop); "running" means "the
  socket answers".
- Before every cycle it pings herdr and **exits if herdr is gone**. It re-reads
  the config every cycle, so edits need no restart.

### herdr access

- Through the herdr CLI (`HERDR_BIN_PATH`, else PATH), as herdr's plugin docs
  recommend. The one exception is `Ping`, which dials the API socket directly.
- `Client.In(session)` targets another herdr session by setting
  `HERDR_SOCKET_PATH` for the CLI; `""` is the daemon's own session. Pane ids are
  per session, so state entries and actions carry their session. Panes of a
  session that's down are never unlinked: they may come back with it.
- `herdrtest.Fake` is the shared test double.

### Notifiers

`internal/notify` is a `Notifier` interface plus a name → factory registry. A new
output implements the interface and calls `Register` in `init()`; users pick
notifiers by name (`[notify] notifiers`, or per rule). `herdr` is the only one so
far. Prompts, `run` and pane titles are not notifiers: they act on a pane, through
the herdr client.

### State, config and token

- The state (`state.json`, daemon files) lives in `~/.local/state/pr-herdr`
  (`PR_HERDR_STATE_DIR` overrides it). It **ignores `HERDR_PLUGIN_STATE_DIR` on
  purpose**: `track` runs in pane shells, which lack the plugin env vars, and must
  share the state with the daemon. Every write goes through `Store.Update` (flock
  and atomic rename); GitHub calls stay outside the lock.
- The config dir is **always herdr's**: `HERDR_PLUGIN_CONFIG_DIR`, else what
  `herdr plugin config-dir pr-herdr` answers, else the same path built with
  herdr's rule (`$XDG_CONFIG_HOME/herdr/plugins/config/pr-herdr`). Never a
  pr-herdr path like `~/.config/pr-herdr` (the user's choice).
- `config.toml` parsing is strict: unknown keys are errors.
- The GitHub token comes from `GITHUB_TOKEN`, then `.env` in the config dir, then
  `gh auth token` (the normal path).

### Diffing

The first snapshot of a PR is a baseline: no events. Reviews are diffed by id,
comments by count. A PR that's no longer open is dropped after its last event; a
discovered PR without a pane is dropped when it leaves the search results; a dead
pane is unlinked, not untracked. A GraphQL `NOT_FOUND` means the PR is gone, not
an error. The event kinds in `diff.Kinds`, `Diff`, the README and
`config.example.toml` must stay in sync.

### Repos and tabs (decided with the user)

- With `[[repos]]`, only PRs of the listed repos are followed; without it, every
  discovered PR is, with notifications only. `track` works for any PR.
- A repo with a `workspace` gets one tab per PR, opened automatically the first
  time the PR is seen, in the repo's `session` (herdr's `default` session when
  it's not set; `doctor` says so) and `cwd`, optionally with an
  `agent`. It's opened **once** (`Entry.Placed`): a closed tab isn't reopened,
  and hand-tracked PRs never get one. A PR whose session is down waits, with
  notifications only. Tabs of merged or closed PRs stay open.
- **pr-herdr doesn't create worktrees or check out branches**: the user decided
  that's not its job (and herdr's own worktrees are one workspace each). Prompts
  tell the agent what to do.
- Per-event prompts live in rules (`[[repos.rules]]`); there's no separate
  prompts table.

### Plugin manifest

`herdr-plugin.toml` runs every command as `["/bin/sh", "bin/launch", …]`: herdr
runs plugin commands without a shell, from the plugin directory, and its PATH may
lack `~/.local/bin`. `bin/launch` execs the installed CLI (PATH, then
`~/.local/bin`) and shows a herdr notification when it's missing. There's no
`[[build]]`: the plugin uses the release `install.sh` installed (the user's
choice). `[[startup]]` runs `daemon start` on every herdr server start.

### Release and install

- A `v*` tag runs `.github/workflows/release.yml`: tests, then GoReleaser
  (`.goreleaser.yaml`). Asset names carry **no version**
  (`pr-herdr_<os>_<arch>.tar.gz`, plus `checksums.txt`), so
  `releases/latest/download/<asset>` is a stable URL for `install.sh`.
- `install.sh` (POSIX sh, shellcheck-clean) takes only `VERSION`, `INSTALL_DIR`
  and `UNINSTALL=1`. It downloads with `gh` when it's logged in (needed while the
  repo is private), else with curl, and verifies the checksum.
- Uninstall removes **everything** pr-herdr leaves: it stops the daemon,
  unregisters the plugin, and deletes the binary, the state dir, herdr's plugin
  state dir and the config dir. Update it whenever pr-herdr writes somewhere new.

### Deliberately absent

- `daemon run`: it would duplicate `poll`.
- A Ctrl+click link handler, and a `track` plugin action: a pane may display
  other panes' PRs, so a click doesn't mean the pane owns the PR.
- A `completion` command.

## herdr behavior (0.9.5)

Verified against a live herdr:
- `ping`, `workspace list/create`, `tab create/rename`, `pane get`;
- `pane report-metadata --title` (shows as the pane title);
- `agent start` and `agent prompt` (the agent answered);
- the herdr CLI honors `HERDR_SOCKET_PATH`;
- the plugin, linked: `[[startup]]` starts the daemon, actions run through
  `bin/launch` and receive `HERDR_PANE_ID`.

herdr rejects agent names outside `^[a-z][a-z0-9_-]{0,31}$` (`agentName`). The
JSON shapes of these commands come from `herdr api schema --json`.

Not verified yet:
- whether a `notification show` is visible (it returns success);
- whether pane shells get `HERDR_PANE_ID` and `HERDR_SESSION`;
- a second *running* herdr session (only a stopped one was tried).
