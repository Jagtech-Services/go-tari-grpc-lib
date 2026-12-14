package protocheck

import (
	"bufio"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"

	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"

	tg "github.com/Jagtech-Services/go-tari-grpc-lib/v3/tari_generated"
)

const protoDir = "../../tari_protos"

// modulePath reads the module path from this repository's go.mod.
func modulePath(t *testing.T) string {
	t.Helper()
	f, err := os.Open("../../go.mod")
	if err != nil {
		t.Fatalf("open go.mod: %v", err)
	}
	defer func() { _ = f.Close() }()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if rest, ok := strings.CutPrefix(strings.TrimSpace(sc.Text()), "module "); ok {
			return strings.TrimSpace(rest)
		}
	}
	t.Fatal("go.mod has no module line")
	return ""
}

// protoSources returns the .proto file names in tari_protos.
func protoSources(t *testing.T) []string {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(protoDir, "*.proto"))
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) == 0 {
		t.Fatalf("no .proto files in %s", protoDir)
	}
	names := make([]string, 0, len(matches))
	for _, m := range matches {
		names = append(names, filepath.Base(m))
	}
	sort.Strings(names)
	return names
}

func registered(t *testing.T, name string) protoreflect.FileDescriptor {
	t.Helper()
	fd, err := protoregistry.GlobalFiles.FindFileByPath(name)
	if err != nil {
		t.Fatalf("%s is in tari_protos but not registered by tari_generated: %v", name, err)
	}
	return fd
}

// TestEveryProtoIsGenerated checks that each .proto in tari_protos has bindings
// in tari_generated, in package tari.rpc, and that tari_generated registers no
// tari.rpc file that has no source.
func TestEveryProtoIsGenerated(t *testing.T) {
	sources := protoSources(t)
	want := map[string]bool{}
	for _, name := range sources {
		want[name] = true
		if pkg := registered(t, name).Package(); pkg != "tari.rpc" {
			t.Errorf("%s: package %q, want tari.rpc", name, pkg)
		}
	}
	protoregistry.GlobalFiles.RangeFilesByPackage("tari.rpc", func(fd protoreflect.FileDescriptor) bool {
		if !want[fd.Path()] {
			t.Errorf("tari_generated registers %s, which has no source in tari_protos", fd.Path())
		}
		return true
	})
}

// TestGoPackageMatchesModule checks that every proto's go_package names this
// module's tari_generated package, both in the source and in the descriptor
// compiled into the bindings. A stale value (an old org, a missing /vN suffix)
// makes protoc generate wrong imports for anyone importing these protos.
func TestGoPackageMatchesModule(t *testing.T) {
	want := modulePath(t) + "/tari_generated"
	optionLine := regexp.MustCompile(`(?m)^option go_package = "([^"]*)";`)
	for _, name := range protoSources(t) {
		src, err := os.ReadFile(filepath.Join(protoDir, name))
		if err != nil {
			t.Fatal(err)
		}
		m := optionLine.FindAllSubmatch(src, -1)
		if len(m) != 1 {
			t.Errorf("%s: want exactly one go_package option, found %d", name, len(m))
		} else if got := string(m[0][1]); got != want {
			t.Errorf("%s source: go_package %q, want %q", name, got, want)
		}

		opts, ok := registered(t, name).Options().(*descriptorpb.FileOptions)
		if !ok || opts == nil {
			t.Errorf("%s: compiled descriptor has no file options", name)
			continue
		}
		if got := opts.GetGoPackage(); got != want {
			t.Errorf("%s compiled descriptor: go_package %q, want %q (regenerate with scripts/update-tari-grpc.sh)", name, got, want)
		}
	}
}

var (
	topLevelMessage = regexp.MustCompile(`(?m)^message\s+(\w+)`)
	topLevelEnum    = regexp.MustCompile(`(?m)^enum\s+(\w+)`)
	serviceDecl     = regexp.MustCompile(`(?m)^service\s+(\w+)\s*\{`)
	rpcDecl         = regexp.MustCompile(`(?m)^\s*rpc\s+(\w+)\s*\(`)
)

func names(re *regexp.Regexp, src []byte) []string {
	var out []string
	for _, m := range re.FindAllSubmatch(src, -1) {
		out = append(out, string(m[1]))
	}
	sort.Strings(out)
	return out
}

