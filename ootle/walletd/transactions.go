package walletd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"
	"unicode/utf8"

	"github.com/Jagtech-Services/go-tari-grpc-lib/v3/ootle"
)

func init() {
	registerTyped(map[string]string{
		MethodTransactionsSubmit:         "SubmitTransaction",
		MethodTransactionsSubmitDryRun:   "DryRun",
		MethodTransactionsSubmitManifest: "SubmitManifest",
		MethodTransactionsGet:            "GetTransaction",
		MethodTransactionsGetResult:      "GetTransactionResult",
		MethodTransactionsWaitResult:     "WaitTransactionResult",
		MethodTransactionsList:           "ListTransactions",
	})
}

// ErrInvalidSubmission is wrapped into the error of a SubmitTransaction,
// DryRun or SubmitManifest that the client refused to send. Such a call never
// reaches the daemon.
var ErrInvalidSubmission = errors.New("walletd: invalid submission")

func invalidSubmission(method, format string, args ...any) error {
	return fmt.Errorf("%w: %s: %s", ErrInvalidSubmission, method, fmt.Sprintf(format, args...))
}

// TransactionSignature is a signature over a transaction collected out of
// band (for example from an external co-signer), with the public key it
// verifies against.
//
// Upstream: crates/transaction/src/v1/signature.rs#TransactionSignature
type TransactionSignature struct {
	PublicKey PublicKey        `json:"public_key"`
	Signature Sr25519Signature `json:"signature"`
}

// UnmarshalJSON decodes the signature, requiring both members.
func (s *TransactionSignature) UnmarshalJSON(data []byte) error {
	type plain TransactionSignature
	return decodeRequired("TransactionSignature", data, (*plain)(s), "public_key", "signature")
}

// TransactionSubmitRequest is the params of transactions.submit and
// transactions.submit_dry_run: an unsigned transaction for the wallet to sign
// (with SealSigner last) and submit.
//
// Upstream: clients/wallet_daemon_client/src/types.rs#TransactionSubmitRequest
type TransactionSubmitRequest struct {
	// Transaction is the unsigned transaction (upstream
	// UnsignedTransaction) as JSON: {"V1": {...}} or {"V2": {...}}. It must
	// be for the daemon's network and its current schema.
	Transaction json.RawMessage `json:"transaction"`
	// SealSigner is the wallet key that pays for and seals the transaction.
	SealSigner KeyID `json:"seal_signer"`
	// OtherSigners are further wallet keys the wallet signs with.
	OtherSigners []KeyID `json:"other_signers"`
	// Signatures are signatures collected out of band over Transaction as
	// given. The daemon refuses them with DetectInputs.
	Signatures []TransactionSignature `json:"signatures"`
	// DetectInputs has the daemon add the inputs the instructions need
	// (a superset of what execution touches). Without it the transaction
	// must declare its inputs.
	DetectInputs bool `json:"detect_inputs"`
	// DetectInputsUseUnversioned, when true, declares detected inputs
	// without versions, leaving consensus to resolve them; false pins the
	// versions the wallet knows, which may be stale. Nil sends the
	// daemon's default, true.
	DetectInputsUseUnversioned *bool `json:"detect_inputs_use_unversioned"`
	// LockIDs are wallet locks (from an earlier call by the same caller)
	// holding the stealth outputs the transaction spends; the wallet signs
	// with their spend keys. For a submission they must be free.
	LockIDs []int32 `json:"lock_ids"`
}

// MarshalJSON writes the request as upstream serializes it: lists never null,
// and detect_inputs_use_unversioned always present.
func (r TransactionSubmitRequest) MarshalJSON() ([]byte, error) {
	type wire struct {
		Transaction                json.RawMessage        `json:"transaction"`
		SealSigner                 KeyID                  `json:"seal_signer"`
		OtherSigners               []KeyID                `json:"other_signers"`
		Signatures                 []TransactionSignature `json:"signatures"`
		DetectInputs               bool                   `json:"detect_inputs"`
		DetectInputsUseUnversioned bool                   `json:"detect_inputs_use_unversioned"`
		LockIDs                    []int32                `json:"lock_ids"`
	}
	w := wire{
		Transaction:                r.Transaction,
		SealSigner:                 r.SealSigner,
		OtherSigners:               r.OtherSigners,
		Signatures:                 r.Signatures,
		DetectInputs:               r.DetectInputs,
		DetectInputsUseUnversioned: r.DetectInputsUseUnversioned == nil || *r.DetectInputsUseUnversioned,
		LockIDs:                    r.LockIDs,
	}
	if w.OtherSigners == nil {
		w.OtherSigners = []KeyID{}
	}
	if w.Signatures == nil {
		w.Signatures = []TransactionSignature{}
	}
	if w.LockIDs == nil {
		w.LockIDs = []int32{}
	}
	return json.Marshal(w)
}

