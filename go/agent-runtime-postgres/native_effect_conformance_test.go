package postgres

import (
	"os"
	"strings"
	"testing"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/conformance"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestRealPostgresNativeEffectConformance(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("TEST_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("TEST_POSTGRES_DSN is not configured")
	}
	conformance.RunNativeEffectSuite(t, func(t *testing.T) (kernel.Store, func() kernel.Store) {
		db, isolated := openIsolatedRealPostgres(t, dsn)
		if err := Migrate(db); err != nil {
			t.Fatal(err)
		}
		return NewKernelStore(db), func() kernel.Store {
			peer, err := gorm.Open(postgres.Open(isolated), realPostgresTestConfig())
			if err != nil {
				t.Fatal(err)
			}
			sqlDB, err := peer.DB()
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = sqlDB.Close() })
			return NewKernelStore(peer)
		}
	})
}
