# Agent Runtime PostgreSQL Adapter

`github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-postgres` owns migrations and the
`agent_*` persistence model. Supply a host-owned `*gorm.DB`; the adapter keeps
transaction context private and implements the complete Kernel `Store` contract.

```go
if err := postgres.Migrate(db); err != nil { return err }
store := postgres.NewKernelStore(db)
relations := postgres.NewRunRelationStore(db)
```

The former Workflow Definition Store API and its migration models were
removed in beta.24. Legacy tables can be retired only after explicitly
reconciling obsolete executions and following
[`docs/migrations/retire-obsolete-orchestration.sql`](../../docs/migrations/retire-obsolete-orchestration.sql).

## Native execution profile

The Kernel transaction commits the Run frontier, original Effect, shared
usage in `agent_runtime_budgets`, immutable history, and transition outbox.
`agent_kernel_effects` keeps one permanent identity per admitted physical
operation. A recorded result can be consumed after the original Run lease
expires. An operation with an unknown outcome retains its original identity
and reservation while awaiting provider evidence.

Use `Migrate(db)` to initialize or verify the current layout. The adapter
refuses the old Host ledger, Managed tables, Effect identities and Run layouts
before any schema writes. Profiles missing the immutable history table are
also refused. Retain the previous writer and its profile for reconciliation
or export. Provision a separate profile for the current cohort.

The adapter uses PostgreSQL row locks and the engine clock for Run claims.
Outbox delivery claims are independent of Run execution. Logical Agent State
is read through the Store, which reconstructs the complete transcript from
the hot Run record and `agent_kernel_state_history`.

For Harness product persistence, use `harnesspostgres.Migrate(db)` and
`harnesspostgres.New(db)`. Product projection commits independently of the
native execution transaction, even when both adapters share one database.

Set `TEST_POSTGRES_DSN` to an isolated PostgreSQL URL for real engine tests.
See the [integration and upgrade contract](../../docs/integration-contract.md)
for coordinated module pins and rollout.
