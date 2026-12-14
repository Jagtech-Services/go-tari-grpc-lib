package walletd

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/Jagtech-Services/go-tari-grpc-lib/v3/ootle/internal/jsonstream"
	"github.com/Jagtech-Services/go-tari-grpc-lib/v3/ootle/jsonrpc"
)

// streamListMember returns a jsonrpc.StreamFunc for a result object whose
// member name is a list that may be too long to buffer. It passes each element
// of the list, with its index, to item as it arrives, and skips every other
// member. The result must be an object holding name exactly once, as an array
// (null is refused); an element item refuses fails the whole call.
func streamListMember(name string, item func(i int, raw json.RawMessage) error) jsonrpc.StreamFunc {
	return func(dec *json.Decoder, open json.Delim) error {
		if open != '{' {
			return errors.New("result is not an object")
		}
		saw := false
		for dec.More() {
			key, err := jsonstream.ObjectKey(dec)
			if err != nil {
				return err
			}
			if key != name {
				if err := jsonstream.SkipValue(dec); err != nil {
					return err
				}
				continue
			}
			if saw {
				return fmt.Errorf("%s appears twice", name)
			}
			saw = true
			if err := jsonstream.ExpectDelim(dec, '['); err != nil {
				return fmt.Errorf("%s: %w", name, err)
			}
			for i := 0; dec.More(); i++ {
				var raw json.RawMessage
				if err := dec.Decode(&raw); err != nil {
					return fmt.Errorf("%s[%d]: %w", name, i, err)
				}
				if err := item(i, raw); err != nil {
					// The item's own error repeats the package prefix.
					return fmt.Errorf("%s[%d]: %w", name, i, trimPrefix(err))
				}
			}
			if err := jsonstream.ExpectDelim(dec, ']'); err != nil {
				return fmt.Errorf("%s: %w", name, err)
			}
		}
		if !saw {
			return fmt.Errorf("no %s", name)
		}
		return nil
	}
}
