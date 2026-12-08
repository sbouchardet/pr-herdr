<p align="center">
  <img src="docs/images/pr-herdr-header.png" alt="Pixel art of a herd of goats, each one a pull request with a numbered ear tag: one with review comments, one with passing CI, one asleep and one stuck on a rock with a conflict" width="100%">
</p>

# pr-herdr

**Stop babysitting your pull requests. pr-herdr watches them and hands every
review, comment and CI failure to the agent working on the PR.**

pr-herdr tracks the pull requests you care about, the ones you opened and the
ones others want you to review, and lets you configure how agents react to
them. A review, a comment or a failing CI run becomes a notification, or a
prompt to the agent in the PR's [herdr](https://herdr.dev) pane, so each round
of feedback is picked up right away instead of whenever someone next checks
GitHub. Faster iterations, without watching the PR page.

<p align="center">
  <img src="docs/images/demo.gif" alt="A herdr workspace: pr-herdr track links a PR to the pane, names its tab, and the agent starts and gets the start prompt while the pane title shows the PR status; a changes-requested review arrives and the pane's agent gets a prompt to address it; the discover popup tracks two more PRs, each opening a tab whose agent gets its start prompt; pr-herdr untrack marks the first pane untracked" width="100%">
</p>

## How it works

- A background daemon (started by herdr's `[[startup]]` hook) polls GitHub
  periodically.
- You choose which PRs are tracked, and every tracked PR has a herdr pane:
  - **Discover**: `pr-herdr discover` opens a herdr popup with the PRs your
    GitHub searches find (by default, open PRs you authored and PRs awaiting
    your review). Check the ones to track: each gets a new tab, set by
    `[defaults]` and `[[repos]]`, optionally with an agent started in it and a
    `start_prompt` sent to it.
  - **Track by hand**: `pr-herdr track <url>` inside a herdr pane links the
    PR to that pane, names the tab after the PR (when the tab has other panes,
    the pane gets the PR's name and the tab lists its panes' PRs, separated by
    commas), and starts the agent and sends `start_prompt` like
    discover does. In the pane `track` runs in, the agent starts once the
    command exits and the shell is free (errors: `track.log` in the state
    dir, and a herdr notification). In a pane that already tracks another PR, the PR gets a new
    tab instead, as in discover.
- A tracked PR shows its status as its pane's title, and its events can send a
  prompt to the pane's agent. Untracking a PR leaves its pane open, titled
  `⊘ untracked`.
- Rules in `config.toml` decide what to do for each event: notify, prompt the
  agent, or run a command in the pane.

## Install

pr-herdr has two parts, and you install both:

1. **The CLI**, `pr-herdr`: it runs the daemon that polls GitHub and reacts to
   PR changes, and the commands you use in your panes.
2. **The herdr plugin**: it starts the daemon whenever herdr starts, and adds
   pr-herdr actions to herdr.

Requires herdr ≥ 0.9.5 on Linux or macOS, and the
[GitHub CLI](https://cli.github.com) logged in (`gh auth login`): pr-herdr
reads GitHub with `gh auth token`.

### 1. CLI

Run:

```sh
gh api repos/sbouchardet/pr-herdr/contents/install.sh -H "Accept: application/vnd.github.raw" | sh
```

That's it: the `pr-herdr` binary is now in `~/.local/bin`.

<details>
<summary>Options, updating and uninstalling</summary>

`install.sh` downloads the latest release for your system (Linux or macOS,
amd64 or arm64) and checks its SHA-256. While the repository is private, it
downloads through the GitHub CLI.

Options, as environment variables (put them before `sh`):

| Variable | Default | |
|---|---|---|
| `VERSION` | `latest` | a release tag, such as `v0.1.0` |
| `INSTALL_DIR` | `~/.local/bin` | where the binary goes |
| `UNINSTALL` | | `1` removes pr-herdr completely |

Running it again updates to the latest release. `UNINSTALL=1` stops the
daemon, unregisters the plugin from herdr, and deletes the binary, the state
(`~/.local/state/pr-herdr`, `~/.local/state/herdr/plugins/pr-herdr`) and the
config (`$(herdr plugin config-dir pr-herdr)`, including `.env`). Tabs
pr-herdr opened in herdr are left as they are.

</details>

### 2. Plugin

```sh
herdr plugin install sbouchardet/pr-herdr
```

The plugin runs the CLI installed above (found in `PATH` or `~/.local/bin`);
it doesn't build anything. On every herdr start it starts the pr-herdr daemon,
and it adds three actions: "PR Herdr: discover PRs", "PR Herdr: poll now" and
"PR Herdr: stop tracking PRs in this pane". To start the daemon right away, without restarting herdr, run
`pr-herdr daemon start`. Then configure it (see
[Configuration](#configuration)) and check everything with `pr-herdr doctor`.

To work on pr-herdr itself, see [`docs/development.md`](docs/development.md).

## Usage

herdr starts the daemon (to start it by hand: `pr-herdr daemon start`).

### Discover

<p align="center">
  <img src="docs/images/discover.gif" alt="The discover screen: open PRs grouped by the search that found them, one already tracked; four are checked, confirmed, and each gets a new tab with claude started in it" width="100%">
</p>

`discover` lists the open PRs your `[discover]` searches find, grouped by the
first search that found each one, and tracks the ones you check. Each row shows
the PR's CI and review status, and where tracking would open it
(`→ workspace · agent · prompt`), or the pane of a PR already tracked (`[✓]`).
The panel below shows the selected PR's author, its search, its destination
and the `start_prompt` its agent would get.

Open it from herdr, as a popup:

- run the plugin action **PR Herdr: discover PRs**, or
  `herdr plugin action invoke --plugin pr-herdr discover` from any pane;
- or bind a key to it in herdr's `config.toml` (a plugin can't declare one),
  then run `herdr server reload-config`, and
  `HERDR_SESSION=<name> herdr server reload-config` for every other session
  that's running:

  ```toml
  [[keys.command]]
  key = "prefix+d"
  type = "plugin_action"
  command = "pr-herdr.discover"
  description = "PR Herdr: discover PRs"
  ```

`pr-herdr discover --ui` draws the same screen in the current terminal.

| Key | What it does |
|---|---|
| `↑` `↓` (`k` `j`) | Move. |
| `space` (`x`) | Check or uncheck the PR, and move down. A tracked PR can't be checked: untrack it from its pane. |
| `a` | Check, or uncheck, every PR on screen. |
| `/` | Filter by key, title or author; `enter` keeps the filter, `esc` clears it. |
| `enter` | Show the checked PRs and where each opens; `enter` again tracks them. |
| `esc` | Back from the confirm screen, clear the filter, or quit. |
| `q` | Clear the filter, or quit, from the list. |

Tracking opens a tab per PR in its destination workspace, then starts its agent
and sends `start_prompt` when those are set, one PR after the other. A PR whose
tab can't open (no workspace configured, say) isn't tracked and shows `✗`; a PR
whose agent fails to start or whose prompt fails to send stays tracked, and the
screen shows the error as a warning. `ctrl+c` while tracking closes after the
current PR.

### Commands

| Command | What it does | Without the daemon |
|---|---|---|
| `pr-herdr discover` | Opens the discover popup in herdr: the open PRs the `[discover]` searches find, the tracked ones marked `[✓]` with their pane. Tracks the PRs you check, each in a new tab; `ctrl+c` while tracking closes after the current PR. `--ui` draws it in the current terminal. | works |
| `pr-herdr track <pr>` | Tracks an open PR (`https://github.com/acme/app/pull/7` or `acme/app#7`) and links it to the current pane. Names the tab after the PR; when the tab has other panes, names the pane after the PR and the tab after its panes' PRs (`acme/app#3, acme/app#7`); starts the repo's `agent` in the pane unless one runs there already, and sends `start_prompt`. In a pane that already tracks another PR, opens a new tab for it, as discover does. Refuses merged or closed PRs. | fails |
| `pr-herdr track <pr> --pane w1:p2` | Same, linked to another pane. | fails |
| `pr-herdr untrack <pr>` | Stops tracking a PR. Its pane stays open, titled `⊘ untracked`. | works |
| `pr-herdr untrack --pane w1:p2` | Stops tracking every PR of a pane (default: the current one). | works |
| `pr-herdr list [--json]` | Every tracked PR, its pane and status. | works |
| `pr-herdr poll` | Asks the daemon for a cycle now and prints its events and actions. | only warns |
| `pr-herdr poll --dry-run` | Runs a cycle here and prints what would happen; runs no action and saves nothing. | works |
| `pr-herdr daemon start` | Starts the daemon in the background; a no-op if it's running. Needs herdr running. | — |
| `pr-herdr daemon stop` | Stops the daemon. | — |
| `pr-herdr daemon status` | Whether the daemon runs (exit code 1 if not), its last cycle and log. | — |
| `pr-herdr events` | The event kinds rules can match. | works |
| `pr-herdr doctor` | Checks config, GitHub auth, herdr, `[defaults]`, repos and the daemon. | works |
| `pr-herdr version` | Prints the version. | works |

The daemon exits by itself when herdr stops.

## Configuration

The config lives in `$(herdr plugin config-dir pr-herdr)/config.toml`. The
daemon re-reads it every cycle, so edits apply without a restart. Run
`pr-herdr doctor` to check it.
[`config.example.toml`](config.example.toml) documents every key.

```toml
[poll]
interval_seconds = 120            # minimum 30

[discover]                        # the searches `pr-herdr discover` lists
queries = ["is:pr is:open author:@me", "is:pr is:open review-requested:@me"]

[defaults]                        # where a PR picked in discover opens
session   = "default"             # herdr session
workspace = "PRs"                 # one tab per PR here
agent     = "claude"              # agent started in the tab
start_prompt = "Read PR {repo}#{number} ({url})."  # sent to it once; omit to start it idle

[notify]
notifiers = ["herdr"]             # where "notify" actions go

[[rules]]                         # global: applies to every PR
on = ["*"]                        # event kinds: `pr-herdr events`
action = "notify"                 # notify | prompt | run

[[repos]]                         # overrides [defaults] for a repo, adds rules
repo      = "acme/app"            # or a glob: "acme/*"
session   = "work"
workspace = "app PRs"
cwd       = "~/code/app"          # directory the PR's tab opens in
start_prompt = "{actor} opened {repo}#{number} ({url}). Review it."

  [[repos.rules]]                 # added to the global rules for this repo
  on = ["review.changes_requested", "review.commented"]
  action = "prompt"
  template = "{actor} reviewed {repo}#{number} ({url}). Address the comments."
```

- **Discover** lists every PR the searches return, from any repo: narrow it in
  the query (`repo:acme/app`, `org:acme`). The daemon doesn't run the
  searches, so nothing is tracked unless you pick it.
- **Defaults and repos** say where a PR picked in discover opens. The first
  `[[repos]]` entry matching the PR overrides each field of `[defaults]` it
  sets. Without a `workspace` in either, discover can't track the PR.
  `agent` needs a `workspace`, and `start_prompt` needs an `agent`.
- **`start_prompt`** is sent once, when discover opens the PR's tab or
  `pr-herdr track` links the PR to a pane, so a PR you pick when it's already
  waiting for review gets its first prompt. `track` sends it to the agent
  already running in the pane, if any, instead of starting one. Placeholders:
  those of templates, with `{actor}` the PR's author.
- **Rules** map event kinds to actions. A `prompt` rule's `template` is the
  text sent to the PR's agent. Placeholders: `{kind}` `{summary}` `{actor}`
  `{detail}` `{key}` `{repo}` `{number}` `{title}` `{url}` `{pane}`.
- Closing a tracked PR's pane untracks it. A pane in a herdr session that
  isn't running is kept: it may come back with the session. Merged and closed
  PRs are untracked after their event, and keep their pane.
- pr-herdr doesn't create worktrees or check out branches. Say in your prompts
  how the agent should get the PR's code.

### Upgrading from 0.1

Tracking is now your choice: the daemon no longer tracks what the searches
find. In an older `config.toml`:

- remove `enabled` from `[discover]`: config parsing is strict, so it's now an
  error that stops the daemon, `track` and `discover`;
- remove `only_linked` from `[[rules]]`, for the same reason: every tracked PR
  has a pane, so the key no longer has anything to skip;
- replace a rule on `pr.discovered`, which no longer fires, with a
  `start_prompt` in `[defaults]` or the repo's `[[repos]]` entry;
- give `[defaults]` (or each `[[repos]]` entry) a `workspace`, or discover
  can't open tabs.

PRs an older version tracked without a pane are untracked on the daemon's
first cycle: pick them again in `pr-herdr discover`.

Daemon logs are in `~/.local/state/pr-herdr/daemon.log` (`pr-herdr daemon
status` shows the path).
