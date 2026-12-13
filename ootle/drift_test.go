package ootle

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/Jagtech-Services/go-tari-grpc-lib/v3/ootle/internal/drift"
)

// TestUpstreamDrift compares this package with a tari-ootle checkout named by
// OOTLE_UPSTREAM_SRC (skipped when it is not set; run
// scripts/check-ootle-drift.sh). It checks every type with an Upstream marker
// (see package drift) and the constants and rules that live outside type
// definitions: network bytes, names and HRPs, memo and destination tag
// limits, the account component address derivation, the identifier prefixes,
// the native Tari resource and unit, and the address codec.
func TestUpstreamDrift(t *testing.T) {
	src := drift.Source(t)
	drift.CheckPackage(t, src, ".", upstreamDeps...)

	up := drift.NewUpstream(src)
	for _, c := range upstreamChecks(t) {
		t.Run(c.name, func(t *testing.T) {
			want := c.upstream(t, up, src)
			if len(want) == 0 {
				t.Fatalf("found nothing upstream; the definition moved or changed shape")
			}
			for _, d := range drift.CompareSets(c.name, c.have, want) {
				t.Error(d)
			}
		})
	}
}

// TestUpstreamFingerprintsRecorded checks, without a tari-ootle checkout, that
// the recorded fingerprints cover exactly the marked types and upstreamDeps.
func TestUpstreamFingerprintsRecorded(t *testing.T) {
	drift.CheckFingerprintFile(t, ".", upstreamDeps...)
}

// Upstream files whose code decides the JSON form of this package's types.
const (
	amountRS       = "crates/template_lib_types/src/amount/amount.rs"
	amountSerdeRS  = "crates/template_lib_types/src/amount/serde.rs"
	ootleAddressRS = "crates/ootle_address/src/ootle_address.rs"
	newtypeSerdeRS = "crates/template_lib_types/src/newtype_serde_macros.rs"
	componentRS    = "crates/template_lib_types/src/substates/component.rs"
	resourceRS     = "crates/template_lib_types/src/substates/resource.rs"
	vaultRS        = "crates/template_lib_types/src/substates/vault.rs"
	maxBytesRS     = "crates/template_lib_types/src/max_bytes.rs"
	maxStringRS    = "crates/template_lib_types/src/max_string.rs"
	serdeHelpersRS = "crates/template_lib_types/src/serde_helpers.rs"
	hexRS          = "crates/template_lib_types/src/hex.rs"
	ristrettoRS    = "crates/template_lib_types/src/crypto/ristretto.rs"
	hash32RS       = "crates/template_lib_types/src/hash.rs"
)

