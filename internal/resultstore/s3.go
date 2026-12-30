package resultstore

import (
	"context"

	"github.com/maltzsama/baleia/internal/storage"
)

// S3 adapts the storage client to ObjectStore.
func S3(c *storage.S3Client) ObjectStore { return s3Objects{c} }

type s3Objects struct{ *storage.S3Client }

func (s s3Objects) ReaderAt(ctx context.Context, key string) (ObjectReader, error) {
	r, err := s.NewReaderAt(ctx, key)
	if err != nil {
		return nil, err
	}
	return r, nil
}
