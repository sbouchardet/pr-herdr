<p align="center">
  <img src="docs/images/pr-herdr-header.png" alt="Pixel art of a herd of goats, each one a pull request with a numbered ear tag: one with review comments, one with passing CI, one asleep and one stuck on a rock with a conflict" width="100%">
</p>

# pr-herdr

A [herdr](https://herdr.dev) plugin that watches your GitHub PRs and reacts to
changes (reviews, comments, CI, conflicts, merges). It either sends a
notification or sends a prompt to the herdr pane linked to the PR.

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

`install.sh` downloads the latest release for your system (Linux or macOS,
amd64 or arm64), checks its SHA-256 and installs the `pr-herdr` binary in
`~/.local/bin`. While the repository is private, it downloads through the
[GitHub CLI](https://cli.github.com), so run `gh auth login` first.

```sh
gh api repos/sbouchardet/pr-herdr/contents/install.sh -H "Accept: application/vnd.github.raw" | sh
```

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

## Install for development

Requires herdr ≥ 0.7.5 on Linux or macOS. You also need the
[GitHub CLI](https://cli.github.com), authenticated with `gh auth login`.
The token comes from `gh auth token`.

### 1. CLI

```sh
make install               # builds and copies to ~/.local/bin/pr-herdr
```

### 2. Plugin

```sh
herdr plugin link "$PWD"                 # local development
CFG="$(herdr plugin config-dir pr-herdr)"
cp config.example.toml "$CFG/config.toml"   # optional
```

> Integrating the Go binary with herdr (the `herdr-plugin.toml` manifest) is
> the next step.

## Usage

The daemon must be running for `track` and `poll`. herdr starts it; to start
it by hand, run `pr-herdr daemon start`.

```sh
pr-herdr track https://github.com/acme/app/pull/7   # link to the current pane
pr-herdr track acme/app#7 --pane w1:p2               # link to another pane
pr-herdr track acme/app#7 --no-pane                  # notifications only
pr-herdr list                                        # PRs across all panes
pr-herdr untrack acme/app#7                          # or: untrack --pane w1:p2
pr-herdr poll                                        # immediate cycle (via the daemon)
pr-herdr poll --dry-run                              # show what would happen, run nothing
pr-herdr daemon start | stop | status
pr-herdr events                                      # event kinds for rules
pr-herdr doctor                                      # diagnostics
```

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
session   = "work"                # herdr session; omit for the daemon's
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
- A tab is opened once per PR. If you close it, it isn't reopened. A PR whose
  session isn't running waits, with notifications only, until it is. Merged
  and closed PRs keep their tab.

Daemon logs are in `~/.local/state/pr-herdr/daemon.log` (`pr-herdr daemon
status` shows the path).

## Use case: an agent per PR

You maintain `acme/app` and want an agent to look after each of your PRs while
you work on something else.

1. Configure the repo, with the prompts you want for each kind of event:

   ```toml
   [[rules]]
   on = ["*"]
   action = "notify"

   [[repos]]
   repo = "acme/app"
   workspace = "app PRs"
   cwd = "~/code/app"
   agent = "claude"

     [[repos.rules]]
     on = ["review.changes_requested"]
     action = "prompt"
     template = "{actor} requested changes on {url}. Check out the PR branch in a worktree, address the review and push."

     [[repos.rules]]
     on = ["ci.failed"]
     action = "prompt"
     template = "CI failed on {url}. Find the failing job, fix it and push."
   ```

2. Preview what the daemon would do, without touching anything:

   ```sh
   pr-herdr poll --dry-run
   # would open tab acme/app#42 in workspace "app PRs", start claude
   ```

3. Open a PR on GitHub. Within one poll interval, a tab `acme/app#42` appears
   in the workspace "app PRs", in `~/code/app`, with Claude running and the
   tab titled with the PR's status (`PR #42 · CI …`).

4. A reviewer requests changes. You get a herdr notification, and Claude in
   that tab receives the review prompt and starts working on it. When CI
   fails, it gets the CI prompt. `pr-herdr list` shows every PR and its pane.

5. When the PR is merged, pr-herdr stops following it. The tab stays, so you
   can read what the agent did before closing it.

pr-herdr doesn't create worktrees or check out branches. Say in your prompts
how the agent should get the PR's code, as in the example above.
