package harnessstore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	harness "github.com/orz-i/Gaoge-Agent-Runtime/go/agent-runtime-harness"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// RejectRetiredFacts prevents retired authority evidence from being silently reopened.
func RejectRetiredFacts(db *gorm.DB) error {
	rows, err := db.Model(&ItemRecord{}).Select("id", "parent_item_id", "payload_json").Rows()
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var item harness.Item
		var payload []byte
		if err := rows.Scan(&item.ID, &item.ParentItemID, &payload); err != nil {
			return err
		}
		item.Payload = payload
		if harness.IsRetiredAuthorityItem(item) {
			return fmt.Errorf("%w: retired Host execution facts; retain the original profile", harness.ErrConflict)
		}
	}
	return rows.Err()
}

func (store *Relational) AppendItem(ctx context.Context, value harness.Item) (harness.Item, bool, error) {
	if strings.TrimSpace(value.ID) == "" || strings.TrimSpace(value.TurnID) == "" {
		return harness.Item{}, false, harness.ErrInvalidRequest
	}
	outcome := itemAppendOutcome{}
	err := store.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return store.appendItemTx(tx, value, &outcome)
	})
	return outcome.item, outcome.created, err
}

type itemAppendOutcome struct {
	item    harness.Item
	created bool
}

func (store *Relational) appendItemTx(tx *gorm.DB, value harness.Item, outcome *itemAppendOutcome) error {
	// A committed ID can be replayed without taking the parent Turn lock.
	// New IDs must still serialize sequence allocation under that lock.
	existing, found, err := findItem(tx, value.ID)
	if err != nil {
		return err
	}
	if found {
		if !sameItem(existing, value) {
			return harness.ErrConflict
		}
		outcome.item = existing
		return nil
	}
	if err = store.lockTurn(tx, value.TurnID); err != nil {
		return err
	}
	if harness.IsRetiredAuthorityItem(value) || value.ParentItemID == harness.RootRetryTransitionParentItemID || strings.HasPrefix(value.ID, "hrootretry_") {
		return harness.ErrConflict
	}
	// The first lookup happened before the Turn lock. A competing append
	// may have committed while we waited; inspect the ID again before
	// reserving a new sequence number.
	existing, found, err = findItem(tx, value.ID)
	if err != nil {
		return err
	}
	if found {
		if !sameItem(existing, value) {
			return harness.ErrConflict
		}
		outcome.item = existing
		return nil
	}
	seq, err := nextItemSeq(tx, value.TurnID)
	if err != nil {
		return err
	}
	value.Seq = seq
	record, err := itemToRecord(value)
	if err != nil {
		return err
	}
	// Item IDs are global across Turns. Compare the winning row on replay.
	result := tx.Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "id"}}, DoNothing: true,
	}).Create(&record)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		existing, found, err = findItem(tx, value.ID)
		if err != nil {
			return err
		}
		if !found || !sameItem(existing, value) {
			return harness.ErrConflict
		}
		outcome.item = existing
		return nil
	}
	// Return the persisted JSON representation on both initial creation and
	// replay (an empty payload is stored as {}).
	value.Payload = json.RawMessage(record.PayloadJSON)
	outcome.item, outcome.created = value, true
	return nil
}

// GetItem resolves a single globally unique immutable Item using the
// existing primary-key index; no per-Turn materialization or extra schema.
func (store *Relational) GetItem(ctx context.Context, id string) (harness.Item, error) {
	id = strings.TrimSpace(id)
	if store == nil || store.db == nil || id == "" {
		return harness.Item{}, harness.ErrInvalidRequest
	}
	item, found, err := findItem(store.db.WithContext(ctx), id)
	if err != nil {
		return harness.Item{}, err
	}
	if !found {
		return harness.Item{}, harness.ErrNotFound
	}
	return item, nil
}

