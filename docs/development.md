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

## Contributing

Every change reaches `main` through a pull request; nobody pushes to it
directly, the owner included. `.github/rulesets/` holds the rules, applied with
the GitHub API:

- `main.json`: changes need a pull request with the code owner's approval
  (`.github/CODEOWNERS`) and a passing `check` job (`.github/workflows/ci.yml`:
  lint, tests, shellcheck). Pull requests are squash-merged (the only merge
  method the repository allows); the commit takes the PR's title and
  description. No force pushes or branch deletion. Repository
  admins (only the owner) may merge their own pull requests without approval,
  but can't push directly.
- `release-tags.json`: only repository admins create, move or delete `v*` tags,
  which publish releases.

To apply or update them (repository rulesets need a public repo on GitHub Free):

```sh
gh api repos/sbouchardet/pr-herdr/rulesets --input .github/rulesets/main.json
gh api repos/sbouchardet/pr-herdr/rulesets --input .github/rulesets/release-tags.json
# update: gh api -X PUT repos/sbouchardet/pr-herdr/rulesets/<id> --input <file>
```