// adminInstructions are the instructions for which transactions.submit
// requires Admin besides Transactions(Create) (upstream component_upgrades and
// component_rules_changes).
var adminInstructions = map[string]bool{
	"UpdateComponentTemplate": true,
	"SetComponentAccessRules": true,
	"SetComponentOwnerRule":   true,
}

// checkUnsignedTransaction checks that tx is {"V1": {...}} or {"V2": {...}}
// and reports whether its fee instructions or instructions include one for
// which the daemon requires Admin.
func checkUnsignedTransaction(method string, tx json.RawMessage) (needsAdmin bool, err error) {
	var outer map[string]json.RawMessage
	if len(bytes.TrimSpace(tx)) == 0 || json.Unmarshal(tx, &outer) != nil || len(outer) != 1 {
		return false, invalidSubmission(method, `transaction must be {"V1": {...}} or {"V2": {...}}`)
	}
	var body json.RawMessage
	for version, b := range outer {
		if version != "V1" && version != "V2" {
			return false, invalidSubmission(method, "unknown transaction version %q", version)
		}
		body = b
	}
	var v struct {
		FeeInstructions []json.RawMessage `json:"fee_instructions"`
		Instructions    []json.RawMessage `json:"instructions"`
	}
	if !isJSONKind(body, '{') || json.Unmarshal(body, &v) != nil {
		return false, invalidSubmission(method, "transaction body must be an object with fee_instructions and instructions lists")
	}
	for _, ins := range append(v.FeeInstructions, v.Instructions...) {
		var tagged map[string]json.RawMessage
		if json.Unmarshal(ins, &tagged) != nil {
			continue
		}
		for name := range tagged {
			if adminInstructions[name] {
				needsAdmin = true
			}
		}
	}
	return needsAdmin, nil
}

// TransactionSubmitResponse is the result of transactions.submit.
//
// Upstream: clients/wallet_daemon_client/src/types.rs#TransactionSubmitResponse
type TransactionSubmitResponse struct {
	TransactionID TransactionID `json:"transaction_id"`
}

// UnmarshalJSON decodes the response, requiring transaction_id.
func (r *TransactionSubmitResponse) UnmarshalJSON(data []byte) error {
	type plain TransactionSubmitResponse
	return decodeRequired("TransactionSubmitResponse", data, (*plain)(r), "transaction_id")
}

// SubmitTransaction has the wallet sign req.Transaction and submit it
// (transactions.submit). It returns once the wallet has stored and handed the
// transaction to the network, before any outcome: follow it with
// WaitTransactionOutcome. The submission continues in the daemon even if ctx
// is cancelled after the request was sent.
//
// Before sending, it refuses (with ErrInvalidSubmission) a transaction that
// is not {"V1": {...}} or {"V2": {...}}. In anonymous mode it also requests
// Admin when the transaction upgrades a component or changes a component's
// rules, as the daemon then requires; opts may override the permissions.
//
// When the call fails but may have submitted the transaction, the error wraps
// ErrAmbiguousSubmit. Codes 401, -32602 and 400 (and failures before sending)
// are certain to come before submission. 404 is reported as ambiguous: at this
// release it comes from input detection before submission, but the same
// handler maps a network "not found" after submission to 404 too. 500 can
// come after the wallet stored the transaction (submitting the same
// transaction twice also fails with 500). The daemon stores and submits the
// transaction in a task that runs on after the caller has gone, so an
// ambiguous submission missing from ListTransactions right after the error may
// still be stored and submitted: see ErrAmbiguousSubmit before building it
// again.
func (c *Client) SubmitTransaction(ctx context.Context, req TransactionSubmitRequest, opts ...CallOption) (TransactionSubmitResponse, error) {
	needsAdmin, err := checkUnsignedTransaction(MethodTransactionsSubmit, req.Transaction)
	if err != nil {
		return TransactionSubmitResponse{}, err
	}
	if needsAdmin {
		opts = append([]CallOption{WithAnonymousPermissions(PermTransactions(CrudCreate), PermAdmin())}, opts...)
	}
	var resp TransactionSubmitResponse
	if err := c.call(ctx, MethodTransactionsSubmit, req, &resp, opts...); err != nil {
		return TransactionSubmitResponse{}, err
	}
	return resp, nil
}

