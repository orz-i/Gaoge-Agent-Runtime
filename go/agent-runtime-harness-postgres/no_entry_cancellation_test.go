package harnesspostgres_test

import (
	"os"
	"strings"
	"testing"

	harness "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness"
	harnesspostgres "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness-postgres"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness/conformance"
	kernelpostgres "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-postgres"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
)

func TestNoEntryCancellationGORM(t *testing.T) {
	conformance.NoEntryCancellation(t, func(t *testing.T) (kernel.Store, harness.Store, func() (kernel.Store, harness.Store)) {
		host, hostDB := newStoreWithDB(t)
		_, db := newStoreWithDB(t)
		if e := kernelpostgres.Migrate(db); e != nil {
			t.Fatal(e)
		}
		return kernelpostgres.NewKernelStore(db), host, func() (kernel.Store, harness.Store) {
			fresh, e := harnesspostgres.New(hostDB)
			if e != nil {
				t.Fatal(e)
			}
			return kernelpostgres.NewKernelStore(db), fresh
		}
	})
}

func TestRealPostgresOriginalDispatchReturn(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("TEST_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("TEST_POSTGRES_DSN is not configured")
	}
	conformance.OriginalDispatchReturn(t, func(t *testing.T) (kernel.Store, harness.Store, func() (kernel.Store, harness.Store)) {
		return newReopenPostgresKernelHost(t, dsn)
	})
}
func TestRealPostgresNoEntryCancellation(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("TEST_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("TEST_POSTGRES_DSN is not configured")
	}
	conformance.NoEntryCancellation(t, func(t *testing.T) (kernel.Store, harness.Store, func() (kernel.Store, harness.Store)) {
		return newReopenPostgresKernelHost(t, dsn)
	})
}

func TestRealPostgresManagedPreparationSummary(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("TEST_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("TEST_POSTGRES_DSN is not configured")
	}
	conformance.ManagedPreparationSummary(t, func(t *testing.T) (kernel.Store, harness.Store, func() (kernel.Store, harness.Store)) {
		return newReopenPostgresKernelHost(t, dsn)
	})
}

func TestRealPostgresNativeTransitionCommit(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("TEST_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("TEST_POSTGRES_DSN is not configured")
	}
	conformance.NativeTransitionCommit(t, func(t *testing.T) (kernel.Store, harness.Store, func() (kernel.Store, harness.Store)) {
		return newReopenPostgresKernelHost(t, dsn)
	})
}

func TestRealPostgresManagedPhysicalDispatch(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("TEST_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("TEST_POSTGRES_DSN is not configured")
	}
	conformance.ManagedPhysicalDispatch(t, func(t *testing.T) (kernel.Store, harness.Store, func() (kernel.Store, harness.Store)) {
		return newReopenPostgresKernelHost(t, dsn)
	})
}

func newReopenPostgresKernelHost(t *testing.T, dsn string) (kernel.Store, harness.Store, func() (kernel.Store, harness.Store)) {
	db, isolated := openIsolatedHarnessPostgres(t, dsn)
	hostDB, hostIsolated := openIsolatedHarnessPostgres(t, dsn)
	if e := kernelpostgres.Migrate(db); e != nil {
		t.Fatal(e)
	}
	if e := harnesspostgres.Migrate(hostDB); e != nil {
		t.Fatal(e)
	}
	host, e := harnesspostgres.New(hostDB)
	if e != nil {
		t.Fatal(e)
	}
	return kernelpostgres.NewKernelStore(db), host, func() (kernel.Store, harness.Store) {
		closeToolRecoveryDB(t, db)
		closeToolRecoveryDB(t, hostDB)
		fresh := reopenToolRecoveryDB(t, isolated)
		hostFresh := reopenToolRecoveryDB(t, hostIsolated)
		h, e := harnesspostgres.New(hostFresh)
		if e != nil {
			t.Fatal(e)
		}
		return kernelpostgres.NewKernelStore(fresh), h
	}
}