// upstreamDeps is the upstream code outside the marked definitions that
// decides the JSON form of this package's types (see drift.Dep): the
// hand-written serde of Amount, OotleAddress and the identifiers, and what it
// calls; the serde of the Memo payloads; the key and hash types inside
// SpendAuthorization.
var upstreamDeps = []drift.Dep{
	// Amount: a decimal string (Display), read from a string or a number.
	{Ref: drift.Ref{Path: amountSerdeRS, Name: "impl:Serialize:Amount"}, Covers: []string{"Amount"}},
	{Ref: drift.Ref{Path: amountSerdeRS, Name: "impl:Deserialize:Amount"}, Covers: []string{"Amount"}},
	{Ref: drift.Ref{Path: amountRS, Name: "impl:Display:Amount"}},
	{Ref: drift.Ref{Path: amountRS, Name: "impl:FromStr:Amount"}},
	// OotleAddress: its bech32m string (decode_bech32 is compared rule by
	// rule in upstreamChecks).
	{Ref: drift.Ref{Path: ootleAddressRS, Name: "mod:serde_impl"}, Covers: []string{"OotleAddress"}},
	{Ref: drift.Ref{Path: ootleAddressRS, Name: "fn:to_bech32_string"}},
	// ComponentAddress, ResourceAddress, VaultId: newtype_struct_serde_impl!
	// writes Display's "<prefix>_<hex>" and reads it with FromStr.
	{Ref: drift.Ref{Path: newtypeSerdeRS, Name: "macro:newtype_struct_serde_impl"}},
	{Ref: drift.Ref{Path: componentRS, Name: "call:newtype_struct_serde_impl:ComponentAddress"}, Covers: []string{"ComponentAddress"}},
	{Ref: drift.Ref{Path: componentRS, Name: "impl:Display:ComponentAddress"}},
	{Ref: drift.Ref{Path: componentRS, Name: "impl:FromStr:ComponentAddress"}},
	{Ref: drift.Ref{Path: resourceRS, Name: "call:newtype_struct_serde_impl:ResourceAddress"}, Covers: []string{"ResourceAddress"}},
	{Ref: drift.Ref{Path: resourceRS, Name: "impl:Display:ResourceAddress"}},
	{Ref: drift.Ref{Path: resourceRS, Name: "impl:FromStr:ResourceAddress"}},
	{Ref: drift.Ref{Path: vaultRS, Name: "call:newtype_struct_serde_impl:VaultId"}, Covers: []string{"VaultId"}},
	{Ref: drift.Ref{Path: vaultRS, Name: "impl:Display:VaultId"}},
	{Ref: drift.Ref{Path: vaultRS, Name: "impl:FromStr:VaultId"}},
	// Memo payloads: MaxBytes as bounded hex, MaxString as a string.
	{Ref: drift.Ref{Path: maxBytesRS, Name: "impl:Serialize:MaxBytes"}},
	{Ref: drift.Ref{Path: maxBytesRS, Name: "impl:Deserialize:MaxBytes"}},
	{Ref: drift.Ref{Path: maxStringRS, Name: "impl:Serialize:MaxString"}},
	{Ref: drift.Ref{Path: maxStringRS, Name: "impl:Deserialize:MaxString"}},
	{Ref: drift.Ref{Path: serdeHelpersRS, Name: "mod:dynamic_hex"}},
	{Ref: drift.Ref{Path: hexRS, Name: "file:*"}},
	// SpendAuthorization's keys and hashes: fixed-length hex.
	{Ref: drift.Ref{Path: ristrettoRS, Name: "RistrettoPublicKeyBytes"}},
	{Ref: drift.Ref{Path: hash32RS, Name: "Hash32"}},
	{Ref: drift.Ref{Path: serdeHelpersRS, Name: "mod:fixed_hex"}, Covers: []string{"crate::serde_helpers::fixed_hex"}},
}

// upstreamCheck compares values this package hard-codes (have) with what the
// upstream source says (upstream), as sets of strings.
type upstreamCheck struct {
	name     string
	have     []string
	upstream func(t *testing.T, up *drift.Upstream, src string) []string
}