// UpgradableComponent is a component a dry run reached whose template can
// still be replaced by whoever satisfies UpgradeRule, so the code that runs
// when the transaction is submitted may differ from the dry run's.
//
// Upstream: clients/wallet_daemon_client/src/types.rs#UpgradableComponent
type UpgradableComponent struct {
	ComponentAddress ootle.ComponentAddress `json:"component_address"`
	// UpgradeRule is upstream's UpdateRule ("Locked", "Owner" or
	// {"AccessRule": ...}), raw.
	UpgradeRule json.RawMessage `json:"upgrade_rule"`
}

// UnmarshalJSON decodes the entry, requiring both members.
func (u *UpgradableComponent) UnmarshalJSON(data []byte) error {
	type plain UpgradableComponent
	return decodeRequired("UpgradableComponent", data, (*plain)(u), "component_address", "upgrade_rule")
}

// TransactionSubmitDryRunResponse is the result of transactions.submit_dry_run.
//
// Upstream: clients/wallet_daemon_client/src/types.rs#TransactionSubmitDryRunResponse
type TransactionSubmitDryRunResponse struct {
	TransactionID TransactionID `json:"transaction_id"`
	// RequiredFees is the max_fee to submit the transaction with (what it
	// was charged, plus an allowance for rounding).
	RequiredFees uint64 `json:"required_fees"`
	// Result is the execution's result. It may be a rejection: a dry run
	// that would fail is still answered, not refused.
	Result ExecuteResult `json:"result"`
	// UpgradableComponents are components the transaction reaches whose
	// code can still change (see UpgradableComponent). An empty list does
	// not mean every component it reaches is locked.
	UpgradableComponents []UpgradableComponent `json:"upgradable_components"`
	// ComponentUpgrades are the transaction's UpdateComponentTemplate
	// instructions (upstream ComponentUpgrade), raw, fee instructions
	// first.
	ComponentUpgrades []json.RawMessage `json:"component_upgrades"`
	// ComponentRulesChanges are its SetComponentAccessRules and
	// SetComponentOwnerRule instructions (upstream ComponentRulesChange),
	// raw, fee instructions first.
	ComponentRulesChanges []json.RawMessage `json:"component_rules_changes"`
}

// UnmarshalJSON decodes the response, requiring the non-defaulted members
// and the result to belong to transaction_id. Absent lists decode as empty.
func (r *TransactionSubmitDryRunResponse) UnmarshalJSON(data []byte) error {
	type plain TransactionSubmitDryRunResponse
	if err := decodeRequired("TransactionSubmitDryRunResponse", data, (*plain)(r), "transaction_id",
		"required_fees", "result"); err != nil {
		return err
	}
	if r.Result.Finalize.TransactionHash != Hash32(r.TransactionID) {
		return errors.New("walletd: TransactionSubmitDryRunResponse: the result is for another transaction")
	}
	r.UpgradableComponents = emptyIfNil(r.UpgradableComponents)
	r.ComponentUpgrades = emptyIfNil(r.ComponentUpgrades)
	r.ComponentRulesChanges = emptyIfNil(r.ComponentRulesChanges)
	return nil
}

func emptyIfNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

// DryRun has the wallet sign req.Transaction as SubmitTransaction would and
// execute it without submitting it (transactions.submit_dry_run). A
// transaction that would be rejected is answered with its rejection in
// Result, not refused. It needs only Transactions(Read), and its errors are
// never ambiguous. It refuses req as SubmitTransaction does.
func (c *Client) DryRun(ctx context.Context, req TransactionSubmitRequest) (TransactionSubmitDryRunResponse, error) {
	if _, err := checkUnsignedTransaction(MethodTransactionsSubmitDryRun, req.Transaction); err != nil {
		return TransactionSubmitDryRunResponse{}, err
	}
	var resp TransactionSubmitDryRunResponse
	if err := c.call(ctx, MethodTransactionsSubmitDryRun, req, &resp); err != nil {
		return TransactionSubmitDryRunResponse{}, err
	}
	return resp, nil
}

// TransactionSubmitManifestRequest is the params of
// transactions.submit_manifest: a transaction manifest (upstream's manifest
// language) for the wallet to build, sign and submit or dry-run.
//
// Upstream: clients/wallet_daemon_client/src/types.rs#TransactionSubmitManifestRequest
type TransactionSubmitManifestRequest struct {
	Manifest string `json:"manifest"`
	// Variables are the manifest's var![...] values, as text.
	Variables map[string]string `json:"variables"`
	// SealSignerKeyID is the key that seals the transaction; nil means the
	// default account's owner key.
	SealSignerKeyID *KeyID `json:"seal_signer_key_id"`
	// SigningKeyIDs are further keys to sign with (for manifests touching
	// several accounts).
	SigningKeyIDs []KeyID `json:"signing_key_ids"`
	// MaxFee is the most the transaction may pay in fees. When the manifest
	// has no fee instructions, the default account pays MaxFee (at least 1).
	MaxFee uint64 `json:"max_fee"`
	// DryRun executes the transaction without submitting it.
	DryRun bool `json:"dry_run"`
	// Blobs are the payloads the manifest names with blob!(name), sent as
	// standard padded base64.
	Blobs map[string][]byte `json:"blobs"`
}

