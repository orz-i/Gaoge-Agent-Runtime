package transaction

import (
	"context"
	"encoding/json"

	"gorm.io/gorm"
)

// IDs binds a complete set as one parameter. Splitting a NOT IN predicate
// across batches would reject an ID that is present on another page.
func IDs(tx *gorm.DB, ids []string) *gorm.DB {
	if ids == nil {
		ids = []string{}
	}
	raw, _ := json.Marshal(ids)
	return tx.Session(&gorm.Session{NewDB: true}).Raw("SELECT value FROM jsonb_array_elements_text(CAST(? AS jsonb))", string(raw))
}

// DeleteIDs accepts only adapter-owned table and key names. Batching keeps
// the number of bind parameters bounded, including very large actor scopes.
func DeleteIDs(ctx context.Context, tx *gorm.DB, table, column string, ids []string) error {
	const batchSize = 512
	for len(ids) > 0 {
		n := min(len(ids), batchSize)
		if err := tx.WithContext(ctx).Exec("DELETE FROM "+table+" WHERE "+column+" IN ?", ids[:n]).Error; err != nil {
			return err
		}
		ids = ids[n:]
	}
	return nil
}
