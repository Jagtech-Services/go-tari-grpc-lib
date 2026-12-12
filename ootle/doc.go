// Package ootle holds the protocol value types of the Tari Ootle network, as
// the tari-ootle daemons (tari_ootle_walletd, tari_indexer,
// tari_validator_node) write them in JSON: networks, Ootle addresses (otl_...),
// component, resource and vault addresses, amounts, memos and the spend
// authorization of a stealth output. It does no I/O; the daemon clients live in
// the sub-packages.
//
// Every type mirrors the upstream Rust type and its serde form at the
// tari-ootle release named by UpstreamVersion. Where this package is stricter
// than upstream it says so on the identifier. The deliberate strictness is:
//
//   - ParseAddress and NewAddress require both keys to be canonical Ristretto255
//     encodings other than the identity point. Upstream accepts any 32 bytes when
//     parsing and checks the points only when a wallet sends to the address; a
//     payments system should refuse a bad address before storing it.
//   - Amount accepts only plain decimal digits (no sign) in its string form and
//     only a non-negative integer literal in its number form.
//   - JSON decoding of Network, Address, ComponentAddress, ResourceAddress,
//     VaultID, Amount and Memo refuses null instead of leaving a zero value
//     (Go's default for a text type), so a missing value is never read as
//     mainnet, a zero key or a zero amount. Use a pointer for an optional field.
//   - The JSON forms that serde's derived and hand-written deserializers also
//     accept but no upstream serializer produces are refused: an Amount as a
//     [lo, hi] array of u64s, a struct variant as a sequence, and a Network
//     (a unit variant) as a one-member object such as {"mainnet":null}.
//
// Safety notes for payment code:
//
//   - An Address's identity is its network, account key and view key
//     (SameAccount). Its destination tag does not change who can spend an
//     output paid to it; a tag, like a memo, is a hint chosen by the payer and
//     never proof of who paid.
//   - A memo that the recipient cannot decode makes the output invisible to the
//     recipient's wallet: build memos with the New*Memo constructors, or check
//     them with Memo.Validate, before sending.
//   - Errors never contain a secret, and address errors echo at most the
//     human-readable prefix of the input.
package ootle

// UpstreamVersion is the tari-ootle release whose wire formats this package
// (and its sub-packages) track.
const UpstreamVersion = "v0.57.0"

// UpstreamCommit is the tari-ootle commit of UpstreamVersion.
const UpstreamCommit = "015986c1e60e7303747b9ddf514d6f5de365bf3e"