// MarshalJSON writes the request as upstream serializes it: maps and lists
// never null.
func (r TransactionSubmitManifestRequest) MarshalJSON() ([]byte, error) {
	type wire struct {
		Manifest        string            `json:"manifest"`
		Variables       map[string]string `json:"variables"`
		SealSignerKeyID *KeyID            `json:"seal_signer_key_id"`
		SigningKeyIDs   []KeyID           `json:"signing_key_ids"`
		MaxFee          uint64            `json:"max_fee"`
		DryRun          bool              `json:"dry_run"`
		Blobs           map[string][]byte `json:"blobs"`
	}
	w := wire(r)
	if w.Variables == nil {
		w.Variables = map[string]string{}
	}
	if w.SigningKeyIDs == nil {
		w.SigningKeyIDs = []KeyID{}
	}
	if w.Blobs == nil {
		w.Blobs = map[string][]byte{}
	}
	return json.Marshal(w)
}

// TransactionSubmitManifestResponse is the result of
// transactions.submit_manifest. For a submission only TransactionID is set;
// the other members are a dry run's.
//
// Upstream: clients/wallet_daemon_client/src/types.rs#TransactionSubmitManifestResponse
type TransactionSubmitManifestResponse struct {
	TransactionID TransactionID `json:"transaction_id"`
	// RequiredFees is a dry run's max_fee to submit with.
	RequiredFees *uint64 `json:"required_fees"`
	// Result is a dry run's result (never a rejection: a rejected dry run
	// fails with CodeDryRunRejected).
	Result                *ExecuteResult        `json:"result"`
	UpgradableComponents  []UpgradableComponent `json:"upgradable_components"`
	ComponentUpgrades     []json.RawMessage     `json:"component_upgrades"`
	ComponentRulesChanges []json.RawMessage     `json:"component_rules_changes"`
}

// UnmarshalJSON decodes the response, requiring transaction_id and a result,
// if any, that belongs to it. Absent lists decode as empty.
func (r *TransactionSubmitManifestResponse) UnmarshalJSON(data []byte) error {
	type plain TransactionSubmitManifestResponse
	if err := decodeRequired("TransactionSubmitManifestResponse", data, (*plain)(r), "transaction_id"); err != nil {
		return err
	}
	if r.Result != nil && r.Result.Finalize.TransactionHash != Hash32(r.TransactionID) {
		return errors.New("walletd: TransactionSubmitManifestResponse: the result is for another transaction")
	}
	r.UpgradableComponents = emptyIfNil(r.UpgradableComponents)
	r.ComponentUpgrades = emptyIfNil(r.ComponentUpgrades)
	r.ComponentRulesChanges = emptyIfNil(r.ComponentRulesChanges)
	return nil
}

// checkManifestText refuses an empty manifest, and text that is not valid
// UTF-8 in the manifest, its variables or its blob names: encoding/json would
// send it altered (each invalid byte replaced by U+FFFD), so the wallet would
// build another transaction than the one described.
func checkManifestText(req TransactionSubmitManifestRequest) error {
	const m = MethodTransactionsSubmitManifest
	if req.Manifest == "" {
		return invalidSubmission(m, "manifest is empty")
	}
	if !utf8.ValidString(req.Manifest) {
		return invalidSubmission(m, "manifest is not valid UTF-8")
	}
	for name, value := range req.Variables {
		if !utf8.ValidString(name) || !utf8.ValidString(value) {
			return invalidSubmission(m, "variable %q is not valid UTF-8", name)
		}
	}
	for name := range req.Blobs {
		if !utf8.ValidString(name) {
			return invalidSubmission(m, "blob name %q is not valid UTF-8", name)
		}
	}
	return nil
}

