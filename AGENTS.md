---
description: go-tari-* ecosystem repo — Tari network Go tooling
---

# AGENTS.md

Instructions for AI coding agents (OpenCode, Claude Code, or any `agents.md`-compatible tool) working in this repository. Read this before making changes.

## Project

- **What this repo is:** GRPC wrapper/client library for the Tari network core node/wallet/base-layer gRPC interfaces, code generated from Tari core's protobuf definitions plus a hand-written wrapper layer. It also carries the Go clients for Tari Ootle (layer 2) under `ootle/`, hand-written against the tari-ootle source because upstream ships no Go client.
- **Module path:** `github.com/Jagtech-Services/go-tari-grpc-lib/v3`
- **Depends on:** none within the ecosystem (this is the base layer everything else builds on)

## Commands

- **Build:** `go build ./...`
- **Test:** `go test ./...`
- **Vet:** `go vet ./...`
- **Format:** `gofmt -l .` (should return nothing; `gofmt -w .` to fix)
- **Tidy:** `go mod tidy`
- **Regenerate L1 bindings:** `scripts/update-tari-grpc.sh <tari-tag>` (pinned toolchain from `.mise.toml`)
- **L1 drift check:** `scripts/check-tari-grpc-drift.sh [tari-tag]` (git only; exit 1 means regenerate)
- **Ootle drift check:** `scripts/check-ootle-drift.sh [tari-ootle-tag]` (exit 1 means a mirrored wire type changed upstream; after updating the Go types, re-record with `OOTLE_DRIFT_UPDATE=1`)

Run build + vet + gofmt + test before considering any change complete. CI will re-check all four; catch failures locally first.

## Conventions

- **Conventional Commits** required — commit type (`feat`/`fix`/`chore`/etc.) drives automated SemVer via release-please. Don't guess the type; pick the one that matches the actual change.
- **Rebase, never merge.** No merge commits in PR branches. Rebase onto `main` before pushing updates.
- **No direct commits/pushes to `main`.** Always via PR.
- Follow existing package structure and naming — don't introduce a new pattern without checking how sibling `go-tari-*` repos do it first (they should be consistent; if they're not, that's a bug to flag, not a license to add a third way).
- **Ootle wire types:** every Go type under `ootle/` that mirrors a tari-ootle Rust type ends its doc comment with `Upstream: <path>#<RustType>` (path relative to the tari-ootle repo root), mirrors every serde field with the exact JSON name, and has its fingerprint recorded in the package's `testdata/upstream-fingerprints.txt`. The drift checks depend on this; a type without a marker is invisible to them. A fingerprint covers only the type's own definition, so list the upstream code outside it that decides its JSON form as a `drift.Dep` in the package's `drift_test.go`. That code includes hand-written serde impls and what they call, `#[serde(with = ...)]` helpers, serde-generating macros, and field types or aliases that no Go type mirrors. Verify shapes against the Rust source, not the TypeScript bindings or `openrpc.json` (stale).
- **Ootle safety rules** (taripay-gateway moves real funds through these packages): never read an error, non-2xx, timeout, truncated or oversize answer as "not found", "empty" or a final status; never zero-fill a missing field; never put a URL, token or key in an error; a submit whose outcome is unknown must wrap `ootle.ErrAmbiguousSubmit` (shared by all three clients) as well as the client's own `ErrAmbiguousSubmit`; only `jsonrpc.ErrNotSent` proves a request was never sent.
- Pin dependency versions explicitly in `go.mod` — this ecosystem has a known history of version skew across repos on `go-tari-grpc-lib`; don't make it worse.

## Don't

- Don't push directly to `main` or force-push shared branches.
- Don't add merge commits — rebase instead.
- Don't touch generated/vendored code (anything under a `_generated`, `tari_generated`, `tari_protos`, or similar directory) by hand — regenerate it from source instead.
- Don't silently change the licensing header or LICENSE file — that's a human decision, flag it instead.
- Don't skip tests because "there weren't any before" — add coverage for what you touch.
- Don't hand-edit anything under the generated proto/grpc output directories — regenerate via `scripts/update-tari-grpc.sh` instead.
- Don't hand-edit `ootle/**/testdata/upstream-*fingerprints.txt` (type and `drift.Dep` fingerprints, walletd's handler fingerprints, any other recorded upstream fingerprints) — re-record with `OOTLE_DRIFT_UPDATE=1 scripts/check-ootle-drift.sh <tag>` after reviewing the upstream change (for a reported `drift.Dep`, the code its message names), and never re-record just to make a failing drift check pass. Don't keep an upstream fingerprint or digest anywhere else, such as a constant in a test: record it through `OOTLE_DRIFT_UPDATE=1` so that re-recording after review is the only way to change it.

## Disclosure

If you (the agent) are making a substantial autonomous contribution, make sure the human operator adds a disclosure note to the PR per `CONTRIBUTING.md`. Don't assume this happens automatically — mention it if it's about to be skipped.
