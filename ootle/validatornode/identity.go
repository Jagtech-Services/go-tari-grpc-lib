package validatornode

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/Jagtech-Services/go-tari-grpc-lib/v3/ootle"
	"github.com/Jagtech-Services/go-tari-grpc-lib/v3/ootle/internal/redact"
)

// Network returns the network the node takes part in, read from
// ProtocolVersion: the protocol version of the node's peer-to-peer swarm,
// "/tari/<network>/<version>" with the network's lower-case name, such as
// "/tari/esmeralda/0.0.1" (upstream applications/tari_validator_node/src/
// bootstrap.rs). The node's peer-to-peer layer drops a peer whose protocol
// version names another domain or network (is_same_network in
// networking/swarm/src/protocol_version.rs), so this is the network whose
// peers it serves. A client that must not mix networks checks it before using
// the node's other answers: an explorer or a health poller pointed at a node
// of another network would otherwise record that network's epochs and
// committees as this one's.
//
// Network reads ProtocolVersion as upstream parses one (a leading "/", a
// non-empty domain and network, and a version of three numbers below 65536,
// and nothing more), and fails when it has another form, names a domain other
// than "tari", or names no network by its exact name. The version is not
// otherwise checked: upstream treats it as informational.
func (r GetIdentityResponse) Network() (ootle.Network, error) {
	parts := strings.Split(r.ProtocolVersion, "/")
	if len(parts) != 4 || parts[0] != "" || parts[1] == "" || parts[2] == "" || !isSwarmVersion(parts[3]) {
		return 0, errors.New("validatornode: get_identity: protocol_version is not of the form /<domain>/<network>/<major>.<minor>.<patch>")
	}
	if parts[1] != "tari" {
		return 0, fmt.Errorf("validatornode: get_identity: protocol_version names domain %s, not tari", quoteName(parts[1]))
	}
	for _, n := range ootle.Networks() {
		if n.String() == parts[2] {
			return n, nil
		}
	}
	return 0, fmt.Errorf("validatornode: get_identity: protocol_version names an unknown network %s", quoteName(parts[2]))
}

// isSwarmVersion reports whether s parses as upstream's swarm Version:
// "<major>.<minor>.<patch>", each a u16 as Rust parses one (decimal digits
// after an optional "+").
func isSwarmVersion(s string) bool {
	nums := strings.Split(s, ".")
	if len(nums) != 3 {
		return false
	}
	for _, n := range nums {
		if _, err := strconv.ParseUint(strings.TrimPrefix(n, "+"), 10, 16); err != nil {
			return false
		}
	}
	return true
}

// quoteName quotes a name the node sent for an error message, cut so that an
// error never carries a long input, and with anything shaped like a token the
// wallet daemon issues replaced by "[redacted]", after the cut: a token cut
// short keeps the start it is recognised by.
func quoteName(s string) string {
	const max = 32
	if len(s) > max {
		return strconv.Quote((*redact.Secrets)(nil).Scrub(strings.ToValidUTF8(s[:max], ""))) + "..."
	}
	return strconv.Quote((*redact.Secrets)(nil).Scrub(s))
}
