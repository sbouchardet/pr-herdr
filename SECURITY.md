# Security policy

## Reporting a vulnerability

Please don't open a public issue. Report it privately through GitHub:
[Report a vulnerability](https://github.com/sbouchardet/pr-herdr/security/advisories/new)
(the **Security** tab → **Report a vulnerability**).

Include what an attacker could do, the steps to reproduce, and the pr-herdr
and herdr versions (`pr-herdr version`, `herdr --version`). You'll get an
answer within a week. Fixes ship in a new release, with an advisory once it's
out.

## Supported versions

Only the latest release gets security fixes. Update with `install.sh` (see the
README).

## Scope

pr-herdr runs locally: it reads GitHub with your `gh auth token`, and sends
text to herdr panes. Reports about how it handles that token, the PR content it
puts into prompts, its state and config files, `install.sh` or the release
binaries are all in scope.
