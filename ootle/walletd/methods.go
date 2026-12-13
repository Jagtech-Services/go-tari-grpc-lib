package walletd

import "fmt"

// The JSON-RPC methods tari_ootle_walletd dispatches (upstream
// applications/tari_walletd/src/server.rs), one constant per method. Methods
// lists what each requires.
const (
	MethodAuthRequest      = "auth.request"
	MethodAuthRefresh      = "auth.refresh"
	MethodAuthRevoke       = "auth.revoke"
	MethodAuthListSessions = "auth.list_sessions"
	MethodAuthMethod       = "auth.method"
	MethodAuthCreateAPIKey = "auth.create_api_key"
	MethodAuthListAPIKeys  = "auth.list_api_keys"
	MethodAuthRevokeAPIKey = "auth.revoke_api_key"

	MethodWebAuthnAlreadyRegistered = "webauthn.already_registered"
	MethodWebAuthnRegStart          = "webauthn.reg_start"
	MethodWebAuthnRegFinish         = "webauthn.reg_finish"
	MethodWebAuthnAuthStart         = "webauthn.auth_start"
	MethodWebAuthnListPasskeys      = "webauthn.list_passkeys"
	MethodWebAuthnRenamePasskey     = "webauthn.rename_passkey"
	MethodWebAuthnRemovePasskey     = "webauthn.remove_passkey"

	MethodSettingsGet = "settings.get"
	MethodSettingsSet = "settings.set"

	MethodWebRTCStart = "webrtc.start"
	MethodKeysImport  = "keys.import"

	MethodTransactionsSubmitInstruction = "transactions.submit_instruction"
	MethodTransactionsSubmit            = "transactions.submit"
	MethodTransactionsSubmitDryRun      = "transactions.submit_dry_run"
	MethodTransactionsDetectInputs      = "transactions.detect_inputs"
	MethodTransactionsSubmitManifest    = "transactions.submit_manifest"
	MethodTransactionsPublishTemplate   = "transactions.publish_template"
	MethodTransactionsGet               = "transactions.get"
	MethodTransactionsGetResult         = "transactions.get_result"
	MethodTransactionsWaitResult        = "transactions.wait_result"
	MethodTransactionsList              = "transactions.list"

	MethodTransactionRequestsCreate  = "transaction_requests.create"
	MethodTransactionRequestsGet     = "transaction_requests.get"
	MethodTransactionRequestsList    = "transaction_requests.list"
	MethodTransactionRequestsApprove = "transaction_requests.approve"
	MethodTransactionRequestsReject  = "transaction_requests.reject"
	MethodTransactionRequestsSubmit  = "transaction_requests.submit"

	MethodSigningRequestsCreate  = "signing_requests.create"
	MethodSigningRequestsGet     = "signing_requests.get"
	MethodSigningRequestsList    = "signing_requests.list"
	MethodSigningRequestsApprove = "signing_requests.approve"
	MethodSigningRequestsReject  = "signing_requests.reject"

	MethodAccountsClaimBurn                      = "accounts.claim_burn"
	MethodAccountsCreate                         = "accounts.create"
	MethodAccountsCreateOrGet                    = "accounts.create_or_get"
	MethodAccountsImportViewOnly                 = "accounts.import_view_only"
	MethodAccountsExportViewKey                  = "accounts.export_view_key"
	MethodAccountsList                           = "accounts.list"
	MethodAccountsGetBalanceChanges              = "accounts.get_balance_changes"
	MethodAccountsGetBalances                    = "accounts.get_balances"
	MethodAccountsGet                            = "accounts.get"
	MethodAccountsGetByKeyIndex                  = "accounts.get_by_key_index"
	MethodAccountsGetDefault                     = "accounts.get_default"
	MethodAccountsTransfer                       = "accounts.transfer"
	MethodAccountsConfidentialTransfer           = "accounts.confidential_transfer"
	MethodAccountsAssociateStealthResource       = "accounts.associate_stealth_resource"
	MethodAccountsStealthTransfer                = "accounts.stealth_transfer"
	MethodAccountsCreateStealthTransferStatement = "accounts.create_stealth_transfer_statement"
	MethodAccountsSetDefault                     = "accounts.set_default"
	MethodAccountsRename                         = "accounts.rename"
	MethodAccountsCreateFreeTestCoins            = "accounts.create_free_test_coins"
	MethodAccountsGetFaucetBalance               = "accounts.get_faucet_balance"

	MethodConfidentialCreateTransferProof = "confidential.create_transfer_proof"
	MethodConfidentialFinalize            = "confidential.finalize"
	MethodConfidentialCancel              = "confidential.cancel"
	MethodConfidentialCreateOutputProof   = "confidential.create_output_proof"
	MethodConfidentialViewVaultBalance    = "confidential.view_vault_balance"
	MethodConfidentialListOutputs         = "confidential.list_outputs"

	MethodSubstatesGet  = "substates.get"
	MethodSubstatesList = "substates.list"

	MethodTemplatesGet          = "templates.get"
	MethodTemplatesListAuthored = "templates.list_authored"
	MethodTemplatesSignMetadata = "templates.sign_metadata"

	MethodNFTsMintFaucetNFT = "nfts.mint_faucet_nft"
	MethodNFTsGet           = "nfts.get"
	MethodNFTsList          = "nfts.list"
	MethodNFTsTransfer      = "nfts.transfer"

	MethodValidatorsGetFees   = "validators.get_fees"
	MethodValidatorsClaimFees = "validators.claim_fees"

	MethodStealthUTXOsList               = "stealth_utxos.list"
	MethodStealthUTXOsDecryptValue       = "stealth_utxos.decrypt_value"
	MethodStealthUTXOsGetValueLookupInfo = "stealth_utxos.get_value_lookup_info"

	MethodBurnProofsList = "burn_proofs.list"
	MethodBurnProofsGet  = "burn_proofs.get"

	MethodSwapPoolsGetExchangeRate = "swap_pools.get_exchange_rate"
	MethodSwapPoolsList            = "swap_pools.list"

	MethodResourcesGet     = "resources.get"
	MethodResourcesGetMany = "resources.get_many"

	MethodAddressBookAdd    = "address_book.add"
	MethodAddressBookList   = "address_book.list"
	MethodAddressBookGet    = "address_book.get"
	MethodAddressBookUpdate = "address_book.update"
	MethodAddressBookDelete = "address_book.delete"

	MethodWalletGetInfo         = "wallet.get_info"
	MethodValidatorSetGetStatus = "validator_set.get_status"
)

