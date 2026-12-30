package storage

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/minio/minio-go/v7"
)

// ResultPrefix holds every stored query result, and nothing else: it is the
// only part of the bucket Baleia lists and deletes. The same bucket may hold
// data policy bundles and cold copies of the history.
const ResultPrefix = "query-results/"

// deleteBatch is what one multi-object delete request takes.
const deleteBatch = 1000

// ErrNotAResult refuses a delete of anything outside ResultPrefix.
var ErrNotAResult = errors.New("s3 delete: not a stored result")

// ResultObject is one object under ResultPrefix.
type ResultObject struct {
	Key          string
	Size         int64
	LastModified time.Time
}

// ListResults calls fn for every object under ResultPrefix, reading the listing
// page by page. It stops at the first error of the store or of fn.
func (c *S3Client) ListResults(ctx context.Context, fn func(ResultObject) error) (err error) {
	ctx, span := tracer().Start(ctx, "s3.list")
	defer func() {
		c.metrics.Op("list", err, 0)
		endSpan(span, 0, err)
	}()
	// Cancelling stops the listing goroutine when fn gives up.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	for obj := range c.client.ListObjects(ctx, c.bucket, minio.ListObjectsOptions{Prefix: ResultPrefix, Recursive: true}) {
		if obj.Err != nil {
			return fmt.Errorf("s3 list: %w", obj.Err)
		}
		if err := fn(ResultObject{Key: obj.Key, Size: obj.Size, LastModified: obj.LastModified}); err != nil {
			return err
		}
	}
	// A cancelled listing closes the channel without an error.
	return ctx.Err()
}

// withoutURL drops the request URL from a transport failure: it can name the
// object, and object keys are not logged.
func withoutURL(err error) error {
	var u *url.Error
	if errors.As(err, &u) {
		return u.Err
	}
	return err
}

// isResult reports whether key names an object under ResultPrefix, with no
// segment a store backed by a file system could resolve out of it.
func isResult(key string) bool {
	return strings.HasPrefix(key, ResultPrefix) && len(key) > len(ResultPrefix) && path.Clean(key) == key
}

// DeleteResults deletes objects under ResultPrefix, in batches. A key outside
// it refuses the whole call before anything is deleted. failed names the
// objects that could not be deleted; the others are gone, and deleting one that
// is not there succeeds. On a versioned bucket the earlier versions stay.
func (c *S3Client) DeleteResults(ctx context.Context, keys []string) (failed []string, err error) {
	for _, k := range keys {
		if !isResult(k) {
			return keys, ErrNotAResult
		}
	}
	ctx, span := tracer().Start(ctx, "s3.delete")
	defer func() {
		c.metrics.Op("delete", err, 0)
		endSpan(span, 0, err)
	}()
	for start := 0; start < len(keys); start += deleteBatch {
		batch := keys[start:min(start+deleteBatch, len(keys))]
		objects := make(chan minio.ObjectInfo, len(batch))
		for _, k := range batch {
			objects <- minio.ObjectInfo{Key: k}
		}
		close(objects)
		var lost []string
		unknown := false
		// Drained to the end: the client blocks on an unread error.
		for e := range c.client.RemoveObjects(ctx, c.bucket, objects, minio.RemoveObjectsOptions{}) {
			if e.ObjectName == "" {
				unknown = true // the answer as a whole could not be read
			} else {
				lost = append(lost, e.ObjectName)
			}
			if err == nil {
				err = fmt.Errorf("s3 delete: %w", withoutURL(e.Err))
			}
		}
		if unknown {
			lost = batch
		}
		failed = append(failed, lost...)
	}
	return failed, err
}