// TestSourcesMatchBindings checks that the top-level messages, enums, services
// and RPCs declared in each .proto source are exactly those compiled into the
// bindings, so a source edited without regenerating (or bindings edited by hand)
// is caught.
func TestSourcesMatchBindings(t *testing.T) {
	for _, name := range protoSources(t) {
		src, err := os.ReadFile(filepath.Join(protoDir, name))
		if err != nil {
			t.Fatal(err)
		}
		fd := registered(t, name)

		var msgs, enums, services, rpcs []string
		for i := 0; i < fd.Messages().Len(); i++ {
			msgs = append(msgs, string(fd.Messages().Get(i).Name()))
		}
		for i := 0; i < fd.Enums().Len(); i++ {
			enums = append(enums, string(fd.Enums().Get(i).Name()))
		}
		for i := 0; i < fd.Services().Len(); i++ {
			sd := fd.Services().Get(i)
			services = append(services, string(sd.Name()))
			for j := 0; j < sd.Methods().Len(); j++ {
				rpcs = append(rpcs, string(sd.Methods().Get(j).Name()))
			}
		}
		for _, s := range [][]string{msgs, enums, services, rpcs} {
			sort.Strings(s)
		}

		check := func(kind string, fromSource, fromBindings []string) {
			if !reflect.DeepEqual(fromSource, fromBindings) {
				t.Errorf("%s: %s differ between source and bindings\n source:   %v\n bindings: %v", name, kind, fromSource, fromBindings)
			}
		}
		check("top-level messages", names(topLevelMessage, src), msgs)
		check("top-level enums", names(topLevelEnum, src), enums)
		check("services", names(serviceDecl, src), services)
		check("rpcs", names(rpcDecl, src), rpcs)
	}
}

// TestClientsCoverServices checks that each generated gRPC client interface has
// a method for every RPC its service declares.
func TestClientsCoverServices(t *testing.T) {
	clients := map[protoreflect.FullName]reflect.Type{
		"tari.rpc.BaseNode":  reflect.TypeOf((*tg.BaseNodeClient)(nil)).Elem(),
		"tari.rpc.Wallet":    reflect.TypeOf((*tg.WalletClient)(nil)).Elem(),
		"tari.rpc.ShaP2Pool": reflect.TypeOf((*tg.ShaP2PoolClient)(nil)).Elem(),
	}
	seen := map[protoreflect.FullName]bool{}
	protoregistry.GlobalFiles.RangeFilesByPackage("tari.rpc", func(fd protoreflect.FileDescriptor) bool {
		for i := 0; i < fd.Services().Len(); i++ {
			sd := fd.Services().Get(i)
			seen[sd.FullName()] = true
			client, ok := clients[sd.FullName()]
			if !ok {
				t.Errorf("service %s has no client listed in this test; add it", sd.FullName())
				continue
			}
			for j := 0; j < sd.Methods().Len(); j++ {
				m := sd.Methods().Get(j).Name()
				if _, ok := client.MethodByName(string(m)); !ok {
					t.Errorf("%s has no method %s", client, m)
				}
			}
		}
		return true
	})
	for name := range clients {
		if !seen[name] {
			t.Errorf("service %s is listed in this test but no longer generated", name)
		}
	}
}

// TestUpstreamVersionRecorded checks the provenance constants the update script
// writes.
func TestUpstreamVersionRecorded(t *testing.T) {
	if !regexp.MustCompile(`^v\d+\.\d+\.\d+(-[0-9A-Za-z.]+)?$`).MatchString(tg.TariVersion) {
		t.Errorf("TariVersion %q is not a release tag", tg.TariVersion)
	}
	if !regexp.MustCompile(`^[0-9a-f]{40}$`).MatchString(tg.TariCommit) {
		t.Errorf("TariCommit %q is not a full commit hash", tg.TariCommit)
	}
}