// AuthRequirement is the kind of credential a method needs.
type AuthRequirement int

const (
	// AuthNone methods need no credential. The client sends them without an
	// Authorization header, even when it has an API key.
	AuthNone AuthRequirement = iota
	// AuthToken methods need a bearer (a JWT, a tw_ API key or a tc_ cookie
	// token) holding the method's permissions.
	AuthToken
	// AuthUserSession methods need a JWT of the wallet's own (non-delegated)
	// session holding the method's permissions: the daemon refuses API keys,
	// cookie tokens and WebRTC-delegated tokens for them with code 401. A
	// JWT from auth.request (the client's anonymous mode, against a daemon
	// with authentication off) is such a session.
	AuthUserSession
)

// String returns "none", "token" or "user-session".
func (a AuthRequirement) String() string {
	switch a {
	case AuthNone:
		return "none"
	case AuthToken:
		return "token"
	case AuthUserSession:
		return "user-session"
	}
	return fmt.Sprintf("AuthRequirement(%d)", int(a))
}

// MethodInfo describes one walletd JSON-RPC method, as its upstream handler
// checks it (applications/tari_walletd/src/handlers).
type MethodInfo struct {
	// Name is the JSON-RPC method name, for example "accounts.get".
	Name string
	// Auth is the kind of credential the method needs.
	Auth AuthRequirement
	// Permissions are the permissions the handler always requires, unscoped.
	// (An unscoped grant satisfies a requirement for any account or
	// resource.) In anonymous mode the client requests exactly these for the
	// method. A few handlers require more depending on the request:
	// accounts.stealth_transfer and accounts.create_stealth_transfer_statement
	// add StealthUtxos(Read) when the request names its inputs;
	// transactions.submit, submit_instruction and submit_manifest add Admin
	// for a transaction that upgrades a component or changes its rules; and
	// settings.set requires Admin to change the indexer URL. The typed
	// methods account for these, except SubmitManifest (this package does
	// not parse manifests); with it and with Call, pass
	// WithAnonymousPermissions.
	Permissions []Permission
	// ClientMethod names the typed Client method that calls it, or "" for a
	// method only Call reaches.
	ClientMethod string
	// Typed reports whether Client has a typed method for this method
	// (ClientMethod is not "").
	Typed bool
	// Submits reports whether a successful call can submit a transaction to
	// the network (for some methods, only when not a dry run). The error of
	// such a call wraps ErrAmbiguousSubmit unless it is certain nothing was
	// submitted.
	Submits bool
}

