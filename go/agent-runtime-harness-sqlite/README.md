# Harness SQLite Store

The desktop adapter implements `harness.Store` for Sessions, Turns, Invocations,
Items and context artifacts. It uses modernc SQLite with a private on-disk file
and `CGO_ENABLED=0`.

## Create and reopen a profile

For encrypted storage, supply the same `encrypted.WithKey(&key)` connection to `harnesssqlite.CreateNewWith` and `harnesssqlite.OpenExistingWith`. The host keeps its Harness key separate from the Kernel key. [Encrypted desktop profiles](../agent-runtime-sqlite/README.md#encrypted-desktop-profiles)

Provision a private profile directory using the [Kernel SQLite profile
instructions](../agent-runtime-sqlite/README.md#minimal-desktop-example).
On first enrollment call `harnesssqlite.CreateNew(ctx, harnessPath)`. Keep the
Kernel database at a separate path in the same directory. For subsequent starts
use the existing database entry point.

```go
host, err := harnesssqlite.OpenExisting(ctx, filepath.Join(dir, "harness.sqlite"))
if err != nil {
    return err
}
defer host.Close()

runner, err := harness.NewRunner(harness.Dependencies{
    Runtime: runtime, Agent: agentRunner, Store: host,
})
```

Configure the shared budget on the Session or Turn. The Kernel file commits
Agent execution and budget together. The Harness file commits the product
projection independently.

## Persistence and recovery

Schema v5 uses application ID `GAHS`. Creation initializes and checkpoints a
temporary file, then publishes the file atomically. Reopen verifies the exact
schema, its application ID, version and WAL mode. Profiles from versions
v1–v4 are rejected. Resume opens the original Kernel and Harness profiles and
projects the original Run and recorded external outcomes into the Turn.

The Checkpoint payload preserves original Tool-call arguments and provider
replay bytes across close/reopen. Each connection uses full synchronous
writes. A contending writer can return a transient lock error. Retry the
original operation with its identity and expected revision. For a consistent
backup, stop executors, close both Stores, and retain both databases together.