// SubmitManifest has the wallet build a transaction from a manifest, sign it
// and submit it, or with req.DryRun execute it without submitting it
// (transactions.submit_manifest). A submission returns before any outcome:
// follow it with WaitTransactionOutcome. A dry run that is rejected (in full
// or only its main instructions) fails with code CodeDryRunRejected, and a
// successful dry run returns RequiredFees and Result.
//
// Before sending, it refuses (with ErrInvalidSubmission) an empty manifest,
// and a manifest, variable or blob name that is not valid UTF-8.
// A manifest that upgrades a component or changes a component's rules needs
// Admin; this package does not parse manifests, so in anonymous mode pass
// WithAnonymousPermissions(PermTransactions(CrudCreate), PermAdmin()) for one.
//
// When a submission fails but may have been submitted, the error wraps
// ErrAmbiguousSubmit. Codes 401, -32602, 400 (no default account) and 404 (an
// input that does not exist), and failures before sending, are certain to come
// before submission; a 500 can come after. A dry run's errors are never
// ambiguous.
func (c *Client) SubmitManifest(ctx context.Context, req TransactionSubmitManifestRequest, opts ...CallOption) (TransactionSubmitManifestResponse, error) {
	if err := checkManifestText(req); err != nil {
		return TransactionSubmitManifestResponse{}, err
	}
	opts = append(opts[:len(opts):len(opts)], withDryRun(req.DryRun))
	var resp TransactionSubmitManifestResponse
	if err := c.call(ctx, MethodTransactionsSubmitManifest, req, &resp, opts...); err != nil {
		return TransactionSubmitManifestResponse{}, err
	}
	if req.DryRun && (resp.Result == nil || resp.RequiredFees == nil) {
		return TransactionSubmitManifestResponse{}, fmt.Errorf("walletd: %s: the dry run returned no result", MethodTransactionsSubmitManifest)
	}
	return resp, nil
}

// TransactionGetRequest is the params of transactions.get.
//
// Upstream: clients/wallet_daemon_client/src/types.rs#TransactionGetRequest
type TransactionGetRequest struct {
	TransactionID TransactionID `json:"transaction_id"`
}

// TransactionGetResponse is the result of transactions.get.
//
// Upstream: clients/wallet_daemon_client/src/types.rs#TransactionGetResponse
type TransactionGetResponse struct {
	// Transaction is the transaction without its blob bytes (upstream
	// PrunedTransaction), raw.
	Transaction json.RawMessage `json:"transaction"`
	// Result is the finalized result, once there is one.
	Result *FinalizeResult   `json:"result"`
	Status TransactionStatus `json:"status"`
	// FinalFee is the fee paid (for a dry run, the fee to submit with).
	FinalFee *uint64 `json:"final_fee"`
	// InvalidReason says why the transaction is InvalidTransaction.
	InvalidReason *string `json:"invalid_reason"`
	// LastUpdateTime is the daemon's UTC time of the last change, in the
	// form "2026-01-02 03:04:05.123456789" (no zone).
	LastUpdateTime string `json:"last_update_time"`
}

// UnmarshalJSON decodes the response, requiring its non-optional members and
// the transaction to be an object.
func (r *TransactionGetResponse) UnmarshalJSON(data []byte) error {
	type plain TransactionGetResponse
	if err := decodeRequired("TransactionGetResponse", data, (*plain)(r), "transaction", "status", "last_update_time"); err != nil {
		return err
	}
	if !isJSONKind(r.Transaction, '{') {
		return errors.New("walletd: TransactionGetResponse: the transaction is not an object")
	}
	return nil
}

// Outcome decides the transaction's outcome (see Outcome).
func (r TransactionGetResponse) Outcome() (Outcome, error) {
	return decideOutcome(r.Status, r.Result, optFee(r.FinalFee), optString(r.InvalidReason))
}

// GetTransaction returns the wallet's record of a transaction
// (transactions.get), with its status, result and fee. An id the wallet does
// not know fails with code 404 (IsNotFound). It fails with
// ErrInconsistentResult if the result is for another transaction.
func (c *Client) GetTransaction(ctx context.Context, id TransactionID) (TransactionGetResponse, error) {
	var resp TransactionGetResponse
	if err := c.call(ctx, MethodTransactionsGet, TransactionGetRequest{TransactionID: id}, &resp); err != nil {
		return TransactionGetResponse{}, err
	}
	if resp.Result != nil && resp.Result.TransactionHash != Hash32(id) {
		return TransactionGetResponse{}, fmt.Errorf("%w: %s: the result is for another transaction", ErrInconsistentResult, MethodTransactionsGet)
	}
	return resp, nil
}

// TransactionGetResultRequest is the params of transactions.get_result.
//
// Upstream: clients/wallet_daemon_client/src/types.rs#TransactionGetResultRequest
type TransactionGetResultRequest struct {
	TransactionID TransactionID `json:"transaction_id"`
}

// TransactionGetResultResponse is the result of transactions.get_result.
//
// Upstream: clients/wallet_daemon_client/src/types.rs#TransactionGetResultResponse
type TransactionGetResultResponse struct {
	TransactionID TransactionID     `json:"transaction_id"`
	Status        TransactionStatus `json:"status"`
	Result        *FinalizeResult   `json:"result"`
}

