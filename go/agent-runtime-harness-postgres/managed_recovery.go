package harnesspostgres

import (
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness"
	"gorm.io/gorm"
)

// Refuse old authority profiles without changing the previous writer's data.
func rejectManagedReservations(db *gorm.DB) error {
	for _, name := range []string{"agent_harness_managed_recovery", "agent_harness_managed_authority"} {
		if db.Migrator().HasTable(name) {
			return harness.ErrConflict
		}
	}
	return nil
}
