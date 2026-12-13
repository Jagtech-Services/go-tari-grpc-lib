// Package validatornode is a client for the JSON-RPC API of a Tari Ootle
// validator node (tari_validator_node, tari-ootle v0.57.0), built on
// ootle/jsonrpc.
//
// Methods lists every method the node dispatches. The read-only ones have
// typed methods (GetIdentity, GetCommittee, GetAllVNs, GetConsensusStatus,
// GetEpochManagerStats, GetSubstate, GetTransactionResult, ...). The ones
// that change the node's state (submit_transaction, add_peer,
// clear_diagnostic_events, create_backup_snapshot,
// prepare_layer_one_transaction) are reached only through Call, with the
// request and response types this package defines for them. The node's
// openrpc.json is stale and was not used: every shape here is taken from the
// upstream Rust source.
//
// # Safety
//
//   - The node authenticates no one: whoever reaches its JSON-RPC port can
//     call every method, the state-changing ones included. Keep the port
//     private. The node also refuses (HTTP 421, IsHostRefused) requests for a
//     host name its operator did not allow. A wrong URL path is not refused:
//     the node answers it with its web UI (HTTP 200, HTML), which surfaces
//     as a *jsonrpc.HTTPError with StatusCode 200.
//   - Transport hardening comes from ootle/jsonrpc: redirects are never
//     followed, the endpoint URL never appears in an error, a response is
//     read only up to a limit (WithMaxResponseBytes, 64 MiB by default) and
//     a call whose context has no deadline gets a default timeout (60 s; a
//     health poller should set a shorter one with WithDefaultTimeout, as
//     GetEpochManagerStats waits for a scanning node's initial scan).
//   - Answers are decoded fail-closed: a required field that is missing or
//     null, a member whose name differs only in case (as encoding/json folds
//     names, Unicode included), a duplicate member, a value of the wrong type
//     or out of range, an unknown enumeration value and inconsistent fields
//     are errors wrapping ErrInvalidResponse, never zero values. An upstream Option is a pointer (or a nil
//     json.RawMessage). Unknown members are skipped, so a node that adds
//     fields still works.
//   - Only JSON-RPC code 404 (IsNotFound) means "not found", and only for the
//     node asked: a validator node stores what involves its own shard group,
//     and a transaction result only once finalized. A transport failure, an
//     HTTP error (421, the web UI's HTTP 200 for a wrong path, a proxy's 404
//     or 5xx, even one whose body is a JSON-RPC error), a timeout or an
//     oversize answer is never "not found" or "empty".
//   - A transaction result's FinalDecision is Commit also when only its fee
//     intent was committed and its main intent was rejected. Use
//     GetTransactionResultResponse.Outcome, which tells Accepted from
//     OnlyFeeAccepted and Rejected, before treating a transaction as done.
//     OnlyFeeAccepted does not prove that a payment was not made either:
//     the fee intent can hold it (see OutcomeOnlyFeeAccepted).
//   - A submit_transaction call through Call whose outcome is unknown returns
//     an error wrapping ErrAmbiguousSubmit; settle it by looking the
//     transaction up (see ErrAmbiguousSubmit), never from the answer to a
//     resend. A payment system should submit through the indexer or wallet
//     daemon instead; the node takes the transaction's JSON form, not the
//     indexer's base64 envelope.
//   - Errors are prefixed "validatornode: " and wrap the *jsonrpc.Error or
//     *jsonrpc.HTTPError the node answered with, so errors.As works; an
//     error wrapping jsonrpc.ErrNotSent proves the request never left. Branch
//     on the codes (CodeNotFound, ...) with the helpers (IsNotFound, ...),
//     never on message text. The node sends every JSON-RPC answer with HTTP
//     status 200; the helpers do not match a JSON-RPC error that came with
//     another status, which a proxy wrote, although jsonrpc.ErrorCode still
//     reports its code.
//
// # Encodings
//
// Public keys, transaction ids, block ids and template addresses are 64 hex
// digits; a SubstateAddress (the shard-space address of a substate version,
// used by get_committee, get_state and shard keys) is 80; a substate id
// ("component_<hex>") is a string. The epoch hash of get_epoch_manager_stats
// is an array of 32 numbers (FixedHash), get_state's data an array of
// numbers (Bytes), durations {"secs","nanos"} (Duration) and timestamps
// "YYYY-MM-DD HH:MM:SS.f" in UTC (DateTime). Transactions, blocks, substate
// values and executions are passed through as json.RawMessage.
package validatornode
