#!/usr/bin/env bash
# check-tari-grpc-drift.sh: report whether a Tari release's application gRPC
# protos differ from the ones this library was generated from.
#
# WHY THIS EXISTS: tari_generated/ is only as current as the last run of
# scripts/update-tari-grpc.sh, and nothing upstream announces proto changes.
# This check needs no proto toolchain (only git), so it can run on a schedule
# (.github/workflows/upstream-drift.yml) and tell a human when to regenerate.
#
# It compares the release's applications/minotari_app_grpc/proto/*.proto with
# tari_protos/*.proto, ignoring the go_package option that
# update-tari-grpc.sh sets, and the release tag with
# tari_generated.TariVersion.
#
# USAGE:
#   scripts/check-tari-grpc-drift.sh [tag]   # default: the latest release tag
#
# EXIT STATUS: 0 the protos match, 1 they differ (regenerate with
# scripts/update-tari-grpc.sh <tag>), 2 usage or setup error.
#
# REQUIRES: git, awk, diff.

set -euo pipefail

UPSTREAM_REPO="https://github.com/tari-project/tari.git"
REPO_PATH="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

for tool in git awk diff; do
  command -v "$tool" >/dev/null 2>&1 || { echo "error: $tool not found on PATH" >&2; exit 2; }
done

TAG="${1:-}"
if [ -z "$TAG" ]; then
  TAG="$(git ls-remote --tags --refs "$UPSTREAM_REPO" 'v*' \
    | awk '{ sub("refs/tags/", "", $2); print $2 }' \
    | grep -E '^v[0-9]+\.[0-9]+\.[0-9]+$' \
    | sort -V \
    | tail -n 1)"
  if [ -z "$TAG" ]; then
    echo "error: could not list tari release tags" >&2
    exit 2
  fi
fi

TMP_DIR="$(mktemp -d)"
trap 'rm -rf "$TMP_DIR"' EXIT

echo "Fetching tari $TAG protos ..."
if ! git clone --quiet --depth 1 --filter=blob:none --sparse --branch "$TAG" "$UPSTREAM_REPO" "$TMP_DIR/tari" 2>"$TMP_DIR/clone.log" ||
  ! git -C "$TMP_DIR/tari" sparse-checkout set applications/minotari_app_grpc/proto 2>>"$TMP_DIR/clone.log"; then
  cat "$TMP_DIR/clone.log" >&2
  echo "error: could not check out tari $TAG" >&2
  exit 2
fi
UPSTREAM_DIR="$TMP_DIR/tari/applications/minotari_app_grpc/proto"
if [ ! -d "$UPSTREAM_DIR" ]; then
  echo "error: tari $TAG has no applications/minotari_app_grpc/proto; update the scripts" >&2
  exit 2
fi
COMMIT="$(git -C "$TMP_DIR/tari" rev-parse HEAD)"

# strip removes go_package options, which update-tari-grpc.sh rewrites.
strip() { grep -v '^option go_package' "$1" || true; }

DRIFT=0
for f in "$UPSTREAM_DIR"/*.proto; do
  name="$(basename "$f")"
  if [ ! -f "$REPO_PATH/tari_protos/$name" ]; then
    echo "ADDED upstream:   $name"
    DRIFT=1
  elif ! diff -u <(strip "$REPO_PATH/tari_protos/$name") <(strip "$f") >"$TMP_DIR/$name.diff"; then
    echo "CHANGED upstream: $name"
    sed -n '3,40p' "$TMP_DIR/$name.diff" | sed 's/^/    /'
    if [ "$(wc -l <"$TMP_DIR/$name.diff")" -gt 40 ]; then
      echo "    ..."
    fi
    DRIFT=1
  fi
done
for f in "$REPO_PATH"/tari_protos/*.proto; do
  name="$(basename "$f")"
  if [ ! -f "$UPSTREAM_DIR/$name" ]; then
    echo "REMOVED upstream: $name"
    DRIFT=1
  fi
done

GENERATED="$(awk -F'"' '/^const TariVersion/ { print $2 }' "$REPO_PATH/tari_generated/upstream_version.go" 2>/dev/null || true)"
echo "tari_generated was generated from ${GENERATED:-an unrecorded version}; checked against $TAG ($COMMIT)."

if [ "$DRIFT" -ne 0 ]; then
  echo
  echo "DRIFT: tari $TAG's gRPC protos differ from tari_protos/."
  echo "Regenerate with: scripts/update-tari-grpc.sh $TAG"
  exit 1
fi
echo "No drift: tari $TAG's gRPC protos match tari_protos/."
if [ -n "$GENERATED" ] && [ "$GENERATED" != "$TAG" ]; then
  echo "(The protos are unchanged since $GENERATED; regenerating would only update tari_generated.TariVersion.)"
fi
