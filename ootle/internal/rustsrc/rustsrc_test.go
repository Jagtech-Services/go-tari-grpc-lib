package rustsrc

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const sample = `
//! Module docs mentioning struct NotAType { x: u8 }.
use serde::{Deserialize, Serialize};

/// A request. The word struct Fake { a: u8 } in a doc comment is ignored.
#[derive(Debug, Clone, Deserialize, Serialize)]
#[cfg_attr(feature = "ts", derive(ts_rs::TS), ts(export, export_to = "wallet-types/"))]
#[serde(deny_unknown_fields)]
pub struct StealthTransfer {
    pub destination_address: OotleAddress,
    #[cfg_attr(feature = "ts", ts(type = "number | bigint | string"))]
    #[serde(deserialize_with = "ootle_serde::str_number::deserialize")]
    pub blinded_output_amount: u64,
    /* block comment with a , comma */ pub revealed_output_amount: Amount,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub output_memo: Option<Memo>,
    #[serde(rename = "pay")]
    pub pay_to: PayTo,
    pub map: HashMap<String, Vec<(u8, u16)>>,
    pub callback: Box<dyn Fn(u8, u8) -> Result<(), String>>,
    pub r#type: String,
    #[serde(skip)]
    pub cache: Option<u8>,
    #[serde(flatten)]
    pub extra: Extra,
}

#[derive(Serialize)]
#[cfg_attr(feature = "serde", serde(rename_all = "lowercase"))]
pub enum Network {
    MainNet = 0x00,
    StageNet = 0x01,
    #[serde(rename = "esme")]
    Esmeralda = 0x26,
}

#[serde(tag = "type", content = "data", rename_all = "snake_case")]
pub(crate) enum Event<'a, T: Trait<X>>
where
    T: Fn(u8) -> u8,
{
    /// Doc with a quote ' and "string".
    TransferSent { amount: Amount, note: &'a str },
    Burnt(u64, [u8; 32]),
    Unknown,
}

pub struct Wrapper(pub [u8; 32], #[serde(with = "hex")] Vec<u8>);

pub struct Marker;

fn f() {
    let s = "struct InString { a: u8 }";
    let c = '{';
    let q = '\'';
    let r = r#"enum InRaw { A }"#;
}

mod tests {
    struct StealthTransfer { only_in_tests: u8 }
}
`

