# Development

How pr-herdr is built, and why: [`arch.md`](arch.md). Installing and using it:
the [README](../README.md).

## Install for development

Go and golangci-lint are pinned in `.tool-versions` ([mise](https://mise.jdx.dev)).

```sh
make install               # builds and copies to ~/.local/bin/pr-herdr
herdr plugin link "$PWD"   # registers this checkout as the plugin
CFG="$(herdr plugin config-dir pr-herdr)"
cp config.example.toml "$CFG/config.toml"   # optional
```

The plugin runs whatever `pr-herdr` is in `PATH` or `~/.local/bin`, so
`make install` is all it takes to try a change.

## Checks

```sh
make lint test
```