func info(name string, auth AuthRequirement, submits bool, perms ...Permission) MethodInfo {
	return MethodInfo{Name: name, Auth: auth, Permissions: perms, Submits: submits}
}

// methodTable lists every method upstream dispatches, in dispatch order, with
// the permissions its handler checks. Conditional requirements are noted
// beside the method.
var methodTable = []MethodInfo{
	info(MethodAuthRequest, AuthNone, false),
	// auth.refresh reads the refresh-token cookie and ignores any bearer.
	info(MethodAuthRefresh, AuthNone, false),
	info(MethodAuthRevoke, AuthUserSession, false, PermAdmin()),
	info(MethodAuthListSessions, AuthUserSession, false, PermAdmin()),
	info(MethodAuthMethod, AuthNone, false),
	info(MethodAuthCreateAPIKey, AuthUserSession, false, PermAdmin()),
	info(MethodAuthListAPIKeys, AuthUserSession, false, PermAdmin()),
	info(MethodAuthRevokeAPIKey, AuthUserSession, false, PermAdmin()),

	info(MethodWebAuthnAlreadyRegistered, AuthNone, false),
	// webauthn.reg_start and reg_finish need no credential until a passkey
	// is enrolled, then an Admin user session.
	info(MethodWebAuthnRegStart, AuthUserSession, false, PermAdmin()),
	info(MethodWebAuthnRegFinish, AuthUserSession, false, PermAdmin()),
	info(MethodWebAuthnAuthStart, AuthNone, false),
	info(MethodWebAuthnListPasskeys, AuthToken, false, PermAdmin()),
	info(MethodWebAuthnRenamePasskey, AuthUserSession, false, PermAdmin()),
	info(MethodWebAuthnRemovePasskey, AuthUserSession, false, PermAdmin()),

	info(MethodSettingsGet, AuthToken, false, PermSettings(CrudRead)),
	// settings.set requires Admin instead when it changes the indexer URL.
	info(MethodSettingsSet, AuthToken, false, PermSettings(CrudUpdate)),

	// webrtc.start refuses a WebRTC-delegated token.
	info(MethodWebRTCStart, AuthToken, false, PermWebrtc()),
	info(MethodKeysImport, AuthToken, false, PermKeys(CrudCreate)),

	// transactions.submit_instruction, submit and submit_manifest also
	// require Admin when the transaction upgrades a component or changes
	// its rules.
	info(MethodTransactionsSubmitInstruction, AuthToken, true, PermTransactions(CrudCreate)),
	info(MethodTransactionsSubmit, AuthToken, true, PermTransactions(CrudCreate)),
	info(MethodTransactionsSubmitDryRun, AuthToken, false, PermTransactions(CrudRead)),
	info(MethodTransactionsDetectInputs, AuthToken, false, PermTransactions(CrudRead)),
	info(MethodTransactionsSubmitManifest, AuthToken, true, PermTransactions(CrudCreate)),
	info(MethodTransactionsPublishTemplate, AuthToken, true, PermTemplates(CrudCreate)),
	info(MethodTransactionsGet, AuthToken, false, PermTransactions(CrudRead)),
	info(MethodTransactionsGetResult, AuthToken, false, PermTransactions(CrudRead)),
	info(MethodTransactionsWaitResult, AuthToken, false, PermTransactions(CrudRead)),
	info(MethodTransactionsList, AuthToken, false, PermTransactions(CrudRead)),

	info(MethodTransactionRequestsCreate, AuthToken, false, PermTransactionRequests(TxRequestCreate)),
	info(MethodTransactionRequestsGet, AuthToken, false, PermTransactionRequests(TxRequestRead)),
	info(MethodTransactionRequestsList, AuthToken, false, PermTransactionRequests(TxRequestRead)),
	info(MethodTransactionRequestsApprove, AuthUserSession, false, PermTransactionRequests(TxRequestApprove)),
	info(MethodTransactionRequestsReject, AuthUserSession, false, PermTransactionRequests(TxRequestApprove)),
	info(MethodTransactionRequestsSubmit, AuthToken, true, PermTransactionRequests(TxRequestCreate)),

	info(MethodSigningRequestsCreate, AuthToken, false, PermSigningRequests(TxRequestCreate)),
	info(MethodSigningRequestsGet, AuthToken, false, PermSigningRequests(TxRequestRead)),
	info(MethodSigningRequestsList, AuthToken, false, PermSigningRequests(TxRequestRead)),
	info(MethodSigningRequestsApprove, AuthUserSession, false, PermSigningRequests(TxRequestApprove)),
	info(MethodSigningRequestsReject, AuthUserSession, false, PermSigningRequests(TxRequestApprove)),

	info(MethodAccountsClaimBurn, AuthToken, true, PermTransfer(CrudCreate, nil)),
	info(MethodAccountsCreate, AuthToken, false, PermAccounts(CrudCreate, nil)),
	info(MethodAccountsCreateOrGet, AuthToken, false, PermAccounts(CrudCreate, nil)),
	info(MethodAccountsImportViewOnly, AuthUserSession, false, PermAdmin()),
	info(MethodAccountsExportViewKey, AuthUserSession, false, PermAdmin()),
	info(MethodAccountsList, AuthToken, false, PermAccounts(CrudRead, nil)),
	info(MethodAccountsGetBalanceChanges, AuthToken, false, PermAccounts(CrudRead, nil)),
	info(MethodAccountsGetBalances, AuthToken, false, PermAccounts(CrudRead, nil)),
	info(MethodAccountsGet, AuthToken, false, PermAccounts(CrudRead, nil)),
	info(MethodAccountsGetByKeyIndex, AuthToken, false, PermAccounts(CrudRead, nil)),
	info(MethodAccountsGetDefault, AuthToken, false, PermAccounts(CrudRead, nil)),
	info(MethodAccountsTransfer, AuthToken, true, PermTransfer(CrudCreate, nil)),
	info(MethodAccountsConfidentialTransfer, AuthToken, true, PermTransfer(CrudCreate, nil)),
	info(MethodAccountsAssociateStealthResource, AuthToken, false, PermAccounts(CrudUpdate, nil)),
	// accounts.stealth_transfer also requires StealthUtxos(Read) when the
	// request names inputs.
	info(MethodAccountsStealthTransfer, AuthToken, true, PermTransfer(CrudCreate, nil)),
	// accounts.create_stealth_transfer_statement also requires
	// StealthUtxos(Read) when the input selection names specific UTXOs.
	info(MethodAccountsCreateStealthTransferStatement, AuthToken, false, PermTransfer(CrudCreate, nil)),
	info(MethodAccountsSetDefault, AuthToken, false, PermAccounts(CrudUpdate, nil)),
	info(MethodAccountsRename, AuthToken, false, PermAccounts(CrudUpdate, nil)),
	info(MethodAccountsCreateFreeTestCoins, AuthToken, true, PermAdmin()),
	info(MethodAccountsGetFaucetBalance, AuthToken, false, PermSubstates()),

	info(MethodConfidentialCreateTransferProof, AuthToken, false, PermConfidential(CrudCreate, nil)),
	// confidential.finalize finalizes a locked transfer proof; it does not
	// submit a transaction.
	info(MethodConfidentialFinalize, AuthToken, false, PermConfidential(CrudUpdate, nil)),
	info(MethodConfidentialCancel, AuthToken, false, PermConfidential(CrudDelete, nil)),
	info(MethodConfidentialCreateOutputProof, AuthToken, false, PermConfidential(CrudCreate, nil)),
	info(MethodConfidentialViewVaultBalance, AuthToken, false, PermConfidential(CrudRead, nil)),
	info(MethodConfidentialListOutputs, AuthToken, false, PermConfidential(CrudRead, nil)),

	info(MethodSubstatesGet, AuthToken, false, PermSubstates()),
	info(MethodSubstatesList, AuthToken, false, PermSubstates()),

	info(MethodTemplatesGet, AuthToken, false, PermTemplates(CrudRead)),
	info(MethodTemplatesListAuthored, AuthToken, false, PermTemplates(CrudRead)),
	info(MethodTemplatesSignMetadata, AuthToken, false, PermTemplates(CrudCreate)),

	info(MethodNFTsMintFaucetNFT, AuthToken, true, PermAdmin()),
	info(MethodNFTsGet, AuthToken, false, PermNfts(CrudRead, nil)),
	info(MethodNFTsList, AuthToken, false, PermNfts(CrudRead, nil), PermAccounts(CrudRead, nil)),
	info(MethodNFTsTransfer, AuthToken, true, PermTransfer(CrudCreate, nil)),

	info(MethodValidatorsGetFees, AuthToken, false, PermVnFees(VnFeesRead, nil)),
	info(MethodValidatorsClaimFees, AuthToken, true, PermVnFees(VnFeesClaim, nil), PermTransfer(CrudCreate, nil)),

	info(MethodStealthUTXOsList, AuthToken, false, PermStealthUtxos(CrudRead, nil)),
	info(MethodStealthUTXOsDecryptValue, AuthToken, false, PermStealthUtxos(CrudRead, nil)),
	info(MethodStealthUTXOsGetValueLookupInfo, AuthToken, false, PermStealthUtxos(CrudRead, nil)),

	info(MethodBurnProofsList, AuthToken, false, PermBurnProofs()),
	info(MethodBurnProofsGet, AuthToken, false, PermBurnProofs()),

	info(MethodSwapPoolsGetExchangeRate, AuthToken, false, PermSwapPools()),
	info(MethodSwapPoolsList, AuthToken, false, PermSwapPools()),

	info(MethodResourcesGet, AuthToken, false, PermResources()),
	info(MethodResourcesGetMany, AuthToken, false, PermResources()),

	info(MethodAddressBookAdd, AuthToken, false, PermAddressBook(CrudCreate)),
	info(MethodAddressBookList, AuthToken, false, PermAddressBook(CrudRead)),
	info(MethodAddressBookGet, AuthToken, false, PermAddressBook(CrudRead)),
	info(MethodAddressBookUpdate, AuthToken, false, PermAddressBook(CrudUpdate)),
	info(MethodAddressBookDelete, AuthToken, false, PermAddressBook(CrudDelete)),

	info(MethodWalletGetInfo, AuthNone, false),
	info(MethodValidatorSetGetStatus, AuthToken, false, PermSettings(CrudRead)),
}