func parseSample(t *testing.T) *File {
	t.Helper()
	f, err := Parse(sample)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func one(t *testing.T, f *File, name string) *Item {
	t.Helper()
	items := f.Lookup(name)
	if len(items) == 0 {
		t.Fatalf("%s not found; have %v", name, f.Names())
	}
	return items[0]
}

func TestParseFindsOnlyRealItems(t *testing.T) {
	f := parseSample(t)
	want := []string{"Event", "Marker", "Network", "StealthTransfer", "Wrapper"}
	if got := f.Names(); !reflect.DeepEqual(got, want) {
		t.Fatalf("Names() = %v, want %v", got, want)
	}
	if n := len(f.Lookup("StealthTransfer")); n != 2 {
		t.Fatalf("StealthTransfer found %d times, want 2 (the test module redefines it)", n)
	}
}

func TestStructFields(t *testing.T) {
	it := one(t, parseSample(t), "StealthTransfer")
	if it.Kind != "struct" || it.Shape != "named" {
		t.Fatalf("kind/shape = %s/%s", it.Kind, it.Shape)
	}
	if !it.Serde.DenyUnknownFields {
		t.Error("deny_unknown_fields not seen")
	}
	if len(it.Attrs) != 3 {
		t.Errorf("Attrs = %q, want 3", it.Attrs)
	}
	wantJSON := []string{"destination_address", "blinded_output_amount", "revealed_output_amount", "output_memo", "pay", "map", "callback", "type"}
	if got := it.JSONNames(); !reflect.DeepEqual(got, wantJSON) {
		t.Fatalf("JSONNames() = %v\nwant %v", got, wantJSON)
	}
	byName := map[string]Field{}
	for _, f := range it.Fields {
		byName[f.Name] = f
	}
	if got := byName["map"].Type; got != "HashMap<String, Vec<(u8, u16)>>" {
		t.Errorf("map type = %q", got)
	}
	if got := byName["callback"].Type; got != "Box<dyn Fn(u8, u8) -> Result<(), String>>" {
		t.Errorf("callback type = %q", got)
	}
	memo := byName["output_memo"].Serde
	if !memo.Default || memo.SkipSerializingIf != "Option::is_none" {
		t.Errorf("output_memo serde = %+v", memo)
	}
	if got := byName["blinded_output_amount"].Serde.DeserializeWith; got != "ootle_serde::str_number::deserialize" {
		t.Errorf("deserialize_with = %q", got)
	}
	if !byName["cache"].Serde.Skip || !byName["extra"].Serde.Flatten {
		t.Error("skip/flatten not seen")
	}
}

func TestEnumVariants(t *testing.T) {
	f := parseSample(t)
	n := one(t, f, "Network")
	if n.Serde.RenameAll != "lowercase" {
		t.Errorf("rename_all inside cfg_attr = %q", n.Serde.RenameAll)
	}
	if got, want := n.JSONNames(), []string{"mainnet", "stagenet", "esme"}; !reflect.DeepEqual(got, want) {
		t.Errorf("Network JSONNames = %v, want %v", got, want)
	}

	e := one(t, f, "Event")
	if e.Generics != "<'a, T: Trait<X>>" {
		t.Errorf("Generics = %q", e.Generics)
	}
	if e.Serde.Tag != "type" || e.Serde.Content != "data" || e.Serde.RenameAll != "snake_case" {
		t.Errorf("container serde = %+v", e.Serde)
	}
	if got, want := e.JSONNames(), []string{"transfer_sent", "burnt", "unknown"}; !reflect.DeepEqual(got, want) {
		t.Errorf("Event JSONNames = %v, want %v", got, want)
	}
	if got := e.Fields[0].Type; got != "{ amount: Amount, note: &'a str }" {
		t.Errorf("TransferSent payload = %q", got)
	}
	if got := e.Fields[1].Type; got != "(u64, [u8; 32])" {
		t.Errorf("Burnt payload = %q", got)
	}
}

func TestTupleAndUnitStructs(t *testing.T) {
	f := parseSample(t)
	w := one(t, f, "Wrapper")
	if w.Shape != "tuple" || len(w.Fields) != 2 || w.Fields[0].Type != "[u8; 32]" || w.Fields[1].Serde.With != "hex" {
		t.Errorf("Wrapper = %+v", w)
	}
	if m := one(t, f, "Marker"); m.Shape != "unit" {
		t.Errorf("Marker shape = %q", m.Shape)
	}
}

func TestFingerprintIgnoresCommentsAndFormatting(t *testing.T) {
	a := `#[serde(default)] pub struct A { pub x: u8, pub y: Option<u8> }`
	b := "/// docs\n#[serde(default)]\npub struct A {\n    // note\n    pub x: u8,\n\n    pub y: Option<u8>\n}"
	c := `#[serde(default)] pub struct A { pub x: u16, pub y: Option<u8> }`
	d := `pub struct A { pub x: u8, pub y: Option<u8> }`
	fp := func(src string) string {
		f, err := Parse(src)
		if err != nil {
			t.Fatal(err)
		}
		return one(t, f, "A").Fingerprint()
	}
	if fp(a) != fp(b) {
		t.Error("comments or formatting changed the fingerprint")
	}
	// R2-DRIFT-8: rustfmt's re-wrapping, with the trailing commas it adds,
	// does not change it either.
	wrapped := "#[cfg_attr(\n    feature = \"ts\",\n    derive(ts_rs::TS),\n    ts(export, export_to = \"x/\"),\n)]\n#[serde(default)]\npub struct A {\n    pub x: u8,\n    pub y: Option<u8>,\n}"
	oneLine := `#[cfg_attr(feature = "ts", derive(ts_rs::TS), ts(export, export_to = "x/"))] #[serde(default)] pub struct A { pub x: u8, pub y: Option<u8> }`
	if fp(wrapped) != fp(oneLine) {
		t.Error("re-wrapping changed the fingerprint")
	}
	tuple := func(body string) string { return "#[derive(Serialize)]\npub struct A(" + body + ");" }
	if fp(tuple("\n    pub u8,\n    pub u16,\n")) != fp(tuple("pub u8, pub u16")) {
		t.Error("re-wrapping a tuple struct changed the fingerprint")
	}
	if fp(a) == fp(c) {
		t.Error("a field type change kept the fingerprint")
	}
	if fp(a) == fp(d) {
		t.Error("an attribute change kept the fingerprint")
	}
}

// TestNormalize (R2-DRIFT-8): rustfmt's re-indenting, re-wrapping and
// trailing commas do not change the normalised code; a change to literals,
// to tokens or to a one-element tuple does.
func TestNormalize(t *testing.T) {
	for _, tc := range []struct{ a, b string }{
		{"hex::decode(&*hex).map_err(|e| D::Error::custom(e))?", "hex::decode(&*hex)\n            .map_err(|e| D::Error::custom(e))?"},
		{"foo(a, b)", "foo(\n    a,\n    b,\n)"},
		{"vec![a, b]", "vec![\n    a,\n    b,\n]"},
		{"S { a: 1, b: 2 }", "S {\n    a: 1,\n    b: 2,\n}"},
		{"match x { A => 1, B => 2 }", "match x {\n    A => 1,\n    B => 2,\n}"},
		{"f(HashMap<K, V>, x)", "f(\n    HashMap<K, V>,\n    x,\n)"},
		{"pub fn f<'a>(x: &'a T) -> Vec<Vec<u8>> {}", "pub fn f<'a>(\n    x: &'a T,\n) -> Vec<Vec<u8>> {}"},
		{"a && b", "a &&\n    b"},
		{"Ok(Some(x))", "Ok(Some(\n    x,\n))"},
		{"m!(x)", "m!(\n    x,\n)"},
		{"pub struct A(pub u8);", "pub struct A(\n    pub u8,\n);"},
	} {
		if Normalize(tc.a) != Normalize(tc.b) {
			t.Errorf("%q and %q normalise differently: %q, %q", tc.a, tc.b, Normalize(tc.a), Normalize(tc.b))
		}
	}
	for _, tc := range []struct{ a, b string }{
		{`write!(f, "{} {}", a, b)`, `write!(f, "{}{}", a, b)`},
		{`s.serialize_str("a b")`, `s.serialize_str("a  b")`},
		{"type P = (u8,);", "type P = (u8);"},
		{"return (x,);", "return (x);"},
		{"x => (y,),", "x => (y),"},
		{"-> (u8,) {}", "-> (u8) {}"},
		{"a > (b,)", "a > (b)"},
		{"let (a,) = t;", "let (a) = t;"},
		{"(HashMap<K, V>,)", "(HashMap<K, V>)"},
		{"(<T as X<A, B>>::Y,)", "(<T as X<A, B>>::Y)"},
		{"(HashMap<Box<dyn Fn() -> <T as X>::Y>, V>,)", "(HashMap<Box<dyn Fn() -> <T as X>::Y>, V>)"},
		{"(a < b, c,)", "(a < b, c)"},
		{"a & &b", "a && b"},
		{"x as u8", "xas u8"},
		{"foo r\"x\"", "foo r \"x\""},
		{"Vec<u8>", "Vec<u16>"},
	} {
		if Normalize(tc.a) == Normalize(tc.b) {
			t.Errorf("%q and %q both normalise to %q", tc.a, tc.b, Normalize(tc.a))
		}
	}
}

func TestRenameRules(t *testing.T) {
	fields := map[string]string{
		"":                     "account_address",
		"lowercase":            "account_address",
		"snake_case":           "account_address",
		"UPPERCASE":            "ACCOUNT_ADDRESS",
		"SCREAMING_SNAKE_CASE": "ACCOUNT_ADDRESS",
		"camelCase":            "accountAddress",
		"PascalCase":           "AccountAddress",
		"kebab-case":           "account-address",
		"SCREAMING-KEBAB-CASE": "ACCOUNT-ADDRESS",
	}
	for rule, want := range fields {
		if got := fieldJSONName("account_address", "", rule); got != want {
			t.Errorf("field rule %q: got %q, want %q", rule, got, want)
		}
	}
	variants := map[string]string{
		"":                     "LockedForSpend",
		"lowercase":            "lockedforspend",
		"UPPERCASE":            "LOCKEDFORSPEND",
		"PascalCase":           "LockedForSpend",
		"camelCase":            "lockedForSpend",
		"snake_case":           "locked_for_spend",
		"SCREAMING_SNAKE_CASE": "LOCKED_FOR_SPEND",
		"kebab-case":           "locked-for-spend",
		"SCREAMING-KEBAB-CASE": "LOCKED-FOR-SPEND",
	}
	for rule, want := range variants {
		if got := variantJSONName("LockedForSpend", "", rule); got != want {
			t.Errorf("variant rule %q: got %q, want %q", rule, got, want)
		}
	}
}

func TestParseErrors(t *testing.T) {
	for _, src := range []string{
		`/* unterminated`,
		`const S: &str = "unterminated;`,
		`const R: &str = r#"unterminated"`,
	} {
		if _, err := Parse(src); err == nil {
			t.Errorf("Parse(%q) succeeded", src)
		}
	}
}

func TestUnreadableItemsAreSkipped(t *testing.T) {
	f, err := Parse("pub struct A { x }\nbitflags! { pub struct Flags: u8 { const A = 1; } }\npub struct B { pub y: u8 }\npub struct C { z: u8 ")
	if err != nil {
		t.Fatal(err)
	}
	if got := f.Names(); !reflect.DeepEqual(got, []string{"B"}) {
		t.Errorf("Names() = %v, want [B]", got)
	}
	if len(f.Skipped) != 3 {
		t.Errorf("Skipped = %q, want 3 entries", f.Skipped)
	}
}

// TestUpstreamDriftSources parses the real upstream client type files when a
// tari-ootle checkout is available (OOTLE_UPSTREAM_SRC, set by
// scripts/check-ootle-drift.sh, which runs the TestUpstreamDrift tests),
// checking a few definitions whose shape is known.
func TestUpstreamDriftSources(t *testing.T) {
	root := os.Getenv("OOTLE_UPSTREAM_SRC")
	if root == "" {
		t.Skip("OOTLE_UPSTREAM_SRC is not set")
	}
	read := func(rel string) *File {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			t.Fatal(err)
		}
		f, err := Parse(string(b))
		if err != nil {
			t.Fatalf("%s: %v", rel, err)
		}
		if len(f.Skipped) > 0 {
			t.Errorf("%s: skipped %q", rel, f.Skipped)
		}
		return f
	}
	types := read("clients/wallet_daemon_client/src/types.rs")
	utxo := one(t, types, "UtxoInfo")
	if got := strings.Join(utxo.JSONNames(), ","); got != "address,value,status,memo,sender_address,auth,is_burnt,is_frozen,is_on_chain" {
		t.Errorf("UtxoInfo fields = %s", got)
	}
	if !one(t, types, "StealthTransfer").Serde.DenyUnknownFields {
		t.Error("StealthTransfer is not deny_unknown_fields")
	}
	network := one(t, read("crates/ootle_network/src/lib.rs"), "Network")
	if got := strings.Join(network.JSONNames(), ","); got != "mainnet,stagenet,nextnet,localnet,igor,esmeralda" && got != "mainnet,stagenet,nextnet,igor,esmeralda,localnet" {
		t.Errorf("Network variants = %s", got)
	}
	for _, rel := range []string{
		"clients/tari_indexer_client/src/types.rs",
		"clients/validator_node_client/src/types.rs",
		"crates/wallet/crypto/src/memo.rs",
	} {
		if f := read(rel); len(f.Items) == 0 {
			t.Errorf("%s: no items", rel)
		}
	}
}