func upstreamChecks(t *testing.T) []upstreamCheck {
	const (
		networkRS   = "crates/ootle_network/src/lib.rs"
		hrpRS       = "crates/ootle_address/src/hrp.rs"
		addressRS   = "crates/ootle_address/src/ootle_address.rs"
		tagRS       = "crates/ootle_address/src/destination_tag.rs"
		memoRS      = "crates/wallet/crypto/src/memo.rs"
		spendAuthRS = "crates/template_lib_types/src/stealth/unspent_output.rs"
		hashingRS   = "crates/engine_types/src/hashing.rs"
		componentRS = "crates/engine_types/src/component.rs"
		builtinRS   = "crates/template_builtin/src/lib.rs"
		constantsRS = "crates/template_lib_types/src/constants.rs"
		prefixesRS  = "crates/template_lib_types/src/address_prefixes.rs"
		entityIDRS  = "crates/template_lib_types/src/entity_id.rs"
	)
	var networkNames, networkBytes, networkHRPs, parseNames []string
	for _, n := range Networks() {
		networkNames = append(networkNames, n.String())
		networkBytes = append(networkBytes, fmt.Sprintf("%s=0x%02x", n, n.Byte()))
		networkHRPs = append(networkHRPs, n.String()+"="+n.HRP())
	}
	for name, n := range parseNetworkNames {
		parseNames = append(parseNames, name+"="+n.String())
	}
	var memoKinds []string
	for _, name := range memoKindNames {
		memoKinds = append(memoKinds, name)
	}
	if senderAddressMaxLen != senderAddressKeysLen+1+MaxDestinationTagLen {
		t.Fatal("senderAddressMaxLen is not keys + 1 + tag, as upstream's SENDER_ADDRESS_MAX_LENGTH is")
	}
	if NativeTariResourceAddress != resourcePrefix+strings.Repeat("01", 32) {
		t.Fatal("NativeTariResourceAddress is not resource_ followed by 32 bytes of 0x01")
	}
	codecRules := []string{
		// Bech32m only (rust-bech32's 1023-character code length applies),
		// BIP-173 padding, payload read as bytes.
		".validate_and_remove_checksum::<Bech32m>()",
		"checked.validate_segwit_padding()?;",
		"let data: Vec<u8> = checked.byte_iter().collect();",
		// Account key first, then view key, then the tag.
		"RistrettoPublicKeyBytes::from_bytes(data.get(..KL)",
		"RistrettoPublicKeyBytes::from_bytes(data.get(KL..KL * 2)",
		"DestinationTag::from_bytes( data.get(KL * 2..)",
	}
	tariUnit := "1"
	for i := 0; i < TariDivisibility; i++ {
		tariUnit += "0"
	}

	return []upstreamCheck{
		{
			name: "network byte",
			have: networkBytes,
			upstream: func(t *testing.T, _ *drift.Upstream, src string) []string {
				return networkPairs(t, find(t, src, networkRS, `(?m)^\s*([A-Z]\w*) = (0x[0-9a-fA-F]{2}),\s*$`), true)
			},
		},
		{
			name: "network serde name",
			have: networkNames,
			upstream: func(t *testing.T, up *drift.Upstream, _ string) []string {
				return variantNames(t, up, networkRS, "Network")
			},
		},
		{
			name: "network display name",
			have: networkHRPsNames(networkNames),
			upstream: func(t *testing.T, _ *drift.Upstream, src string) []string {
				// as_key_str, which Display and the HRP table share.
				return networkPairs(t, find(t, src, networkRS, `(?m)^\s*([A-Z]\w*) => "(\w+)",\s*$`), false)
			},
		},
		{
			name: "network FromStr name",
			have: parseNames,
			upstream: func(t *testing.T, _ *drift.Upstream, src string) []string {
				var out []string
				for _, arm := range find(t, src, networkRS, `(?m)^\s*((?:"\w+"(?: \| )?)+) => Ok\((\w+)\),\s*$`) {
					names, variant, _ := strings.Cut(arm, "\x00")
					for _, name := range regexp.MustCompile(`"(\w+)"`).FindAllStringSubmatch(names, -1) {
						out = append(out, name[1]+"="+strings.ToLower(variant))
					}
				}
				return out
			},
		},
		{
			name: "address HRP",
			have: networkHRPs,
			upstream: func(t *testing.T, _ *drift.Upstream, src string) []string {
				return hrpPairs(t, src, hrpRS, `(?m)^\s*Network::(\w+) => (HRP_\w+),\s*$`)
			},
		},
		{
			name: "address HRP lookup",
			have: networkHRPs,
			upstream: func(t *testing.T, _ *drift.Upstream, src string) []string {
				// network_from_hrp: "*hrp == HRP_X { Some(Network::Y) }", as (Y, HRP_X).
				var swapped []string
				for _, m := range find(t, src, hrpRS, `\*hrp == (HRP_\w+) \{\s*Some\(Network::(\w+)\)`) {
					h, n, _ := strings.Cut(m, "\x00")
					swapped = append(swapped, n+"\x00"+h)
				}
				return hrpPairsFrom(t, src, hrpRS, swapped)
			},
		},
		{
			name: "address codec",
			have: codecRules,
			upstream: func(t *testing.T, _ *drift.Upstream, src string) []string {
				// The rules ParseAddress mirrors, as statements of decode_bech32.
				body := strings.Join(find(t, src, addressRS, `(?s)\n    pub fn decode_bech32\(s: &str\)(.*?)\n    \}\n`), "")
				var out []string
				for _, line := range codecRules {
					if strings.Contains(body, line) {
						out = append(out, line)
					}
				}
				return out
			},
		},
		{
			name: "bech32 crate",
			// internal/bech32m implements rust-bech32 0.11.1's rules, including
			// its 1023-character Bech32m code length.
			have: []string{"0.11.1"},
			upstream: func(t *testing.T, _ *drift.Upstream, src string) []string {
				return find(t, src, "Cargo.lock", `(?m)^name = "bech32"\nversion = "([^"]+)"`)
			},
		},
		{
			name: "destination tag",
			have: []string{
				"MAX_LEN=" + strconv.Itoa(MaxDestinationTagLen),
				"rule=contents.is_empty() || contents.len() > Self::MAX_LEN",
			},
			upstream: func(t *testing.T, _ *drift.Upstream, src string) []string {
				out := prefixAll("MAX_LEN=", find(t, src, tagRS, `pub const MAX_LEN: usize = (\d+);`))
				return append(out, prefixAll("rule=", find(t, src, tagRS, `if (contents\.is_empty\(\) \|\| contents\.len\(\) > Self::MAX_LEN) \{`))...)
			},
		},
		{
			name: "memo variant",
			have: memoKinds,
			upstream: func(t *testing.T, up *drift.Upstream, _ string) []string {
				return variantNames(t, up, memoRS, "Memo")
			},
		},
		{
			name: "memo body",
			have: []string{
				"U256=MaxBytes<" + strconv.Itoa(memoU256Len) + ">",
				"Message=MaxString<MAX_BYTES_LENGTH>",
				"Bytes=MaxBytes<MAX_BYTES_LENGTH>",
				"DestinationTagAndBytes=MaxBytes<MAX_BYTES_LENGTH>",
				"SenderAddress=MaxBytes<SENDER_ADDRESS_MAX_LENGTH>",
			},
			upstream: func(t *testing.T, up *drift.Upstream, _ string) []string {
				it, err := up.Item(drift.Ref{Path: memoRS, Name: "Memo"})
				if err != nil {
					t.Fatal(err)
				}
				var out []string
				for _, f := range it.Fields {
					body := regexp.MustCompile(`Max(?:Bytes|String)<\w+>`).FindAllString(f.Type, -1)
					out = append(out, f.JSONName+"="+strings.Join(body, ","))
				}
				return out
			},
		},
		{
			name: "memo limit",
			have: []string{
				"MAX_BYTES_LENGTH=" + strconv.Itoa(MaxMemoLen),
				"MAX_BYTES_LENGTH=MAX_BYTES_LENGTH", // Memo::MAX_BYTES_LENGTH
				"SENDER_ADDRESS_KEYS_LENGTH=" + strconv.Itoa(senderAddressKeysLen),
				"SENDER_ADDRESS_MAX_DESTINATION_TAG_LENGTH=" + strconv.Itoa(MaxDestinationTagLen),
				"SENDER_ADDRESS_MAX_LENGTH=SENDER_ADDRESS_KEYS_LENGTH + 1 + SENDER_ADDRESS_MAX_DESTINATION_TAG_LENGTH",
			},
			upstream: func(t *testing.T, _ *drift.Upstream, src string) []string {
				return joinPairs(find(t, src, memoRS, `(?m)^\s*(?:pub\s+)?const (\w+): usize = ([^;]+);`), "=")
			},
		},
		{
			name: "spend authorization variant",
			have: []string{
				SpendAuthKey.String() + "=(RistrettoPublicKeyBytes)",
				SpendAuthScript.String() + "=(Hash32)",
				SpendAuthKeyAndScript.String() + "={spend_key: RistrettoPublicKeyBytes, condition_root: Hash32}",
			},
			upstream: func(t *testing.T, up *drift.Upstream, _ string) []string {
				it, err := up.Item(drift.Ref{Path: spendAuthRS, Name: "SpendAuthorization"})
				if err != nil {
					t.Fatal(err)
				}
				var out []string
				for _, f := range it.Fields {
					// Drop the minicbor #[n(..)] attributes and spacing.
					typ := regexp.MustCompile(`#\[[^\]]*\]\s*`).ReplaceAllString(f.Type, "")
					typ = regexp.MustCompile(`\s*,\s*([}\)])`).ReplaceAllString(typ, "$1")
					typ = regexp.MustCompile(`([{(])\s*`).ReplaceAllString(typ, "$1")
					typ = regexp.MustCompile(`\s*([})])`).ReplaceAllString(typ, "$1")
					out = append(out, f.JSONName+"="+typ)
				}
				return out
			},
		},
		{
			name: "engine hash domain",
			have: []string{componentAddressHashLabel},
			upstream: func(t *testing.T, _ *drift.Upstream, src string) []string {
				domain := find(t, src, hashingRS, `hash_domain!\(TariEngineHashDomain, "([^"]*)", (\d+)\);`)
				label := find(t, src, hashingRS, `Self::ComponentAddress => "([^"]*)",`)
				if len(domain) != 1 || len(label) != 1 {
					return nil
				}
				name, version, _ := strings.Cut(domain[0], "\x00")
				// tari_crypto's hash_domain! label: "{domain}.v{version}.{label}".
				return []string{name + ".v" + version + "." + label[0]}
			},
		},
		{
			name: "engine hasher",
			have: []string{"hasher: DomainSeparatedBorshHasher<TariEngineHashDomain, Blake2b<U32>>,"},
			upstream: func(t *testing.T, up *drift.Upstream, _ string) []string {
				it, err := up.Item(drift.Ref{Path: hashingRS, Name: "TariHasher32"})
				if err != nil {
					t.Fatal(err)
				}
				return []string{it.Body}
			},
		},
		{
			name: "account component address derivation",
			have: []string{
				"template_address: &TemplateAddress, public_key: &RistrettoPublicKeyBytes, ) -> ComponentAddress { " +
					"let address = hasher32(EngineHashDomainLabel::ComponentAddress) .chain(template_address) .chain(public_key) .result(); " +
					"let key = ObjectKey::from_array(address.leading_bytes()); ComponentAddress::new(key)",
				// The account template is 32 zero bytes.
				"ACCOUNT_TEMPLATE_ADDRESS=TemplateAddress::from_array([0; 32])",
			},
			upstream: func(t *testing.T, _ *drift.Upstream, src string) []string {
				out := find(t, src, componentRS, `(?s)\npub fn derive_component_address_from_public_key\((.*?)\n\}\n`)
				return append(out, prefixAll("ACCOUNT_TEMPLATE_ADDRESS=", find(t, src, builtinRS, `(?m)^pub const ACCOUNT_TEMPLATE_ADDRESS: TemplateAddress = (.+);$`))...)
			},
		},
		{
			name: "identifier prefix",
			have: []string{
				"COMPONENT=" + strings.TrimSuffix(componentPrefix, "_"),
				"RESOURCE=" + strings.TrimSuffix(resourcePrefix, "_"),
				"VAULT=" + strings.TrimSuffix(vaultPrefix, "_"),
			},
			upstream: func(t *testing.T, _ *drift.Upstream, src string) []string {
				return joinPairs(find(t, src, prefixesRS, `(?m)^pub const (COMPONENT|RESOURCE|VAULT): &str = "([^"]*)";`), "=")
			},
		},
		{
			name: "identifier string form",
			have: []string{
				"component.rs strips " + componentPrefix, "component.rs writes COMPONENT_",
				"resource.rs strips " + resourcePrefix, "resource.rs writes RESOURCE_",
				"vault.rs strips " + vaultPrefix, "vault.rs writes VAULT_",
			},
			upstream: func(t *testing.T, _ *drift.Upstream, src string) []string {
				var out []string
				for _, file := range []string{"component.rs", "resource.rs", "vault.rs"} {
					path := "crates/template_lib_types/src/substates/" + file
					out = append(out, prefixAll(file+" strips ", find(t, src, path, `let s = s\.strip_prefix\("([^"]*)"\)\.unwrap_or\(s\);`))...)
					for _, p := range find(t, src, path, `write!\(f, "\{\}_\{\}", address_prefixes::(\w+), \*self\.0\)`) {
						out = append(out, file+" writes "+p+"_")
					}
				}
				return out
			},
		},
		{
			name: "identifier length",
			// ComponentAddress, ResourceAddress and VaultID hold an ObjectKey.
			have: []string{"EntityId=1", "ComponentKey=31", "ObjectKey=EntityId::LENGTH + ComponentKey::LENGTH"},
			upstream: func(t *testing.T, _ *drift.Upstream, src string) []string {
				return joinPairs(find(t, src, entityIDRS, `(?s)\nimpl (EntityId|ComponentKey|ObjectKey) \{.*?pub const LENGTH: usize = ([^;]+);`), "=")
			},
		},
		{
			name: "native Tari",
			have: []string{
				"STEALTH_TARI_RESOURCE_ADDRESS=ResourceAddress::new(ObjectKey::from_array([1u8; ObjectKey::LENGTH]))",
				"TARI_TOKEN=STEALTH_TARI_RESOURCE_ADDRESS",
				"TARI=" + tariUnit,
			},
			upstream: func(t *testing.T, _ *drift.Upstream, src string) []string {
				out := joinPairs(find(t, src, constantsRS, `(?ms)^pub const (STEALTH_TARI_RESOURCE_ADDRESS|TARI_TOKEN): ResourceAddress =\s*(.*?);$`), "=")
				for _, v := range find(t, src, constantsRS, `(?m)^pub const TARI: u64 = ([0-9_]+);`) {
					out = append(out, "TARI="+strings.ReplaceAll(v, "_", ""))
				}
				return out
			},
		},
	}
}