// UnmarshalJSON decodes the response, requiring transaction_id and status.
func (r *TransactionGetResultResponse) UnmarshalJSON(data []byte) error {
	type plain TransactionGetResultResponse
	return decodeRequired("TransactionGetResultResponse", data, (*plain)(r), "transaction_id", "status")
}

// Outcome decides the transaction's outcome (see Outcome). The response
// carries no final_fee, so FinalFee is the result's FeeReceipt.TotalFeesPaid
// (what the wallet records as final_fee), and no invalid reason: an
// OutcomeInvalidTransaction from it has no InvalidReason, so Expired is false
// even for an expired transaction. Read the reason with GetTransaction before
// acting on it.
func (r TransactionGetResultResponse) Outcome() (Outcome, error) {
	if err := checkResultFor(r.TransactionID, r.Result); err != nil {
		return Outcome{}, err
	}
	var fee uint64
	if r.Result != nil {
		fee = r.Result.FeeReceipt.TotalFeesPaid
	}
	return decideOutcome(r.Status, r.Result, fee, "")
}

// checkResultFor refuses a result that is not for transaction id.
func checkResultFor(id TransactionID, result *FinalizeResult) error {
	if result != nil && result.TransactionHash != Hash32(id) {
		return fmt.Errorf("%w: the result is for another transaction", ErrInconsistentResult)
	}
	return nil
}

// GetTransactionResult returns a transaction's status and result
// (transactions.get_result) without waiting. An id the wallet does not know
// fails with code 404 (IsNotFound).
func (c *Client) GetTransactionResult(ctx context.Context, id TransactionID) (TransactionGetResultResponse, error) {
	var resp TransactionGetResultResponse
	if err := c.call(ctx, MethodTransactionsGetResult, TransactionGetResultRequest{TransactionID: id}, &resp); err != nil {
		return TransactionGetResultResponse{}, err
	}
	if resp.TransactionID != id {
		return TransactionGetResultResponse{}, fmt.Errorf("walletd: %s: the answer is for another transaction", MethodTransactionsGetResult)
	}
	return resp, nil
}

// TransactionWaitResultRequest is the params of transactions.wait_result.
//
// Upstream: clients/wallet_daemon_client/src/types.rs#TransactionWaitResultRequest
type TransactionWaitResultRequest struct {
	TransactionID TransactionID `json:"transaction_id"`
	// TimeoutSecs is how long the daemon waits; nil waits without limit.
	// WaitTransactionResult always sets it.
	TimeoutSecs *uint64 `json:"timeout_secs"`
}

// TransactionWaitResultResponse is the result of transactions.wait_result.
//
// Upstream: clients/wallet_daemon_client/src/types.rs#TransactionWaitResultResponse
type TransactionWaitResultResponse struct {
	TransactionID TransactionID   `json:"transaction_id"`
	Result        *FinalizeResult `json:"result"`
	// Status is the transaction's status; when TimedOut, the one it had
	// when the wait began.
	Status TransactionStatus `json:"status"`
	// FinalFee is the fee paid, 0 when the daemon has none.
	FinalFee uint64 `json:"final_fee"`
	// TimedOut is set when the wait ended without an outcome.
	TimedOut bool `json:"timed_out"`
}

// UnmarshalJSON decodes the response, requiring every non-optional member.
func (r *TransactionWaitResultResponse) UnmarshalJSON(data []byte) error {
	type plain TransactionWaitResultResponse
	return decodeRequired("TransactionWaitResultResponse", data, (*plain)(r), "transaction_id", "status",
		"final_fee", "timed_out")
}

// Outcome decides the transaction's outcome (see Outcome). A wait that timed
// out is OutcomePending with TimedOut set, whatever status it reports. The
// response carries no invalid reason: an OutcomeInvalidTransaction from it has
// no InvalidReason, so Expired is false even for an expired transaction. Use
// GetTransaction (or WaitTransactionOutcome) for the reason before acting on
// it.
func (r TransactionWaitResultResponse) Outcome() (Outcome, error) {
	if r.TimedOut {
		return Outcome{Kind: OutcomePending, TimedOut: true}, nil
	}
	if err := checkResultFor(r.TransactionID, r.Result); err != nil {
		return Outcome{}, err
	}
	return decideOutcome(r.Status, r.Result, r.FinalFee, "")
}

// MaxWaitTimeout is the longest timeout WaitTransactionResult accepts.
const MaxWaitTimeout = 24 * time.Hour

// waitResultMargin is how long past the daemon's own timeout
// WaitTransactionResult lets the HTTP request run when ctx has no deadline.
const waitResultMargin = 30 * time.Second

