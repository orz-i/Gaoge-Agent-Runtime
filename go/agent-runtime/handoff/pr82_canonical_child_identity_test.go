package handoff_test

import (
	"errors"
	"testing"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/handoff"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
)

func TestAuditHandoffKernelCanonicalInputs(t *testing.T) {
	for _, field := range []string{"goal", "child-id", "delegation-id", "actor", "thread"} {
		t.Run(field, func(t *testing.T) {
			rt, child, provider := deferredFixture(t, nil)
			coordinator, err := handoff.New(handoff.Config{Local: child, PrepareLocal: true})
			if err != nil {
				t.Fatal(err)
			}
			parent := kernel.Snapshot{Run: kernel.Run{ID: "parent", Actor: kernel.ActorRef{TenantID: "tenant", ActorID: "actor"}, Thread: kernel.ThreadRef{Kind: "chat", ID: "thread"}}}
			d := handoff.Delegation{MaxModelOutputTokens: 128, ID: "delegation", MemberID: "member", NativeLocal: true, ChildRunID: "child", Goal: "task", Status: handoff.StatusQueued}
			switch field {
			case "goal":
				d.Goal = " task "
			case "child-id":
				d.ChildRunID = " child "
			case "delegation-id":
				d.ID = "delegation "
			case "actor":
				parent.Run.Actor.ActorID = " actor "
			case "thread":
				parent.Run.Thread.ID = " thread "
			}
			parent = persistHandoffParent(t, rt, parent)
			got, err := coordinator.StartNative(t.Context(), rt, child, parent, d, []byte("{}"))
			persisted, loadErr := rt.Load(t.Context(), d.ChildRunID)
			t.Logf("field=%s model calls=%d result=%+v error=%v persisted=%+v loadError=%v", field, provider.calls, got, err, persisted.Run, loadErr)
			if loadErr != nil {
				t.Fatal(loadErr)
			}
			if err != nil || got.Run.ID == "" || provider.calls != 0 {
				t.Errorf("valid input performed physical Start but could not project persisted child")
			}
			_, refreshErr := coordinator.Refresh(t.Context(), parent, d)
			if !errors.Is(refreshErr, handoff.ErrChildPending) {
				t.Errorf("cannot recover persisted child: %v", refreshErr)
			}
		})
	}
}