const selectSample = `
#![allow(dead_code)]
use serde::{Deserialize, Serialize};

/// The pair a client sends.
pub type ShardStateVersion = (Shard, StateVersion);
pub(crate) type Map<K> where K: Ord = BTreeMap<K, Vec<[u8; 32]>>;

pub trait Codec {
    type Item;
    type Error: Display;
}

#[derive(Debug)]
pub struct Amount(u128);

impl FromStr for Amount {
    type Err = ParseIntError;
    fn from_str(s: &str) -> Result<Self, Self::Err> { Ok(Self(u128::from_str(s)?)) }
}

impl fmt::Display for Amount {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result { write!(f, "{}", self.0) }
}

#[cfg(feature = "serde")]
impl<'de, const N: usize> serde::Deserialize<'de> for Amount {
    fn deserialize<D>(d: D) -> Result<Self, D::Error> where D: serde::Deserializer<'de> {
        struct Visitor;
        impl<'de> serde::de::Visitor<'de> for Visitor { type Value = Amount; }
        d.deserialize_any(Visitor)
    }
}

#[cfg(feature = "serde")]
mod serde_impl {
    use super::*;
    impl Serialize for Amount {
        fn serialize<S: Serializer>(&self, s: S) -> Result<S::Ok, S::Error> { s.serialize_str(&self.to_string()) }
    }
}

pub mod fixed_hex {
    pub fn serialize<S: Serializer, T: AsRef<[u8]>>(v: &T, s: S) -> Result<S::Ok, S::Error> {
        let pad: [u8; 2] = [b'{', b'}'];
        s.serialize_str(&bytes_to_hex(v.as_ref()))
    }
    pub fn deserialize(x: [u8; 4]) -> u8 { x[0] }
}

#[macro_export]
macro_rules! newtype_struct_serde_impl {
    ($ty:ident, $inner:ty) => { impl serde::Serialize for $ty {} };
}

crate::newtype_struct_serde_impl!(ComponentAddress, BorTag<ObjectKey, TAG>);
newtype_struct_serde_impl!(VaultId, BorTag<ObjectKey, TAG>);

pub mod legacy {
    pub struct Amount(u64);
}

#[cfg(test)]
mod tests {
    use super::*;
    pub type ShardStateVersion = u8;
    pub struct Amount(u8);
    impl Serialize for Amount {}
    fn to_bech32_string() {}
    newtype_struct_serde_impl!(ComponentAddress, u8);
    pub mod fixed_hex {}
}

pub fn to_bech32_string(&self) -> String { encode(self) }
`

