package harnesssqlite_test

import (
	"bytes"
	"crypto/rand"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	harness "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness"
	harnesssqlite "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness-sqlite"
	kernelsqlite "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-sqlite"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-sqlite/profile/encrypted"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-sqlite/profile/testprofile"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
)

func TestEncryptedProfilesPreserveRunAndSession(t *testing.T) {
	ctx := t.Context()
	dir := testprofile.Dir(t)
	var key [32]byte
	if _, err := rand.Read(key[:]); err != nil {
		t.Fatal(err)
	}
	defer clear(key[:])
	open := encrypted.WithKey(&key)
	assertEncrypted := func(t *testing.T, path string) {
		t.Helper()
		raw, err := os.ReadFile(path)
		if err != nil || len(raw) < 4096 || bytes.Contains(raw, []byte("SQLite format 3")) || bytes.Contains(raw, []byte("CREATE TABLE")) {
			t.Fatal("encrypted database evidence", err)
		}
	}
	req := request()
	t.Run("Kernel", func(t *testing.T) {
		path := filepath.Join(dir, "Kernel #100%.sqlite")
		store, err := kernelsqlite.CreateNewWith(ctx, path, open)
		if err != nil {
			t.Fatal(err)
		}
		rt, err := kernel.New(kernel.Dependencies{Store: store})
		if err != nil {
			t.Fatal(err)
		}
		before, err := rt.Create(ctx, kernel.CreateRequest{
			ID: "run", Kind: "test", Actor: req.Actor, Thread: req.Thread, Goal: "original", State: []byte(`{"private":"original"}`),
		})
		if err != nil {
			t.Fatal(err)
		}
		if err = store.Close(); err != nil {
			t.Fatal(err)
		}
		assertEncrypted(t, path)
		store, err = kernelsqlite.OpenExistingWith(ctx, path, open)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := store.Close(); err != nil {
				t.Error(err)
			}
		})
		after, err := store.Load(ctx, before.Run.ID)
		if err != nil || !reflect.DeepEqual(after, before) {
			t.Fatalf("reopen changed original Run: %+v %v", after.Run, err)
		}
	})
	t.Run("Harness", func(t *testing.T) {
		path := filepath.Join(dir, "Harness #100%.sqlite")
		store, err := harnesssqlite.CreateNewWith(ctx, path, open)
		if err != nil {
			t.Fatal(err)
		}
		id, err := harness.SessionID(req.HostThread)
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now().UTC()
		before, _, err := store.CreateSession(ctx, harness.Session{
			ID: id, HostThread: req.HostThread, Actor: req.Actor, Revision: 1, CreatedAt: now, UpdatedAt: now,
		})
		if err != nil {
			t.Fatal(err)
		}
		if err = store.Close(); err != nil {
			t.Fatal(err)
		}
		assertEncrypted(t, path)
		store, err = harnesssqlite.OpenExistingWith(ctx, path, open)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := store.Close(); err != nil {
				t.Error(err)
			}
		})
		after, err := store.GetSession(ctx, id)
		if err != nil || !reflect.DeepEqual(after, before) {
			t.Fatalf("reopen changed original Session: %+v %v", after, err)
		}
	})
}
