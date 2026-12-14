package indexer

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestHexValues(t *testing.T) {
	upper := strings.ToUpper(hexTx)
	type parser func(string) (string, error)
	parsers := map[string]parser{
		"Hash32": func(s string) (string, error) { v, err := ParseHash32(s); return v.String(), err },
		"TransactionID": func(s string) (string, error) {
			v, err := ParseTransactionID(s)
			return v.String(), err
		},
		"PublicKey": func(s string) (string, error) { v, err := ParsePublicKey(s); return v.String(), err },
		"UTXOID":    func(s string) (string, error) { v, err := ParseUTXOID(s); return v.String(), err },
		"ReceiptAddress": func(s string) (string, error) {
			v, err := ParseReceiptAddress(s)
			return v.Hex(), err
		},
	}
	for name, parse := range parsers {
		for _, tc := range []struct {
			in string
			ok bool
		}{
			{hexTx, true},
			{upper, true},
			{"", false},
			{hexTx[:63], false},
			{hexTx + "0", false},
			{hexTx[:62], false},
			{"0x" + hexTx[:62], false},
			{hexTx[:63] + "g", false},
			{" " + hexTx[:63], false},
		} {
			got, err := parse(tc.in)
			if (err == nil) != tc.ok {
				t.Errorf("%s(%q): err = %v", name, tc.in, err)
				continue
			}
			if tc.ok && got != hexTx {
				t.Errorf("%s(%q) = %s, want lower case", name, tc.in, got)
			}
			if err != nil && (!strings.HasPrefix(err.Error(), "indexer: ") || strings.Contains(err.Error(), tc.in) && tc.in != "") {
				t.Errorf("%s(%q): error text %q", name, tc.in, err)
			}
		}
	}
	// JSON: strings only.
	for _, in := range []string{`null`, `1`, `["` + hexTx + `"]`, `"` + hexTx[:10] + `"`} {
		var h Hash32
		if err := json.Unmarshal([]byte(in), &h); err == nil {
			t.Errorf("Hash32 decoded %s", in)
		}
		var id TransactionID
		if err := json.Unmarshal([]byte(in), &id); err == nil {
			t.Errorf("TransactionID decoded %s", in)
		}
	}
}

func TestReceiptAddress(t *testing.T) {
	a, err := ParseReceiptAddress("txreceipt_" + hexReceipt)
	if err != nil || a.Hex() != hexReceipt || a.String() != "txreceipt_"+hexReceipt {
		t.Fatalf("%v %v", a, err)
	}
	b, _ := json.Marshal(a)
	if string(b) != `"`+hexReceipt+`"` {
		t.Errorf("JSON %s: upstream writes bare hex", b)
	}
	var back ReceiptAddress
	if err := json.Unmarshal(b, &back); err != nil || back != a {
		t.Errorf("round trip: %v", err)
	}
	if _, err := ParseReceiptAddress("component_" + hexReceipt); err == nil {
		t.Error("wrong prefix accepted")
	}
}

