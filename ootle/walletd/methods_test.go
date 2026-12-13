package walletd

import (
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestMethods_Table(t *testing.T) {
	methods := Methods()
	if len(methods) != 93 {
		t.Errorf("%d methods, want the 93 upstream dispatches", len(methods))
	}
	seen := map[string]bool{}
	for _, mi := range methods {
		if seen[mi.Name] {
			t.Errorf("%s listed twice", mi.Name)
		}
		seen[mi.Name] = true
		if !strings.Contains(mi.Name, ".") {
			t.Errorf("%s has no namespace", mi.Name)
		}
		switch mi.Auth {
		case AuthNone:
			if len(mi.Permissions) != 0 {
				t.Errorf("%s needs no credential but lists permissions %v", mi.Name, mi.Permissions)
			}
			if mi.Submits {
				t.Errorf("%s submits without a credential", mi.Name)
			}
		case AuthToken, AuthUserSession:
			if len(mi.Permissions) == 0 {
				t.Errorf("%s needs a credential but lists no permissions", mi.Name)
			}
		default:
			t.Errorf("%s has auth requirement %d", mi.Name, mi.Auth)
		}
		for _, p := range mi.Permissions {
			if p.validate() != nil {
				t.Errorf("%s: invalid permission %#v", mi.Name, p)
			}
		}
		got, ok := LookupMethod(mi.Name)
		if !ok || !reflect.DeepEqual(got, mi) {
			t.Errorf("LookupMethod(%s) = %+v, %v", mi.Name, got, ok)
		}
	}
	if _, ok := LookupMethod("accounts.nope"); ok {
		t.Error("LookupMethod found an unknown method")
	}
}

// TestMethods_SubmittersHaveAmbiguityRules: every method that submits has a
// reviewed list of codes raised before submission, and no other method has
// one.
func TestMethods_SubmittersHaveAmbiguityRules(t *testing.T) {
	var submitters []string
	for _, mi := range Methods() {
		if mi.Submits {
			submitters = append(submitters, mi.Name)
		}
	}
	var listed []string
	for m := range preSubmitCodes {
		listed = append(listed, m)
	}
	slices.Sort(submitters)
	slices.Sort(listed)
	if !slices.Equal(submitters, listed) {
		t.Errorf("submitting methods %v\npreSubmitCodes   %v", submitters, listed)
	}
	for m, codes := range preSubmitCodes {
		for _, c := range codes {
			switch c {
			case CodeInternalError, CodeGeneralError, CodeTransactionPending, CodeTransactionRejected:
				t.Errorf("%s lists code %d, which is raised after submission", m, c)
			}
		}
	}
}

// TestMethods_TypedMethodsExist: every typed method registered names a method
// of *Client, so a rename cannot leave the table pointing nowhere.
func TestMethods_TypedMethodsExist(t *testing.T) {
	ct := reflect.TypeFor[*Client]()
	if len(typedMethods) == 0 {
		t.Fatal("no typed methods registered")
	}
	for method, goMethod := range typedMethods {
		if _, ok := ct.MethodByName(goMethod); !ok {
			t.Errorf("%s is typed by Client.%s, which does not exist", method, goMethod)
		}
		mi, _ := LookupMethod(method)
		if !mi.Typed {
			t.Errorf("%s: Typed not set", method)
		}
		if mi.ClientMethod != goMethod {
			t.Errorf("%s: ClientMethod %q, want %q", method, mi.ClientMethod, goMethod)
		}
	}
	for _, mi := range Methods() {
		if mi.Typed != (mi.ClientMethod != "") {
			t.Errorf("%s: Typed %v with ClientMethod %q", mi.Name, mi.Typed, mi.ClientMethod)
		}
	}
	for _, method := range []string{
		MethodWalletGetInfo, MethodAuthMethod, MethodAuthCreateAPIKey, MethodAuthListAPIKeys,
		MethodAuthRevokeAPIKey, MethodAccountsGet, MethodAccountsGetDefault, MethodAccountsList,
		MethodAccountsCreate, MethodAccountsCreateOrGet, MethodAccountsGetBalances,
		MethodAccountsGetBalanceChanges, MethodAccountsTransfer, MethodAccountsStealthTransfer,
		MethodStealthUTXOsList, MethodResourcesGet, MethodTransactionsSubmit, MethodTransactionsSubmitDryRun,
		MethodTransactionsSubmitManifest, MethodTransactionsGet, MethodTransactionsGetResult,
		MethodTransactionsWaitResult, MethodTransactionsList, MethodSubstatesGet, MethodSubstatesList,
	} {
		if _, ok := typedMethods[method]; !ok {
			t.Errorf("%s is not registered as typed", method)
		}
	}
}

func TestRegisterTyped_Panics(t *testing.T) {
	for name, m := range map[string]map[string]string{
		"unknown":   {"accounts.nope": "Nope"},
		"duplicate": {MethodAccountsGet: "GetAccountAgain"},
	} {
		t.Run(name, func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Error("no panic")
				}
			}()
			registerTyped(m)
		})
	}
}

func TestMethods_ReturnsCopies(t *testing.T) {
	a := Methods()
	idx := slices.IndexFunc(a, func(mi MethodInfo) bool { return mi.Name == MethodValidatorsClaimFees })
	a[idx].Permissions[0] = PermAdmin()
	a[idx].Name = "changed"
	b := Methods()
	if b[idx].Name != MethodValidatorsClaimFees || b[idx].Permissions[0] != PermVnFees(VnFeesClaim, nil) {
		t.Errorf("Methods() shares state: %+v", b[idx])
	}
	mi, _ := LookupMethod(MethodNFTsList)
	mi.Permissions[1] = PermAdmin()
	again, _ := LookupMethod(MethodNFTsList)
	if again.Permissions[1] != PermAccounts(CrudRead, nil) {
		t.Errorf("LookupMethod shares state: %+v", again)
	}
}

func TestAuthRequirement_String(t *testing.T) {
	for a, want := range map[AuthRequirement]string{AuthNone: "none", AuthToken: "token", AuthUserSession: "user-session", AuthRequirement(9): "AuthRequirement(9)"} {
		if got := a.String(); got != want {
			t.Errorf("%d.String() = %q, want %q", a, got, want)
		}
	}
}
