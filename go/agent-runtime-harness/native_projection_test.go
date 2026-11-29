package harness_test

import (
	"slices"

	harness "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness"
)

func hasRetiredAuthorityItem(items []harness.Item) bool {
	return slices.ContainsFunc(items, harness.IsRetiredAuthorityItem)
}
