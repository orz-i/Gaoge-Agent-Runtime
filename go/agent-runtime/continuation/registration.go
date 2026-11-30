package continuation

import (
	"strings"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
)

// ResumerRegistration binds exactly one Runtime kind to its continuation surface.
// It is a dispatcher-only routing entry, not a general service locator.
type ResumerRegistration struct {
	kind    kernel.RunKind
	resumer Resumer
}

// RegisterResumer creates one explicit continuation resumption binding.
func RegisterResumer(kind kernel.RunKind, resumer Resumer) ResumerRegistration {
	return ResumerRegistration{kind: kind, resumer: resumer}
}

func validRegistrationKind(kind kernel.RunKind) bool {
	value := string(kind)
	return value != "" && strings.TrimSpace(value) == value
}
