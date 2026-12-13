#!/usr/bin/env bash
# check-ootle-drift.sh: compare this library's Ootle packages with a Tari Ootle
# release and report every place the two no longer agree.
#
# WHY THIS EXISTS: Tari Ootle has no Go client, so this module carries its own
# copies of the daemons' wire types and method tables (ootle/...). Nothing
# upstream tells us when those change. This script does: it checks out a
# tari-ootle release and runs the TestUpstreamDrift tests, which compare
#
#   - every Go type that mirrors an upstream type (its doc comment says
#     "Upstream: <path>#<Type>") field by field, or variant by variant, with
#     the Rust definition, and its fingerprint with the one recorded when the
#     type was last reviewed (testdata/upstream-fingerprints.txt), so a changed
#     field type or serde attribute is caught even when the names still match;
#   - the upstream code outside those definitions that decides their JSON form
#     (hand-written serde impls, serde helpers, macros; each package's
#     drift_test.go lists it as drift.Deps), by fingerprint;
#   - the walletd and validator-node method tables with the daemons' JSON-RPC
#     dispatch tables, and the indexer route table with its REST router;
#   - address HRPs, network bytes and memo limits with their definitions.
#
# Every test that needs the checkout must be a TestUpstreamDrift* test or be
# called from one: ootle/internal/drift's TestUpstreamTestsRunInDriftScript
# checks that against the -run pattern below. Every package with a
# testdata/upstream-fingerprints.txt must run its own TestUpstreamDrift; this
# script fails (exit 2) when one did not.
#
# Run it against each new tari-ootle release BEFORE upgrading the daemons a
# payment system talks to. A clean run means the wire formats this library
# knows are unchanged; then bump ootle.UpstreamVersion/UpstreamCommit. A
# failing run lists what to review.
#
# USAGE:
#   scripts/check-ootle-drift.sh [tag]      # default: the latest release tag
#   OOTLE_UPSTREAM_SRC=/path/to/tari-ootle scripts/check-ootle-drift.sh
#                                           # use an existing checkout instead
#   OOTLE_DRIFT_UPDATE=1 scripts/check-ootle-drift.sh <tag>
#                                           # after review: record the new
#                                           # fingerprints (review the diff!)
#
# EXIT STATUS: 0 no drift, 1 drift found, 2 usage or setup error.
#
# REQUIRES: git, go.

set -euo pipefail

UPSTREAM_REPO="https://github.com/tari-project/tari-ootle.git"
REPO_PATH="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

for tool in git go; do
  command -v "$tool" >/dev/null 2>&1 || { echo "error: $tool not found on PATH" >&2; exit 2; }
done

# latest_release_tag prints the highest vMAJOR.MINOR.PATCH tag (no pre-releases).
latest_release_tag() {
  git ls-remote --tags --refs "$UPSTREAM_REPO" 'v*' \
    | awk '{ sub("refs/tags/", "", $2); print $2 }' \
    | grep -E '^v[0-9]+\.[0-9]+\.[0-9]+$' \
    | sort -V \
    | tail -n 1
}

TMP_DIR=""
cleanup() { if [ -n "$TMP_DIR" ]; then rm -rf "$TMP_DIR"; fi; }
trap cleanup EXIT

if [ -n "${OOTLE_UPSTREAM_SRC:-}" ]; then
  if [ "$#" -gt 0 ]; then
    echo "error: give either a tag or OOTLE_UPSTREAM_SRC, not both" >&2
    exit 2
  fi
  SRC="$(cd "$OOTLE_UPSTREAM_SRC" && pwd)"
  TAG="$(git -C "$SRC" describe --tags --exact-match 2>/dev/null || git -C "$SRC" rev-parse --short HEAD)"