// find returns every match of pattern in an upstream file, with line comments
// removed first. Each result is the match's capture groups, whitespace
// collapsed, joined with "\x00".
func find(t *testing.T, src, path, pattern string) []string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(src, filepath.FromSlash(path)))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(b), "\n")
	kept := lines[:0]
	for _, line := range lines {
		if !strings.HasPrefix(strings.TrimSpace(line), "//") {
			kept = append(kept, line)
		}
	}
	var out []string
	for _, m := range regexp.MustCompile(pattern).FindAllStringSubmatch(strings.Join(kept, "\n"), -1) {
		groups := make([]string, 0, len(m)-1)
		for _, g := range m[1:] {
			groups = append(groups, strings.Join(strings.Fields(g), " "))
		}
		out = append(out, strings.Join(groups, "\x00"))
	}
	return out
}

// joinPairs joins each two-group result of find with sep.
func joinPairs(found []string, sep string) []string {
	out := make([]string, len(found))
	for i, f := range found {
		out[i] = strings.ReplaceAll(f, "\x00", sep)
	}
	return out
}

func prefixAll(prefix string, found []string) []string {
	out := make([]string, len(found))
	for i, f := range found {
		out[i] = prefix + f
	}
	return out
}

// networkPairs turns (Rust variant, value) results into "<serde name>=<value>",
// the serde name being the variant lower-cased (rename_all = "lowercase").
// With lowerValue the value is lower-cased too (hex digits).
func networkPairs(t *testing.T, found []string, lowerValue bool) []string {
	t.Helper()
	out := make([]string, 0, len(found))
	for _, f := range found {
		variant, value, _ := strings.Cut(f, "\x00")
		if lowerValue {
			value = strings.ToLower(value)
		}
		out = append(out, strings.ToLower(variant)+"="+value)
	}
	return out
}