func (store *Relational) ListItems(ctx context.Context, turnID string, afterSeq uint64, limit int) ([]harness.Item, error) {
	turnID = strings.TrimSpace(turnID)
	if turnID == "" || limit < 0 {
		return nil, harness.ErrInvalidRequest
	}
	if limit == 0 || limit > 500 {
		limit = 500
	}
	var records []ItemRecord
	if err := store.db.WithContext(ctx).Where("turn_id = ? AND seq > ?", turnID, afterSeq).
		Order("seq ASC").Limit(limit).Find(&records).Error; err != nil {
		return nil, err
	}
	result := make([]harness.Item, len(records))
	for index, record := range records {
		value, err := itemFromRecord(record)
		if err != nil {
			return nil, err
		}
		result[index] = value
	}
	return result, nil
}

func nextItemSeq(tx *gorm.DB, turnID string) (uint64, error) {
	var maxSeq struct{ Value uint64 }
	err := tx.Model(&ItemRecord{}).Select("COALESCE(MAX(seq), 0) AS value").Where("turn_id = ?", turnID).Scan(&maxSeq).Error
	return maxSeq.Value + 1, err
}

func findItem(tx *gorm.DB, id string) (harness.Item, bool, error) {
	var record ItemRecord
	err := tx.Where("id = ?", id).Take(&record).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return harness.Item{}, false, nil
	}
	if err != nil {
		return harness.Item{}, false, err
	}
	value, err := itemFromRecord(record)
	return value, err == nil, err
}

func itemToRecord(value harness.Item) (ItemRecord, error) {
	if value.ID == "" || value.TurnID == "" || value.Seq == 0 {
		return ItemRecord{}, harness.ErrInvalidRequest
	}
	hostKind, hostID := "", ""
	if value.HostRef != nil {
		hostKind, hostID = value.HostRef.Kind, value.HostRef.ID
	}
	payload := itemPayloadJSON(value.Payload)
	if !json.Valid([]byte(payload)) {
		return ItemRecord{}, harness.ErrInvalidRequest
	}
	return ItemRecord{
		ID: value.ID, TurnID: value.TurnID, Seq: value.Seq, Kind: string(value.Kind), Status: string(value.Status),
		HostRefKind: hostKind, HostRefID: hostID, RunID: value.RunID, InvocationID: value.InvocationID, ParentItemID: value.ParentItemID,
		PayloadJSON: payload, CreatedAt: value.CreatedAt, UpdatedAt: value.UpdatedAt,
	}, nil
}

func itemFromRecord(value ItemRecord) (harness.Item, error) {
	result := harness.Item{
		ID: value.ID, TurnID: value.TurnID, Seq: value.Seq, Kind: harness.ItemKind(value.Kind), Status: harness.ItemStatus(value.Status),
		RunID: value.RunID, InvocationID: value.InvocationID, ParentItemID: value.ParentItemID, Payload: json.RawMessage(value.PayloadJSON),
		CreatedAt: value.CreatedAt, UpdatedAt: value.UpdatedAt,
	}
	if value.HostRefKind != "" || value.HostRefID != "" {
		result.HostRef = &harness.HostRef{Kind: value.HostRefKind, ID: value.HostRefID}
	}
	if !json.Valid(result.Payload) {
		return harness.Item{}, harness.ErrConflict
	}
	return result, nil
}

func sameItem(left, right harness.Item) bool {
	return left.ID == right.ID && left.TurnID == right.TurnID && left.Kind == right.Kind && left.Status == right.Status &&
		left.RunID == right.RunID && left.InvocationID == right.InvocationID && left.ParentItemID == right.ParentItemID &&
		itemPayloadJSON(left.Payload) == itemPayloadJSON(right.Payload) &&
		sameItemHostRef(left.HostRef, right.HostRef)
}

func itemPayloadJSON(payload json.RawMessage) string {
	value := strings.TrimSpace(string(payload))
	if value == "" {
		return `{}`
	}
	return value
}

func sameItemHostRef(left, right *harness.HostRef) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	return *left == *right
}
