#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
#
# Prints the SHA-256 of everything a CI image is built from: its Dockerfile, package locks, metadata, and the toolchain pins the
# build and its checks read. automation/images/<image>/published.env records this value for the published image, so a pull request
# can tell whether the digest it pins was built from the inputs in its own tree, without building anything.
set -euo pipefail

usage() {
  echo "usage: automation/ci/ci-image-inputs.sh <go>" >&2
  exit 2
}

[ "$#" -eq 1 ] || usage
root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"

case "$1" in
  go)
    files=(
      .go-version
      automation/images/ci-go/Dockerfile
      automation/images/ci-go/metadata.env
      automation/images/ci-go/packages.lock
    )
    ;;
  *) usage ;;
esac

digest() {
  if command -v sha256sum >/dev/null 2>&1; then sha256sum; else shasum -a 256; fi | awk '{ print $1 }'
}

{
  for file in "${files[@]}"; do
    printf '%s %s\n' "$file" "$(digest < "$root/$file")"
  done
} | digest
