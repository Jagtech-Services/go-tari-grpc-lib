package walletd

import (
	"context"
	"encoding/json"

	"github.com/Jagtech-Services/go-tari-grpc-lib/v3/ootle"
)

func init() {
	registerTyped(map[string]string{MethodResourcesGet: "GetResource"})
}

// Resource is a resource's on-chain definition. The access rules, owner rule,
// metadata and auth hook are engine types kept as raw JSON.
//
// Upstream: crates/engine_types/src/resource.rs#Resource
type Resource struct {
	ResourceType ResourceType    `json:"resource_type"`
	OwnerRule    json.RawMessage `json:"owner_rule"`
	AccessRules  json.RawMessage `json:"access_rules"`
	// Metadata is a map of names to CBOR values, as the engine writes it.
	Metadata json.RawMessage `json:"metadata"`
	// TotalSupply is nil when the resource does not track its supply.
	TotalSupply *ootle.Amount `json:"total_supply"`
	// ViewKey is set for a resource whose confidential balances can be
	// viewed with the matching secret key.
	ViewKey      *PublicKey      `json:"view_key"`
	AuthHook     json.RawMessage `json:"auth_hook"`
	Divisibility uint8           `json:"divisibility"`
}

// UnmarshalJSON decodes the resource, requiring every non-optional member.
func (r *Resource) UnmarshalJSON(data []byte) error {
	type plain Resource
	if err := decodeRequired("Resource", data, (*plain)(r), "resource_type", "owner_rule", "access_rules",
		"metadata", "divisibility"); err != nil {
		return err
	}
	r.AuthHook = nullToNil(r.AuthHook)
	return nil
}

// ResourcesGetRequest is the params of resources.get.
//
// Upstream: clients/wallet_daemon_client/src/types.rs#ResourcesGetRequest
type ResourcesGetRequest struct {
	Address ootle.ResourceAddress `json:"address"`
}

// resourcesGetResponse is the result of resources.get.
//
// Upstream: clients/wallet_daemon_client/src/types.rs#ResourcesGetResponse
type resourcesGetResponse struct {
	Resource Resource `json:"resource"`
}

func (r *resourcesGetResponse) UnmarshalJSON(data []byte) error {
	type plain resourcesGetResponse
	return decodeRequired("ResourcesGetResponse", data, (*plain)(r), "resource")
}

// GetResource returns the definition of the resource at address
// (resources.get). An unknown resource is IsNotFound.
func (c *Client) GetResource(ctx context.Context, address ootle.ResourceAddress) (Resource, error) {
	var resp resourcesGetResponse
	if err := c.call(ctx, MethodResourcesGet, ResourcesGetRequest{Address: address}, &resp); err != nil {
		return Resource{}, err
	}
	return resp.Resource, nil
}
