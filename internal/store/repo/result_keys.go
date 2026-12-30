package repo

import (
	"context"
	"time"

	"github.com/maltzsama/baleia/internal/store"
	"github.com/maltzsama/baleia/internal/store/model"
	"gorm.io/gorm"
)

// resultKeys is the connection the data keys go through: neither the sealed
// keys nor the object keys are written to a log.
func (r *Repo) resultKeys(ctx context.Context) *gorm.DB {
	return store.HideValues(r.Users.db).WithContext(ctx)
}

// InsertResultKey saves the sealed data key of a stored result object.
func (r *Repo) InsertResultKey(ctx context.Context, objectKey, sealed string, createdAt time.Time) error {
	return r.resultKeys(ctx).Create(&model.QueryResultKey{
		ObjectKey: model.Text(objectKey), KeyEnc: model.Text(sealed), CreatedAt: createdAt.UTC(),
	}).Error
}

// ResultKey returns the sealed data key of an object; found is false when it
// has none.
func (r *Repo) ResultKey(ctx context.Context, objectKey string) (sealed string, found bool, err error) {
	var rows []model.QueryResultKey
	err = r.resultKeys(ctx).Where("object_key = ?", objectKey).Limit(1).Find(&rows).Error
	if err != nil || len(rows) == 0 {
		return "", false, err
	}
	return string(rows[0].KeyEnc), true, nil
}

// DeleteResultKeys deletes the data keys of the objects; a missing one is not
// an error.
func (r *Repo) DeleteResultKeys(ctx context.Context, objectKeys []string) error {
	if len(objectKeys) == 0 {
		return nil
	}
	return r.resultKeys(ctx).Where("object_key IN ?", objectKeys).Delete(&model.QueryResultKey{}).Error
}

// DeleteResultKeysBefore deletes up to limit data keys created before cutoff,
// oldest first, and returns how many. Selecting and then deleting by key is
// the same on every backend.
func (r *Repo) DeleteResultKeysBefore(ctx context.Context, cutoff time.Time, limit int) (int, error) {
	var keys []string
	err := r.resultKeys(ctx).Model(&model.QueryResultKey{}).
		Where("created_at < ?", cutoff.UTC()).Order("created_at").Limit(limit).
		Pluck("object_key", &keys).Error
	if err != nil || len(keys) == 0 {
		return 0, err
	}
	if err := r.DeleteResultKeys(ctx, keys); err != nil {
		return 0, err
	}
	return len(keys), nil
}
