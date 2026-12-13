package validatornode

import (
	"context"
	"reflect"
	"strings"
	"testing"
)

// TestMethodTable checks the method table's internal consistency. The drift
// test compares its names with upstream's dispatch.
func TestMethodTable(t *testing.T) {
	methods := Methods()
	if len(methods) != 25 {
		t.Errorf("%d methods, want the 25 v0.57.0 dispatches", len(methods))
	}
	clientType := reflect.TypeFor[*Client]()
	ctxType := reflect.TypeFor[context.Context]()
	errType := reflect.TypeFor[error]()
	seen := map[string]bool{}
	var mutating, submits []string
	for _, mi := range methods {
		if seen[mi.Name] {
			t.Errorf("%s listed twice", mi.Name)
		}
		seen[mi.Name] = true
		if mi.Name == "" || strings.ToLower(mi.Name) != mi.Name || strings.ContainsAny(mi.Name, " .-") {
			t.Errorf("method name %q is not snake case", mi.Name)
		}
		if got, ok := LookupMethod(mi.Name); !ok || got != mi {
			t.Errorf("LookupMethod(%s) = %+v, %v", mi.Name, got, ok)
		}
		if mi.Typed != (mi.ClientMethod != "") {
			t.Errorf("%s: Typed %v with ClientMethod %q", mi.Name, mi.Typed, mi.ClientMethod)
		}
		if mi.Mutating && mi.Typed {
			t.Errorf("%s changes state but has a typed method", mi.Name)
		}
		if !mi.Mutating && !mi.Typed {
			t.Errorf("read-only %s has no typed method", mi.Name)
		}
		if mi.Submits && !mi.Mutating {
			t.Errorf("%s submits but is not mutating", mi.Name)
		}
		if mi.Mutating {
			mutating = append(mutating, mi.Name)
		}
		if mi.Submits {
			submits = append(submits, mi.Name)
		}
		if !mi.Typed {
			continue
		}
		m, ok := clientType.MethodByName(mi.ClientMethod)
		if !ok {
			t.Errorf("%s: Client has no method %s", mi.Name, mi.ClientMethod)
			continue
		}
		ft := m.Type
		if ft.NumIn() < 2 || ft.In(1) != ctxType || ft.NumOut() != 2 || ft.Out(1) != errType || ft.Out(0).Kind() != reflect.Pointer {
			t.Errorf("%s: %s has signature %s, want (ctx, ...) (*Result, error)", mi.Name, mi.ClientMethod, ft)
		}
	}
	wantMutating := []string{MethodSubmitTransaction, MethodClearDiagnosticEvents, MethodCreateBackupSnapshot, MethodAddPeer, MethodPrepareLayerOneTransaction}
	if !reflect.DeepEqual(mutating, wantMutating) {
		t.Errorf("mutating methods = %v, want %v", mutating, wantMutating)
	}
	if !reflect.DeepEqual(submits, []string{MethodSubmitTransaction}) {
		t.Errorf("submitting methods = %v", submits)
	}

	// Every exported Client method other than Call is a typed method of
	// the table.
	typed := map[string]bool{}
	for _, mi := range methods {
		typed[mi.ClientMethod] = true
	}
	for i := 0; i < clientType.NumMethod(); i++ {
		if name := clientType.Method(i).Name; name != "Call" && !typed[name] {
			t.Errorf("Client.%s is not in the method table", name)
		}
	}
}

func TestMethodsIsACopy(t *testing.T) {
	m := Methods()
	m[0].Name = "changed"
	m[0].Submits = false
	if Methods()[0].Name != MethodSubmitTransaction || !Methods()[0].Submits {
		t.Error("Methods returns the table itself")
	}
}

func TestLookupMethodUnknown(t *testing.T) {
	// Commented out upstream, or only in the stale openrpc.json.
	for _, name := range []string{"get_transaction_status", "get_network_committees", "get_recent_transactions", "get_templates", "get_substates", "get_fees", "register_validator_node", "", "GET_IDENTITY"} {
		if mi, ok := LookupMethod(name); ok {
			t.Errorf("LookupMethod(%q) = %+v", name, mi)
		}
	}
}
