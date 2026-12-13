package harness

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/agent"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/kernel"
	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/memory"
)

type steeringJournal struct {
	*memory.Store
	after  []int64
	events []kernel.Event
}

func (j *steeringJournal) ListEvents(_ context.Context, _ string, after int64, limit int) ([]kernel.Event, error) {
	j.after = append(j.after, after)
	return j.events[after:min(int(after)+limit, len(j.events))], nil
}

type interruptedProjection struct {
	*MemoryStore
	failure error
}

func (s *interruptedProjection) AppendItem(ctx context.Context, item Item) (Item, bool, error) {
	saved, fresh, err := s.MemoryStore.AppendItem(ctx, item)
	if fresh && s.failure != nil {
		return Item{}, false, s.failure // lost ACK before the second note in the event
	}
	return saved, fresh, err
}

func TestSteeringProjectionCursorSurvivesPartialBatchReplay(t *testing.T) {
	j := &steeringJournal{Store: memory.NewStore()}
	for seq := int64(1); seq <= 133; seq++ {
		j.events = append(j.events, kernel.Event{Seq: seq, Type: "other"})
	}
	j.events[131] = kernel.Event{Seq: 132, Type: "agent.input_applied", Data: json.RawMessage(`{"inputs":[{"Sequence":1,"ID":"a","Text":"one"},{"Sequence":2,"ID":"b","Text":"two"}]}`)}
	j.events[132] = kernel.Event{Seq: 133, Type: "agent.user_resumed", Data: json.RawMessage(`{"steeringNote":"three"}`)}
	rt, err := kernel.New(kernel.Dependencies{Store: j})
	if err != nil {
		t.Fatal(err)
	}
	host := &interruptedProjection{NewMemoryStore(), errors.New("lost ACK")}
	open := func() *Runner {
		return &Runner{runtime: rt, store: host, clock: systemClock{}, steering: &steeringCursors{heads: make(map[string]int64)}}
	}
	r := open()
	inv := Invocation{ID: "inv", TurnID: "turn", ExecutionRefID: "run"}
	project := func(head int64, view agent.View) error {
		return r.recordUserSteeringItems(t.Context(), inv, head, view)
	}
	if err := project(2, agent.View{}); err != nil {
		t.Fatal(err)
	}
	view := agent.View{InputCursor: 2}
	if err := project(132, view); !errors.Is(err, host.failure) {
		t.Fatalf("partial batch: %v", err)
	}
	host.failure = nil
	if err := project(132, view); err != nil {
		t.Fatal(err)
	}
	items, err := host.ListItems(t.Context(), inv.TurnID, 0, 10)
	if err != nil || len(items) != 2 {
		t.Fatalf("projection crossed snapshot head or lost an input: %v %v", items, err)
	}
	view.AppliedSteeringCount = 1
	for _, head := range []int64{133, 132, 133} {
		if err := project(head, view); err != nil {
			t.Fatal(err)
		}
	}
	if !slices.Equal(j.after, []int64{2, 130, 131, 132}) {
		t.Fatalf("journal read positions %v", j.after)
	}
	r = open()
	if err := project(133, view); err != nil {
		t.Fatal(err)
	}
	items, err = host.ListItems(t.Context(), inv.TurnID, 0, 10)
	if err != nil || len(items) != 3 {
		t.Fatalf("restart duplicated items: %v %v", items, err)
	}
	inv.ExecutionRefID = "retry"
	if err := project(133, view); err != nil {
		t.Fatal(err)
	}
	items, err = host.ListItems(t.Context(), inv.TurnID, 0, 10)
	if err != nil || len(items) != 6 || items[3].RunID != "retry" {
		t.Fatalf("attempt reused the old cursor: %v %v", items, err)
	}
}
