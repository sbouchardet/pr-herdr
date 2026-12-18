# Architecture

How pr-herdr is built, and why. What each command does for users is in the
[README](../README.md).

## One poll cycle

`cmd/pr-herdr` → `internal/cli` (cobra) wires everything. One cycle
(`poller.Cycle`):

1. PRs without a pane are untracked: their pane is gone, or an older version
   tracked them without one (`untrackPaneless`).
2. A snapshot of every tracked PR is fetched (`github`, GraphQL, flattened).
3. `diff.Diff(old, new)` turns snapshot changes into events, and the state is saved.
4. `rules.Plan` turns each event into actions: global `[[rules]]` plus the PR's
   `[[repos.rules]]` (`Config.RulesFor`).
5. `rules.Executor` performs them through notifiers or the herdr client.

The daemon never adds a PR: `discover` and `track` do, through the tracking
core.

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
  `HERDR_SOCKET_PATH` for the CLI; `""` and the client's own session (the one
  `HERDR_SESSION` names, `default` when unset) keep the client, so an isolating
  `HERDR_SOCKET_PATH` still applies. Pane ids are per session, so state entries and
  actions carry their session: `track` and `untrack` always write the caller's
  session by name; `""` survives only in a 0.1 state, read as the daemon's own. Panes of a
  session that's down are never unlinked: they may come back with it.
- `herdrtest.Fake` is the shared test double.
- `herdr.Panes` adapts a `Client` to the tracking core's `Panes` port (the
  session is a parameter of each call).

### Notifiers

`internal/notify` is a `Notifier` interface plus a name → factory registry. A new
output implements the interface and calls `Register` in `init()`; users pick
notifiers by name (`[notify] notifiers`, or per rule). `herdr` is the only one so
far. Prompts, `run` and pane titles are not notifiers: they act on a pane, through
the herdr client.

### State, config and token

- The state (`state.json`, daemon files, `discover.log`, `track.log`) lives in `~/.local/state/pr-herdr`
  (`PR_HERDR_STATE_DIR` overrides it). It **ignores `HERDR_PLUGIN_STATE_DIR` on
  purpose**: `track` runs in pane shells, which lack the plugin env vars, and must
  share the state with the daemon. Every write goes through `Store.Update` (flock
  and atomic rename); GitHub calls stay outside the lock. `discover` logs to
  `discover.log` there, because stderr would draw over its screen; the agent
  step `track` leaves to a detached process logs to `track.log`.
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
PR whose pane is gone is untracked. A GraphQL `NOT_FOUND` means the PR is gone,
not an error. The event kinds in `diff.Kinds`, `Diff`, the README and
`config.example.toml` must stay in sync. `diff.Vars` and `diff.Render` fill the
templates of rules and of `start_prompt`.

### The tracking core

