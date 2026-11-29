package agent

import (
	"errors"
	"testing"
)

// No-send classification does not grant ledger mutation authority. The
// original request and commit proof are checked at the native Store boundary.
func TestNativeModelDenialIsNotProviderError(t *testing.T) {
	denied := modelPreDispatchDenied{cause: ErrInvalidRequest}
	if !IsModelPreDispatchDenied(denied) || !errors.Is(denied, ErrInvalidRequest) {
		t.Fatal("original admission denial lost")
	}
	if IsModelPreDispatchDenied(errors.New(denied.Error())) {
		t.Fatal("provider error forged admission denial")
	}
}