// methodIndex maps a method name to its position in methodTable.
var methodIndex = func() map[string]int {
	m := make(map[string]int, len(methodTable))
	for i, mi := range methodTable {
		m[mi.Name] = i
	}
	return m
}()

// typedMethods maps a method name to the name of the Client method that calls
// it with typed values. Each file that adds typed methods registers them from
// its own init function with registerTyped, so adding one needs no edit here.
var typedMethods = map[string]string{}

// registerTyped records typed Client methods. It panics on a method name that
// is not in the table or is registered twice: both are programming errors
// that every test run catches.
func registerTyped(m map[string]string) {
	for method, goMethod := range m {
		if _, ok := methodIndex[method]; !ok {
			panic("walletd: registerTyped: unknown method " + method)
		}
		if prev, dup := typedMethods[method]; dup {
			panic("walletd: registerTyped: " + method + " is already typed by " + prev)
		}
		typedMethods[method] = goMethod
	}
}

func lookupMethod(name string) (MethodInfo, bool) {
	i, ok := methodIndex[name]
	if !ok {
		return MethodInfo{}, false
	}
	return methodTable[i], true
}

// Methods returns every JSON-RPC method tari_ootle_walletd dispatches at the
// release named by ootle.UpstreamVersion, in the daemon's dispatch order. The
// result is a copy; modifying it changes nothing.
func Methods() []MethodInfo {
	out := make([]MethodInfo, len(methodTable))
	for i, mi := range methodTable {
		out[i] = copyInfo(mi)
	}
	return out
}

// LookupMethod returns the MethodInfo of the method called name.
func LookupMethod(name string) (MethodInfo, bool) {
	mi, ok := lookupMethod(name)
	if !ok {
		return MethodInfo{}, false
	}
	return copyInfo(mi), true
}

func copyInfo(mi MethodInfo) MethodInfo {
	mi.Permissions = append([]Permission(nil), mi.Permissions...)
	mi.ClientMethod, mi.Typed = typedMethods[mi.Name]
	return mi
}
