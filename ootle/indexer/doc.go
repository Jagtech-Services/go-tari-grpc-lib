// Package indexer is a client for the REST API of a Tari Ootle indexer
// (tari_indexer, tari-ootle v0.57.0). It has a typed method for every route
// of the indexer's API router (see Routes), including its streams: the
// server-sent event routes /events and /transactions/events/stream, and
// /utxos/stream in its newline-delimited JSON framing.
//
// # Safety
//
// The client is meant for indexers that others may run or reach:
//
//   - Redirects are never followed: a 3xx is returned as a *StatusError.
//   - The base URL never appears in an error. Its secrets are removed from
//     error messages a server echoes back: the userinfo (user, password and
//     the Basic Authorization value built from them), the base path and its
//     longer segments, and the query and its values, each as written,
//     escaped, and as Go's %q verb quotes it. A transport error keeps Go's
//     own text, which can name the host and port dialled or the host name
//     looked up, but never the URL's userinfo, path or query: where Go's
//     text quotes one (a server that echoes the request line back makes it
//     quote the request target), it is replaced by "[redacted]", as in the
//     text of a read that failed.
//   - Responses are read whole only up to a limit (DefaultMaxResponseBytes,
//     64 MiB, upstream's own client limit); past it a call fails with
//     ErrResponseTooLarge instead of decoding a truncated document. Error
//     bodies are read up to 64 KiB. Stream lines are limited to
//     MaxStreamLineBytes.
//   - A call whose context has no deadline gets DefaultTimeout. Event streams
//     have no overall deadline but fail after DefaultStreamIdleTimeout without
//     any bytes (the indexer sends keep-alives every 15 s).
//   - Path parameters are escaped and queries built with net/url.
//
// # Decoding
//
// Every response is decoded fail-closed: a required field that is missing or
// null, a member whose name differs only in case, a duplicate member, a value
// of the wrong type or out of range, and non-canonical base64 are all errors
// wrapping ErrInvalidResponse, never zero values. Upstream Option fields are
// pointers. Unknown members are skipped, so an indexer that adds fields
// still works. Base64 fields (upstream ootle_serde::base64, the padded
// STANDARD alphabet) are []byte, usually a CBOR encoding this package does
// not decode further. Epochs, heights and versions are uint64.
//
// # Errors
//
// An error of a Client method reads "indexer: <route>: ..." (for example
// "indexer: GET /identity: HTTP 503 Service Unavailable: ...") and names the
// package once, however deeply the failure was nested; it falls in one of
// these classes, tested in this order:
//
//   - Caller's mistake: ErrInvalidRequest (always with ErrNotSent). Nothing
//     was sent.
//   - The context ended: errors.Is(err, context.Canceled) or
//     context.DeadlineExceeded (including DefaultTimeout).
//   - The server answered with an error status: a *StatusError (see below).
//   - The server answered 2xx with something this package does not read:
//     ErrInvalidResponse or ErrResponseTooLarge. Retrying will not help; the
//     server is misconfigured, hostile or another version.
//   - The server is the wrong one: ErrNetworkMismatch, or
//     ErrIncompatibleVersion from VerifyNetwork or
//     GetIndexerInfoResponse.CheckCompatible.
//   - A stream stopped: ErrStreamEnded or ErrStreamIdle.
//   - Anything else is a transport failure (DNS, connection refused or
//     reset, TLS): transient, and it says nothing about the thing asked for.
//     An error wrapping ErrNotSent proves the request was never sent (its
//     absence proves nothing). ErrNotSent is jsonrpc.ErrNotSent, shared with
//     ootle/walletd and ootle/validatornode.
//
// A *StatusError carries the status, the indexer's message ({"error":"..."}
// or, for axum's extractor rejections, plain text), whether the body had the
// indexer's own error shape (FromIndexer) and any Retry-After delay.
// IsNotFound, IsRouteNotFound, IsRateLimited, IsUnavailable and IsGone
// classify it. Only IsNotFound means "not found": a 404 answered by an
// indexer handler. A 404 without the indexer's error body (IsRouteNotFound)
// means the route does not exist there (wrong base URL, another server or
// version) and is a configuration error; a 503 (still syncing, no
// committee), a 429, a 410 or a transport error is never an empty answer.
//
// SubmitTransaction wraps ErrAmbiguousSubmit (IsAmbiguousSubmit) into every
// error after which the transaction may have been submitted. Reconcile with
// GetTransactionResult, but only a Finalized Commit settles it: Rejected is
// a local record of this indexer, not a final outcome, and a Finalized Abort
// is final only once the network's current epoch is more than 3 epochs past
// the transaction's max_epoch (upstream's TRANSACTION_EXPIRY_GRACE_EPOCHS),
// because consensus sequences an aborted transaction again when it is
// resubmitted up to its max_epoch, and a shard group that prepared it can
// still finalize it as COMMIT up to two epochs past it. Until the
// transaction has a Finalized Commit or the network's epoch is more than 3
// past its max_epoch, a replacement must spend the same inputs. The indexer
// keeps answering a verified Abort it remembers even after a later attempt
// committed, so once that point has passed, confirm an Abort with a
// validator node (see ErrAmbiguousSubmit).
// A Finalized Commit decision includes fee-intent commits
// (AcceptFeeRejectRest), whose main intent was rejected, so check the
// execution result, not Decision.IsCommit alone, before treating a
// transaction as having done what it was built to do. A fee-intent commit
// can hold the payment itself (the wallet daemon puts a merged stealth
// transfer there), so check what it committed before treating a payment as
// not made either.
//
// Each of ootle/indexer, ootle/walletd and ootle/validatornode has its own
// ErrAmbiguousSubmit sentinel, and every error wrapping one also wraps
// ootle.ErrAmbiguousSubmit: test for that one (ootle.IsAmbiguousSubmit) to
// cover all three. Likewise ErrNotSent is jsonrpc.ErrNotSent in all three. Their
// TransactionID types are distinct Go types over the same [32]byte, so
// convert explicitly, for example indexer.TransactionID(id) for a walletd or
// validatornode transaction id.
//
// GetInfo checks that the indexer's network and network byte agree;
// VerifyNetwork also checks the network is the one the caller expects, and
// that the indexer serves the /info shape of the version this package reads.
// Neither compares versions: an indexer of another release whose answers
// still decode is read as v0.57.0, and what it added or changed the meaning
// of is not detected. GetIndexerInfoResponse.CheckCompatible checks the
// release.
package indexer