`internal/tracking` decides which PRs are tracked, behind ports: hexagonal is
applied to this responsibility only (the user's choice); the daemon and the
poller are not restructured.

- Use cases: `Discovery` implements `Discoverer` (`Suggest`); `Tracking`
  implements `Tracker` (`Track`) and `Untracker` (`Untrack`). The discover
  screen gets only `Discoverer` and `Tracker`.
- `Track` returns a `TrackResult`: the PR's `Location` and which steps ran
  (`AlreadyTracked`, `OpenedTab`, `AgentStarted`, `PromptSent`). An error with a
  pane in the result means the PR is tracked and a later step (agent, prompt)
  failed; the screen shows it as a warning, not a failure.
- `Track` stores a PR under GitHub's spelling of its key (`Snapshot.Ref`), and
  rechecks the entry under the state lock after opening a tab: a pane linked by
  another process meanwhile wins, and the new tab is titled untracked. Linking a
  PR to another pane titles the pane it leaves untracked.
- Outbound ports: `PRSource` (`github.Client`), `TrackedStore`
  (`state.Store`), `Panes` (`herdr.Panes`). The core imports only `config`,
  `diff`, `github` and `state`.
- Inbound adapters: the discover screen (`internal/tui`), and the `track`,
  `untrack` and untrack-action commands. Wiring is in `internal/cli`.
- `untrack` wires `Tracking` without config or GitHub, so it works without a
  token.

### Discover and tabs (decided with the user)

Until 2026-12-08 the daemon ran the `[discover]` searches every cycle and
tracked everything they found, opening a tab for PRs of a repo with a
`workspace` and firing `pr.discovered` for them. The user reversed it: not
everything a search finds deserves a pane and an agent, so tracking is the
user's choice.

- The daemon runs no search. `pr-herdr discover` (a herdr popup) lists the open
  PRs the searches find, from any repo (narrowing belongs in the query), and
  tracks the PRs the user checks. `pr.discovered`, `place` and the baseline are gone.
- **A tracked PR always has a pane.** `discover` opens a tab per PR; `track`
  links the current pane (`--no-pane` is gone). Closing the pane untracks the
  PR; `untrack` keeps the pane and titles it `⊘ untracked · <status>`.
- `[defaults]` (`session`, `workspace`, `cwd`, `agent`, `start_prompt`) says
  where a picked PR opens; the first matching `[[repos]]` entry overrides each
  field it sets (`Config.DestinationFor`). `agent` needs a `workspace` and
  `start_prompt` needs an `agent`, checked on the merged values.
- `start_prompt` is sent once, when `discover` opens the tab or `track` links
  the PR to a pane, so a PR picked when it's already waiting for review still
  gets a first prompt.
- `track` links and titles the pane, and renames neither its tab nor the pane
  (the user's decision, 2026-12-18). From 2026-12-08 it named the tab after the
  PR and, in a tab with several panes, the pane after the PR and the tab after
  its panes' PRs, comma-separated: unreadable with a few PRs. The PR now shows
  through the pane's metadata tokens (below). `discover` still names the tab it
  opens after the PR. `track` starts the repo's `agent` unless one already runs
  in the pane, and sends `start_prompt` to the pane's agent either way. Running
  `track` again for the pane the PR already has only refreshes its title.
- **Pane metadata.** Every `pane report-metadata` call sets the title (the
  status line, or `⊘ untracked · …`) and the tokens `pr` (the key) and
  `pr_status` (`diff.Status`, the status line without the number) together;
  an untracked pane clears both. The user shows them in herdr's sidebar rows
  (`$pr`, `$pr_status`). herdr drops tokens when its server restarts and
  `[[startup]]` restarts the daemon with it, so the daemon's first successful
  cycle reports every tracked pane (`Poller.RefreshAll`), from the last stored
  snapshot when a fetch fails; later cycles report a pane only when its status
  line changes. The default is one PR per tab: `track` in a pane that
  already tracks another PR (same session) opens a new tab from the Destination,
  as `discover` does, or answers where the PR is if it's already tracked. A pane
  holding several PRs is only a leftover of older versions.
- A PR whose session is down: discover fails to open its tab and says so; panes
  of a stopped session are never untracked.
- **pr-herdr doesn't create worktrees or check out branches**: the user decided
  that's not its job (and herdr's own worktrees are one workspace each). Prompts
  tell the agent what to do.
- Per-event prompts live in rules (`[[repos.rules]]`); there's no separate
  prompts table.

### The agent of `track`'s own pane

`track` runs in the pane it links, so that pane's shell isn't free until the
command exits: herdr answers `agent start` with `agent_pane_busy`
(`herdr.ErrPaneBusy`). For its own pane, `track` passes `Target.DeferAgent`:
`Track` links and titles the pane and returns `AgentDeferred`, and `track` launches
`pr-herdr track brief <pr> --pane <id>` detached (`Setsid`, as `daemon start`
does). That process retries `Tracking.StartAgent` while herdr answers
`agent_pane_busy` (every 500 ms, up to 60 s): it checks that the PR is still
in the pane, starts the agent unless one runs there, and sends `start_prompt`.
A failure goes to `track.log` and a herdr notification. `track --pane` with
another pane, and discover's new tabs, do the agent step in-process.

The user chose to keep this in the commands, as discover does, over
delegating it to the daemon. The trade-off, to revisit if more operations
need to wait on herdr or the detached processes multiply:

- **In the commands (chosen).** Each command does its own herdr work and
  reports it where the user is: discover marks each PR ✓ or warns, `track`
  prints the error. The daemon stays "poll and react", with no new
  `daemon.sock` request. The cost: the own-pane case needs a detached process
  whose outcome only reaches the user through `track.log` and a notification,
  and commands write to herdr at the same time as the daemon's cycles.
- **Delegated to the daemon.** One long-lived process would own every herdr
  write: it could wait for a pane across cycles, order agent steps against its
  own title writes, and log everything to `daemon.log`, with no re-exec. The
  cost: a new `daemon.sock` request and the daemon waiting on panes inside
  `Serve`; commands become clients whose result arrives later (discover could
  no longer show the agent step per PR); a daemon restart drops pending work;
  and the daemon must reach every pane's session.

### Plugin manifest

`herdr-plugin.toml` declares the `discover` pane as a `popup` (herdr draws no
widget for plugins: the plugin draws its own TUI in a terminal), and a
"discover PRs" action that runs `pr-herdr discover`, which asks herdr to open
that pane. `herdr-plugin.toml` runs every command as `["/bin/sh", "bin/launch", …]`: herdr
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
- The tag must match `version` in `herdr-plugin.toml` (`v` + version), or the
  release fails before building: herdr's plugin marketplace shows that version.
  Bump the manifest in the PR that prepares the release.
- `install.sh` (POSIX sh, shellcheck-clean) takes only `VERSION`, `INSTALL_DIR`
  and `UNINSTALL=1`. It downloads with `gh` when it's logged in, else with curl,
  and verifies the checksum.
- Uninstall removes **everything** pr-herdr leaves: it stops the daemon,
  unregisters the plugin, and deletes the binary, the state dir, herdr's plugin
  state dir and the config dir. Update it whenever pr-herdr writes somewhere new.

### Deliberately absent

- `daemon run`: it would duplicate `poll`.
- A Ctrl+click link handler, and a `track` plugin action: a pane may display
  other panes' PRs, so a click doesn't mean the pane owns the PR.
- A notification of new search results: the user opens `discover` when they
  want to look.
- A `completion` command.

## herdr behavior (0.9.5)

Verified against a live herdr:
- `ping`, `workspace list/create`, `tab create/rename`, `pane get`,
  `pane list`;
- `pane report-metadata --title` (shows as the pane title);
- `agent start` and `agent prompt` (the agent answered);
- the herdr CLI honors `HERDR_SOCKET_PATH`;
- the plugin, linked: `[[startup]]` starts the daemon, actions run through
  `bin/launch` and receive `HERDR_PANE_ID`;
- a plugin `popup` pane, opened with `plugin pane open`.

herdr rejects agent names outside `^[a-z][a-z0-9_-]{0,31}$` (`agentName`). The
JSON shapes of these commands come from `herdr api schema --json`.

Not verified yet:
- `pane report-metadata --token`/`--clear-token` and the `$pr` sidebar rows;
- whether a `report-metadata` call without a token keeps the source's earlier
  tokens (pr-herdr always sends title and tokens together, so it doesn't rely
  on either answer);
- whether a `notification show` is visible (it returns success);
- whether pane shells get `HERDR_PANE_ID` and `HERDR_SESSION`;
- a second *running* herdr session (only a stopped one was tried).
