package harnesspostgres

import (
	"errors"
	"reflect"
	"slices"
	"testing"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

func TestEraseTablesCoverHarnessSchema(t *testing.T) {
	remaining := make(map[string]bool)
	for _, model := range Models() {
		name := model.(schema.Tabler).TableName()
		if remaining[name] {
			t.Fatalf("duplicate model for %s", name)
		}
		remaining[name] = true
	}
	for _, spec := range EraseTables() {
		if !remaining[spec.Table] {
			t.Fatalf("unknown or repeated table %s", spec.Table)
		}
		delete(remaining, spec.Table)
	}
	if len(remaining) != 0 {
		t.Fatalf("tables without an erasure policy: %v", remaining)
	}
}

func TestEraseScopePostgresStatements(t *testing.T) {
	ctx := t.Context()
	if err := EraseScope(ctx, nil, ScopeEraseRequest{}); !errors.Is(err, ErrNilDatabase) {
		t.Fatalf("nil database = %v", err)
	}
	db, err := gorm.Open(postgres.Open("host=localhost dbname=harness"), &gorm.Config{DryRun: true, DisableAutomaticPing: true})
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pool.Close() })
	type statement struct {
		sql  string
		args []any
	}
	var got []statement
	if err := db.Callback().Raw().Before("gorm:raw").Register("test:capture_deletes", func(tx *gorm.DB) {
		got = append(got, statement{tx.Statement.SQL.String(), slices.Clone(tx.Statement.Vars)})
	}); err != nil {
		t.Fatal(err)
	}
	turns, sessions := []any{"turn-b", "turn-a"}, []any{"session-a"}
	want := []statement{
		{"DELETE FROM agent_harness_items WHERE turn_id IN ($1,$2)", turns},
		{"DELETE FROM agent_harness_interactions WHERE turn_id IN ($1,$2)", turns},
		{"DELETE FROM agent_harness_invocations WHERE turn_id IN ($1,$2)", turns},
		{"DELETE FROM agent_harness_config_snapshots WHERE turn_id IN ($1,$2)", turns},
		{"DELETE FROM agent_harness_turns WHERE id IN ($1,$2)", turns},
		{"DELETE FROM agent_harness_context_artifacts WHERE scope_id IN ($1)", sessions},
		{"DELETE FROM agent_harness_context_heads WHERE scope_id IN ($1)", sessions},
		{"DELETE FROM agent_harness_context_checkpoints WHERE scope_id IN ($1)", sessions},
		{"DELETE FROM agent_harness_sessions WHERE id IN ($1)", sessions},
	}
	turnIDs := []string{" turn-b ", "turn-a", "", "turn-b"}
	sessionIDs := []string{" ", "session-a", "\tsession-a"}
	for _, tc := range []struct {
		name string
		req  ScopeEraseRequest
		want []statement
	}{
		{"empty", ScopeEraseRequest{}, nil},
		{"blank", ScopeEraseRequest{TurnIDs: []string{" "}, SessionIDs: []string{"", "\t"}}, nil},
		{"turns", ScopeEraseRequest{TurnIDs: turnIDs}, want[:5]},
		{"sessions", ScopeEraseRequest{SessionIDs: sessionIDs}, want[5:]},
		{"both", ScopeEraseRequest{TurnIDs: turnIDs, SessionIDs: sessionIDs}, want},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got = nil
			if err := EraseScope(ctx, db, tc.req); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("DELETE statements = %v, want %v", got, tc.want)
			}
		})
	}
}
