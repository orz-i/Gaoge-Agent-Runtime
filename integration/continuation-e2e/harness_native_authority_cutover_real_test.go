package continuatione2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	harness "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness"
	harnesspostgres "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness-postgres"
	lifecycle "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness-postgres/conformance"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness/conformance"
	kernelpostgres "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-postgres"
	nativesqlite "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-sqlite"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-sqlite/profile/testprofile"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/runrelation"
)

func TestRealPostgresAndSQLiteRootGenerationLifecycle(t *testing.T) {
	t.Run("postgres", lifecycle.Backend(func(t *testing.T) lifecycle.Fixture {
		f := nativeAuthorityPostgresFixture(t)
		return lifecycle.Fixture{Host: f.Host, Kernel: f.Kernel, Relations: f.Relations, Reopen: f.Reopen}
	}).Run)
	t.Run("native-sqlite", lifecycle.Backend(nativeSQLiteGeneration).Run)
}

func nativeSQLiteGeneration(t *testing.T) lifecycle.Fixture {
	path := filepath.Join(testprofile.Dir(t), "kernel.sqlite")
	s, err := nativesqlite.CreateNew(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	host := harness.NewMemoryStore()
	reopen := func() (kernel.Store, harness.Store, runrelation.Store) {
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		s, err = nativesqlite.OpenExisting(t.Context(), path)
		if err != nil {
			t.Fatal(err)
		}
		return s, host, nativesqlite.NewRunRelationStore(s)
	}
	return lifecycle.Fixture{Host: host, Kernel: s, Relations: nativesqlite.NewRunRelationStore(s), Reopen: reopen}
}

func TestRealPostgresNativeAuthorityCutover(t *testing.T) {
	conformance.NativeAuthorityCutover(t, nativeAuthorityPostgresFixture)
}

func TestRealPostgresRejectedHostedReceiptPreservesOriginalQuota(t *testing.T) {
	conformance.RejectedHostedReceiptPreservesOriginalQuota(t, nativeAuthorityPostgresFixture)
}

func nativeAuthorityPostgresFixture(t *testing.T) conformance.NativeAuthorityFixture {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("TEST_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("TEST_POSTGRES_DSN is not configured")
	}
	db, isolated := isolatedPostgresDatabase(t, dsn)
	if e := kernelpostgres.Migrate(db); e != nil {
		t.Fatal(e)
	}
	if e := harnesspostgres.Migrate(db); e != nil {
		t.Fatal(e)
	}
	h, e := harnesspostgres.New(db)
	if e != nil {
		t.Fatal(e)
	}
	reopen := func() (kernel.Store, harness.Store, runrelation.Store) {
		next := openPostgresDatabase(t, isolated)
		host, e := harnesspostgres.New(next)
		if e != nil {
			t.Fatal(e)
		}
		return kernelpostgres.NewKernelStore(next), host, kernelpostgres.NewRunRelationStore(next)
	}
	return conformance.NativeAuthorityFixture{Kernel: kernelpostgres.NewKernelStore(db), Host: h, Relations: kernelpostgres.NewRunRelationStore(db), Reopen: reopen, SharedTable: true}
}
