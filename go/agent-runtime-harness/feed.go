package harness

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime/runfeed"
)

const (
	EventTurnStarted      = "turn.started"
	EventTurnWaitingInput = "turn.waiting_input"
	EventTurnPausedBudget = "turn.paused_budget"
	EventTurnPausedUser   = "turn.paused_user"
	EventTurnCompleted    = "turn.completed"
	EventTurnFailed       = "turn.failed"
	EventTurnCancelled    = "turn.cancelled"
	EventItemStarted      = "item.started"
	EventItemDelta        = "item.delta"
	EventItemCompleted    = "item.completed"
)

// TurnEvent is the product-facing live projection of one Harness Turn. Durable
// Items remain authoritative; delta events are short-lived previews only.
type TurnEvent struct {
	Seq       int64           `json:"seq"`
	TurnID    string          `json:"turnID"`
	Type      string          `json:"type"`
	ItemID    string          `json:"itemID,omitempty"`
	ItemKind  ItemKind        `json:"itemKind,omitempty"`
	Delta     string          `json:"delta,omitempty"`
	Message   string          `json:"message,omitempty"`
	Data      json.RawMessage `json:"data,omitempty"`
	Status    string          `json:"status,omitempty"`
	Terminal  bool            `json:"terminal,omitempty"`
	CreatedAt time.Time       `json:"createdAt"`
}

type TurnEventDraft struct {
	Type     string
	ItemID   string
	ItemKind ItemKind
	Delta    string
	Message  string
	Data     json.RawMessage
	Status   string
	Terminal bool
}

type turnFeedEnvelope struct {
	ItemID   string          `json:"itemID,omitempty"`
	ItemKind ItemKind        `json:"itemKind,omitempty"`
	Data     json.RawMessage `json:"data,omitempty"`
}

// TurnFeed reuses the Runtime replay transport while replacing root Run
// identity with the stable Harness Turn identity and semantic Item events.
type TurnFeed struct {
	feed *runfeed.Feed
	// Serialize best-effort terminal replay checks and publication for all
	// Runners sharing this Feed; cross-process delivery remains at-least-once.
	terminalMu sync.Mutex
}

func NewTurnFeed(feed *runfeed.Feed) (*TurnFeed, error) {
	if feed == nil {
		return nil, ErrInvalidRequest
	}
	return &TurnFeed{feed: feed}, nil
}

func (feed *TurnFeed) Publish(ctx context.Context, turnID string, draft TurnEventDraft) (TurnEvent, error) {
	turnID = strings.TrimSpace(turnID)
	draft.Type = strings.TrimSpace(draft.Type)
	draft.ItemID = strings.TrimSpace(draft.ItemID)
	draft.Status = strings.TrimSpace(draft.Status)
	if feed == nil || feed.feed == nil || turnID == "" || !validTurnEventDraft(draft) {
		return TurnEvent{}, ErrInvalidRequest
	}
	envelope, err := json.Marshal(turnFeedEnvelope{
		ItemID: draft.ItemID, ItemKind: draft.ItemKind, Data: append(json.RawMessage(nil), draft.Data...),
	})
	if err != nil {
		return TurnEvent{}, err
	}
	event, err := feed.feed.Publish(ctx, turnID, runfeed.Draft{
		Type: draft.Type, Delta: draft.Delta, Message: draft.Message, Data: envelope,
		Status: draft.Status, Terminal: draft.Terminal,
	})
	if err != nil {
		return TurnEvent{}, err
	}
	return turnEventFromRunFeed(event)
}

// publishTerminalOnce deduplicates a terminal event across the *entire*
// retained Feed, not just its first bounded replay page. It serializes local
// publishers without introducing another persisted execution state machine.
// Across processes the Feed remains at-least-once; consumers deduplicate.
func (feed *TurnFeed) publishTerminalOnce(ctx context.Context, turn Turn) error {
	if feed == nil || feed.feed == nil || !terminalTurnStatus(turn.Status) || strings.TrimSpace(turn.ID) == "" {
		return ErrInvalidRequest
	}
	feed.terminalMu.Lock()
	defer feed.terminalMu.Unlock()
	// Long-running Turns can outlive the feed's progress-event retention.
	// Find the earliest readable cursor without assuming the expired prefix
	// includes (or excludes) a terminal event. Binary search uses only the
	// existing monotonic cursor contract, then scans all retained pages.
	after, err := feed.firstRetainedCursor(ctx, turn.ID)
	if err != nil {
		return err
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		page, err := feed.Replay(ctx, turn.ID, after)
		if err != nil {
			// Expiry can race a scan. Fail closed and let a later explicit
			// Refresh/FinalizeHostOutput retry with a fresh cursor.
			return err
		}
		if len(page) == 0 {
			break
		}
		for _, event := range page {
			if event.Seq <= after {
				return ErrConflict
			}
			after = event.Seq
			if event.Terminal && event.Type == turnEventTypeForStatus(turn.Status) {
				return nil
			}
		}
	}
	_, err = feed.Publish(ctx, turn.ID, TurnEventDraft{
		Type: turnEventTypeForStatus(turn.Status), Status: string(turn.Status),
		Message: turn.ErrorDetail, Terminal: true,
	})
	return err
}