func TestSubstateID(t *testing.T) {
	nft := "nft_" + hexResource + "_"
	upper := strings.ToUpper(hexResource)
	str64 := strings.Repeat("é", 32) // 64 bytes, 32 runes
	for _, tc := range []struct {
		in, want string
	}{
		{"component_" + hexComponent, "component_" + hexComponent},
		{"component_" + strings.ToUpper(hexComponent), "component_" + hexComponent},
		{"resource_" + hexResource, ""},
		{"vault_" + hexResource, ""},
		{"tombstone_" + hexResource, ""},
		{"txreceipt_" + hexResource, ""},
		{"template_" + hexResource, ""},
		{"vnfp_" + hexResource, ""},
		{"component_" + hexComponent[:63], "!"},
		{"component", "!"},
		{"component_", "!"},
		{"Component_" + hexComponent, "!"},
		{"account_" + hexComponent, "!"},
		{"", "!"},

		// nft: upstream NonFungibleAddress::from_str.
		{nft + "u64_7", ""},
		{nft + "u32_4294967295", ""},
		{nft + "u32_4294967296", "!"},
		{nft + "u64_18446744073709551615", ""},
		{nft + "u64_18446744073709551616", "!"},
		{nft + "u32_+7", nft + "u32_7"},
		{nft + "u32_007", nft + "u32_7"},
		{nft + "u64_0", ""},
		{nft + "u32_", "!"},
		{nft + "u32_+", "!"},
		{nft + "u32_-1", "!"},
		{nft + "u32_++1", "!"},
		{nft + "u32_1 ", "!"},
		{nft + "u32_0x1", "!"},
		{nft + "uuid_" + hexKey, ""},
		{nft + "uuid_" + strings.ToUpper(hexKey), nft + "uuid_" + hexKey},
		{nft + "uuid_" + hexKey[:62], "!"},
		{"nft_" + upper + "_str_x", nft + "str_x"},
		{nft + "str_hello", ""},
		// A string id is any UTF-8 of 1 to 64 bytes (validate_nft_id_str).
		{nft + "str_my nft", ""},
		{nft + "str_tab\there", ""},
		{nft + "str_nbsp\u00a0here", ""},
		{nft + "str_line\u2028sep", ""},
		{nft + "str_under_score_", ""},
		{nft + "str_a/b?c#d%e", ""},
		{nft + "str_\x00", ""},
		{nft + "str_❌nope❌", ""},
		{nft + "str__", ""},
		{nft + "str_" + str64, ""},
		{nft + "str_" + str64 + "x", "!"},
		{nft + "str_" + strings.Repeat("a", 64), ""},
		{nft + "str_" + strings.Repeat("a", 65), "!"},
		{nft + "str_", "!"},
		{nft + "str_\xff", "!"},
		{nft + "u16_1", "!"},
		{nft + "str", "!"},
		{"nft_" + hexResource, "!"},
		{"nft_resource_" + hexResource + "_str_x", "!"},
		{"nft_", "!"},
		{"nft_a b", "!"},

		// utxo and coutput: <resource hex>_<64 hex>.
		{"utxo_" + hexResource + "_" + hexUTXO, ""},
		{"utxo_" + upper + "_" + strings.ToUpper(hexUTXO), "utxo_" + hexResource + "_" + hexUTXO},
		{"coutput_" + hexResource + "_" + hexUTXO, ""},
		{"coutput_" + hexResource, "!"},
		{"utxo_" + hexResource, "!"},
		{"utxo_" + hexResource + "_" + hexUTXO[:63], "!"},
		{"utxo_" + hexResource + "_" + hexUTXO + "_", "!"},
		{"coutput_" + hexResource + "__" + hexUTXO, "!"},
	} {
		got, err := ParseSubstateID(tc.in)
		switch tc.want {
		case "!":
			if err == nil {
				t.Errorf("ParseSubstateID(%q) = %q", tc.in, got)
			} else if !strings.HasPrefix(err.Error(), "indexer: invalid substate id") {
				t.Errorf("ParseSubstateID(%q): error text %q", tc.in, err)
			}
			continue
		case "":
			tc.want = tc.in
		}
		if err != nil || string(got) != tc.want {
			t.Errorf("ParseSubstateID(%q) = %q, %v", tc.in, got, err)
			continue
		}
		if got.Kind() != strings.SplitN(tc.want, "_", 2)[0] {
			t.Errorf("Kind(%q) = %q", got, got.Kind())
		}
		// Canonical: parsing the result again changes nothing, and JSON
		// round-trips it (map keys included).
		if again, err := ParseSubstateID(string(got)); err != nil || again != got {
			t.Errorf("ParseSubstateID(%q) = %q, %v: not canonical", got, again, err)
		}
		b, err := json.Marshal(map[SubstateID]uint64{got: 1})
		if err != nil {
			t.Errorf("marshal %q: %v", got, err)
			continue
		}
		var back GetSubstateVersionsResponse
		if err := decodeResponse([]byte(`{"versions":`+string(b)+`}`), &back); err != nil || back.Versions[got] != 1 {
			t.Errorf("decode versions keyed by %q: %v", got, err)
		}
	}
	if _, err := json.Marshal(SubstateID("bogus")); err == nil {
		t.Error("an invalid id was marshalled")
	}
	if got := TombstoneSubstateID(mustHash(t, hexUTXO)); got != SubstateID("tombstone_"+hexUTXO) {
		t.Errorf("TombstoneSubstateID = %q", got)
	} else if _, err := ParseSubstateID(string(got)); err != nil {
		t.Errorf("TombstoneSubstateID is not a valid id: %v", err)
	}
}

