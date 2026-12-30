package resultstore

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/maltzsama/baleia/internal/storage"
)

// purgeBatch is how many keys or objects one delete takes.
const purgeBatch = 1000

// PurgeStats counts what a retention pass removed.
type PurgeStats struct {
	Keys    int
	Objects int
	Bytes   int64
	// Failed counts the expired objects the store would not delete.
	Failed int
	// DeleteError is the first of those failures.
	DeleteError error `json:"-"`
	// More reports that the pass stopped at its limit, with objects left.
	More bool
}

var errLimit = errors.New("resultstore: pass limit reached")

// Purge deletes what was stored before cutoff. The data keys go first, so the
// results are unreadable at once even if the objects cannot be deleted; then
// the objects, by their age in the store, which covers those with no key: of
// failed uploads and from before encryption. An object that cannot be deleted
// does not stop the others. The pass stops after about limit objects, and a
// later one continues: what was deleted is no longer listed. progress is called
// as it goes.
func (s *Store) Purge(ctx context.Context, cutoff time.Time, limit int, progress func(PurgeStats)) (PurgeStats, error) {
	var st PurgeStats
	var keyErr error
	for {
		n, err := s.keys.DeleteResultKeysBefore(ctx, cutoff, purgeBatch)
		st.Keys += n
		progress(st)
		if err != nil {
			keyErr = fmt.Errorf("resultstore: delete expired data keys: %w", err)
		}
		if err != nil || n < purgeBatch {
			break
		}
	}

	var batch []string
	sizes := map[string]int64{}
	var expired int64
	flush := func() {
		if len(batch) == 0 {
			return
		}
		failed, err := s.objects.DeleteResults(ctx, batch)
		for _, k := range failed {
			expired -= sizes[k]
		}
		st.Objects += len(batch) - len(failed)
		st.Bytes += expired
		st.Failed += len(failed)
		if st.DeleteError == nil {
			st.DeleteError = err
		}
		batch, expired = batch[:0], 0
		clear(sizes)
		progress(st)
	}
	listed := 0
	err := s.objects.ListResults(ctx, func(o storage.ResultObject) error {
		if listed++; listed%purgeBatch == 0 {
			progress(st)
		}
		if !o.LastModified.Before(cutoff) {
			return nil
		}
		batch, sizes[o.Key] = append(batch, o.Key), o.Size
		expired += o.Size
		if len(batch) == purgeBatch || st.Objects+len(batch) >= limit {
			flush()
		}
		if st.Objects >= limit {
			st.More = true
			return errLimit
		}
		return nil
	})
	flush()
	if errors.Is(err, errLimit) {
		err = nil
	} else if err != nil {
		err = fmt.Errorf("resultstore: list stored results: %w", err)
	}
	return st, errors.Join(keyErr, err)
}
