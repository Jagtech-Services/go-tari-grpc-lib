package walletd

import (
	"context"
	"errors"
	"testing"
)

func TestGetSubstate(t *testing.T) {
	ctx := context.Background()
	remoteOnly := `{"local_record":null,"substate_from_remote":{"substate":{"Vault":{}},"version":3}}`
	localOnly := `{"local_record":{"substate_id":"` + vaultID1 + `","parent_id":"` + walletComponent +
		`","module_name":null,"version":3,"template_address":null}}`
	f := newFakeWalletd(t, map[string]handler{MethodSubstatesGet: rawResult(remoteOnly)})
	c := f.client(t, WithAPIKey("k"))
	resp, err := c.GetSubstate(ctx, SubstateID(vaultID1))
	if err != nil || resp.LocalRecord != nil || resp.SubstateFromRemote.ValueType() != "Vault" {
		t.Errorf("remote only: %+v, %v", resp, err)
	}
	f.setHandler(MethodSubstatesGet, rawResult(localOnly))
	resp, err = c.GetSubstate(ctx, SubstateID(vaultID1))
	if err != nil || resp.SubstateFromRemote != nil || resp.LocalRecord.ParentID == nil || *resp.LocalRecord.ParentID != walletComponent {
		t.Errorf("local only: %+v, %v", resp, err)
	}
	for _, body := range []string{
		`{"local_record":null,"substate_from_remote":null}`,
		`{}`,
		`{"local_record":{"substate_id":"` + vaultID1 + `"}}`,
		`{"local_record":{"substate_id":"","version":1}}`,
	} {
		f.setHandler(MethodSubstatesGet, rawResult(body))
		if resp, err := c.GetSubstate(ctx, SubstateID(vaultID1)); err == nil {
			t.Errorf("%s decoded as %+v", body, resp)
		}
	}
	f.setHandler(MethodSubstatesGet, rpcError(404, "Substate not found"))
	if _, err := c.GetSubstate(ctx, SubstateID(vaultID1)); !IsNotFound(err) {
		t.Errorf("err = %v", err)
	}
	n := f.count(MethodSubstatesGet)
	if _, err := c.GetSubstate(ctx, "vault_xyz"); !errors.Is(err, ErrInvalidSubstateID) || f.count(MethodSubstatesGet) != n {
		t.Errorf("invalid id: %v", err)
	}
}

func TestListSubstates(t *testing.T) {
	f := newFakeWalletd(t, map[string]handler{MethodSubstatesList: rawResult(`{"substates":[]}`)})
	c := f.client(t, WithAPIKey("k"))
	resp, err := c.ListSubstates(context.Background(), SubstatesListRequest{})
	if err != nil || resp.Substates == nil {
		t.Fatalf("%+v, %v", resp, err)
	}
	if got := f.paramsOf(t, MethodSubstatesList); got != `{"filter_by_template":null,"filter_by_type":null,"limit":null,"offset":null}` {
		t.Errorf("params = %s", got)
	}
	for _, body := range []string{`{}`, `{"substates":null}`, `{"substates":[{"version":1}]}`} {
		f.setHandler(MethodSubstatesList, rawResult(body))
		if _, err := c.ListSubstates(context.Background(), SubstatesListRequest{}); err == nil {
			t.Errorf("%s decoded", body)
		}
	}
}
