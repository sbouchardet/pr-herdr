# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

pr-herdr is a [herdr](https://herdr.dev) plugin written in Go: the `pr-herdr` CLI watches the
user's GitHub PRs and notifies, or prompts the agent in the herdr pane linked to a PR.

- What each command does and how to configure it: `README.md`.
- Setting up a development install (CLI and plugin): `docs/development.md`.
- Architecture and the decisions behind it: `docs/arch.md`. Read it before changing how a
  command, the daemon, the state, the config or the plugin manifest behaves.

## Commands

Go and golangci-lint are pinned in `.tool-versions` (mise).

```sh
make build      # static binary → dist/pr-herdr
make test       # go test -race ./...
make lint
make install    # build + copy to ~/.local/bin
go test ./internal/poller -run TestDryRunChangesNothing   # one test
```

Run `make lint test` before calling a change done.

## Manual runs

Never touch the user's real state, config or herdr when trying things out. Isolate them with
`PR_HERDR_STATE_DIR`, `HERDR_PLUGIN_CONFIG_DIR`, `HERDR_SOCKET_PATH` and `HERDR_BIN_PATH`. A fake
herdr is a unix socket answering `{"result":{"type":"pong"}}` plus a no-op script.

## Conventions

- Code, comments and docs are in English.
- Decisions marked as the user's in `docs/arch.md` don't change without asking.
- When behavior changes, update the README, `config.example.toml` and `docs/arch.md` with it.