func parseSelectSample(t *testing.T) *File {
	t.Helper()
	f, err := Parse(selectSample)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// TestTypeAliases: a type alias is an item whose body is the aliased type, so
// a Go type can mirror it and its fingerprint covers what it aliases.
// Associated types are local to their impl or trait.
func TestTypeAliases(t *testing.T) {
	f := parseSelectSample(t)
	if len(f.Skipped) != 0 {
		t.Errorf("Skipped = %q", f.Skipped)
	}
	defs := f.Definitions("ShardStateVersion")
	if len(defs) != 1 {
		t.Fatalf("ShardStateVersion defined %d times outside tests, want 1", len(defs))
	}
	ssv := defs[0]
	if ssv.Kind != "type" || ssv.Shape != "alias" || ssv.Body != "(Shard, StateVersion)" {
		t.Errorf("ShardStateVersion = %+v", ssv)
	}
	if m := f.Definitions("Map"); len(m) != 1 || m[0].Body != "BTreeMap<K, Vec<[u8; 32]>>" || m[0].Generics != "<K>" {
		t.Errorf("Map = %+v", m)
	}
	for _, name := range []string{"Item", "Error"} {
		if got := f.Lookup(name); len(got) != 0 {
			t.Errorf("trait declaration %s read as an alias: %+v", name, got)
		}
	}
	for _, name := range []string{"Err", "Value"} {
		got := f.Lookup(name)
		if len(got) != 1 || !got[0].Local || len(f.Definitions(name)) != 0 {
			t.Errorf("associated type %s: Lookup %+v, want one local item", name, got)
		}
	}
	changed, err := Parse(strings.Replace(selectSample, "(Shard, StateVersion);", "(Shard, StateVersion, Epoch);", 1))
	if err != nil {
		t.Fatal(err)
	}
	if changed.Definitions("ShardStateVersion")[0].Fingerprint() == ssv.Fingerprint() {
		t.Error("changing the aliased type kept the fingerprint")
	}
}

// TestDefinitions: copies in #[cfg(test)] modules and types local to a
// function are not definitions; a second module-level copy is.
func TestDefinitions(t *testing.T) {
	f := parseSelectSample(t)
	if got := len(f.Lookup("Amount")); got != 3 {
		t.Errorf("Lookup(Amount) = %d items, want 3", got)
	}
	if got := len(f.Definitions("Amount")); got != 2 {
		t.Errorf("Definitions(Amount) = %d, want 2 (the module-level one and legacy::Amount)", got)
	}
	if v := f.Lookup("Visitor"); len(v) != 1 || !v[0].Local || len(f.Definitions("Visitor")) != 0 {
		t.Errorf("Visitor (local to a fn) = %+v", v)
	}
	for _, it := range f.Lookup("Amount") {
		if it.Body == "u8" && !it.InTest {
			t.Error("the test module's Amount is not InTest")
		}
	}
	direct, err := Parse("#[cfg(test)]\npub struct A;\npub struct A;\n")
	if err != nil {
		t.Fatal(err)
	}
	if got := len(direct.Definitions("A")); got != 1 {
		t.Errorf("a #[cfg(test)] struct counted as a definition: %d", got)
	}
}

// TestSelect: each selector form picks the code it names, with its
// attributes, outside test-only code, and an empty selection is an error.
func TestSelect(t *testing.T) {
	f := parseSelectSample(t)
	for sel, want := range map[string][]string{
		"impl:FromStr:Amount":     {"impl FromStr for Amount { type Err = ParseIntError; fn from_str"},
		"impl:Display:Amount":     {"impl fmt::Display for Amount {"},
		"impl:Deserialize:Amount": {"#[cfg(feature = \"serde\")] impl<'de, const N: usize> serde::Deserialize<'de> for Amount {"},
		"impl:Serialize:Amount":   {"impl Serialize for Amount { fn serialize"},
		"mod:serde_impl":          {"#[cfg(feature = \"serde\")] mod serde_impl { use super::*; impl Serialize for Amount"},
		"mod:fixed_hex":           {"pub mod fixed_hex { pub fn serialize"},
		"fn:to_bech32_string":     {"pub fn to_bech32_string(&self) -> String { encode(self) }"},
		// Every fn of the name: the impl's method and the module's.
		"fn:deserialize": {"fn deserialize<D>(d: D)", "pub fn deserialize(x: [u8; 4]) -> u8 { x[0] }"},
		"macro:newtype_struct_serde_impl": {
			"#[macro_export] macro_rules! newtype_struct_serde_impl { ($ty:ident, $inner:ty) => { impl serde::Serialize for $ty {} }; }",
		},
		"call:newtype_struct_serde_impl:ComponentAddress": {"crate::newtype_struct_serde_impl!(ComponentAddress, BorTag<ObjectKey, TAG>)"},
		"call:newtype_struct_serde_impl:VaultId":          {"newtype_struct_serde_impl!(VaultId, BorTag<ObjectKey, TAG>)"},
	} {
		got, err := f.Select(sel)
		if err != nil {
			t.Errorf("%s: %v", sel, err)
			continue
		}
		if len(got) != len(want) {
			t.Errorf("%s selected %d pieces, want %d: %q", sel, len(got), len(want), got)
			continue
		}
		for i := range want {
			if !strings.HasPrefix(got[i], want[i]) {
				t.Errorf("%s = %q\nwant a piece starting %q", sel, got[i], want[i])
			}
		}
	}
	// The whole file, without the test module.
	whole, err := f.Select("file:*")
	if err != nil || len(whole) != 1 || strings.Contains(whole[0], "mod tests") || !strings.Contains(whole[0], "pub mod legacy") {
		t.Errorf("file:* = %q, %v", whole, err)
	}
	for _, sel := range []string{
		"impl:Serialize:Missing", "fn:missing", "mod:tests", "call:newtype_struct_serde_impl:ResourceAddress",
		"macro:other", "impl:Amount", "impl::Amount", "file:x", "nokind", "struct:Amount",
	} {
		if got, err := f.Select(sel); err == nil {
			t.Errorf("Select(%q) = %q, want an error", sel, got)
		}
	}
	// A change to the selected code, its attributes included, changes the
	// text; a comment does not.
	sel := func(src, s string) string {
		t.Helper()
		f, err := Parse(src)
		if err != nil {
			t.Fatal(err)
		}
		got, err := f.Select(s)
		if err != nil {
			t.Fatal(err)
		}
		return strings.Join(got, "\n")
	}
	base := sel(selectSample, "mod:serde_impl")
	if sel(strings.Replace(selectSample, "use super::*;\n    impl Serialize", "use super::*; // note\n    impl Serialize", 1), "mod:serde_impl") != base {
		t.Error("a comment changed mod:serde_impl")
	}
	if sel(strings.Replace(selectSample, "#[cfg(feature = \"serde\")]\nmod serde_impl", "#[cfg(feature = \"never\")]\nmod serde_impl", 1), "mod:serde_impl") == base {
		t.Error("an attribute change kept mod:serde_impl")
	}
	if sel(strings.Replace(selectSample, "s.serialize_str(&self.to_string())", "s.serialize_str(&format!(\"{:#x}\", self.0))", 1), "impl:Serialize:Amount") == sel(selectSample, "impl:Serialize:Amount") {
		t.Error("a changed Serialize impl kept its text")
	}
}

// TestSelectBracesInHeaders (R2-DRIFT-10): a brace in an item's header (a
// const generic argument, an array length) or inside brackets in a body (a
// closure in call arguments) does not cut the selection short, so a change to
// the body after it is seen.
func TestSelectBracesInHeaders(t *testing.T) {
	const src = `
pub fn deserialize<'de, D>(d: D) -> Result<MaxBytes<{ LEN }>, D::Error> where D: Deserializer<'de> {
    let v = Vec::<u8>::deserialize(d)?;
    BODY_A
}

impl<'de> Deserialize<'de> for Blobs<{ MAX }> {
    fn deserialize<D>(d: D) -> Result<Self, D::Error> { BODY_B }
}

fn arr() -> [u8; { 2 * 16 }] {
    run(|x| { let y = x; y }, [0u8; { 4 }]);
    BODY_C
}

impl Display for Small<{ N < 3 }> {
    fn fmt(&self) { BODY_D }
}

fn after() { BODY_E }
`
	f, err := Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	for sel, want := range map[string][]string{
		"fn:deserialize":         {"pub fn deserialize<'de, D>(d: D) -> Result<MaxBytes<{ LEN }>, D::Error> where D: Deserializer<'de> { let v = Vec::<u8>::deserialize(d)?; BODY_A }", "fn deserialize<D>(d: D) -> Result<Self, D::Error> { BODY_B }"},
		"impl:Deserialize:Blobs": {"impl<'de> Deserialize<'de> for Blobs<{ MAX }> { fn deserialize<D>(d: D) -> Result<Self, D::Error> { BODY_B } }"},
		"fn:arr":                 {"fn arr() -> [u8; { 2 * 16 }] { run(|x| { let y = x; y }, [0u8; { 4 }]); BODY_C }"},
		"impl:Display:Small":     {"impl Display for Small<{ N < 3 }> { fn fmt(&self) { BODY_D } }"},
		"fn:fmt":                 {"fn fmt(&self) { BODY_D }"},
		"fn:after":               {"fn after() { BODY_E }"},
	} {
		got, err := f.Select(sel)
		if err != nil {
			t.Errorf("%s: %v", sel, err)
			continue
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s = %q\nwant %q", sel, got, want)
		}
	}
	// No block starts at a brace inside a header or brackets.
	for _, b := range f.blocks {
		if b.kind == "" && b.name == "" && strings.TrimSpace(f.clean[b.start:b.open]) != "" {
			t.Errorf("a block opened inside a header or brackets: %q", f.clean[b.start:b.close+1])
		}
	}
}

// TestTestOnlyCfg (R2-DRIFT-11): a cfg that requires test is test-only,
// wherever test sits in an all(...); one that also holds outside tests is not.
func TestTestOnlyCfg(t *testing.T) {
	for attr, want := range map[string]bool{
		`#[cfg(test)]`:                            true,
		`#[ cfg ( test ) ]`:                       true,
		`#[cfg(all(test, feature = "x"))]`:        true,
		`#[cfg(all(feature = "x", test))]`:        true,
		`#[cfg(all(unix, all(test, debug)))]`:     true,
		`#[cfg(any(test, feature = "fixtures"))]`: false,
		`#[cfg(not(test))]`:                       false,
		`#[cfg(all(not(test), feature = "x"))]`:   false,
		`#[cfg(feature = "test")]`:                false,
		`#[cfg(all(feature = "test"))]`:           false,
		`#[cfg(tests)]`:                           false,
		`#[cfg_attr(test, derive(Debug))]`:        false,
		`#[test]`:                                 false,
	} {
		if got := TestOnlyCfg(attr); got != want {
			t.Errorf("TestOnlyCfg(%s) = %v, want %v", attr, got, want)
		}
	}

	// Code under such a cfg is left out of selections and definitions.
	const src = `
pub struct Amount(u64);
pub fn helper() -> u8 { 1 }

#[cfg(all(test, feature = "x"))]
mod tests {
    pub struct Amount(u8);
    pub fn helper() -> u8 { 2 }
}

#[cfg(any(test, feature = "fixtures"))]
pub fn fixture() -> u8 { 3 }
`
	f, err := Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	if got := len(f.Definitions("Amount")); got != 1 {
		t.Errorf("Definitions(Amount) = %d, want 1", got)
	}
	if got, err := f.Select("fn:helper"); err != nil || len(got) != 1 || got[0] != "pub fn helper() -> u8 { 1 }" {
		t.Errorf("fn:helper = %q, %v", got, err)
	}
	if got, err := f.Select("mod:tests"); err == nil {
		t.Errorf("mod:tests = %q, want an error", got)
	}
	if got, err := f.Select("fn:fixture"); err != nil || len(got) != 1 {
		t.Errorf("fn:fixture (any(test, ...) is compiled outside tests) = %q, %v", got, err)
	}
	if whole, err := f.Select("file:*"); err != nil || strings.Contains(whole[0], "{ 2 }") {
		t.Errorf("file:* = %q, %v", whole, err)
	}
}

func TestSerdeArgs(t *testing.T) {
	f, err := Parse(`#[derive(Serialize)]
#[serde(try_from = "String")]
pub enum KeyId {
    Derived { #[cfg_attr(feature = "serde", serde(deserialize_with = "ootle_serde::str_number::deserialize"))] index: u64 },
    Raw(#[serde(with = "crate::serde_helpers::fixed_hex")] [u8; 32]),
}`)
	if err != nil {
		t.Fatal(err)
	}
	got := one(t, f, "KeyId").SerdeArgs()
	want := []string{`try_from = "String"`, `deserialize_with = "ootle_serde::str_number::deserialize"`, `with = "crate::serde_helpers::fixed_hex"`}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("SerdeArgs = %q, want %q", got, want)
	}
}
