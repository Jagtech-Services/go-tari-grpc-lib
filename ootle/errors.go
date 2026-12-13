package ootle

import "errors"

// ErrAmbiguousSubmit is wrapped into the error of every call of the walletd,
// indexer and validatornode clients that may have submitted a transaction
// although it failed: the request may have reached the daemon, or the daemon
// answered with an error raised after it submitted, or its answer could not be
// read. The transaction may still finalize. Each client also wraps its own
// sentinel (walletd.ErrAmbiguousSubmit, indexer.ErrAmbiguousSubmit,
// validatornode.ErrAmbiguousSubmit), whose documentation says how to settle
// the outcome against that daemon; test for this one to cover all three.
//
// Never build a replacement transaction (new inputs, a new nonce) until the
// first one is known to have failed: both could finalize and pay twice. A
// commit of only the fee intent (OnlyFeeAccepted, AcceptFeeRejectRest) is
// not such proof: the fee intent can hold the payment itself (the wallet
// daemon puts a merged stealth transfer there), so read what it committed. An
// aborted transaction, or one with no result, is known to have failed only
// once the network's epoch is more than 3 epochs past its max_epoch
// (upstream's TRANSACTION_EXPIRY_GRACE_EPOCHS): until its max_epoch,
// consensus sequences it again whenever it is resubmitted, and a shard group
// that prepared it by then can still finalize it as COMMIT up to two epochs
// later. A replacement built earlier must spend the same inputs, so that at
// most one of the two can commit.
var ErrAmbiguousSubmit = errors.New("ootle: the transaction may have been submitted; look it up before replacing it")

// IsAmbiguousSubmit reports whether err wraps ErrAmbiguousSubmit.
func IsAmbiguousSubmit(err error) bool { return errors.Is(err, ErrAmbiguousSubmit) }