else
  TAG="${1:-}"
  if [ -z "$TAG" ]; then
    TAG="$(latest_release_tag)"
    if [ -z "$TAG" ]; then
      echo "error: could not list tari-ootle release tags" >&2
      exit 2
    fi
  fi
  TMP_DIR="$(mktemp -d)"
  SRC="$TMP_DIR/tari-ootle"
  echo "Fetching tari-ootle $TAG ..."
  if ! git clone --quiet --depth 1 --branch "$TAG" "$UPSTREAM_REPO" "$SRC" 2>"$TMP_DIR/clone.log"; then
    cat "$TMP_DIR/clone.log" >&2
    echo "error: could not check out tari-ootle $TAG" >&2
    exit 2
  fi
fi

COMMIT="$(git -C "$SRC" rev-parse HEAD)"
TRACKED="$(awk -F'"' '/^const UpstreamVersion/ { print $2 }' "$REPO_PATH"/ootle/*.go 2>/dev/null | head -n 1)"
echo "Comparing with tari-ootle $TAG ($COMMIT); this library tracks ${TRACKED:-an unknown version}."

cd "$REPO_PATH"
LOG="$(mktemp)"
set +e
OOTLE_UPSTREAM_SRC="$SRC" go test -count=1 -v -run 'TestUpstreamDrift' ./ootle/... >"$LOG" 2>&1
STATUS=$?
set -e
# Each package's results end with its "ok <package>" or "FAIL <package>" line;
# packages without a drift test ("[no tests to run]") are left out.
grep -vE '^(=== (RUN|PAUSE|CONT)|\?|PASS$|testing: warning: no tests to run)|\[no tests to run\]$' "$LOG" || true
# The packages whose own TestUpstreamDrift ran: its result line (exactly that
# name, not another TestUpstreamDrift* test) comes before the package's "ok" or
# "FAIL" line.
MODULE="$(awk '$1 == "module" { print $2; exit }' go.mod)"
RAN_PKGS="$(awk '
  /^--- (PASS|FAIL): TestUpstreamDrift \(/ { ran = 1; next }
  /^(ok|FAIL)[ \t]+[^ \t]/ { if (ran) print $2; ran = 0 }
' "$LOG")"
SKIPPED="$(grep -cE '^--- SKIP: TestUpstreamDrift' "$LOG" || true)"
BROKEN="$(grep -cE '\[(setup|build) failed\]' "$LOG" || true)"
rm -f "$LOG"
if [ "$BROKEN" -gt 0 ]; then
  echo "error: this library does not build; fix that before checking for drift" >&2
  exit 2
fi
# Every package that records fingerprints must have run its own drift test.
EXPECTED=0
MISSING=""
for f in $(find ootle -path '*/testdata/upstream-fingerprints.txt' | sort); do
  EXPECTED=$((EXPECTED + 1))
  dir="${f%/testdata/upstream-fingerprints.txt}"
  if ! printf '%s\n' "$RAN_PKGS" | grep -qxF "$MODULE/$dir"; then
    MISSING="$MISSING $dir"
  fi
done
if [ "$STATUS" -eq 0 ]; then
  if [ "$EXPECTED" -eq 0 ]; then
    echo "error: no package under ootle/ records fingerprints; nothing was compared" >&2
    exit 2
  fi
  if [ -n "$MISSING" ] || [ "$SKIPPED" -gt 0 ]; then
    echo "error: not everything was compared: TestUpstreamDrift did not run in:${MISSING:- (none)}; $SKIPPED drift tests skipped" >&2
    exit 2
  fi
fi

if [ "${OOTLE_DRIFT_UPDATE:-}" = "1" ]; then
  echo
  echo "Recorded fingerprints for tari-ootle $TAG. Review 'git diff -- ootle' before committing."
  exit "$STATUS"
fi
if [ "$STATUS" -ne 0 ]; then
  echo
  echo "DRIFT: this library and tari-ootle $TAG disagree (see above)."
  echo "Update the Go types and tables, then re-record with: OOTLE_DRIFT_UPDATE=1 $0 $TAG"
  exit 1
fi
echo "No drift: the wire formats this library knows match tari-ootle $TAG."
if [ -n "$TRACKED" ] && [ "$TRACKED" != "$TAG" ]; then
  echo "Bump ootle.UpstreamVersion ($TRACKED) and ootle.UpstreamCommit to $TAG / $COMMIT."
fi
