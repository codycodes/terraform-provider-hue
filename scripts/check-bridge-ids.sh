#!/bin/sh
# Fails if a Hue bridge ID that is not on the allowlist is found.
#
# A bridge ID is the bridge's MAC address with fffe in the middle, for example
# 001788fffe0a1b2c, so it identifies one physical device. Keep real IDs in the
# HUE_BRIDGE_ID environment variable, never in this repository.
#
#   scripts/check-bridge-ids.sh                 staged files (tracked files in CI)
#   scripts/check-bridge-ids.sh --message FILE  a commit message
#   scripts/check-bridge-ids.sh --history       every commit message in history
set -eu

root=$(git rev-parse --show-toplevel)
allow="$root/.github/bridge-id-allowlist.txt"
pattern='(^|[^0-9A-Za-z])[0-9A-Fa-f]{6}[Ff]{3}[Ee][0-9A-Fa-f]{6}([^0-9A-Za-z]|$)'

filter() {
  grep -Ei "$pattern" | while IFS= read -r line; do
    found=$(printf '%s\n' "$line" | grep -Eio '[0-9a-f]{6}fffe[0-9a-f]{6}' | tr 'A-F' 'a-f')
    for id in $found; do
      grep -qxF "$id" "$allow" || printf '%s\n' "$line"
    done
  done | sort -u
}

case "${1:-}" in
  --message) hits=$(filter < "$2") ;;
  --history) hits=$(git log --all --format='%h %s%n%b' | filter) ;;
  "") hits=$(git -C "$root" grep --cached -n -I -E "$pattern" -- . ':!*.pem' ':!go.sum' | filter || true) ;;
  *) echo "usage: $0 [--message FILE | --history]" >&2; exit 2 ;;
esac

if [ -n "$hits" ]; then
  echo "A Hue bridge ID was found. Bridge IDs identify a physical device;" >&2
  echo "set HUE_BRIDGE_ID instead of committing one:" >&2
  printf '%s\n' "$hits" >&2
  exit 1
fi
