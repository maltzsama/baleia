package datapolicy

import (
	"context"
	"errors"
	"io"
	"testing"

	"github.com/maltzsama/baleia/internal/storage"
	"github.com/maltzsama/baleia/internal/storage/s3test"
)

// fallbackFixture is a split store over two buckets of an in-memory server.
func fallbackFixture(t *testing.T) (*s3test.Server, *FallbackStore) {
	t.Helper()
	fake := s3test.New(t)
	client := func(bucket string) *storage.S3Client {
		c, err := storage.New(storage.Options{
			Endpoint: fake.URL, AccessKey: bucket + "-access", SecretKey: "secret", Bucket: bucket, Region: "r1",
		})
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	return fake, &FallbackStore{Primary: client("bundles"), Legacy: client("results")}
}

func readAll(t *testing.T, s ObjectStore, key string) (string, error) {
	t.Helper()
	body, _, err := s.GetReader(context.Background(), key)
	if err != nil {
		return "", err
	}
	defer func() { _ = body.Close() }()
	data, err := io.ReadAll(body)
	return string(data), err
}

func TestFallbackStoreWritesOnlyToPrimary(t *testing.T) {
	t.Parallel()
	fake, s := fallbackFixture(t)
	if err := s.Put(context.Background(), "k", []byte("new"), bundleContentType); err != nil {
		t.Fatal(err)
	}
	if got, ok := fake.Object("bundles", "k"); !ok || string(got) != "new" {
		t.Errorf("primary object = %q, %v", got, ok)
	}
	if _, ok := fake.Object("results", "k"); ok {
		t.Error("the bundle was also written to the old location")
	}
}

func TestFallbackStoreReads(t *testing.T) {
	t.Parallel()
	t.Run("primary first", func(t *testing.T) {
		t.Parallel()
		fake, s := fallbackFixture(t)
		fake.Set("bundles", "k", []byte("new"))
		fake.Set("results", "k", []byte("old"))
		if got, err := readAll(t, s, "k"); err != nil || got != "new" {
			t.Errorf("read = %q, %v; want the primary object", got, err)
		}
	})
	t.Run("old location when not found", func(t *testing.T) {
		t.Parallel()
		fake, s := fallbackFixture(t)
		fake.Set("results", "k", []byte("old"))
		if got, err := readAll(t, s, "k"); err != nil || got != "old" {
			t.Errorf("read = %q, %v; want the old object", got, err)
		}
	})
	t.Run("missing from both", func(t *testing.T) {
		t.Parallel()
		_, s := fallbackFixture(t)
		if _, err := readAll(t, s, "k"); !errors.Is(err, storage.ErrNotFound) {
			t.Errorf("err = %v, want not found", err)
		}
	})
	t.Run("no fallback when the bucket is missing", func(t *testing.T) {
		t.Parallel()
		fake, s := fallbackFixture(t)
		fake.Set("results", "k", []byte("old"))
		fake.Remove("bundles")
		if got, err := readAll(t, s, "k"); err == nil || errors.Is(err, storage.ErrNotFound) {
			t.Errorf("read = %q, %v; want the missing bucket reported", got, err)
		}
	})
	t.Run("no fallback when refused", func(t *testing.T) {
		t.Parallel()
		fake, s := fallbackFixture(t)
		fake.Set("results", "k", []byte("old"))
		fake.Deny("bundles")
		if got, err := readAll(t, s, "k"); err == nil || errors.Is(err, storage.ErrNotFound) {
			t.Errorf("read = %q, %v; want the primary's refusal", got, err)
		}
		for _, r := range fake.Requests() {
			if r.Bucket == "results" {
				t.Errorf("the old location was read after a refusal: %+v", r)
			}
		}
	})
}
