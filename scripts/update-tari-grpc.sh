#!/usr/bin/env bash
# update-tari-grpc.sh — regenerate go-tari-grpc-lib's protos/Go bindings
# from a given upstream Tari release tag.
#
# WHY THIS EXISTS: go-tari-grpc-lib wraps Tari's application-facing GRPC
# interface (applications/minotari_app_grpc/proto in the tari-project/tari
# repo). That interface changes with every Tari release and the wrapper repo
# has historically drifted badly out of sync (confirmed 2026-08-16: base_node
# and wallet protos were 800+ line diffs behind current source). This script
# makes "update to release vX.Y.Z" a repeatable one-command operation instead
# of a manual proto-by-proto diff exercise.
#
# WHAT IT DOES:
#   1. Shallow-clones tari-project/tari at the given tag into a scratch dir.
#   2. Checks that the upstream proto directory holds exactly the proto files
#      listed in PROTO_FILES below, and stops if Tari added or removed one:
#      a new upstream proto is a decision for a human (add it to PROTO_FILES),
#      never something to skip silently.
#   3. Copies those protos into a work dir and sets their go_package option to
#      this module's own tari_generated package. The import path is read from
#      go.mod, so it follows the module (including its /vN suffix) instead of
#      being hardcoded. Upstream's protos do not set go_package; any they do set
#      is replaced.
#   4. Checks that protoc, protoc-gen-go and protoc-gen-go-grpc are the versions
#      pinned in .mise.toml, so the same input always produces the same output.
#   5. Runs protoc to regenerate tari_generated/*.pb.go for every proto, plus
#      *_grpc.pb.go for every proto that declares a `service` (detected, not
#      hardcoded). It also writes tari_generated/upstream_version.go, recording
#      the Tari tag and commit the bindings came from (TariVersion, TariCommit).
#   6. Diffs the result against what is committed, reports what changed and
#      applies it (stale generated files are removed). It does NOT commit.
#      Review the diff, run build/vet/gofmt/test, then commit yourself.
#
# USAGE:
#   ./update-tari-grpc.sh <tari-release-tag> [path-to-go-tari-grpc-lib-clone]
#
# EXAMPLE:
#   ./update-tari-grpc.sh v6.3.0 /workspace/go-tari-grpc-lib
#
# REQUIRES: git, awk, protoc, protoc-gen-go, protoc-gen-go-grpc on PATH, at the
# versions pinned in the repo's .mise.toml (`mise install` provides them).
# Set ALLOW_TOOL_VERSION_MISMATCH=1 to run with other versions anyway; the
# generated headers will then differ from a pinned run.

set -euo pipefail

TAG="${1:?usage: update-tari-grpc.sh <tari-release-tag> [path-to-go-tari-grpc-lib-clone]}"
REPO_PATH="${2:-$(pwd)}"

if [ ! -f "$REPO_PATH/go.mod" ]; then
  echo "error: $REPO_PATH has no go.mod; pass the path of a go-tari-grpc-lib checkout" >&2
  exit 1
fi
MODULE_PATH="$(awk '$1 == "module" { print $2; exit }' "$REPO_PATH/go.mod")"
case "$MODULE_PATH" in
  */go-tari-grpc-lib | */go-tari-grpc-lib/v[0-9]*) ;;
  *)
    echo "error: $REPO_PATH/go.mod declares module '$MODULE_PATH', not go-tari-grpc-lib" >&2
    exit 1
    ;;
esac
GO_PACKAGE="$MODULE_PATH/tari_generated"

for tool in git awk protoc protoc-gen-go protoc-gen-go-grpc; do
  command -v "$tool" >/dev/null 2>&1 || { echo "error: $tool not found on PATH" >&2; exit 1; }
done

# pinned_version TOOL prints the version .mise.toml pins TOOL to (empty if none).
pinned_version() {
  awk -F'"' -v tool="$1" '$1 ~ "^" tool " *= *$" { print $2; exit }' "$REPO_PATH/.mise.toml" 2>/dev/null || true
}

# check_version TOOL ACTUAL compares ACTUAL (leading "v" ignored) with the pin.
check_version() {
  local tool="$1" actual="${2#v}" want
  want="$(pinned_version "$tool")"
  want="${want#v}"
  if [ -z "$want" ]; then
    echo "error: .mise.toml does not pin $tool; pin it so regeneration is reproducible" >&2
    exit 1
  fi
  if [ "$actual" != "$want" ]; then
    if [ "${ALLOW_TOOL_VERSION_MISMATCH:-0}" = "1" ]; then
      echo "warning: $tool is $actual, .mise.toml pins $want (ALLOW_TOOL_VERSION_MISMATCH=1)" >&2
    else
      echo "error: $tool is $actual, .mise.toml pins $want (run 'mise install', or set ALLOW_TOOL_VERSION_MISMATCH=1)" >&2
      exit 1
    fi
  fi
}

check_version protoc "$(protoc --version | awk '{ print $NF }')"
check_version protoc-gen-go "$(protoc-gen-go --version | awk '{ print $NF }')"
check_version protoc-gen-go-grpc "$(protoc-gen-go-grpc --version | awk '{ print $NF }')"

SCRATCH_DIR="$(mktemp -d)"
trap 'rm -rf "$SCRATCH_DIR"' EXIT

echo "==> Cloning tari-project/tari @ $TAG (shallow)..."
git clone --quiet --depth 1 --branch "$TAG" https://github.com/tari-project/tari.git "$SCRATCH_DIR/tari"
TARI_COMMIT="$(git -C "$SCRATCH_DIR/tari" rev-parse HEAD)"