func TestDateTime(t *testing.T) {
	for _, tc := range []struct {
		in   string
		ok   bool
		want time.Time
	}{
		{"2026-01-02 03:04:09.5", true, time.Date(2026, 1, 2, 3, 4, 9, 5e8, time.UTC)},
		{"2026-01-02 03:04:09.0", true, time.Date(2026, 1, 2, 3, 4, 9, 0, time.UTC)},
		{"2026-01-02 03:04:09.123456789", true, time.Date(2026, 1, 2, 3, 4, 9, 123456789, time.UTC)},
		{"2026-01-02 03:04:09.000001", true, time.Date(2026, 1, 2, 3, 4, 9, 1000, time.UTC)},
		{"2024-02-29 23:59:59.9", true, time.Date(2024, 2, 29, 23, 59, 59, 9e8, time.UTC)},
		{"-0044-03-15 12:00:00.0", true, time.Date(-44, 3, 15, 12, 0, 0, 0, time.UTC)},
		{"2026-01-02 03:04:09", false, time.Time{}},
		{"2026-01-02 03:04:09.", false, time.Time{}},
		{"2026-01-02 03:04:09.1234567890", false, time.Time{}},
		{"2026-01-02T03:04:09.5", false, time.Time{}},
		{"2026-01-02 03:04:09.5Z", false, time.Time{}},
		{"2026-01-02 03:04:09.5 +00:00", false, time.Time{}},
		{"2026-13-02 03:04:09.5", false, time.Time{}},
		{"2025-02-29 03:04:09.5", false, time.Time{}},
		{"2026-01-02 24:00:00.0", false, time.Time{}},
		{"2026-01-02 03:60:09.5", false, time.Time{}},
		{"2026-01-02 03:04:60.0", false, time.Time{}},
		{"+2026-01-02 03:04:09.5", false, time.Time{}},
		{"26-01-02 03:04:09.5", false, time.Time{}},
		{"2026-1-02 03:04:09.5", false, time.Time{}},
		{"2026-01-02 03:04:+9.5", false, time.Time{}},
		{"", false, time.Time{}},
	} {
		var d DateTime
		err := json.Unmarshal([]byte(`"`+tc.in+`"`), &d)
		if (err == nil) != tc.ok {
			t.Errorf("%q: err = %v", tc.in, err)
			continue
		}
		if !tc.ok {
			continue
		}
		if !d.Time().Equal(tc.want) {
			t.Errorf("%q = %v, want %v", tc.in, d.Time(), tc.want)
		}
		if d.String() != tc.in {
			t.Errorf("%q re-encoded as %q", tc.in, d.String())
		}
	}
	var d DateTime
	if err := json.Unmarshal([]byte(`null`), &d); err == nil {
		t.Error("null decoded")
	}
}

func TestDuration(t *testing.T) {
	for _, tc := range []struct {
		in   string
		ok   bool
		want Duration
	}{
		{`{"secs":1,"nanos":5}`, true, Duration{1, 5}},
		{`{"secs":1,"nanos":1500000000}`, true, Duration{2, 5e8}},
		{`{"secs":18446744073709551615,"nanos":999999999}`, true, Duration{1<<64 - 1, 999999999}},
		{`{"secs":18446744073709551615,"nanos":1000000000}`, false, Duration{}},
		{`{"secs":1}`, false, Duration{}},
		{`{"nanos":1}`, false, Duration{}},
		{`{"secs":-1,"nanos":0}`, false, Duration{}},
		{`{"secs":1,"nanos":4294967296}`, false, Duration{}},
		{`1.5`, false, Duration{}},
		{`null`, false, Duration{}},
	} {
		var d Duration
		err := json.Unmarshal([]byte(tc.in), &d)
		if (err == nil) != tc.ok || d != tc.want {
			t.Errorf("%s = %+v, %v", tc.in, d, err)
		}
	}
	if got := (Duration{1<<64 - 1, 999999999}).Std(); got != time.Duration(1<<63-1) {
		t.Errorf("Std does not saturate: %v", got)
	}
	if got := (Duration{3, 250}).Std(); got != 3*time.Second+250 {
		t.Errorf("Std = %v", got)
	}
}

