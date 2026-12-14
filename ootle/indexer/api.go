package indexer

import (
	"context"
	"encoding"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"strconv"
	"strings"

	"github.com/Jagtech-Services/go-tari-grpc-lib/v3/ootle"
)

// invalidRequest is a call refused locally: nothing was sent.
func invalidRequest(op, format string, args ...any) error {
	return opErrorf(op, "%w: %w: %s", ErrInvalidRequest, ErrNotSent, fmt.Sprintf(format, args...))
}

// queryOf encodes a request struct as URL query parameters, as upstream's
// serde_urlencoded reads them: a nil pointer and a zero omitempty field are
// left out, text types use their text form.
func queryOf(v any) (url.Values, error) {
	q := url.Values{}
	rv := reflect.ValueOf(v)
	rt := rv.Type()
	for i := 0; i < rt.NumField(); i++ {
		f := rt.Field(i)
		tag := f.Tag.Get("json")
		name, opts, _ := strings.Cut(tag, ",")
		if !f.IsExported() || name == "-" || name == "" {
			continue
		}
		fv := rv.Field(i)
		if fv.Kind() == reflect.Pointer {
			if fv.IsNil() {
				continue
			}
			fv = fv.Elem()
		} else if hasOpt(opts, "omitempty") && fv.IsZero() {
			continue
		}
		if tm, ok := fv.Interface().(encoding.TextMarshaler); ok {
			b, err := tm.MarshalText()
			if err != nil {
				return nil, fmt.Errorf("%s: %w", name, err)
			}
			q.Set(name, string(b))
			continue
		}
		switch fv.Kind() {
		case reflect.String:
			q.Set(name, fv.String())
		case reflect.Bool:
			q.Set(name, strconv.FormatBool(fv.Bool()))
		case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
			q.Set(name, strconv.FormatInt(fv.Int(), 10))
		case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
			q.Set(name, strconv.FormatUint(fv.Uint(), 10))
		default:
			return nil, fmt.Errorf("%s: cannot be a query parameter", name)
		}
	}
	return q, nil
}

func (c *Client) getQuery(ctx context.Context, op, path string, req, out any) error {
	q, err := queryOf(req)
	if err != nil {
		return invalidRequest(op, "%v", err)
	}
	return c.get(ctx, op, path, q, out)
}

// Health calls GET /health. A nil error means the indexer reported itself
// healthy. When it answers 503 with its health report, Health returns the
// report together with an error wrapping a 503 *StatusError (IsUnavailable),
// so that a caller checking only the error never reads an unhealthy indexer
// as healthy.
func (c *Client) Health(ctx context.Context) (*Health, error) {
	const op = "GET /health"
	resp, err := c.sendAccepting(ctx, request{op: op, method: http.MethodGet, path: "/health"}, http.StatusServiceUnavailable)
	if err != nil {
		return nil, err
	}
	defer resp.Close()
	raw, err := c.readBody(resp)
	if err != nil {
		return nil, opErrorf(op, "%w", err)
	}
	var h Health
	decodeErr := decodeStrict(raw, &h)
	if resp.StatusCode == http.StatusServiceUnavailable {
		// readBody read the body whole (it fails on a read error).
		se := c.newStatusError(resp.Response, raw, false)
		if decodeErr != nil {
			return nil, opErrorf(op, "%w", se)
		}
		se.Message = "indexer reports itself unhealthy"
		return &h, opErrorf(op, "%w", se)
	}
	if decodeErr != nil {
		return nil, opErrorf(op, "%w: %w", ErrInvalidResponse, decodeErr)
	}
	if !h.Healthy() {
		return &h, opErrorf(op, "%w: HTTP 200 with an unhealthy report", ErrInvalidResponse)
	}
	return &h, nil
}

// Ready calls GET /ready. A nil error means the indexer has finished its
// initial scan; while it scans, the error wraps a 503 *StatusError.
func (c *Client) Ready(ctx context.Context) error {
	return c.get(ctx, "GET /ready", "/ready", nil, nil)
}

// WaitUntilReady calls GET /wait-until-ready, which the indexer answers only
// once its initial scan is done. The indexer itself sets no limit on how long
// that takes, so pass a context with a deadline; without one the client's
// default timeout applies.
func (c *Client) WaitUntilReady(ctx context.Context) error {
	return c.get(ctx, "GET /wait-until-ready", "/wait-until-ready", nil, nil)
}

