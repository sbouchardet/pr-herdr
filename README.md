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

## How it works

- A background daemon (started by herdr's `[[startup]]` hook) polls GitHub
  periodically.
- PRs get onto the list in two ways:
  - **Discovered**: GitHub searches (by default, open PRs you authored and PRs
    awaiting your review). With `[[repos]]` configured, only PRs of the
    listed repos are kept, and a repo with a workspace gets a herdr tab per
    PR, optionally with an agent started in it.
  - **Tracked by hand**: `pr-herdr track <url>` inside a herdr pane links the
    PR to that pane.
- A PR linked to a pane shows its status as the pane title, and its events can
  send a prompt to the pane's agent.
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
and it adds two actions: "PR Herdr: poll now" and "PR Herdr: stop tracking PRs
in this pane". To start the daemon right away, without restarting herdr, run
`pr-herdr daemon start`. Then configure it (see
[Configuration](#configuration)) and check everything with `pr-herdr doctor`.

To work on pr-herdr itself, see [`docs/development.md`](docs/development.md).

## Usage

herdr starts the daemon (to start it by hand: `pr-herdr daemon start`).

| Command | What it does | Without the daemon |
|---|---|---|
| `pr-herdr track <pr>` | Tracks an open PR (`https://github.com/acme/app/pull/7` or `acme/app#7`) and links it to the current pane. A pane can track several PRs. Refuses merged or closed PRs. | fails |
| `pr-herdr track <pr> --pane w1:p2` | Same, linked to another pane. | fails |
| `pr-herdr track <pr> --no-pane` | Same, with notifications only. | fails |
| `pr-herdr untrack <pr>` | Stops tracking a PR. | works |
| `pr-herdr untrack --pane w1:p2` | Stops tracking every PR of a pane (default: the current one). | works |
| `pr-herdr list [--json]` | Every tracked PR, its pane and status. | works |
| `pr-herdr poll` | Asks the daemon for a cycle now and prints its events and actions. | only warns |
| `pr-herdr poll --dry-run` | Runs a cycle here and prints what would happen; runs no action and saves nothing. | works |
| `pr-herdr daemon start` | Starts the daemon in the background; a no-op if it's running. Needs herdr running. | — |
| `pr-herdr daemon stop` | Stops the daemon. | — |
| `pr-herdr daemon status` | Whether the daemon runs (exit code 1 if not), its last cycle and log. | — |
| `pr-herdr events` | The event kinds rules can match. | works |
| `pr-herdr doctor` | Checks config, GitHub auth, herdr, repos and the daemon. | works |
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

[discover]
queries = ["is:pr is:open author:@me", "is:pr is:open review-requested:@me"]

[notify]
notifiers = ["herdr"]             # where "notify" actions go

[[rules]]                         # global: applies to every PR
on = ["*"]                        # event kinds: `pr-herdr events`
action = "notify"                 # notify | prompt | run

[[repos]]                         # which repos are followed, and where
repo      = "acme/app"            # or a glob: "acme/*"
session   = "work"                # herdr session; omit for "default"
workspace = "app PRs"             # one tab per PR here; omit for no tabs
cwd       = "~/code/app"          # directory the PR's tab opens in
agent     = "claude"              # agent started in the tab

  [[repos.rules]]                 # added to the global rules for this repo
  on = ["review.changes_requested", "review.commented"]
  action = "prompt"
  template = "{actor} reviewed {repo}#{number} ({url}). Address the comments."
```

- **Repos** choose which PRs are followed. Without any `[[repos]]`, every PR
  the searches find is followed, with notifications only.
- **Rules** map event kinds to actions. A `prompt` rule's `template` is the
  text sent to the PR's agent. Placeholders: `{kind}` `{summary}` `{actor}`
  `{detail}` `{key}` `{repo}` `{number}` `{title}` `{url}` `{pane}`.
- **`pr.discovered`** is matched only by name: `"*"` and `"pr.*"` skip it, so
  a broad rule never fires for every PR a search finds. It fires once when a `[discover]` search brings in an open
  PR that isn't tracked yet (not for `track`). `{actor}` is the PR's author and
  `{detail}` the search that found it. For a repo with a `workspace`, it fires
  after the PR's tab opens and its agent starts, so a `prompt` rule can act
  on the new PR, such as reviewing it. The daemon's first cycle only records
  what the searches find, so starting pr-herdr doesn't fire it for every open
  PR. Adding a search or a repo later fires it for the PRs they bring in. A PR
  without a tab that leaves the results and comes back fires it again.
- A tab is opened once per PR. If you close it, it isn't reopened. A PR whose
  session isn't running waits, with notifications only, until it is. Merged
  and closed PRs keep their tab.
- pr-herdr doesn't create worktrees or check out branches. Say in your prompts
  how the agent should get the PR's code.

Daemon logs are in `~/.local/state/pr-herdr/daemon.log` (`pr-herdr daemon
status` shows the path).
