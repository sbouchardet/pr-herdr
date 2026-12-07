#!/bin/sh
# Installs the pr-herdr CLI from its GitHub releases.
#
#   sh install.sh                                  latest release into ~/.local/bin
#   VERSION=v0.1.0 INSTALL_DIR=/usr/local/bin sh install.sh
#   UNINSTALL=1 sh install.sh                      remove pr-herdr completely
#
# Downloads with the GitHub CLI when it's logged in (needed while the repo is
# private), otherwise with curl.
set -eu

REPO="sbouchardet/pr-herdr"
VERSION="${VERSION:-latest}"
INSTALL_DIR="${INSTALL_DIR:-$HOME/.local/bin}"

fail() {
  echo "pr-herdr: $*" >&2
  exit 1
}

asset_name() {
  case "$(uname -s)" in
    Linux) os=linux ;;
    Darwin) os=darwin ;;
    *) fail "unsupported OS: $(uname -s) (linux and macOS only)" ;;
  esac
  case "$(uname -m)" in
    x86_64 | amd64) arch=amd64 ;;
    aarch64 | arm64) arch=arm64 ;;
    *) fail "unsupported CPU: $(uname -m) (amd64 and arm64 only)" ;;
  esac
  echo "pr-herdr_${os}_${arch}.tar.gz"
}

# download <asset> <dir>: the asset and checksums.txt of $VERSION into <dir>.
download() {
  if command -v gh >/dev/null 2>&1 && gh auth status >/dev/null 2>&1; then
    if [ "$VERSION" = latest ]; then
      gh release download -R "$REPO" -p "$1" -p checksums.txt -D "$2"
    else
      gh release download "$VERSION" -R "$REPO" -p "$1" -p checksums.txt -D "$2"
    fi || fail "download of $VERSION failed"
    return
  fi
  command -v curl >/dev/null 2>&1 || fail "needs curl, or the GitHub CLI (gh) logged in"
  base="https://github.com/$REPO/releases/latest/download"
  [ "$VERSION" = latest ] || base="https://github.com/$REPO/releases/download/$VERSION"
  if ! curl -fsSL -o "$2/$1" "$base/$1" || ! curl -fsSL -o "$2/checksums.txt" "$base/checksums.txt"; then
    fail "download of $VERSION failed (the repo is private: log in with \`gh auth login\` and retry)"
  fi
}

sha256_check() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum -c -
  else
    shasum -a 256 -c -
  fi
}

install_pr_herdr() {
  asset="$(asset_name)"
  tmp="$(mktemp -d)"
  trap 'rm -rf "$tmp"' EXIT
  download "$asset" "$tmp"
  (cd "$tmp" && grep " $asset\$" checksums.txt | sha256_check >/dev/null) ||
    fail "checksum mismatch for $asset; nothing was installed"
  tar -xzf "$tmp/$asset" -C "$tmp" pr-herdr
  { mkdir -p "$INSTALL_DIR" && install -m 755 "$tmp/pr-herdr" "$INSTALL_DIR/pr-herdr"; } 2>/dev/null ||
    fail "can't write to $INSTALL_DIR (run with sudo, or choose another INSTALL_DIR)"
  echo "installed $("$INSTALL_DIR/pr-herdr" version) in $INSTALL_DIR"
  case ":$PATH:" in
    *":$INSTALL_DIR:"*) ;;
    *) echo "$INSTALL_DIR is not in your PATH; add: export PATH=\"$INSTALL_DIR:\$PATH\"" ;;
  esac
  echo "next: pr-herdr doctor"
}

uninstall_pr_herdr() {
  bin="$INSTALL_DIR/pr-herdr"
  [ -x "$bin" ] || bin="$(command -v pr-herdr 2>/dev/null || true)"
  if [ -n "$bin" ]; then
    "$bin" daemon stop >/dev/null 2>&1 || true
  fi

  config="${XDG_CONFIG_HOME:-$HOME/.config}/herdr/plugins/config/pr-herdr"
  herdr_state="${XDG_STATE_HOME:-$HOME/.local/state}/herdr/plugins/pr-herdr"
  if command -v herdr >/dev/null 2>&1; then
    config="$(herdr plugin config-dir pr-herdr 2>/dev/null || echo "$config")"
    # A GitHub install is removed with its files; a local link is only unregistered.
    herdr plugin uninstall pr-herdr >/dev/null 2>&1 ||
      herdr plugin unlink pr-herdr >/dev/null 2>&1 || true
  fi

  for path in "$bin" "$config" "$herdr_state" "${XDG_STATE_HOME:-$HOME/.local/state}/pr-herdr"; do
    if [ -n "$path" ] && [ -e "$path" ]; then
      rm -rf "$path" || fail "can't remove $path (run with sudo?)"
      echo "removed $path"
    fi
  done
  echo "pr-herdr uninstalled (tabs it opened in herdr were left as they are)"
}

main() {
  if [ "${UNINSTALL:-}" = 1 ]; then
    uninstall_pr_herdr
  else
    install_pr_herdr
  fi
}

main
