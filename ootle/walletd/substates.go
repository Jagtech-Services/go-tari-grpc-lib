package walletd

import (
	"context"
	"errors"
)

func init() {
	registerTyped(map[string]string{
		MethodSubstatesGet:  "GetSubstate",
		MethodSubstatesList: "ListSubstates",
	})
}

// WalletSubstateInfo is a substate the wallet keeps track of.
//
// Upstream: clients/wallet_daemon_client/src/types.rs#WalletSubstateInfo
type WalletSubstateInfo struct {
	SubstateID SubstateID `json:"substate_id"`
	// ParentID is the substate this one belongs to (for example a vault's
	// account component), if any.
	ParentID *SubstateID `json:"parent_id"`
	// ModuleName is the template module of a component.
	ModuleName *string `json:"module_name"`
	Version    uint64  `json:"version"`
	// TemplateAddress is a component's template.
	TemplateAddress *Hash32 `json:"template_address"`
}

// UnmarshalJSON decodes the record, requiring substate_id and version.
func (w *WalletSubstateInfo) UnmarshalJSON(data []byte) error {
	type plain WalletSubstateInfo
	return decodeRequired("WalletSubstateInfo", data, (*plain)(w), "substate_id", "version")
}

// SubstatesListRequest is the params of substates.list. Nil members are sent
// as null: no filter, no limit, no offset.
//
// Upstream: clients/wallet_daemon_client/src/types.rs#SubstatesListRequest
type SubstatesListRequest struct {
	// FilterByTemplate keeps substates of components of this template.
	FilterByTemplate *Hash32       `json:"filter_by_template"`
	FilterByType     *SubstateType `json:"filter_by_type"`
	Limit            *uint64       `json:"limit"`
	Offset           *uint64       `json:"offset"`
}

// SubstatesListResponse is the result of substates.list.
//
// Upstream: clients/wallet_daemon_client/src/types.rs#SubstatesListResponse
type SubstatesListResponse struct {
	Substates []WalletSubstateInfo `json:"substates"`
}

// UnmarshalJSON decodes the response, requiring substates.
func (r *SubstatesListResponse) UnmarshalJSON(data []byte) error {
	type plain SubstatesListResponse
	return decodeRequired("SubstatesListResponse", data, (*plain)(r), "substates")
}

// ListSubstates lists the substates the wallet keeps track of
// (substates.list), filtered and paged by req. The answer is read up to the
// client's response limit (WithMaxResponseBytes): page with Limit and Offset.
func (c *Client) ListSubstates(ctx context.Context, req SubstatesListRequest) (SubstatesListResponse, error) {
	var resp SubstatesListResponse
	if err := c.call(ctx, MethodSubstatesList, req, &resp); err != nil {
		return SubstatesListResponse{}, err
	}
	return resp, nil
}

// SubstatesGetRequest is the params of substates.get.
//
// Upstream: clients/wallet_daemon_client/src/types.rs#SubstatesGetRequest
type SubstatesGetRequest struct {
	SubstateID SubstateID `json:"substate_id"`
}

// SubstatesGetResponse is the result of substates.get. At least one member is
// set: the wallet's record of the substate, the substate as the network holds
// it, or both.
//
// Upstream: clients/wallet_daemon_client/src/types.rs#SubstatesGetResponse
type SubstatesGetResponse struct {
	LocalRecord        *WalletSubstateInfo `json:"local_record"`
	SubstateFromRemote *Substate           `json:"substate_from_remote"`
}

// UnmarshalJSON decodes the response, refusing one with neither member (the
// daemon answers 404 instead).
func (r *SubstatesGetResponse) UnmarshalJSON(data []byte) error {
	type plain SubstatesGetResponse
	if err := decodeRequired("SubstatesGetResponse", data, (*plain)(r)); err != nil {
		return err
	}
	if r.LocalRecord == nil && r.SubstateFromRemote == nil {
		return errors.New("walletd: SubstatesGetResponse has neither a local record nor a substate")
	}
	return nil
}

// GetSubstate returns the wallet's record of a substate and the substate as
// the daemon's indexer holds it (substates.get). A substate known to neither
// fails with code 404 (IsNotFound). id is checked with ParseSubstateID before
// sending (an error wrapping ErrInvalidSubstateID).
func (c *Client) GetSubstate(ctx context.Context, id SubstateID) (SubstatesGetResponse, error) {
	if _, err := ParseSubstateID(string(id)); err != nil {
		return SubstatesGetResponse{}, err
	}
	var resp SubstatesGetResponse
	if err := c.call(ctx, MethodSubstatesGet, SubstatesGetRequest{SubstateID: id}, &resp); err != nil {
		return SubstatesGetResponse{}, err
	}
	return resp, nil
}
