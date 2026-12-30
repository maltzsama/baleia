package migrate

import (
	"context"
	"fmt"

	"github.com/maltzsama/baleia/internal/crypto"
	"github.com/maltzsama/baleia/internal/resultstore"
	"github.com/maltzsama/baleia/internal/store"
	"github.com/maltzsama/baleia/internal/store/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// resultKeyBatch is how many data keys one transaction re-seals: there is one
// per stored result, so they are not all taken at once.
const resultKeyBatch = 500

// ResultKeyRow is the sealed data key of one stored result.
type ResultKeyRow struct {
	ObjectKey string
	Enc       string
}

// ResultKeyStore is the storage the re-seal of the result keys reads and
// writes, valid inside one transaction.
type ResultKeyStore interface {
	// ListResultKeys returns up to limit rows after the object key after, in
	// its order, locked until the transaction ends.
	ListResultKeys(ctx context.Context, after string, limit int) ([]ResultKeyRow, error)
	UpdateResultKey(ctx context.Context, objectKey, enc string) error
}

// ResultKeysResult counts the outcomes. It names no object: object keys are not
// logged.
type ResultKeysResult struct {
	Resealed int
	Skipped  int // already under the current key
	Failed   int // could not be opened; left untouched
}

// MigrateResultKeys moves the data keys of stored results sealed under the
// previous key to the current one, a batch per call of inTx. It is idempotent,
// and rows it cannot open are counted and left as they are.
func MigrateResultKeys(ctx context.Context, inTx func(func(ResultKeyStore) error) error, kr *crypto.Keyring) (ResultKeysResult, error) {
	var res ResultKeysResult
	for after, more := "", true; more; {
		var batch ResultKeysResult
		var last string
		err := inTx(func(store ResultKeyStore) error {
			// A transaction the caller runs again starts from zero.
			batch, last = ResultKeysResult{}, after
			rows, err := store.ListResultKeys(ctx, after, resultKeyBatch)
			if err != nil {
				return fmt.Errorf("list result keys: %w", err)
			}
			more = len(rows) == resultKeyBatch
			for _, r := range rows {
				last = r.ObjectKey
				if kr.IsCurrent(r.Enc) {
					batch.Skipped++
					continue
				}
				enc, err := resultstore.Reseal(kr, r.ObjectKey, r.Enc)
				if err != nil {
					batch.Failed++
					continue
				}
				if err := store.UpdateResultKey(ctx, r.ObjectKey, enc); err != nil {
					return fmt.Errorf("update a result key: %w", err)
				}
				batch.Resealed++
			}
			return nil
		})
		if err != nil {
			return res, err
		}
		after = last
		res.Resealed += batch.Resealed
		res.Skipped += batch.Skipped
		res.Failed += batch.Failed
	}
	return res, nil
}

// NewResultKeyStore adapts a transaction to ResultKeyStore. It goes through
// GORM, so it runs on every backend. No value of its statements is logged.
func NewResultKeyStore(tx *gorm.DB) ResultKeyStore {
	return gormResultKeyStore{tx: store.HideValues(tx)}
}

type gormResultKeyStore struct{ tx *gorm.DB }

func (s gormResultKeyStore) ListResultKeys(ctx context.Context, after string, limit int) ([]ResultKeyRow, error) {
	var rows []model.QueryResultKey
	err := s.tx.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("object_key > ?", after).Order("object_key").Limit(limit).Find(&rows).Error
	if err != nil {
		return nil, err
	}
	out := make([]ResultKeyRow, len(rows))
	for i, r := range rows {
		out[i] = ResultKeyRow{ObjectKey: string(r.ObjectKey), Enc: string(r.KeyEnc)}
	}
	return out, nil
}

func (s gormResultKeyStore) UpdateResultKey(ctx context.Context, objectKey, enc string) error {
	return s.tx.WithContext(ctx).Model(&model.QueryResultKey{}).
		Where("object_key = ?", objectKey).Update("key_enc", enc).Error
}