// GetIdentity calls GET /identity.
func (c *Client) GetIdentity(ctx context.Context) (*GetIdentityResponse, error) {
	var out GetIdentityResponse
	if err := c.get(ctx, "GET /identity", "/identity", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetInfo calls GET /info: the indexer's network and the configuration that
// shapes its answers. Decoding fails unless network_byte matches network.
//
// It needs the v0.57.0 shape of /info: an older indexer lacks required
// members (utxo_tombstone_horizons, for one), and its answer fails with
// ErrInvalidResponse; VerifyNetwork reports such an indexer with
// ErrIncompatibleVersion. CheckCompatible on the result checks the version
// the indexer reports.
func (c *Client) GetInfo(ctx context.Context) (*GetIndexerInfoResponse, error) {
	var out GetIndexerInfoResponse
	if err := c.get(ctx, "GET /info", "/info", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// VerifyNetwork calls GET /info and returns an error wrapping
// ErrNetworkMismatch unless the indexer serves want. Call it before trusting
// an indexer with network-specific data.
//
// It reads the network and network byte first, which indexers of every
// version serve, so that an indexer on another network is reported as a
// mismatch even when it runs an older version. An indexer on the right
// network whose /info lacks v0.57.0's members fails with ErrInvalidResponse
// and ErrIncompatibleVersion, naming the version it reports: this package's
// other methods would not decode its answers either.
//
// It does not compare versions: an indexer of another release whose /info
// still decodes passes, and its other answers are read as v0.57.0's. Such
// an answer fails with ErrInvalidResponse where a required member was lost
// or renamed, a member's JSON type changed, a hash, key, id, address, time
// or base64 value changed form, or a network, transaction result,
// decision, finalize outcome, substate state, UTXO update or preshard
// count is one this package does not know. But added members are skipped,
// a lost or renamed optional member reads as absent, the other enums
// (AbortReason and TransactionSource among them) keep an unknown value as
// received, the raw JSON of a transaction entry's transaction and of a
// template's definition, and every CBOR value, are passed on unchecked,
// and a member whose meaning changed is read as before: none of these is
// detected.
//
// Call CheckCompatible on the returned info, which accepts any patch
// release of ootle.UpstreamVersion's minor release. A client that moves
// funds should refuse, or alert on, an indexer it rejects, until this
// package's drift check (scripts/check-ootle-drift.sh) has been run against
// that release. An indexer swapped behind the same URL is not noticed after
// the call: a long-running client that must not mix networks calls
// VerifyNetwork again from time to time.
func (c *Client) VerifyNetwork(ctx context.Context, want ootle.Network) (*GetIndexerInfoResponse, error) {
	const op = "GET /info"
	resp, err := c.send(ctx, request{op: op, method: http.MethodGet, path: "/info"})
	if err != nil {
		return nil, err
	}
	defer resp.Close()
	raw, err := c.readBody(resp)
	if err != nil {
		return nil, opErrorf(op, "%w", err)
	}
	var id struct {
		Version     *string       `json:"version"`
		Network     ootle.Network `json:"network"`
		NetworkByte uint8         `json:"network_byte"`
	}
	if err := decodeWith(raw, &id, false); err != nil {
		return nil, opErrorf(op, "%w: %w", ErrInvalidResponse, err)
	}
	if err := checkNetworkByte(id.Network, id.NetworkByte); err != nil {
		return nil, opErrorf(op, "%w: %w", ErrInvalidResponse, err)
	}
	if id.Network != want {
		return nil, opErrorf(op, "%w: indexer serves %s, want %s", ErrNetworkMismatch, id.Network, want)
	}
	var info GetIndexerInfoResponse
	if err := decodeResponse(raw, &info); err != nil {
		version := "no version"
		if id.Version != nil {
			version = "version " + c.quoteReported(*id.Version)
		}
		return nil, opErrorf(op, "%w (indexer reports %s; this package reads tari-ootle %s): %w",
			ErrIncompatibleVersion, version, ootle.UpstreamVersion, err)
	}
	return &info, nil
}

// quoteReported quotes text the indexer chose for an error message: at most
// 64 bytes of it, with the client's secrets and anything shaped like a token
// the wallet daemon issues replaced by "[redacted]". It scrubs before it cuts,
// so that no secret is cut in two, and no more of s than it keeps and the
// longest secret, so that a long s costs little.
func (c *Client) quoteReported(s string) string {
	const max = 64
	window := max + c.secrets.Longest()
	cut := len(s) > window
	if cut {
		s = s[:window]
	}
	s = c.secrets.ScrubPrefix(s, cut, func(s string) string { return s })
	if len(s) > max {
		s = strings.ToValidUTF8(s[:max], "") + "..."
	}
	return strconv.Quote(s)
}

// GetEpochManagerStats calls GET /epoch-manager/stats.
func (c *Client) GetEpochManagerStats(ctx context.Context) (*GetEpochManagerStatsResponse, error) {
	var out GetEpochManagerStatsResponse
	if err := c.get(ctx, "GET /epoch-manager/stats", "/epoch-manager/stats", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetNetwork calls GET /network. Decoding fails unless network_byte matches
// network.
func (c *Client) GetNetwork(ctx context.Context) (*GetNetworkInfoResponse, error) {
	var out GetNetworkInfoResponse
	if err := c.get(ctx, "GET /network", "/network", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetNetworkEconomics calls GET /network/economics.
func (c *Client) GetNetworkEconomics(ctx context.Context) (*GetNetworkEconomicsResponse, error) {
	var out GetNetworkEconomicsResponse
	if err := c.get(ctx, "GET /network/economics", "/network/economics", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetNetworkStats calls GET /network/stats: the indexer's view of network
// sync.
func (c *Client) GetNetworkStats(ctx context.Context) (*GetNetworkSyncStateResponse, error) {
	var out GetNetworkSyncStateResponse
	if err := c.get(ctx, "GET /network/stats", "/network/stats", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetConnections calls GET /network/connections.
func (c *Client) GetConnections(ctx context.Context) (*GetConnectionsResponse, error) {
	var out GetConnectionsResponse
	if err := c.get(ctx, "GET /network/connections", "/network/connections", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ListValidators calls GET /validators.
func (c *Client) ListValidators(ctx context.Context, req ListValidatorsRequest) (*ListValidatorsResponse, error) {
	var out ListValidatorsResponse
	if err := c.getQuery(ctx, "GET /validators", "/validators", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetCommittee calls GET /committees: the committee of the shard group
// holding req.Shard at req.Epoch. IsNotFound (a 404 the indexer answered)
// means the indexer holds no validator set for that epoch.
func (c *Client) GetCommittee(ctx context.Context, req GetCommitteeRequest) (*GetCommitteeResponse, error) {
	var out GetCommitteeResponse
	if err := c.getQuery(ctx, "GET /committees", "/committees", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetSubstate calls GET /substates/{substate_id}.
//
// IsNotFound (a 404 the indexer answered) means the substate does not exist,
// or the version looked up is down: the latest version when req.Version is
// nil, so a substate that existed and was spent or destroyed is also "not
// found". Ask with req.IncludeProof to tell the two apart: a down version is
// then answered with State.Down and its proof. A 404 without the indexer's
// error body (IsRouteNotFound) is a routing answer, a wrong base path for
// example, and says nothing about the substate. 503 (IsUnavailable) means
// the indexer is still syncing or no committee answered, which says nothing
// about the substate either.
//
// With req.LocalSearchOnly, IsNotFound means less: the indexer looks only in
// its cache, and a 404 means only that it holds no cached copy (of the
// version asked for). It says nothing about whether the substate exists or
// is up, so never read it as the substate being absent, spent or destroyed.
func (c *Client) GetSubstate(ctx context.Context, id SubstateID, req GetSubstateRequest) (*GetSubstateResponse, error) {
	const op = "GET /substates/{substate_id}"
	canon, err := ParseSubstateID(string(id))
	if err != nil {
		return nil, invalidRequest(op, "%v", err)
	}
	var out GetSubstateResponse
	if err := c.getQuery(ctx, op, "/substates/"+url.PathEscape(string(canon)), req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func checkSubstateIDs(op string, ids []SubstateID) error {
	if len(ids) == 0 || len(ids) > MaxSubstatesPerFetch {
		return invalidRequest(op, "want 1 to %d substate ids, got %d", MaxSubstatesPerFetch, len(ids))
	}
	for _, id := range ids {
		if _, err := ParseSubstateID(string(id)); err != nil {
			return invalidRequest(op, "%v", err)
		}
	}
	return nil
}

// FetchSubstates calls POST /substates/fetch for 1 to MaxSubstatesPerFetch
// ids. An id missing from the answer was not returned; that does not prove it
// does not exist. The answer is keyed by canonical ids: look ids up with
// GetSubstatesResponse.Substate and Proof.
func (c *Client) FetchSubstates(ctx context.Context, req GetSubstatesRequest) (*GetSubstatesResponse, error) {
	const op = "POST /substates/fetch"
	if err := checkSubstateIDs(op, req.Requests); err != nil {
		return nil, err
	}
	var out GetSubstatesResponse
	if err := c.post(ctx, op, "/substates/fetch", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetSubstateVersions calls POST /substates/versions for 1 to
// MaxSubstatesPerFetch ids. The answer is keyed by canonical ids: look ids up
// with GetSubstateVersionsResponse.Version.
func (c *Client) GetSubstateVersions(ctx context.Context, req GetSubstateVersionsRequest) (*GetSubstateVersionsResponse, error) {
	const op = "POST /substates/versions"
	if err := checkSubstateIDs(op, req.SubstateIDs); err != nil {
		return nil, err
	}
	var out GetSubstateVersionsResponse
	if err := c.post(ctx, op, "/substates/versions", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ListWatchedSubstates calls GET /substates/watched.
func (c *Client) ListWatchedSubstates(ctx context.Context, req ListWatchedSubstatesRequest) (*ListWatchedSubstatesResponse, error) {
	var out ListWatchedSubstatesResponse
	if err := c.getQuery(ctx, "GET /substates/watched", "/substates/watched", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// SubmitTransaction calls POST /transactions.
//
// Every error after which the transaction may have reached validators wraps
// ErrAmbiguousSubmit (see there); only an error wrapping ErrNotSent, or a
// 413, 415, 422 or 429 answer (refused before the handler ran), proves it was
// not submitted. Reconcile an ambiguous submission with GetTransactionResult,
// which settles it only once it answers a Finalized Commit: a Rejected
// answer is this indexer's own, non-final record (see TransactionRejected),
// so it cannot resolve an ambiguous 400, and a Finalized Abort is not final
// until the network's epoch is more than 3 epochs past the transaction's
// max_epoch (see ErrAmbiguousSubmit).
func (c *Client) SubmitTransaction(ctx context.Context, req SubmitTransactionRequest) (*SubmitTransactionResponse, error) {
	const op = "POST /transactions"
	if len(req.Transaction) == 0 {
		return nil, invalidRequest(op, "empty transaction")
	}
	var out SubmitTransactionResponse
	if err := c.post(ctx, op, "/transactions", req, &out); err != nil {
		return nil, ambiguousSubmit(err)
	}
	return &out, nil
}

// ambiguousSubmit wraps ErrAmbiguousSubmit into err unless the request
// provably never reached the submission handler.
func ambiguousSubmit(err error) error {
	if errors.Is(err, ErrNotSent) {
		return err
	}
	switch code, _ := statusCode(err); code {
	case http.StatusRequestEntityTooLarge, http.StatusUnsupportedMediaType,
		http.StatusUnprocessableEntity, http.StatusTooManyRequests:
		return err
	}
	return &ambiguousError{err: err}
}

// DryRunTransaction calls POST /transactions/dry-run: the transaction is
// executed but not submitted. 429 means every dry-run slot is busy.
func (c *Client) DryRunTransaction(ctx context.Context, req SubmitTransactionRequest) (*SubmitTransactionDryRunResponse, error) {
	const op = "POST /transactions/dry-run"
	if len(req.Transaction) == 0 {
		return nil, invalidRequest(op, "empty transaction")
	}
	var out SubmitTransactionDryRunResponse
	if err := c.post(ctx, op, "/transactions/dry-run", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ListRecentTransactions calls GET /transactions/recent.
func (c *Client) ListRecentTransactions(ctx context.Context, req ListRecentTransactionsRequest) (*ListRecentTransactionsResponse, error) {
	var out ListRecentTransactionsResponse
	if err := c.getQuery(ctx, "GET /transactions/recent", "/transactions/recent", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetTransactionResult calls GET /transactions/{transaction_id}/result.
//
// A Finalized Commit is final, but FinalDecision.IsCommit() includes
// fee-intent commits, in which the main intent was rejected and only the fee
// intent committed: never record a payment as made from IsCommit alone, nor
// as not made from a fee-intent commit, whose fee intent may hold the payment
// (see TransactionFinalized). A Finalized Abort is final only once the
// network's current epoch is more than 3 epochs past the transaction's
// max_epoch: until then consensus sequences the transaction again when it is
// resubmitted (up to its max_epoch), and it may commit (up to two epochs
// past it). The indexer answers from the verified finalized results it
// remembers, aborts included, without asking the committee again, so after
// such a commit it can still answer Abort: once the network's epoch is more
// than 3 past max_epoch, confirm an Abort with a validator node of a
// committee the transaction involves (see ErrAmbiguousSubmit). A Rejected
// answer is this indexer's local, non-final record (see
// TransactionRejected); Pending means no final result yet. IsNotFound (a 404
// the indexer answered) means the indexer does not know the transaction: it
// may still be in flight, or past the indexer's retention. A 404 without the
// indexer's error body (IsRouteNotFound) is a routing answer and says
// nothing about the transaction.
func (c *Client) GetTransactionResult(ctx context.Context, id TransactionID, req GetTransactionResultQuery) (*GetTransactionResultResponse, error) {
	var out GetTransactionResultResponse
	if err := c.getQuery(ctx, "GET /transactions/{transaction_id}/result", "/transactions/"+id.String()+"/result", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetTransaction calls GET /transactions/{transaction_id}.
func (c *Client) GetTransaction(ctx context.Context, id TransactionID) (*GetTransactionResponse, error) {
	var out GetTransactionResponse
	if err := c.get(ctx, "GET /transactions/{transaction_id}", "/transactions/"+id.String(), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// QueryTransactionEvents calls GET /transactions/events.
func (c *Client) QueryTransactionEvents(ctx context.Context, req QueryTransactionEventsRequest) (*QueryTransactionEventsResponse, error) {
	var out QueryTransactionEventsResponse
	if err := c.getQuery(ctx, "GET /transactions/events", "/transactions/events", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ListWatchedTemplates calls GET /templates/watched.
func (c *Client) ListWatchedTemplates(ctx context.Context) (*ListWatchedTemplatesResponse, error) {
	var out ListWatchedTemplatesResponse
	if err := c.get(ctx, "GET /templates/watched", "/templates/watched", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ListTemplateCatalogue calls GET /templates/catalogue.
func (c *Client) ListTemplateCatalogue(ctx context.Context, req ListTemplateCatalogueRequest) (*ListTemplateCatalogueResponse, error) {
	var out ListTemplateCatalogueResponse
	if err := c.getQuery(ctx, "GET /templates/catalogue", "/templates/catalogue", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetTemplateCatalogueEntry calls GET /templates/catalogue/{template_address}.
func (c *Client) GetTemplateCatalogueEntry(ctx context.Context, address TemplateAddress) (*TemplateCatalogueItem, error) {
	var out TemplateCatalogueItem
	if err := c.get(ctx, "GET /templates/catalogue/{template_address}", "/templates/catalogue/"+address.String(), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetTemplateDefinition calls GET /templates/{template_address}.
func (c *Client) GetTemplateDefinition(ctx context.Context, address TemplateAddress) (*GetTemplateDefinitionResponse, error) {
	var out GetTemplateDefinitionResponse
	if err := c.get(ctx, "GET /templates/{template_address}", "/templates/"+address.String(), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// FetchUTXOs calls POST /utxos/fetch for at most 1000 tag and nonce pairs.
// A zero req.ResourceAddress is refused locally (ErrInvalidRequest): no
// resource has it, so it can only be a field left unset. A nil
// TagAndNoncePairs is sent as an empty list.
//
// Each requested pair is in one of three states (see GetUtxosResponse):
// unspent (its UTXOs are in UTXOs), spent or burnt (it is in Spent), or
// unknown to this indexer (in neither). A response holds at most 1000 UTXOs:
// follow NextCursor with req.Cursor until it is nil before concluding that a
// pair has no unspent UTXO.
func (c *Client) FetchUTXOs(ctx context.Context, req GetUtxosRequest) (*GetUtxosResponse, error) {
	const op = "POST /utxos/fetch"
	if req.ResourceAddress == (ootle.ResourceAddress{}) {
		return nil, invalidRequest(op, "resource_address is not set")
	}
	if len(req.TagAndNoncePairs) > maxFetchedUTXOs {
		return nil, invalidRequest(op, "at most %d tag and nonce pairs", maxFetchedUTXOs)
	}
	if len(req.UnspentAt) != 0 && len(req.UnspentAt) != len(req.TagAndNoncePairs) {
		return nil, invalidRequest(op, "unspent_at must be empty or hold one entry per pair")
	}
	var out GetUtxosResponse
	if err := c.post(ctx, op, "/utxos/fetch", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// maxFetchedUTXOs is upstream's limit on /utxos/fetch pairs.
const maxFetchedUTXOs = 1000

// ListTransactionReceipts calls GET /transaction-receipts. IsNotFound (a 404
// the indexer answered) means the LastID receipt is not stored on this indexer (pruned, or never held by
// it), not that there are no receipts: restart the listing without LastID.
func (c *Client) ListTransactionReceipts(ctx context.Context, req ListTransactionReceiptsRequest) (*ListTransactionReceiptsResponse, error) {
	var out ListTransactionReceiptsResponse
	if err := c.getQuery(ctx, "GET /transaction-receipts", "/transaction-receipts", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetTransactionReceipt calls GET /transaction-receipts/{address}.
func (c *Client) GetTransactionReceipt(ctx context.Context, address ReceiptAddress) (*GetTransactionReceiptResponse, error) {
	var out GetTransactionReceiptResponse
	if err := c.get(ctx, "GET /transaction-receipts/{address}", "/transaction-receipts/"+address.Hex(), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetTariResource calls GET /resources/tari (also served as /resources/xtr):
// the native Tari resource.
func (c *Client) GetTariResource(ctx context.Context) (*GetResourceResponse, error) {
	var out GetResourceResponse
	if err := c.get(ctx, "GET /resources/tari", "/resources/tari", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetResource calls GET /resources/{resource_address}. 503 means the indexer
// is still syncing.
func (c *Client) GetResource(ctx context.Context, address ootle.ResourceAddress) (*GetResourceResponse, error) {
	var out GetResourceResponse
	if err := c.get(ctx, "GET /resources/{resource_address}", "/resources/"+url.PathEscape(address.String()), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ListEpochCheckpoints calls GET /epoch-checkpoints.
func (c *Client) ListEpochCheckpoints(ctx context.Context, req ListEpochCheckpointsRequest) (*ListEpochCheckpointsResponse, error) {
	var out ListEpochCheckpointsResponse
	if err := c.getQuery(ctx, "GET /epoch-checkpoints", "/epoch-checkpoints", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetLatestEpochCheckpoint calls GET /epoch-checkpoints/latest. IsNotFound
// (a 404 the indexer answered) means the indexer holds no checkpoint yet.
//
// The answer carries the epoch, the shard group and the CBOR-encoded
// checkpoint, but no block header: the end-of-epoch block's height, id,
// parent and justify ids, proposer, merkle roots and epoch hash exist only
// inside EpochCheckpointEntry.Checkpoint, which this package does not decode
// (see EpochCheckpointEntry).
func (c *Client) GetLatestEpochCheckpoint(ctx context.Context, req GetLatestEpochCheckpointRequest) (*GetLatestEpochCheckpointResponse, error) {
	var out GetLatestEpochCheckpointResponse
	if err := c.getQuery(ctx, "GET /epoch-checkpoints/latest", "/epoch-checkpoints/latest", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetLatestShardGroupCheckpoints calls GET
// /epoch-checkpoints/latest/shard-groups.
func (c *Client) GetLatestShardGroupCheckpoints(ctx context.Context) (*GetLatestShardGroupCheckpointsResponse, error) {
	var out GetLatestShardGroupCheckpointsResponse
	if err := c.get(ctx, "GET /epoch-checkpoints/latest/shard-groups", "/epoch-checkpoints/latest/shard-groups", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
