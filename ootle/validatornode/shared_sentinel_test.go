package validatornode

import (
	"errors"
	"testing"

	"github.com/Jagtech-Services/go-tari-grpc-lib/v3/ootle"
)

// TestAmbiguousSubmitWrapsSharedSentinel: an ambiguous submit matches this
// package's sentinel, the one the three clients share, and the cause.
func TestAmbiguousSubmitWrapsSharedSentinel(t *testing.T) {
	cause := errors.New("connection reset")
	var err error = &ambiguousError{err: cause}
	if !errors.Is(err, ErrAmbiguousSubmit) || !IsAmbiguousSubmit(err) {
		t.Error("does not wrap this package's ErrAmbiguousSubmit")
	}
	if !errors.Is(err, ootle.ErrAmbiguousSubmit) || !ootle.IsAmbiguousSubmit(err) {
		t.Error("does not wrap ootle.ErrAmbiguousSubmit")
	}
	if !errors.Is(err, cause) {
		t.Error("does not wrap its cause")
	}
	if ootle.IsAmbiguousSubmit(cause) {
		t.Error("an unwrapped cause matches ootle.ErrAmbiguousSubmit")
	}
}
