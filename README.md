<p align="center">
  <img src="docs/images/pr-herdr-header.png" alt="Pixel art of a herd of goats, each one a pull request with a numbered ear tag: one with review comments, one with passing CI, one asleep and one stuck on a rock with a conflict" width="100%">
</p>

# pr-herdr

**Stop babysitting your pull requests. pr-herdr watches them and hands every
review, conflict and CI failure to the agent working on the PR.**

pr-herdr is a [herdr](https://herdr.dev) plugin. Link a pull request to a
herdr pane, and it watches the PR on GitHub and reacts to each event with the
prompt you set for it, so the agent in that pane picks up feedback as soon as
it lands.

<p align="center">
  <img src="docs/images/demo.gif" alt="A herdr workspace: pr-herdr track links a PR to the pane, names its tab, and the agent starts and gets the start prompt while the pane title shows the PR status; a changes-requested review arrives and the pane's agent gets a prompt to address it; the discover popup tracks two more PRs, each opening a tab whose agent gets its start prompt; pr-herdr untrack marks the first pane untracked" width="100%">
</p>

## What it does

**Track a PR.** Run `pr-herdr track <url>` in a pane, or pick PRs in the
`discover` popup, which lists the PRs you opened and the ones waiting for your
review. A PR picked in discover gets its own tab, named after it; `track` links
the pane you're in and renames nothing. pr-herdr starts your agent there and
sends it a first prompt (`start_prompt`). The pane's title shows the PR's
status, and herdr's sidebar can show which PR each pane tracks
([Sidebar](#sidebar)).

**Wait for events.** A background daemon polls GitHub and notices when
something happens on a tracked PR:

| | Events |
|---|---|
| Reviews | `review.requested` `review.approved` `review.changes_requested` `review.commented` `review.dismissed` |
| Comments | `comment.added` |
| CI | `ci.failed` `ci.passed` |
| Branch | `pr.conflict` `pr.pushed` |
| Lifecycle | `pr.merged` `pr.closed` `pr.reopened` |

**React with a prompt per event.** Rules in `config.toml` map events to an
action: send a prompt to the PR's agent, show a notification, or run a
command in the pane. Each prompt is a template, filled in with the PR's
details:

```toml
[[rules]]
on = ["pr.conflict"]
action = "prompt"
template = "{repo}#{number} ({url}) has merge conflicts. Rebase it on its base branch and resolve them."
```

With no rules set, requested changes and failed CI prompt the agent, and
every other event is a notification.

**Untrack it.** `pr-herdr untrack` (or the *stop tracking* action in herdr)
stops watching the PR. Its pane stays open, titled `⊘ untracked`. A PR is
also untracked when you close its pane, or after it's merged or closed.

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
curl -fsSL https://raw.githubusercontent.com/sbouchardet/pr-herdr/main/install.sh | sh
```

That's it: the `pr-herdr` binary is now in `~/.local/bin`.

<details>
<summary>Options, updating and uninstalling</summary>

`install.sh` downloads the latest release for your system (Linux or macOS,
amd64 or arm64) and checks its SHA-256. It downloads through the GitHub CLI
when it's logged in, otherwise with curl.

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

### Tracking details

- `track` renames neither the tab nor the pane. The PR shows in the pane's
  title and in its metadata tokens ([Sidebar](#sidebar)).
- In the pane `track` runs in, the agent starts once the command exits and the
  shell is free. Errors go to `track.log` in the state dir, and to a herdr
  notification.
- `track` in a pane that already tracks another PR opens the PR in a new tab
  instead, as discover does.

### Sidebar

The pane of a tracked PR reports two metadata tokens to herdr: `pr`, its key
(`acme/app#7`), and `pr_status`, its status without the number (`approved · CI ✓`,
empty when there's nothing to report). An untracked pane clears them. Show them
in the expanded sidebar from herdr's own `config.toml`, for example:

```toml
[ui.sidebar.agents]
rows = [
  ["state_icon", "workspace", "$pr"],
  ["agent", { token = "$pr_status", rules = [
      { contains = "changes requested", fg = "#f55", bold = true },
      { contains = "approved", fg = "#98c379" },
  ] }],
]
```

herdr forgets tokens when its server restarts; the daemon, which starts with
herdr, reports every tracked pane again on its first cycle.

### Commands

| Command | What it does | Without the daemon |
|---|---|---|
| `pr-herdr discover` | Opens the discover popup in herdr: the open PRs the `[discover]` searches find, the tracked ones marked `[✓]` with their pane. Tracks the PRs you check, each in a new tab; `ctrl+c` while tracking closes after the current PR. `--ui` draws it in the current terminal. | works |
| `pr-herdr track <pr>` | Tracks an open PR (`https://github.com/acme/app/pull/7` or `acme/app#7`) and links it to the current pane. Reports the PR on the pane (title and [tokens](#sidebar)) and renames neither tab nor pane; starts the repo's `agent` in the pane unless one runs there already, and sends `start_prompt`. In a pane that already tracks another PR, opens a new tab for it, as discover does. Refuses merged or closed PRs. | fails |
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

Daemon logs are in `~/.local/state/pr-herdr/daemon.log` (`pr-herdr daemon
status` shows the path).

## License

[MIT](LICENSE)
