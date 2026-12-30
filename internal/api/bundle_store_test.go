package api

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"testing"

	"github.com/maltzsama/baleia/internal/datapolicy"
	"github.com/maltzsama/baleia/internal/storage"
	"github.com/maltzsama/baleia/internal/storage/s3test"
	"gorm.io/gorm"
)

func bundleTestClient(t *testing.T, endpoint, bucket string) *storage.S3Client {
	t.Helper()
	c, err := storage.New(storage.Options{Endpoint: endpoint, AccessKey: "a", SecretKey: "s", Bucket: bucket, Region: "r1"})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestDataPolicyPublisherUsesBundleStore(t *testing.T) {
	t.Parallel()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	s3 := bundleTestClient(t, "localhost:9000", "results")
	own := &datapolicy.FallbackStore{Primary: bundleTestClient(t, "localhost:9000", "bundles"), Legacy: s3}

	h := newDataPolicyHandlers(&core{store: &gorm.DB{}, s3: s3, bundles: own}, key)
	if h.publisher.Objects != datapolicy.ObjectStore(own) {
		t.Errorf("publisher writes to %T, want the bundle store", h.publisher.Objects)
	}
	h = newDataPolicyHandlers(&core{store: &gorm.DB{}, s3: s3}, key)
	if h.publisher.Objects != datapolicy.ObjectStore(s3) {
		t.Errorf("publisher writes to %T, want the results client", h.publisher.Objects)
	}
}

// TestObjectStorageStatusCoversBundleStore: a bundle store of its own that is
// unreachable shows in the object storage section.
func TestObjectStorageStatusCoversBundleStore(t *testing.T) {
	t.Parallel()
	up := s3test.New(t)
	s3 := bundleTestClient(t, up.URL, "results")
	status := func(bundles datapolicy.ObjectStore) SystemStatusSection {
		h := &OpsHandlers{core: &core{s3: s3, bundles: bundles}}
		return h.objectStorageStatusSection(context.Background())
	}

	if got := status(nil); got.Status != Ok {
		t.Fatalf("status without a bundle store = %v", got.Status)
	}
	reachable := &datapolicy.FallbackStore{Primary: bundleTestClient(t, up.URL, "bundles"), Legacy: s3}
	if got := status(reachable); got.Status != Ok {
		t.Errorf("status = %v, want ok", got.Status)
	}
	down := &datapolicy.FallbackStore{Primary: bundleTestClient(t, "127.0.0.1:1", "bundles"), Legacy: s3}
	if got := status(down); got.Status != Unknown {
		t.Errorf("status = %v with the bundle store down, want unknown", got.Status)
	}
}
