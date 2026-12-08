# `pr-herdr discover`: pick the PRs to track

## Why

Today the daemon tracks every PR the `[discover] queries` find, and opens a tab
for those of a repo with a `workspace`. Not everything a search finds deserves
a pane and an agent. Tracking becomes the user's choice: searches only suggest,
and the user picks from a screen inside herdr.

## What changes

1. **Discovery only suggests.** The daemon no longer runs the queries. They feed
   the `discover` screen and nothing else. Only the user starts tracking a PR.
   This reverses a decision recorded in `docs/arch.md` ("Repos and tabs",
   `pr.discovered`); the reversal and its reason are recorded there, marked as
   decided with the user.
2. **`pr-herdr discover`** opens a herdr popup with a TUI:
   - it lists every PR the queries return, from any repo (narrowing belongs in
     the query);
   - a tracked PR shows checked and locked, with its workspace/pane;
   - the user checks untracked ones and confirms.
3. **A tracked PR always has a pane.** Checking a PR opens a tab for it.
   `track <pr>` inside a pane links it to that pane. `--no-pane` is removed.
4. **`[defaults]`** sets `session`, `workspace`, `cwd`, `agent` and
   `start_prompt`. A matching `[[repos]]` entry overrides them field by field.
   A repo without an entry uses `[defaults]`.
5. **`start_prompt`** is sent to the agent once, when `Track` opens the PR's tab.
   It uses the rule placeholders (`{repo}`, `{number}`, `{title}`, `{url}`,
   `{actor}`, …). Without it, the agent starts idle. It is not sent by
   `track <pr>` into an existing pane, because an agent may already be working
   there. `start_prompt` without `agent` is a config error.
6. **`untrack` keeps the pane** and sets its title to `⊘ untracked · <status>`.
7. **Closing a tracked PR's pane untracks it.** Without a pane there is no
   tracking. The PR comes back as a suggestion on the next `discover`.
8. **`pr.discovered`, `place` and `State.Baselined` are removed.** The
   `start_prompt` replaces the discovered-PR prompt.

## Non-goals

- Restructuring the daemon/poller beyond removing what this change makes dead.
- Notifying about new suggestions: the user opens `discover` when they want to
  look.
- Creating worktrees or checking out branches (unchanged).

## Approaches

| Approach | Trade-off | Picked |
|---|---|---|
| Go TUI (bubbletea + bubbles + lipgloss) in the `pr-herdr` binary, run in a herdr `popup` pane | Two deps, binary stays static; same stack as `cloudmanic/herdr-plus` | ✅ |
| `fzf --multi` in a shell popup | Little code, but needs fzf installed; locked "already tracked" rows are awkward | |
| Plain numbered prompt | No deps, but no "check a box" experience | |

herdr has no native widgets. A plugin draws its own TUI in a terminal it
declares under `[[panes]]`. Community plugins (herdr-bar,
herdr-plugin-manager) use `placement = "popup"` plus an action that runs
`herdr plugin pane open`.

## Design

The TUI is only an inbound adapter. The logic lives in a new core package,
applied to this responsibility only:

```
Inbound Adapter ──chama──▶ Inbound Port ◀──implementa── UseCase
UseCase ──chama──▶ Outbound Port ◀──implementa── Outbound Adapter
```

```
Package     internal/tracking

UseCases    ⬢ Discovery: implements Discoverer; uses PRSource, TrackedStore
            ⬢ Tracking:  implements Tracker;    uses PRSource, TrackedStore, Panes

Inbound     ⬢ Discoverer.Suggest(ctx) ([]Suggestion, error)
            ⬢ Tracker.Track(ctx, key string, to Target) (Location, error)
            ⬢ Tracker.Untrack(ctx, sel Selection) ([]string, error)

Outbound    ⬢ PRSource.SearchPRs / FetchPR                  ← github.Client
            ⬢ TrackedStore.Read / Update                    ← state.Store
            ⬢ Panes.In / OpenTab / SetPaneTitle / StartAgent / PromptAgent ← herdr.CLI

Entities    ⬢ Suggestion  { Key; Snapshot; Tracked *Location }
            ⬢ Location    { Session; Workspace; PaneID }
            ⬢ Target      { PaneID; Session }        PaneID "" = new tab from the Destination
            ⬢ Selection   { Key; PaneID; Session }   one PR, or every PR of a pane
            ⬢ Destination { Session; Workspace; Cwd; Agent; StartPrompt }
              ← config.Config.DestinationFor(repo): [defaults] overridden by [[repos]]
```

- **Inbound adapters:**
  - `internal/tui` (the discover screen) receives a `Discoverer` and a
    `Tracker`;
  - the `track`/`untrack` commands and the untrack action receive a `Tracker`.
- **Wiring:** `internal/cli`.
- **`Track`:**
  1. fetches the PR and refuses one that isn't open;
  2. returns the current `Location` if the PR is already tracked;
  3. otherwise resolves the `Destination`, opens the tab, starts the agent and
     sends `start_prompt`;
  4. sets the title and saves the entry. `state.Entry` gains `Workspace`.
- **`Suggest`:** runs the queries, dedupes, fetches each snapshot (title and
  status) and joins with the state.
- **Plugin:** `herdr-plugin.toml` gains `[[panes]] id = "discover"`
  (`placement = "popup"`, `bin/launch discover --ui`) and an action
  "PR Herdr: discover PRs" that opens it. `pr-herdr discover` typed in a pane
  asks herdr to open the same popup.
- **Poller:**
  - stops searching and placing, and no longer emits `pr.discovered`;
  - `unlinkDeadPanes` becomes "untrack when the pane is gone" (panes of a
    stopped session are still left alone).

## Left to the builder (my calls)

- An entry left without a pane in an existing `state.json` is untracked on the
  daemon's first cycle, with a log line.
- When neither `[defaults]` nor the repo sets a `workspace`, `Track` fails with
  a message naming `[defaults] workspace`. The TUI shows it on the PR's row.
- Keys in the TUI: `↑/↓` move, `space` checks, `enter` tracks the checked PRs,
  `esc` quits. Results stay on screen until a key is pressed.
- Snapshots are fetched concurrently (bounded) so the popup opens fast.

## Done when

- README, `config.example.toml` and `docs/arch.md` match the new behavior.
- `make lint test` is green, with use case tests on fakes of the three ports.
- The prototype runs inside a real herdr against an isolated state dir and
  config. Tracking from the popup opens the tab, starts the agent and sends
  `start_prompt`. `untrack` changes the title and leaves the pane open.
