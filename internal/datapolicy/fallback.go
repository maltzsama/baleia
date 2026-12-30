package datapolicy

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/maltzsama/baleia/internal/storage"
)

// FallbackStore keeps the bundles in a store of their own and still reads the
// ones published before it was configured from where they were. Without that,
// turning the setting on would leave OPA with no bundle until the next
// publish, its lease would lapse and every user would be denied. OPA verifies
// each bundle's signature, so a bundle read from Legacy cannot inject a policy
// that Baleia did not sign.
type FallbackStore struct {
	// Primary takes every write and is read first.
	Primary ObjectStore
	// Legacy is only read, and only for what Primary does not have.
	Legacy ObjectStore
}

// Put writes to Primary alone.
func (s *FallbackStore) Put(ctx context.Context, key string, data []byte, contentType string) error {
	return s.Primary.Put(ctx, key, data, contentType)
}

// GetReader reads from Primary, and from Legacy when Primary says the object
// does not exist. Any other failure is returned: an unreachable, refused or
// missing store must not be hidden behind an older object.
func (s *FallbackStore) GetReader(ctx context.Context, key string) (io.ReadCloser, string, error) {
	body, contentType, err := s.Primary.GetReader(ctx, key)
	if !errors.Is(err, storage.ErrNotFound) {
		return body, contentType, err
	}
	// S3 answers a missing object and a missing bucket alike, so the bucket
	// is checked before the object is looked for elsewhere.
	if err := s.Health(ctx); err != nil {
		return nil, "", fmt.Errorf("bundle store: %w", err)
	}
	return s.Legacy.GetReader(ctx, key)
}

// Health checks Primary; Legacy is the query results store, checked as such.
func (s *FallbackStore) Health(ctx context.Context) error {
	if h, ok := s.Primary.(interface{ Health(context.Context) error }); ok {
		return h.Health(ctx)
	}
	return nil
}