// networkHRPsNames gives the expected as_key_str pairs: each name maps to
// itself.
func networkHRPsNames(names []string) []string {
	out := make([]string, len(names))
	for i, n := range names {
		out[i] = n + "=" + n
	}
	return out
}

// hrpPairs reads hrp.rs's HRP constants and the (network, constant) pairs
// matched by pattern, as "<serde name>=<hrp>".
func hrpPairs(t *testing.T, src, path, pattern string) []string {
	t.Helper()
	return hrpPairsFrom(t, src, path, find(t, src, path, pattern))
}

func hrpPairsFrom(t *testing.T, src, path string, pairs []string) []string {
	t.Helper()
	consts := map[string]string{}
	for _, c := range find(t, src, path, `const (HRP_\w+): Hrp = Hrp::parse_unchecked\("([^"]*)"\);`) {
		name, hrp, _ := strings.Cut(c, "\x00")
		consts[name] = hrp
	}
	out := make([]string, 0, len(pairs))
	for _, p := range pairs {
		variant, constName, _ := strings.Cut(p, "\x00")
		hrp, ok := consts[constName]
		if !ok {
			hrp = "<undefined " + constName + ">"
		}
		out = append(out, strings.ToLower(variant)+"="+hrp)
	}
	return out
}

// variantNames returns the serde names of an upstream enum's variants.
func variantNames(t *testing.T, up *drift.Upstream, path, name string) []string {
	t.Helper()
	it, err := up.Item(drift.Ref{Path: path, Name: name})
	if err != nil {
		t.Fatal(err)
	}
	if it.Kind != "enum" {
		t.Fatalf("%s#%s is a %s, not an enum", path, name, it.Kind)
	}
	var out []string
	for _, f := range it.Fields {
		out = append(out, f.JSONName)
	}
	return out
}
