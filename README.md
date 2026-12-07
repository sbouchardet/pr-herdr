# pr-herdr

A [herdr](https://herdr.dev) plugin that watches your GitHub PRs and reacts to
changes (reviews, comments, CI, conflicts, merges). It either sends a
notification or sends a prompt to the herdr pane linked to the PR.

## How it works

- A background daemon (started by herdr's `[[startup]]` hook) polls GitHub
  periodically.
- PRs get onto the list in two ways:
  - **Discovered**: GitHub searches (by default, open PRs you authored and PRs
    awaiting your review). These only produce notifications.
  - **Linked to a pane**: `pr-herdr track <url>` inside a herdr pane. Events
    on these PRs can send a prompt to the pane's agent, and the pane title
    shows the PR's status.
- Rules in `config.toml` decide what to do for each event.

## Install for development

> Prebuilt release binaries are planned. Until then, build from source as
> described below.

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

See [`config.example.toml`](config.example.toml). Daemon logs are in
`~/.local/state/pr-herdr/daemon.log` (`pr-herdr daemon status` shows the path).