func TestShardGroupAndPreshards(t *testing.T) {
	for _, tc := range []struct {
		in string
		ok bool
	}{
		{`{"start":0,"end_inclusive":0}`, true},
		{`{"start":0,"end_inclusive":256}`, true},
		{`{"start":3,"end_inclusive":2}`, false},
		{`{"start":0,"end_inclusive":257}`, false},
		{`{"start":0}`, false},
		{`{"start":0,"end_inclusive":1,"End_inclusive":1}`, false},
		{`[0,1]`, false},
	} {
		var g ShardGroup
		if err := json.Unmarshal([]byte(tc.in), &g); (err == nil) != tc.ok {
			t.Errorf("%s: %v", tc.in, err)
		}
	}
	g := ShardGroup{4, 7}
	if !g.Contains(4) || !g.Contains(7) || g.Contains(8) || g.String() != "4-7" {
		t.Errorf("ShardGroup helpers: %v", g)
	}
	for _, tc := range []struct {
		in     string
		shards uint32
	}{
		{`"P1"`, 1}, {`"P2"`, 2}, {`"P64"`, 64}, {`"P256"`, 256},
		{`"P3"`, 0}, {`"p256"`, 0}, {`"P512"`, 0}, {`256`, 0}, {`null`, 0}, {`"P"`, 0},
	} {
		var n NumPreshards
		err := json.Unmarshal([]byte(tc.in), &n)
		if (err == nil) != (tc.shards != 0) || n.Shards() != tc.shards {
			t.Errorf("%s: %q (%d), %v", tc.in, n, n.Shards(), err)
		}
	}
}

func TestEnumStrings(t *testing.T) {
	for _, tc := range []struct {
		in string
		ok bool
	}{
		{`"Commit"`, true}, {`"FeeIntentCommit"`, true}, {`"commit"`, false}, {`"Reject"`, false}, {`""`, false}, {`null`, false},
	} {
		var o FinalizeOutcome
		if err := json.Unmarshal([]byte(tc.in), &o); (err == nil) != tc.ok {
			t.Errorf("FinalizeOutcome %s: %v", tc.in, err)
		}
	}
	for _, tc := range []struct {
		in string
		ok bool
	}{
		{"ab", true}, {"AB", true}, {strings.Repeat("ab", 128), true},
		{"", false}, {"a", false}, {strings.Repeat("ab", 129), false}, {"zz", false},
	} {
		var h MetadataHash
		err := json.Unmarshal([]byte(`"`+tc.in+`"`), &h)
		if (err == nil) != tc.ok {
			t.Errorf("MetadataHash %q: %v", tc.in, err)
		}
		if tc.ok && h.String() != strings.ToLower(tc.in) {
			t.Errorf("MetadataHash %q = %s", tc.in, h)
		}
	}
}

func TestSanitize(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"  plain  ", "plain"},
		{"a\x1b[0mb\r\nc\td", "a[0mbcd"},
		{"bad \xff utf8", "bad  utf8"},
		{strings.Repeat("é", 10), strings.Repeat("é", 10)},
	} {
		if got := sanitize(tc.in, 100); got != tc.want {
			t.Errorf("sanitize(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	got := sanitize(strings.Repeat("é", 10), 7)
	if !strings.HasSuffix(got, "...") || strings.ContainsRune(got, '�') || len(got) > 7+3 {
		t.Errorf("truncation %q", got)
	}
}