// firstRetainedCursor never guesses from HeadSeq that the terminal event was
// absent. An expired prefix requires finding the first readable suffix, which
// may still contain the terminal event (including after a process restart).
// If no events remain, HeadSeq itself is the valid empty cursor and a new
// terminal event may be appended to the same durable Turn.
func (feed *TurnFeed) firstRetainedCursor(ctx context.Context, turnID string) (int64, error) {
	_, err := feed.Replay(ctx, turnID, 0)
	if err == nil {
		return 0, nil
	}
	var expired *runfeed.CursorExpiredError
	if !errors.As(err, &expired) || expired.HeadSeq <= 0 {
		return 0, err
	}
	low, high := int64(0), expired.HeadSeq
	for low+1 < high {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		mid := low + (high-low)/2
		_, replayErr := feed.Replay(ctx, turnID, mid)
		switch {
		case replayErr == nil:
			high = mid
		case errors.Is(replayErr, runfeed.ErrCursorExpired):
			low = mid
		default:
			return 0, replayErr
		}
	}
	return high, nil
}

func (feed *TurnFeed) Replay(ctx context.Context, turnID string, afterSeq int64) ([]TurnEvent, error) {
	if feed == nil || feed.feed == nil {
		return nil, ErrInvalidRequest
	}
	events, err := feed.feed.Replay(ctx, strings.TrimSpace(turnID), afterSeq)
	if err != nil {
		return nil, err
	}
	return turnEventsFromRunFeed(events)
}

type TurnSubscription struct {
	Replay []TurnEvent
	Events <-chan TurnEvent
	Errors <-chan error
	inner  *runfeed.Subscription
}

func (subscription *TurnSubscription) Close() {
	if subscription != nil && subscription.inner != nil {
		subscription.inner.Close()
	}
}

func (feed *TurnFeed) Subscribe(ctx context.Context, turnID string, afterSeq int64) (*TurnSubscription, error) {
	if feed == nil || feed.feed == nil {
		return nil, ErrInvalidRequest
	}
	inner, err := feed.feed.Subscribe(ctx, strings.TrimSpace(turnID), afterSeq)
	if err != nil {
		return nil, err
	}
	replay, err := turnEventsFromRunFeed(inner.Replay)
	if err != nil {
		inner.Close()
		return nil, err
	}
	events := make(chan TurnEvent, 32)
	errorsChannel := make(chan error, 1)
	go translateTurnSubscription(ctx, inner, events, errorsChannel)
	return &TurnSubscription{Replay: replay, Events: events, Errors: errorsChannel, inner: inner}, nil
}

func translateTurnSubscription(
	ctx context.Context,
	inner *runfeed.Subscription,
	events chan<- TurnEvent,
	errorsChannel chan<- error,
) {
	defer close(events)
	defer close(errorsChannel)
	for {
		select {
		case event, open := <-inner.Events:
			if !open {
				return
			}
			projected, err := turnEventFromRunFeed(event)
			if err != nil {
				sendTurnSubscriptionError(errorsChannel, err)
				return
			}
			if !sendTurnSubscriptionEvent(ctx, events, projected) {
				return
			}
		case err, open := <-inner.Errors:
			if open {
				sendTurnSubscriptionError(errorsChannel, err)
			}
			return
		case <-ctx.Done():
			return
		}
	}
}

func sendTurnSubscriptionEvent(ctx context.Context, events chan<- TurnEvent, event TurnEvent) bool {
	select {
	case events <- event:
		return true
	case <-ctx.Done():
		return false
	}
}

func sendTurnSubscriptionError(errorsChannel chan<- error, err error) {
	if err == nil {
		return
	}
	select {
	case errorsChannel <- err:
	default:
	}
}

