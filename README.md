# go-tari-grpc-lib

Go bindings for the Tari network:

- **Layer 1:** gRPC bindings for the Tari base node, console wallet and p2pool, generated from the protobuf definitions of a pinned [tari-project/tari](https://github.com/tari-project/tari) release.
- **Ootle (layer 2):** hand-written clients for [tari-ootle](https://github.com/tari-project/tari-ootle), which ships no Go client. Each Go type mirroring a tari-ootle wire type is checked against the Rust source, and CI checks every week whether upstream has changed it.

```
go get github.com/Jagtech-Services/go-tari-grpc-lib/v3
```

| Package | What it is | Tracks |
|---|---|---|
| `tari_generated` | Generated L1 gRPC clients and messages (`BaseNode`, `Wallet`, `ShaP2Pool`) | tari `v6.3.0` (`tari_generated.TariVersion`) |
| `ootle` | Ootle value types: `Network`, `Address` (bech32m, destination tags), `ComponentAddress`, `ResourceAddress`, `VaultID`, `Amount` (u128), `Memo`, `SpendAuthorization`, and the shared `ErrAmbiguousSubmit` | tari-ootle `v0.57.0` (`ootle.UpstreamVersion`) |
| `ootle/walletd` | `tari_ootle_walletd` JSON-RPC client | tari-ootle `v0.57.0` |
| `ootle/indexer` | `tari_indexer` REST client, including its event and UTXO streams | tari-ootle `v0.57.0` |
| `ootle/validatornode` | `tari_validator_node` JSON-RPC client | tari-ootle `v0.57.0` |
| `ootle/jsonrpc` | The JSON-RPC 2.0 transport `walletd` and `validatornode` are built on | n/a |

The package docs (`go doc ./ootle/walletd` and so on) are the reference. This README covers what you need before reading them.

## Layer 1 (gRPC)

```go
import (
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	tari "github.com/Jagtech-Services/go-tari-grpc-lib/v3/tari_generated"
)

conn, err := grpc.NewClient("127.0.0.1:18142", grpc.WithTransportCredentials(insecure.NewCredentials()))
if err != nil { /* ... */ }
defer conn.Close()

tip, err := tari.NewBaseNodeClient(conn).GetTipInfo(ctx, &tari.Empty{})
```

`tari_protos/` holds the upstream `.proto` files exactly as released, except for their `go_package` option. `tari_generated/` is generated from them. Do not edit either by hand:

- `scripts/update-tari-grpc.sh <tari-tag>` regenerates both. It needs the toolchain pinned in `.mise.toml` and refuses to run with any other version.
- `scripts/check-tari-grpc-drift.sh [tari-tag]` uses git only. It compares `tari_protos/` with a tari release, the latest stable one by default, and exits 1 when they differ, meaning it is time to regenerate.

## Ootle clients

All three clients behave the same way, because taripay-gateway moves real funds through them.

- **Fail closed.** A transport error, a non-2xx answer, a timeout, or a truncated, oversized or malformed answer is an error. It is never read as "not found", "empty" or a final status. Required fields that are missing or null fail decoding instead of being zero-filled.
- **Ambiguous submissions.** Every error after which a transaction may have been submitted wraps `ootle.ErrAmbiguousSubmit`, together with the client's own `ErrAmbiguousSubmit`. Only errors that are provably pre-submission are left unwrapped: a refusal raised before the handler submits, or `jsonrpc.ErrNotSent`, meaning the request never left the client. Never build a replacement transaction for an ambiguous one until it is known to have failed. Each client's `ErrAmbiguousSubmit` doc says how to settle the outcome.
- **No secrets in errors.** Errors never contain the endpoint URL, its credentials, an API key or a token. Server-supplied text such as proxy error pages or daemon messages has them redacted.
- **No redirects** are followed. Responses are size-capped, except for the streamed lists, which have no fixed bound. Calls without a context deadline get a default timeout.

### Watching for payments (walletd)

```go
w, err := walletd.New("http://127.0.0.1:5100", // the daemon's json_rpc_address (upstream default)
	walletd.WithAPIKey(os.Getenv("WALLETD_API_KEY")),
	walletd.WithNetwork(ootle.Esmeralda),
)

xtr, _ := ootle.ParseResourceAddress(ootle.NativeTariResourceAddress)
paid, err := w.ListStealthUTXOs(ctx, walletd.StealthUTXOsListRequest{ResourceAddress: xtr},
	func(u *walletd.UTXO) bool {
		// CreditProblem refuses burnt, frozen and wrong-resource outputs, and
		// outputs the payer could still spend. The destination tag is chosen
		// by the payer.
		return u.CreditProblem(ootle.NativeTariResourceAddress) == "" &&
			bytes.Equal(u.DestinationTag(), orderTag)
	})
if err != nil {
	// The list could not be read. This is not "no payment".
}
```

`ListStealthUTXOs` decodes the list as it streams in and keeps only the outputs `keep` accepts. Anyone can grow an account's output list by sending it dust, so no response cap is applied. Bound the call with `ctx` instead.

### Sending (walletd)

```go
resp, err := w.StealthTransfer(ctx, req)
switch {
case err == nil:
	outcome, err := w.WaitTransactionOutcome(ctx, resp.TransactionID, 2*time.Minute)
	// outcome.IsFinal() == false (or err != nil) means not settled yet: wait again later.
	// outcome.Kind tells Accepted from OnlyFeeAccepted, Rejected and InvalidTransaction.
case ootle.IsAmbiguousSubmit(err):
	// The transfer may exist. Record it for reconciliation; do not send a replacement.
case errors.Is(err, jsonrpc.ErrNotSent):
	// It never reached the daemon, so it is safe to retry as is.
default:
	// The daemon refused it before submitting (invalid request, auth, ...).
}
```

`StealthTransfer` validates the request locally against the daemon's own rules before sending. Those rules cover the network, memo and destination-tag limits, and the output count. It sends at most 15 blinded outputs when a change output is possible.

### Indexer and validator node

`indexer.New(baseURL)` (upstream default `http://127.0.0.1:18300`) and `validatornode.New(baseURL)` take the same kind of options. Before trusting either for a network, call `indexer.Client.VerifyNetwork(ctx, ootle.MainNet)`. It also reports an indexer too old for this package as `ErrIncompatibleVersion`.

Each client keeps one transaction state local to itself, and neither treats it as final:

- **Indexer:** `Rejected` is only that indexer's local record. Only a `Finalized` answer settles a submission.
- **Validator node:** a `Commit` decision includes fee-only commits. Use `GetTransactionResultResponse.Outcome()`.

### Current limitations

- Fields that tari-ootle sends as base64 CBOR, such as epoch checkpoints and some indexer substate payloads, are returned as raw bytes and not decoded.
- `/utxos/stream` is consumed in its NDJSON framing only. The client asks for it explicitly, and the protobuf framing is not implemented.
- The validator node's `GET /health` is not wrapped.
- Engine-level structures such as substate diffs, events and logs are kept as `json.RawMessage`, apart from what is needed to decide outcomes.

## Upstream drift

Every Go type that mirrors a tari-ootle Rust type ends its doc comment with `Upstream: <path>#<RustType>`. Its fingerprint is recorded in the package's `testdata/upstream-fingerprints.txt`. Each package's `TestUpstreamDrift` compares the following against a tari-ootle checkout:

- the mirrored types: JSON field names, enum variants and fingerprints;
- the method and route tables against the daemons' dispatchers and routers;
- protocol constants: network bytes, HRPs, memo limits, hash domains and error codes.

```
scripts/check-ootle-drift.sh [tari-ootle-tag]   # default: latest release; exit 1 = drift
OOTLE_UPSTREAM_SRC=/path/to/tari-ootle scripts/check-ootle-drift.sh   # use a local checkout
```

When the check reports drift:

1. Review the upstream change.
2. Update the Go types and their tests.
3. Bump `ootle.UpstreamVersion` and `ootle.UpstreamCommit`.
4. Re-record the fingerprints with `OOTLE_DRIFT_UPDATE=1 scripts/check-ootle-drift.sh <tag>`. Never re-record just to make a failing check pass.

`.github/workflows/upstream-drift.yml` runs both drift checks every Monday and on demand.

## Migrating a hand-written Ootle client

A port that only renames calls can change behaviour, because these clients are stricter than typical hand-written ones:

- `ootle.ParseAddress` does not trim whitespace. It also refuses keys that are not canonical, non-identity Ristretto points, so test fixtures built from patterned bytes (`0x01..0x20`) must be regenerated with real keys.
- `ootle.SameResource` is false when either side is not a valid resource address. There is no textual fallback.
- `Address.Network()` returns `ootle.Network`, not a string. walletd's unauthorized error is code `401`.
- Burnt outputs are never creditable (`UTXO.CreditProblem`). A transaction status is decided from status and result together (`Outcome`), so a fee-only commit is not a success.
- walletd appends `/json_rpc` only to a URL with no path. Behind a path-prefixed proxy, pass the full `.../json_rpc` URL.

See the "Migrating from a hand-written client" section of `go doc ./ootle/walletd` for the rest.

## Development

```
go build ./... && go vet ./... && gofmt -l . && go test -race ./...
```

See `AGENTS.md` for conventions (Conventional Commits, rebase-only, Ootle safety rules) and `CONTRIBUTING.md` for the AI-disclosure rule.
