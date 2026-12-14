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
- **No secrets in errors.** Errors never contain the endpoint URL, its credentials, an API key or a token. Server-supplied text such as proxy error pages or daemon messages has them redacted, together with anything shaped like a token the wallet daemon issues (a JSON Web Token, or a `tw_` or `tc_` token), which a client cannot know in advance. The walletd and validatornode clients' HTTP error (`jsonrpc.HTTPError`) quotes nothing of a body that reads like JSON-RPC, as received or once control characters are removed: one that contains the word `jsonrpc`, or a `result` or `params` member name right after a quote, however that quote is escaped (a proxy's page may embed the request as a JSON string, as HTML or percent-encoded, in UTF-16, or with a line break every few characters). Nor does it quote a body over 64 KiB, which it does not look through. In what it does quote, any run of 64 or more hex digits is replaced by `[redacted]` too: that is how the wallet daemon's secret keys are written, and no such check sees every form a proxy may echo a request in. The indexer's `StatusError` keeps such runs, which name transactions and substates in its messages; no indexer request carries a secret key. A transport error keeps Go's own text, which can name the host and port dialled or the host name looked up, but never the URL's userinfo, path or query: where Go's text quotes one (a server that echoes the request line back makes it quote the request target), it is replaced by `[redacted]`, as in the text of a read that failed.
- **No redirects** are followed. Responses are size-capped, except for the streamed lists, whose length has no fixed bound (each entry is still capped). Calls without a context deadline get a default timeout.

### Watching for payments (walletd)

```go
w, err := walletd.New("http://127.0.0.1:5100", // the daemon's json_rpc_address (upstream default)
	walletd.WithAPIKey(os.Getenv("WALLETD_API_KEY")),
	walletd.WithNetwork(ootle.Esmeralda),
)

xtr, _ := ootle.ParseResourceAddress(ootle.NativeTariResourceAddress)
paid, err := w.ListStealthUTXOs(ctx, walletd.StealthUTXOsListRequest{ResourceAddress: xtr},
	func(u *walletd.UTXO) bool {
		// CreditProblem refuses burnt, frozen, Invalid, Spent and
		// wrong-resource outputs, and outputs the payer could still spend.
		// Credit an output the first time it is seen on chain with no
		// problem; one first seen Spent or Invalid needs manual review. The
		// destination tag is chosen by the payer.
		return u.IsOnChain &&
			u.CreditProblem(ootle.NativeTariResourceAddress) == "" &&
			bytes.Equal(u.DestinationTag(), orderTag)
	})
if err != nil {
	// The list could not be read. This is not "no payment".
}
```

`ListStealthUTXOs` decodes the list as it streams in and keeps only the outputs `keep` accepts. Anyone can grow an account's output list by sending it dust, so the list as a whole has no size cap. Each output is still held to `WithMaxResponseBytes` (64 MiB by default) and nesting depth is limited. Bound how long the call may take with `ctx`.

