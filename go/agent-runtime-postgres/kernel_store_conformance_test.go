package postgres

import (
	"testing"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/conformance"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
)

func TestKernelControlStoreConformance(t *testing.T) {
	conformance.RunKernelControlSuite(t, func(child *testing.T) kernel.Store {
		return NewKernelStore(openKernelStoreTestDB(child))
	})
}
func TestKernelApplyEvidenceConformance(t *testing.T) {
	conformance.RunKernelApplyEvidenceSuite(t, func(child *testing.T) kernel.Store {
		return NewKernelStore(openKernelStoreTestDB(child))
	})
}
func TestKernelQuarantineStoreConformance(t *testing.T) {
	conformance.RunKernelQuarantineSuite(t, func(child *testing.T) kernel.Store {
		return NewKernelStore(openKernelStoreTestDB(child))
	})
}
func TestKernelExecutionStoreConformance(t *testing.T) {
	conformance.RunKernelExecutionSuite(t, func(child *testing.T) kernel.Store {
		return NewKernelStore(openKernelStoreTestDB(child))
	})
}
func TestKernelStoreConformance(t *testing.T) {
	t.Parallel()
	conformance.RunKernelStoreSuite(t, func(tb testing.TB) kernel.Store {
		tb.Helper()
		db := openKernelStoreTestDB(tb)
		return NewKernelStore(db)
	})
}
func TestIssue107PostgresChildExecutionConformance(t *testing.T) {
	conformance.RunChildExecutionSuite(t, func(child *testing.T) kernel.Store {
		return NewKernelStore(openKernelStoreTestDB(child))
	})
}
func TestAuditIssue107GORMChildSelfPhysicalGrantFence(t *testing.T) {
	conformance.RunAuditPhysicalChildSelfFence(t, func(child *testing.T) kernel.Store {
		return NewKernelStore(openKernelStoreTestDB(child))
	})
}
func TestEA1P0SourceAdmissionGORM(t *testing.T) {
	conformance.RunEA1P0SourceAdmissionSuite(t, func(sub *testing.T) kernel.Store {
		return NewKernelStore(openKernelStoreTestDB(sub))
	})
}