UPSTREAM_PROTO_DIR="$SCRATCH_DIR/tari/applications/minotari_app_grpc/proto"
if [ ! -d "$UPSTREAM_PROTO_DIR" ]; then
  echo "error: $UPSTREAM_PROTO_DIR doesn't exist in this tag — Tari may have moved the proto dir. Update this script." >&2
  exit 1
fi

# The protos go-tari-grpc-lib consumes. The script stops if upstream's proto
# directory holds any file not listed here, or lacks one that is.
PROTO_FILES=(base_node block network p2pool sidechain_types transaction types wallet)

UPSTREAM_FILES="$(cd "$UPSTREAM_PROTO_DIR" && for f in *.proto; do echo "${f%.proto}"; done | sort)"
EXPECTED_FILES="$(printf '%s\n' "${PROTO_FILES[@]}" | sort)"
if [ "$UPSTREAM_FILES" != "$EXPECTED_FILES" ]; then
  echo "error: upstream proto files at $TAG differ from PROTO_FILES:" >&2
  diff <(echo "$EXPECTED_FILES") <(echo "$UPSTREAM_FILES") | sed -n 's/^</  only in PROTO_FILES:/p; s/^>/  only upstream:     /p' >&2
  echo "Decide whether each belongs in this library, update PROTO_FILES, and re-run." >&2
  exit 1
fi

WORK_PROTO_DIR="$SCRATCH_DIR/work_protos"
GEN_DIR="$SCRATCH_DIR/generated"
mkdir -p "$WORK_PROTO_DIR" "$GEN_DIR"

echo "==> Copying protos and setting go_package = \"$GO_PACKAGE\"..."
for f in "${PROTO_FILES[@]}"; do
  # Drop any go_package option upstream sets, then insert ours right after the
  # `package` line (option statements must follow syntax/package).
  grep -v '^option go_package' "$UPSTREAM_PROTO_DIR/$f.proto" |
    awk -v opt="option go_package = \"$GO_PACKAGE\";" '{ print } /^package / { print opt }' \
      > "$WORK_PROTO_DIR/$f.proto"
  if ! grep -q "^option go_package = \"$GO_PACKAGE\";" "$WORK_PROTO_DIR/$f.proto"; then
    echo "error: $f.proto has no 'package' line to anchor go_package to" >&2
    exit 1
  fi
done

echo "==> Regenerating Go bindings..."
SERVICE_FILES=()
for f in "${PROTO_FILES[@]}"; do
  if grep -q '^service ' "$WORK_PROTO_DIR/$f.proto"; then
    SERVICE_FILES+=("$f")
    protoc \
      --proto_path="$WORK_PROTO_DIR" \
      --go_out="$GEN_DIR" --go_opt=paths=source_relative \
      --go-grpc_out="$GEN_DIR" --go-grpc_opt=paths=source_relative \
      "$WORK_PROTO_DIR/$f.proto"
  else
    protoc \
      --proto_path="$WORK_PROTO_DIR" \
      --go_out="$GEN_DIR" --go_opt=paths=source_relative \
      "$WORK_PROTO_DIR/$f.proto"
  fi
done
echo "    services: ${SERVICE_FILES[*]}"

cat > "$GEN_DIR/upstream_version.go" <<EOF
// Code generated by scripts/update-tari-grpc.sh. DO NOT EDIT.

package tari_generated

// TariVersion is the tari-project/tari release tag the protos in tari_protos/
// and the Go bindings in this package were generated from.
const TariVersion = "$TAG"

// TariCommit is the tari-project/tari commit TariVersion pointed at when the
// bindings were generated.
const TariCommit = "$TARI_COMMIT"
EOF

echo "==> Diffing against current repo state..."
# report_dir LABEL HAVE_DIR WANT_DIR PATTERN prints each file matching PATTERN
# that the regeneration adds, removes or changes.
report_dir() {
  local label="$1" have="$2" want="$3" pattern="$4" name
  echo ""
  echo "--- $label ---"
  for name in $(cd "$want" && ls $pattern 2>/dev/null) $(cd "$have" && ls $pattern 2>/dev/null); do
    if [ ! -f "$want/$name" ]; then
      echo "REMOVED: $label$name"
    elif [ ! -f "$have/$name" ]; then
      echo "ADDED:   $label$name"
    elif ! cmp -s "$have/$name" "$want/$name"; then
      echo "CHANGED: $label$name"
    fi
  done | sort -u
}
CHANGES="$(
  report_dir "tari_protos/" "$REPO_PATH/tari_protos" "$WORK_PROTO_DIR" '*.proto'
  report_dir "tari_generated/" "$REPO_PATH/tari_generated" "$GEN_DIR" '*.pb.go upstream_version.go'
)"
echo "$CHANGES"

if ! echo "$CHANGES" | grep -qE '^(ADDED|REMOVED|CHANGED):'; then
  echo ""
  echo "==> No changes detected — go-tari-grpc-lib is already current with $TAG."
  exit 0
fi

echo ""
echo "==> Applying changes to $REPO_PATH..."
rm -f "$REPO_PATH"/tari_protos/*.proto "$REPO_PATH"/tari_generated/*.pb.go "$REPO_PATH"/tari_generated/upstream_version.go
cp "$WORK_PROTO_DIR"/*.proto "$REPO_PATH/tari_protos/"
cp "$GEN_DIR"/*.go "$REPO_PATH/tari_generated/"

echo ""
echo "==> Done. Review the diff, then in $REPO_PATH:"
echo "      git diff"
echo "      go build ./... && go vet ./... && gofmt -l . && go test ./..."
echo "    Upstream changes to message/service shapes reach consumers directly;"
echo "    note any breaking ones in the commit message (feat!/BREAKING CHANGE)."