If walletd runs with `indexer_trust = "verify"` (the default is `"trust"`), an output can turn Unspent again without being validated again: a freeze or unfreeze re-versions it, and the wallet adopts the new version once the indexer proves it. An output whose spend key the payer chose, which the wallet marked Invalid, can so come back as Unspent with no problem, and neither the list nor a record of the outputs once seen Invalid catches it. With `"verify"`, accept payments only in a resource no payer can freeze (its owner and Freeze rule admit only a party you trust; native XTR's Freeze rule is DenyAll), or review them by hand. See `walletd.UTXO.CreditProblem`.

### Sending (walletd)

```go
resp, err := w.StealthTransfer(ctx, req)
switch {
case err == nil:
	outcome, err := w.WaitTransactionOutcome(ctx, resp.TransactionID, 2*time.Minute)
	if err != nil || !outcome.IsFinal() {
		// Not settled yet: wait again later.
		return
	}
	// outcome.Kind tells Accepted from OnlyFeeAccepted, Rejected and InvalidTransaction.
	// OnlyFeeAccepted does not prove that nothing was paid: the wallet puts a merged
	// stealth transfer's payments in the fee intent, so read what it committed first.
	// Rejected and InvalidTransaction are the wallet's record, not settled network
	// outcomes: settle them before paying again. A Rejected transfer can still commit
	// until the network's epoch is more than 3 epochs past its max_epoch;
	// InvalidTransaction (Expired() or not) is the wallet giving up. Only an indexer's
	// Finalized Commit, or the network's epoch being more than 3 epochs past max_epoch
	// without a commit (checked with a validator node), settles them; the balance and
	// output status never show that a transfer will not commit. Until then a
	// replacement must spend the same inputs. See walletd.OutcomeRejected and
	// walletd.OutcomeInvalidTransaction.
case ootle.IsAmbiguousSubmit(err):
	// The transfer may exist. Record it for reconciliation; do not send a replacement.
case errors.Is(err, jsonrpc.ErrNotSent):
	// It never reached the daemon, so it is safe to retry as is.
default:
	// The daemon refused it before submitting (invalid request, auth, ...).
}
```

`StealthTransfer` validates the request locally against the daemon's own rules before sending. Those rules cover the network, memo and destination-tag limits, and the output count. It refuses more than 16 blinded outputs, but it cannot know whether the daemon will add a change output, which also counts toward 16. A transfer of 16 blinded outputs that needs change fails only after it was sent. The daemon answers 500, which is reported as an ambiguous error although nothing was submitted. Send at most 15 unless you know there will be no change.

### Indexer and validator node

`indexer.New(baseURL)` (upstream default `http://127.0.0.1:18300`) and `validatornode.New(baseURL)` take the same kind of options. Before trusting an indexer for a network, call `VerifyNetwork(ctx, ootle.MainNet)`. It also reports an indexer whose `/info` this package cannot read (an older release) as `ErrIncompatibleVersion`, but it does not compare versions: call `CheckCompatible()` on the info it returns, which accepts any patch release of the minor release this package mirrors, since a newer indexer's additions and changed meanings decode without error.

Each client keeps one transaction state local to itself, and neither treats it as final:

- **Indexer:** `Rejected` is only that indexer's local record. Only a `Finalized` Commit settles a submission, and only as far as its execution result says (a Commit can be a fee-intent commit, and the fee intent can hold the payment itself). A `Finalized` Abort is final only once the network's epoch is more than 3 epochs past the transaction's `max_epoch`: up to `max_epoch` a resubmission is sequenced again, and a shard group that prepared it can still finalize it as COMMIT up to two epochs later, so until then a replacement must spend the same inputs. The indexer may also keep answering a cached Abort after a later attempt committed, so after that point confirm an Abort with a validator node.
- **Validator node:** a `Commit` decision includes fee-intent commits (`OnlyFeeAccepted`), whose fee intent can hold the payment. An `Abort`, or no result, is not final until the network's epoch is more than 3 epochs past the transaction's `max_epoch`, and a node keeps answering an earlier attempt's Abort until its shard group sequences the new attempt. Use `GetTransactionResultResponse.Outcome()`.

### Current limitations

- Fields that tari-ootle sends as base64 CBOR, such as epoch checkpoints and some indexer substate payloads, are returned as raw bytes and not decoded.
- `/utxos/stream` is consumed in its NDJSON framing only. The client asks for it explicitly, and the protobuf framing is not implemented.
- The validator node's `GET /health` is not wrapped.
- Engine-level structures such as substate diffs, events and logs are kept as `json.RawMessage`, apart from what is needed to decide outcomes.

## Upstream drift

Every Go type that mirrors a tari-ootle Rust type ends its doc comment with `Upstream: <path>#<RustType>`. Its fingerprint is recorded in the package's `testdata/upstream-fingerprints.txt`. The JSON form of a type often depends on code outside its definition: hand-written serde impls, serde helper modules, macros, field types that no Go type mirrors. Each package's `drift_test.go` lists that code as `drift.Dep`s, and their fingerprints are recorded in the same file. Each package's `TestUpstreamDrift` compares the following against a tari-ootle checkout:

- The mirrored types: JSON field names, enum variants and fingerprints. A type defined twice upstream fails the check.
- The listed serde code, by fingerprint. A mirrored type that does not derive serde, or that names a serde helper, fails the check until that code is listed.
- The method and route tables against the daemons' dispatchers and routers.
- Protocol constants: network bytes, HRPs, memo limits and hash domains.
- The application error codes of walletd and the validator node. For walletd this also covers the fingerprints of the handlers that `preSubmitCodes` was reviewed against (in `testdata/upstream-handler-fingerprints.txt`) and of the code that dispatches to them. For the validator node it covers `submit_transaction`, whose error mapping `submitOutcomeUnknown` was reviewed against, and the mempool code that raises its validation refusal. For the indexer it covers the code that decides which HTTP statuses prove a submission was refused before it ran: the submit handler, the error responses, the rate limiter, the server's layer stack, and the versions of axum and tower-http (whose extractors and body limit answer 413, 415 and 422 before the handler runs).
- The `Cargo.lock` versions of the transport crates (axum, axum-jrpc, tower-http) whose answers the error classification relies on.

A fingerprint covers only the code it names. Code that the named code calls in turn is covered only where it is listed too, for example a `Display` impl that a `Serialize` impl uses. Comments and formatting (whitespace, line wrapping, rustfmt's trailing commas) do not change a fingerprint. A failing `drift.Dep` names what to review against it.

```
scripts/check-ootle-drift.sh [tari-ootle-tag]   # default: latest release; exit 1 = drift
OOTLE_UPSTREAM_SRC=/path/to/tari-ootle scripts/check-ootle-drift.sh   # use a local checkout
```

The script exits 2 when it compared less than it should: every package with a `testdata/upstream-fingerprints.txt` must have run its own `TestUpstreamDrift`, and no drift test may be skipped.

When the check reports drift:

1. Review the upstream change.
2. Update the Go types and their tests.
3. For each walletd handler reported, review walletd's method table (permissions, `Submits`), `preSubmitCodes` and the finalizing methods against it. For the validator node, review `submitOutcomeUnknown` against `submit_transaction`. For a reported dependency, review what its message names.
4. Bump `ootle.UpstreamVersion` and `ootle.UpstreamCommit`, and make the validator node's block fixtures again with `ootle/validatornode/testdata/gen_block_fixtures.rs` (its header says how). The client passes blocks through undecoded, so no drift check covers the block type; the fixtures are written by upstream's own serde, and their diff shows what changed.
5. Re-record the fingerprints with `OOTLE_DRIFT_UPDATE=1 scripts/check-ootle-drift.sh <tag>`. This rewrites every `ootle/**/testdata/upstream-*fingerprints.txt`, the handler and submit-path files included; those files are never edited by hand. Never re-record just to make a failing check pass.

`.github/workflows/upstream-drift.yml` runs both drift checks every Monday and on demand.

## Migrating a hand-written Ootle client

A port that only renames calls can change behaviour, because these clients are stricter than typical hand-written ones:

- `ootle.ParseAddress` does not trim whitespace. It also refuses keys that are not canonical, non-identity Ristretto points, so test fixtures built from patterned bytes (`0x01..0x20`) must be regenerated with real keys.
- `ootle.SameResource` is false when either side is not a valid resource address. There is no textual fallback.
- `Address.Network()` returns `ootle.Network`, not a string. walletd's unauthorized error is code `401`.
- Burnt, Invalid and Spent outputs, and outputs whose status the package does not know, are never creditable (`UTXO.CreditProblem`). An output the wallet marks Invalid can carry the payer's own key with the right value and memo. A transaction status is decided from status and result together (`Outcome`), so a fee-intent commit (`OnlyFeeAccepted`) is not a success, nor proof that nothing was paid: walletd puts a merged native-XTR stealth transfer, payments included, in the fee intent.
- walletd appends `/json_rpc` only to a URL with no path (or only `/`). Behind a path-prefixed proxy, pass the full `.../json_rpc` URL.

See the "Migrating from a hand-written client" section of `go doc ./ootle/walletd` for the rest.

## Development

```
go build ./... && go vet ./... && gofmt -l . && go test -race ./...
```

See `AGENTS.md` for conventions (Conventional Commits, rebase-only, Ootle safety rules) and `CONTRIBUTING.md` for the AI-disclosure rule.
