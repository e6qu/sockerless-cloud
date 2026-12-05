#!/usr/bin/env bash
# Vendor (or refresh) one source file of a GitHub repository verbatim into
# specs/cloud-api/<cloud>/.
#
# Some behaviour no specification states is fixed by a client's or a reference
# implementation's source: the AWS Common Runtime's SigV4 chunk signing, the
# Gateway Load Balancer tunnel handler's GENEVE parsing, the ElastiCache cluster
# client's configuration read. The simulator takes such facts from a vendored,
# pinned copy of the file, never from memory.
#
# Usage:
#   scripts/fetch-github-source.sh <cloud> <repo>[@<branch>] <path> <local-file> <license>
#   scripts/fetch-github-source.sh aws awslabs/aws-c-auth@main source/aws_signing.c aws-c-auth-sigv4-signing.c.gz Apache-2.0
#
# <local-file> carries its own extension and ends in .gz. The pin is the commit
# that last touched the file on <branch> (default: the repository's default
# branch), so the freshness check reports drift only when the file changes.
set -euo pipefail

if [ $# -ne 5 ]; then
  echo "usage: $0 <cloud> <repo>[@<branch>] <path> <local-file> <license>" >&2
  exit 2
fi

CLOUD="$1"
ORIGIN="$2"
UPSTREAM_PATH="$3"
LOCAL_FILE="$4"
LICENSE="$5"
REPO="${ORIGIN%@*}"
BRANCH=""
case "$ORIGIN" in *@*) BRANCH="${ORIGIN#*@}" ;; esac
case "$LOCAL_FILE" in
*.gz) ;;
*)
  echo "error: $LOCAL_FILE must end in .gz" >&2
  exit 2
  ;;
esac

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
DEST_DIR="$ROOT/specs/cloud-api/$CLOUD"
if [ ! -d "$DEST_DIR" ]; then
  echo "error: no vendored specifications for cloud $CLOUD" >&2
  exit 2
fi

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
git clone --quiet --filter=blob:none --no-checkout --single-branch ${BRANCH:+--branch "$BRANCH"} "https://github.com/$REPO" "$work/repo"
SHA="$(git -C "$work/repo" log -1 --format=%H -- "$UPSTREAM_PATH")"
if [ -z "$SHA" ]; then
  echo "no upstream commit found for $UPSTREAM_PATH in $ORIGIN" >&2
  exit 1
fi

echo "Fetching $ORIGIN/$UPSTREAM_PATH @ ${SHA:0:12}"
git -C "$work/repo" show "$SHA:$UPSTREAM_PATH" >"$work/source"
if [ ! -s "$work/source" ]; then
  echo "error: $UPSTREAM_PATH is empty at ${SHA:0:12}" >&2
  exit 1
fi
gzip -9 -n -c "$work/source" >"$DEST_DIR/$LOCAL_FILE"

bash "$ROOT/scripts/spec-sources-row.sh" "$DEST_DIR/SOURCES.md" "$CLOUD" \
  "$LOCAL_FILE" "$ORIGIN" "$UPSTREAM_PATH" "$LICENSE" "$SHA"

echo "Vendored $DEST_DIR/$LOCAL_FILE ($(wc -c <"$DEST_DIR/$LOCAL_FILE" | tr -d ' ') bytes gzipped)"
