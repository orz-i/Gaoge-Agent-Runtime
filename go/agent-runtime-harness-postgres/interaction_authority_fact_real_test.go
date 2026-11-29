package harnesspostgres_test

import (
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"strings"
	"testing"

	harness "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness"
	harnesspostgres "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness-postgres"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// Separate SQL handles model two Harness processes sharing a profile.
func realAuthorityStorePair(t *testing.T) (*harnesspostgres.Store, *harnesspostgres.Store, *gorm.DB) {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("TEST_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("TEST_POSTGRES_DSN is not configured")
	}
	db, isolated := openIsolatedHarnessPostgres(t, dsn)
	if err := harnesspostgres.Migrate(db); err != nil {
		t.Fatal(err)
	}
	first, err := harnesspostgres.New(db)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := url.Parse(isolated)
	if err != nil {
		t.Fatal(err)
	}
	remoteDB, err := gorm.Open(postgres.Open(parsed.String()), realHarnessPostgresTestConfig())
	if err != nil {
		t.Fatal(err)
	}
	conn, err := remoteDB.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	second, err := harnesspostgres.New(remoteDB)
	if err != nil {
		t.Fatal(err)
	}
	return first, second, db
}

func TestRealPostgresInteractionResponseCASAcrossConnections(t *testing.T) {
	first, second, _ := realAuthorityStorePair(t)
	_, _, waiting := createWaitingInteractionFixture(t, first, "two_responses")
	waiting.Status = harness.InteractionResolved
	start := make(chan struct{})
	type result struct {
		response json.RawMessage
		err      error
	}
	results := make(chan result, 2)
	for index, store := range []*harnesspostgres.Store{first, second} {
		go func() {
			response := waiting
			response.Response = json.RawMessage(`{"candidate":"first"}`)
			if index == 1 {
				response.Response = json.RawMessage(`{"candidate":"second"}`)
			}
			<-start
			_, err := store.ResolveInteraction(t.Context(), response, waiting.Revision)
			results <- result{response.Response, err}
		}()
	}
	close(start)
	var accepted json.RawMessage
	conflicts := 0
	for range 2 {
		observed := <-results
		switch {
		case observed.err == nil:
			if accepted != nil {
				t.Fatal("two different Host responses committed")
			}
			accepted = observed.response
		case errors.Is(observed.err, harness.ErrConflict):
			conflicts++
		default:
			t.Fatal(observed.err)
		}
	}
	if accepted == nil || conflicts != 1 {
		t.Fatalf("business response CAS did not choose one answer: accepted=%s conflicts=%d", accepted, conflicts)
	}
	for _, store := range []*harnesspostgres.Store{first, second} {
		resolved, err := store.GetInteraction(t.Context(), waiting.ID)
		if err != nil || resolved.Status != harness.InteractionResolved || resolved.Revision != waiting.Revision+1 || string(resolved.Response) != string(accepted) {
			t.Fatalf("SQL handles disagree on the original response: %+v %v", resolved, err)
		}
	}
}