func turnEventsFromRunFeed(events []runfeed.Event) ([]TurnEvent, error) {
	result := make([]TurnEvent, 0, len(events))
	for _, event := range events {
		projected, err := turnEventFromRunFeed(event)
		if err != nil {
			return nil, err
		}
		result = append(result, projected)
	}
	return result, nil
}

func turnEventFromRunFeed(event runfeed.Event) (TurnEvent, error) {
	var envelope turnFeedEnvelope
	if len(event.Data) > 0 {
		if err := json.Unmarshal(event.Data, &envelope); err != nil {
			return TurnEvent{}, errors.Join(ErrConflict, err)
		}
	}
	return TurnEvent{
		Seq: event.Seq, TurnID: event.RunID, Type: event.Type,
		ItemID: envelope.ItemID, ItemKind: envelope.ItemKind,
		Delta: event.Delta, Message: event.Message, Data: append(json.RawMessage(nil), envelope.Data...),
		Status: event.Status, Terminal: event.Terminal, CreatedAt: event.CreatedAt,
	}, nil
}

func validTurnEventDraft(draft TurnEventDraft) bool {
	switch draft.Type {
	case EventTurnStarted, EventTurnWaitingInput, EventTurnPausedBudget, EventTurnPausedUser, EventTurnCompleted, EventTurnFailed, EventTurnCancelled:
		return draft.ItemID == "" && draft.ItemKind == ""
	case EventItemStarted, EventItemDelta, EventItemCompleted:
		return draft.ItemID != "" && validItemKind(draft.ItemKind)
	default:
		return false
	}
}

func turnEventTypeForItem(item Item) string {
	switch item.Status {
	case ItemCompleted, ItemFailed, ItemCancelled:
		return EventItemCompleted
	case ItemStarted, ItemWaiting:
		return EventItemStarted
	default:
		return EventItemStarted
	}
}

func itemLifecycleID(item Item) string {
	if parent := strings.TrimSpace(item.ParentItemID); parent != "" {
		return parent
	}
	return strings.TrimSpace(item.ID)
}

// TerminalFeedReady reports whether a terminal Turn may be synthesized from a
// durable Snapshot when retained live events are unavailable. Host-bound
// Assistant Messages must have their terminal child Item first so clients can
// never observe Turn completion ahead of the product projection commit.
func TerminalFeedReady(snapshot Snapshot) bool {
	if !terminalTurnStatus(snapshot.Turn.Status) {
		return false
	}
	startedID := hostOutputStartedMessageItemID(snapshot.Items)
	return startedID == "" || hostOutputLifecycleFinalized(snapshot.Items, startedID)
}

func hostOutputStartedMessageItemID(items []Item) string {
	for index := len(items) - 1; index >= 0; index-- {
		item := items[index]
		if item.Kind == ItemAgentMessage && item.Status == ItemStarted && strings.TrimSpace(item.ParentItemID) == "" && item.HostRef != nil {
			return item.ID
		}
	}
	return ""
}

func hostOutputLifecycleFinalized(items []Item, startedID string) bool {
	for _, item := range items {
		if item.Kind != ItemAgentMessage || strings.TrimSpace(item.ParentItemID) != startedID {
			continue
		}
		if item.Status == ItemCompleted || item.Status == ItemFailed || item.Status == ItemCancelled {
			return true
		}
	}
	return false
}

func appendItemFact(
	ctx context.Context,
	store Store,
	feed *TurnFeed,
	item Item,
) (Item, error) {
	createdItem, _, err := appendItemFactWithAdmission(ctx, store, feed, item)
	return createdItem, err
}

// This Store-provided fresh bit is the sole authority for exactly-once
// Start admission. A same-ID replay returns the original Item but can never
// authorize a second physical child dispatch.
func appendItemFactWithAdmission(
	ctx context.Context,
	store Store,
	feed *TurnFeed,
	item Item,
) (Item, bool, error) {
	createdItem, created, err := store.AppendItem(ctx, item)
	if err != nil || !created || feed == nil {
		return createdItem, created, err
	}
	publishItemFact(ctx, feed, createdItem)
	return createdItem, created, nil
}

func publishItemFact(ctx context.Context, feed *TurnFeed, item Item) {
	raw, marshalErr := json.Marshal(item)
	if marshalErr == nil {
		_, _ = feed.Publish(ctx, item.TurnID, TurnEventDraft{
			Type: turnEventTypeForItem(item), ItemID: itemLifecycleID(item), ItemKind: item.Kind,
			Data: raw, Status: string(item.Status),
		})
	}
}
