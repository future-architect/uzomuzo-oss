#!/usr/bin/env bash
# One-time npm setup, run by a maintainer. See docs/publishing.md.
# Usage: npm/setup.sh publish <version> | npm/setup.sh trust [package...]
set -euo pipefail

REPO=future-architect/uzomuzo-oss
here=$(cd "$(dirname "$0")" && pwd)

publish() {
  local version=$1
  work=$(mktemp -d)
  trap 'rm -rf "$work"' EXIT
  gh release download "v$version" -R "$REPO" --dir "$work/release"
  cosign verify-blob "$work/release/checksums.txt" \
    --bundle "$work/release/checksums.txt.bundle" \
    --certificate-identity "https://github.com/$REPO/.github/workflows/release.yml@refs/tags/v$version" \
    --certificate-oidc-issuer https://token.actions.githubusercontent.com
  node "$here/pack.mjs" "$version" "$work/release" "$work/dist"
  node "$here/publish.mjs" --first "$work/dist"
}

trust() {
  local packages=("$@") p
  [ $# -gt 0 ] || packages=(uzomuzo @uzomuzo/{darwin,linux,win32}-{arm64,x64})
  # npm asks for 2FA on the terminal, so its output must not be captured.
  for p in "${packages[@]}"; do
    echo "== $p"
    npm trust github "$p" --repo "$REPO" --file release.yml --env release --allow-publish --yes || {
      echo "stopped at $p; fix the cause, then pass the remaining packages: npm/setup.sh trust $p ..." >&2
      exit 1
    }
    sleep 2
  done
  for p in "${packages[@]}"; do
    echo "== $p"
    npm trust list "$p"
  done
}

usage() {
  echo "usage: npm/setup.sh publish <version> | npm/setup.sh trust [package...]" >&2
  exit 2
}

case "${1:-}" in
  publish) [ $# -eq 2 ] || usage; publish "$2" ;;
  trust) shift; trust "$@" ;;
  *) usage ;;
esac
