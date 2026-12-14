// Package walletd is a client for the JSON-RPC API of tari_ootle_walletd, the
// Tari Ootle wallet daemon, at the release named by ootle.UpstreamVersion.
//
// Every method the daemon dispatches is listed by Methods, with the
// credential and permissions it needs, the typed method that calls it, if
// any, and whether it can submit a transaction. Call calls any of them; typed
// methods (WalletInfo, GetAccount, GetBalances, Transfer, StealthTransfer,
// ListStealthUTXOs, SubmitTransaction, WaitTransactionResult, GetSubstate,
// ...) send and decode the exact upstream request and response shapes.
//
// # Transactions
//
// SubmitTransaction and SubmitManifest return as soon as the wallet has handed
// a transaction to the network. WaitTransactionOutcome (or
// WaitTransactionResult and its Outcome method) then says what became of it,
// deciding from the daemon's status and result together: Accepted,
// OnlyFeeAccepted (the fee intent committed and the main intent rejected, with
// the reason; the fee intent can hold a whole merged stealth transfer, so it
// does not prove that a payment was not made), Rejected, InvalidTransaction
// (with the reason
// transactions.get carries), or Pending. An InvalidTransaction, whatever its
// reason, is the wallet giving up on the transaction, not proof that the
// network refused it or charged no fee: the wallet derives it from its
// indexer's refusal, which is not final, or stops tracking the transaction
// (a reason starting "Expired:", Outcome.Expired). Only an indexer's
// Finalized Commit, or the network's epoch being more than 3 epochs past the
// transaction's max_epoch without it committing (checked with a validator
// node), settles it, and the same holds for Rejected; the balance and the
// outputs' status can show that it committed, never that it will not. Until
// it is settled, a payment sent again must spend the same inputs (see
// OutcomeInvalidTransaction). A wait that timed out is always Pending, never
// final; a status and result that contradict each other are an error
// (ErrInconsistentResult), never a guess. The fee a transaction paid is the
// daemon's final_fee. Deep engine values (substate diffs, events, logs,
// substate values) are kept as raw JSON.
//
// # Authentication
//
// With WithAPIKey, every call that needs a credential carries the key. Without
// one the client is in anonymous mode, for a daemon running with
// authentication "none": before each call it obtains, with auth.request and
// credentials "None", a token holding exactly the permissions that method
// requires (never Admin unless the method requires it), and reuses it for
// later calls needing the same permissions until shortly before it expires.
// Concurrent calls share one auth.request. When the daemon answers 401 the
// cached token is dropped; the call is not retried. Methods that need no
// credential (auth.method, wallet.get_info, ...) are always sent without an
// Authorization header. A daemon in "none" mode gives any permission, Admin
// included, to anyone who can reach it; AnonymousAuthAccepted tests for that.
//
// # Safety
//
//   - Errors never contain the base URL, a token, an API key or the request
//     the client sent (a daemon's own error message, which errors quote, may
//     echo parts of the params). Errors returned by Client methods, by
//     UTXO.Sender and by this package's JSON decoding start with "walletd: "
//     once, however deeply the failure was nested; errors from other packages
//     that this package hands on unchanged (ootle's, encoding/json's) do not.
//     An error from the daemon wraps the *jsonrpc.Error or *jsonrpc.HTTPError
//     it answered with, so errors.As works; branch on codes (IsUnauthorized,
//     IsNotFound, IsInvalidParams, IsMethodNotFound, IsPending,
//     IsHostRefused, the Code constants), never on message text. The daemon
//     sends every JSON-RPC answer with HTTP status 200: a JSON-RPC error that
//     comes with another status was written by a proxy
//     (jsonrpc.Error.Relayed), and the helpers read its HTTP status, not its
//     code, although jsonrpc.ErrorCode still reports the code.
//   - A call of a method that can submit a transaction (MethodInfo.Submits)
//     whose outcome is unknown returns an error wrapping ErrAmbiguousSubmit:
//     a transport failure or timeout after the request may have been sent, a
//     JSON-RPC error the daemon raises after submitting (such as 1003, still
//     pending), or an answer that could not be read. Only failures before
//     sending, the HTTP statuses that refuse a request before any handler
//     runs (400, 401, 403, 404, 405, 407, 411, 413, 414, 415, 421, 429 and
//     431, from the daemon or a proxy in front of it), and the codes each
//     handler provably raises before submitting are not ambiguous. Any other
//     status (408, 409, 499, 5xx, ...) may come from a proxy that had
//     already forwarded the request, so it is ambiguous. Never retry an
//     ambiguous submission blindly, and do not take its absence from the
//     wallet's list soon after as proof that it was not submitted: see
//     ErrAmbiguousSubmit for how to settle it.
//   - Responses are decoded fail-closed: a missing or null required member,
//     or a value of the wrong type, is an error, never a zero value. Unknown
//     members are ignored, so a newer daemon's additions of members do not
//     break decoding. New enum variants generally do, except in a listed
//     output, which a payer shapes: an unknown spend authorization decodes as
//     ootle.SpendAuthUnknown, an unknown status is kept as written, and a
//     memo that does not decode leaves UTXO.Memo nil and is reported by
//     UTXO.MemoErr, so one odd output cannot fail ListStealthUTXOs.
//     WalletGetInfoResponse.CheckCompatible says whether a daemon is the
//     release this package mirrors.
//   - Responses are read up to a limit (WithMaxResponseBytes, 64 MiB by
//     default), except ListStealthUTXOs and ListTransactions, which decode
//     their unbounded lists as they arrive and keep only the entries the
//     caller asks for. Each entry of those lists is still held to the limit,
//     and nesting depth is bounded.
//   - Redirects are never followed.
//   - StealthTransfer and Transfer check their request before sending it
//     and refuse what the daemon would refuse or silently change;
//     SubmitTransaction, DryRun and SubmitManifest refuse malformed
//     transactions (ErrInvalidSubmission). Text that is not valid UTF-8
//     (account names, destination tags, manifests and their variables, API
//     key names), which encoding/json would send altered, is refused before
//     sending.
//   - UTXO.CreditProblem says why a received output must not be counted as a
//     payment (burnt; Invalid, as an output whose spend key the payer
//     chose is; Spent, which the list cannot show this wallet did; a status
//     this package does not know; spendable by a condition the payer
//     controls; frozen; or in another resource). Count an output when it is
//     first seen Unspent or LockedForSpend with no problem, and only once
//     IsOnChain is set; one first seen Spent or Invalid needs manual
//     review. With walletd's indexer_trust "verify", a freeze or unfreeze
//     lists an Invalid output Unspent again without validating it, so
//     accept only resources no payer can freeze (see UTXO.CreditProblem).
//     Memos, sender addresses, spend keys and destination tags are chosen
//     by the payer and prove nothing.
//
// # Migrating from a hand-written client
//
// A port that only renames calls can change behaviour in these places:
//
//   - Endpoint: New appends /json_rpc only to a URL with no path (or only
//     "/"). A client that always appended it to a configured base URL must
//     keep doing so when the base has a path: behind a proxy, pass
//     "https://host/walletd/json_rpc", not "https://host/walletd". A wrong
//     path shows up as "HTTP 200, response is not JSON-RPC" (the daemon's
//     web UI page), not as a 404.
//   - Account references are always sent tagged ({"Name": ...} or
//     {"ComponentAddress": ...}), never as a bare string. A setting that held
//     either and was sent bare becomes ParseComponentAddressOrName(setting),
//     which reads it as the daemon reads a bare string; an empty setting that
//     meant the default account becomes a call of GetDefaultAccount.
//   - Accounts hold pointers (Account.Name, Account.OwnerKeyID): compare them
//     with Account.Equal, AccountGetResponse.Equal or
//     AccountGetResponse.SameAccount, never with ==, which is false for two
//     decodes of the same answer.
//   - Finalizing methods (accounts.transfer, accounts.create_free_test_coins,
//     nfts.mint_faucet_nft, nfts.transfer, validators.claim_fees) wait up to
//     5 minutes in the daemon; this package gives them 6 when ctx has no
//     deadline (see Client.Call). A shorter ctx deadline makes them
//     ambiguous.
//   - Stealth transfers: the daemon refuses more than 16 blinded outputs
//     including the change output, and only once it builds the transfer, as
//     an ambiguous 500. Send at most 15 when there may be change (see
//     StealthTransfer).
//   - Retrying on a rate limit: the daemon relays an indexer's refusal (HTTP
//     429) during a stealth transfer as a JSON-RPC 500, which this package
//     reports as ambiguous, like any other failure after the transaction may
//     have been submitted. There is no rate-limit classification, and
//     matching message text is not supported. A retry loop becomes: settle
//     the ambiguous outcome first (ErrAmbiguousSubmit says how), then send
//     again only if the first attempt did not land. Read daemon codes with
//     the Is functions (jsonrpc.ErrorCode also reports a proxy's code).
//   - Error texts: a daemon's JSON-RPC error reads
//     "walletd: <method>: daemon error <code>: <message>" (hand-written
//     clients often wrote "wallet daemon error <code>"), a response that is
//     not JSON-RPC reads "walletd: <method>: HTTP <status>, response is not
//     JSON-RPC", and a JSON-RPC result with a non-2xx status reads
//     "walletd: <method>: HTTP <status>, JSON-RPC result with a non-2xx
//     status (not trusted)". The daemon's message is kept as sent, except
//     that the call's credentials, and anything shaped like a token the
//     daemon issues (a JSON Web Token, or a tw_ or tc_ token), are redacted
//     (see jsonrpc.Error). An HTTP error quotes the start of a proxy's page,
//     redacted the same way, but nothing of a body that reads like
//     JSON-RPC, which may carry a token the daemon issued (see
//     jsonrpc.HTTPError). Documentation or alerts that quote the old texts
//     must be updated, and code must not match them.
package walletd