// waitTimeoutSecs converts a wait timeout into the whole seconds sent as
// timeout_secs: rounded up, and at least 1 (a timeout of 0 would make the
// daemon answer at once, and a missing one would make it wait forever).
func waitTimeoutSecs(timeout time.Duration) (uint64, error) {
	if timeout > MaxWaitTimeout {
		return 0, fmt.Errorf("walletd: %s: timeout %s is longer than %s", MethodTransactionsWaitResult, timeout, MaxWaitTimeout)
	}
	if timeout <= time.Second {
		return 1, nil
	}
	secs := timeout / time.Second
	if timeout%time.Second != 0 {
		secs++
	}
	return uint64(secs), nil
}

// WaitTransactionResult waits up to timeout for a transaction's outcome
// (transactions.wait_result). It answers at once for a transaction that
// already has one. When the wait ends without an outcome the response has
// TimedOut set, which is never final (see TransactionWaitResultResponse.
// Outcome). An id the wallet does not know fails with code 404 (IsNotFound).
//
// timeout is sent in whole seconds, rounded up; anything up to one second
// (zero and negative included) waits one second, and a timeout over
// MaxWaitTimeout is refused. When ctx has no deadline the request may run
// until the daemon's timeout plus a margin, overriding WithDefaultTimeout;
// a deadline on ctx is never extended, so a ctx that ends before the daemon's
// timeout ends the call with ctx's error.
//
// Upstream gap: the daemon only treats a stored transaction as having an
// outcome when it has a result or is InvalidTransaction, so a transaction it
// already recorded as Rejected without a result makes the wait run until it
// times out. WaitTransactionOutcome follows a timed-out wait with
// GetTransaction to catch it.
func (c *Client) WaitTransactionResult(ctx context.Context, id TransactionID, timeout time.Duration) (TransactionWaitResultResponse, error) {
	secs, err := waitTimeoutSecs(timeout)
	if err != nil {
		return TransactionWaitResultResponse{}, err
	}
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(secs)*time.Second+waitResultMargin)
		defer cancel()
	}
	var resp TransactionWaitResultResponse
	req := TransactionWaitResultRequest{TransactionID: id, TimeoutSecs: &secs}
	if err := c.call(ctx, MethodTransactionsWaitResult, req, &resp); err != nil {
		return TransactionWaitResultResponse{}, err
	}
	if resp.TransactionID != id {
		return TransactionWaitResultResponse{}, fmt.Errorf("walletd: %s: the answer is for another transaction", MethodTransactionsWaitResult)
	}
	return resp, nil
}

// WaitTransactionOutcome waits up to timeout for a transaction's outcome, as
// WaitTransactionResult does, and decides it. When the wait reports
// InvalidTransaction (whose reason only transactions.get carries) or times
// out, it follows with GetTransaction and returns that outcome, which also
// catches a transaction the daemon recorded as Rejected without a result (see
// WaitTransactionResult); a timed-out wait whose follow-up is still pending
// keeps TimedOut set. If the follow-up of a timed-out wait fails, the
// timed-out OutcomePending is returned. If the follow-up of an
// InvalidTransaction fails, the call fails: without its reason the outcome
// cannot be told from an expired one (Outcome.Expired). An OutcomePending
// result is never final: wait again. An OutcomeInvalidTransaction never
// proves that the transaction cannot commit: see OutcomeInvalidTransaction.
func (c *Client) WaitTransactionOutcome(ctx context.Context, id TransactionID, timeout time.Duration) (Outcome, error) {
	w, err := c.WaitTransactionResult(ctx, id, timeout)
	if err != nil {
		return Outcome{}, err
	}
	o, err := w.Outcome()
	if err != nil {
		return Outcome{}, err
	}
	if o.Kind != OutcomePending && o.Kind != OutcomeInvalidTransaction {
		return o, nil
	}
	g, err := c.GetTransaction(ctx, id)
	if err != nil {
		if o.Kind == OutcomeInvalidTransaction {
			return Outcome{}, fmt.Errorf("walletd: %s: the transaction is InvalidTransaction, but reading its reason failed, so it may have expired rather than been refused: %w",
				MethodTransactionsWaitResult, trimPrefix(err))
		}
		return o, nil
	}
	got, err := g.Outcome()
	if err != nil {
		return Outcome{}, err
	}
	if got.Kind == OutcomePending {
		got.TimedOut = o.TimedOut
	}
	return got, nil
}

// TransactionGetAllRequest is the params of transactions.list. Nil filters
// are sent as null: every status, every account.
//
// Upstream: clients/wallet_daemon_client/src/types.rs#TransactionGetAllRequest
type TransactionGetAllRequest struct {
	Status *TransactionStatus `json:"status"`
	// Account limits the list to transactions linked to this account at
	// submission.
	Account *ootle.ComponentAddress `json:"account"`
}