// TestFieldNumbers pins the wire numbers of fields that payment detection
// relies on (taripay-gateway attributes L1 payments through TransactionInfo).
// Bindings and a running wallet of different Tari versions only agree if these
// numbers do, so an upstream renumbering fails here rather than in production.
func TestFieldNumbers(t *testing.T) {
	cases := []struct {
		message protoreflect.FullName
		field   protoreflect.Name
		number  protoreflect.FieldNumber
	}{
		{"tari.rpc.TransactionInfo", "tx_id", 1},
		{"tari.rpc.TransactionInfo", "source_address", 2},
		{"tari.rpc.TransactionInfo", "dest_address", 3},
		{"tari.rpc.TransactionInfo", "status", 4},
		{"tari.rpc.TransactionInfo", "direction", 5},
		{"tari.rpc.TransactionInfo", "amount", 6},
		{"tari.rpc.TransactionInfo", "is_cancelled", 8},
		{"tari.rpc.TransactionInfo", "raw_payment_id", 12},
		{"tari.rpc.TransactionInfo", "mined_in_block_height", 13},
		{"tari.rpc.TransactionInfo", "user_payment_id", 14},
		{"tari.rpc.TransactionInfo", "source_address_claimed", 22},
		{"tari.rpc.NetworkDifficultyResponse", "adjusted_difficulty", 12},
		{"tari.rpc.PrepareOneSidedTransactionForSigningRequest", "payload_expiry_hours", 2},
	}
	for _, c := range cases {
		d, err := protoregistry.GlobalFiles.FindDescriptorByName(c.message)
		if err != nil {
			t.Errorf("%s: %v", c.message, err)
			continue
		}
		md, ok := d.(protoreflect.MessageDescriptor)
		if !ok {
			t.Errorf("%s is not a message", c.message)
			continue
		}
		f := md.Fields().ByName(c.field)
		if f == nil {
			t.Errorf("%s has no field %s", c.message, c.field)
			continue
		}
		if f.Number() != c.number {
			t.Errorf("%s.%s is field %d, want %d", c.message, c.field, f.Number(), c.number)
		}
	}
}

// TestEnumNumbers pins the wire numbers of the transaction states and
// directions payment detection branches on, for the same reason as
// TestFieldNumbers.
func TestEnumNumbers(t *testing.T) {
	cases := []struct {
		value  protoreflect.Enum
		number protoreflect.EnumNumber
	}{
		{tg.TransactionStatus_TRANSACTION_STATUS_COMPLETED, 0},
		{tg.TransactionStatus_TRANSACTION_STATUS_BROADCAST, 1},
		{tg.TransactionStatus_TRANSACTION_STATUS_MINED_UNCONFIRMED, 2},
		{tg.TransactionStatus_TRANSACTION_STATUS_IMPORTED, 3},
		{tg.TransactionStatus_TRANSACTION_STATUS_PENDING, 4},
		{tg.TransactionStatus_TRANSACTION_STATUS_COINBASE, 5},
		{tg.TransactionStatus_TRANSACTION_STATUS_MINED_CONFIRMED, 6},
		{tg.TransactionStatus_TRANSACTION_STATUS_REJECTED, 7},
		{tg.TransactionStatus_TRANSACTION_STATUS_ONE_SIDED_UNCONFIRMED, 8},
		{tg.TransactionStatus_TRANSACTION_STATUS_ONE_SIDED_CONFIRMED, 9},
		{tg.TransactionStatus_TRANSACTION_STATUS_QUEUED, 10},
		{tg.TransactionStatus_TRANSACTION_STATUS_NOT_FOUND, 11},
		{tg.TransactionStatus_TRANSACTION_STATUS_COINBASE_UNCONFIRMED, 12},
		{tg.TransactionStatus_TRANSACTION_STATUS_COINBASE_CONFIRMED, 13},
		{tg.TransactionStatus_TRANSACTION_STATUS_COINBASE_NOT_IN_BLOCK_CHAIN, 14},
		{tg.TransactionStatus_TRANSACTION_STATUS_MINED_CONFIRMED_LOCKED, 15},
		{tg.TransactionStatus_TRANSACTION_STATUS_ONE_SIDED_CONFIRMED_LOCKED, 16},
		{tg.TransactionStatus_TRANSACTION_STATUS_COINBASE_CONFIRMED_LOCKED, 17},
		{tg.TransactionDirection_TRANSACTION_DIRECTION_UNKNOWN, 0},
		{tg.TransactionDirection_TRANSACTION_DIRECTION_INBOUND, 1},
		{tg.TransactionDirection_TRANSACTION_DIRECTION_OUTBOUND, 2},
	}
	for _, c := range cases {
		if got := c.value.Number(); got != c.number {
			t.Errorf("%v is %d on the wire, want %d", c.value, got, c.number)
		}
	}
}
