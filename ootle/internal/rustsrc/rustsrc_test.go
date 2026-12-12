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
	if fp(a) == fp(c) {
		t.Error("a field type change kept the fingerprint")
	}
	if fp(a) == fp(d) {
		t.Error("an attribute change kept the fingerprint")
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

// TestUpstreamSources parses the real upstream client type files when a
// tari-ootle checkout is available (OOTLE_UPSTREAM_SRC), checking a few
// definitions whose shape is known.
func TestUpstreamSources(t *testing.T) {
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