// TransactionGetAllResponse is the result of transactions.list, for use with
// Call. ListTransactions decodes it as a stream instead.
//
// Upstream: clients/wallet_daemon_client/src/types.rs#TransactionGetAllResponse
type TransactionGetAllResponse struct {
	Transactions []WalletTransaction `json:"transactions"`
}

// UnmarshalJSON decodes the response, requiring transactions.
func (r *TransactionGetAllResponse) UnmarshalJSON(data []byte) error {
	type plain TransactionGetAllResponse
	return decodeRequired("TransactionGetAllResponse", data, (*plain)(r), "transactions")
}

// WalletTransaction is the wallet's record of a transaction, as
// transactions.list returns it.
//
// Upstream: crates/wallet/sdk/src/models/wallet_transaction.rs#WalletTransaction
type WalletTransaction struct {
	ID TransactionID `json:"id"`
	// Transaction is the transaction without its blob bytes (upstream
	// PrunedTransaction), raw.
	Transaction json.RawMessage   `json:"transaction"`
	Status      TransactionStatus `json:"status"`
	// Finalize is the finalized result, once there is one.
	Finalize *FinalizeResult `json:"finalize"`
	// FinalFee is the fee paid (for a dry run, the fee to submit with).
	FinalFee *uint64 `json:"final_fee"`
	// QCs are the quorum certificates (upstream ProposalCertificate), raw.
	QCs json.RawMessage `json:"qcs"`
	// InvalidReason says why the transaction is InvalidTransaction.
	InvalidReason *string   `json:"invalid_reason"`
	ExecutionTime *Duration `json:"execution_time"`
	FinalizedTime *Duration `json:"finalized_time"`
	// NewAccountInfo is upstream NewAccountData, raw, for a transaction
	// that created an account.
	NewAccountInfo json.RawMessage `json:"new_account_info"`
	IsDryRun       bool            `json:"is_dry_run"`
	// SubmittedAt is when the wallet's indexer accepted the transaction,
	// nil before; LastUpdateTime is the last change. Both are UTC in the
	// form "2026-01-02 03:04:05.123456789" (no zone).
	SubmittedAt    *string `json:"submitted_at"`
	LastUpdateTime string  `json:"last_update_time"`
}

// UnmarshalJSON decodes the record, requiring its non-optional members, the
// transaction to be an object and qcs a list.
func (w *WalletTransaction) UnmarshalJSON(data []byte) error {
	type plain WalletTransaction
	if err := decodeRequired("WalletTransaction", data, (*plain)(w), "id", "transaction", "status", "qcs",
		"is_dry_run", "last_update_time"); err != nil {
		return err
	}
	if !isJSONKind(w.Transaction, '{') || !isJSONKind(w.QCs, '[') {
		return errors.New("walletd: WalletTransaction: transaction must be an object and qcs a list")
	}
	w.NewAccountInfo = nullToNil(w.NewAccountInfo)
	return nil
}

// Outcome decides the transaction's outcome (see Outcome). A dry run's
// record has none.
func (w WalletTransaction) Outcome() (Outcome, error) {
	if w.IsDryRun {
		return Outcome{}, errors.New("walletd: the transaction is a dry run: it was never submitted and has no outcome")
	}
	if err := checkResultFor(w.ID, w.Finalize); err != nil {
		return Outcome{}, err
	}
	return decideOutcome(w.Status, w.Finalize, optFee(w.FinalFee), optString(w.InvalidReason))
}

// ListTransactions lists the wallet's transactions (transactions.list),
// filtered by req, and returns those for which keep returns true (every one
// when keep is nil), in the daemon's order.
//
// The list is decoded as it arrives and only kept records are retained: the
// daemon returns every transaction the wallet ever stored, with its full
// result and certificates, so it can exceed any fixed response limit. The
// list as a whole is not limited by WithMaxResponseBytes, but each record is:
// one larger fails with jsonrpc.ErrResponseTooLarge. Bound the call with ctx.
// keep may drop members it does not need (for example Transaction and QCs) to
// save memory. Every record is still checked for its required members; one
// that is malformed fails the whole call, so a partial list is never
// returned. keep must not retain the pointer it is given.
func (c *Client) ListTransactions(ctx context.Context, req TransactionGetAllRequest, keep func(*WalletTransaction) bool) ([]WalletTransaction, error) {
	var kept []WalletTransaction
	decode := streamListMember("transactions", func(_ int, raw json.RawMessage) error {
		var w WalletTransaction
		if err := json.Unmarshal(raw, &w); err != nil {
			return err
		}
		if keep == nil || keep(&w) {
			kept = append(kept, w)
		}
		return nil
	})
	if err := c.callStream(ctx, MethodTransactionsList, req, decode); err != nil {
		return nil, err
	}
	return kept, nil
}
