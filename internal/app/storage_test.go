package app

import (
	"context"
	"io"
	"log/slog"
	"testing"

	"github.com/maltzsama/baleia/internal/config"
	"github.com/maltzsama/baleia/internal/storage"
	"github.com/maltzsama/baleia/internal/storage/s3test"
)

// bundleFixture builds the results client and the bundle store of cfg over an
// in-memory server.
func bundleFixture(t *testing.T, override config.S3Override) (*s3test.Server, *storage.S3Client, func()) {
	t.Helper()
	fake := s3test.New(t)
	cfg := &config.Config{
		S3Endpoint: fake.URL, S3AccessKey: "results-access", S3SecretKey: "results-secret",
		S3Bucket: "results", S3Region: "r1", DataPolicyS3: override,
	}
	results, err := storage.New(storage.Options{
		Endpoint: cfg.S3Endpoint, AccessKey: cfg.S3AccessKey, SecretKey: cfg.S3SecretKey,
		Bucket: cfg.S3Bucket, Region: cfg.S3Region,
	})
	if err != nil {
		t.Fatal(err)
	}
	bundles, err := newBundleStore(cfg, results, slog.New(slog.DiscardHandler), nil)
	if err != nil {
		t.Fatal(err)
	}
	// use writes a bundle and reads one that only the results bucket has.
	use := func() {
		t.Helper()
		if err := bundles.Put(context.Background(), "new", []byte("n"), "application/gzip"); err != nil {
			t.Fatal(err)
		}
		fake.Set("results", "old", []byte("o"))
		body, _, err := bundles.GetReader(context.Background(), "old")
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = body.Close() }()
		if data, err := io.ReadAll(body); err != nil || string(data) != "o" {
			t.Errorf("old bundle = %q, %v", data, err)
		}
	}
	return fake, results, use
}

func TestNewBundleStore(t *testing.T) {
	t.Parallel()
	t.Run("nothing configured keeps the results client", func(t *testing.T) {
		t.Parallel()
		cfg := &config.Config{S3Endpoint: "localhost:9000", S3Bucket: "results"}
		results, err := storage.New(storage.Options{Endpoint: cfg.S3Endpoint, Bucket: cfg.S3Bucket})
		if err != nil {
			t.Fatal(err)
		}
		bundles, err := newBundleStore(cfg, results, nil, nil)
		if err != nil || bundles != results {
			t.Fatalf("newBundleStore = %v, %v; want the results client itself", bundles, err)
		}
	})
	t.Run("own bucket and credential", func(t *testing.T) {
		t.Parallel()
		fake, _, use := bundleFixture(t, config.S3Override{Bucket: "bundles", AccessKey: "policy-access", SecretKey: "policy-secret"})
		use()
		if _, ok := fake.Object("results", "new"); ok {
			t.Error("the bundle was written to the results bucket")
		}
		want := map[string]string{"bundles": "policy-access", "results": "results-access"}
		for _, r := range fake.Requests() {
			if r.AccessKey != want[r.Bucket] {
				t.Errorf("request %+v, want credential %q", r, want[r.Bucket])
			}
		}
		if _, ok := fake.Object("bundles", "new"); !ok {
			t.Error("the bundle is not in the bundle bucket")
		}
	})
	t.Run("half a credential", func(t *testing.T) {
		t.Parallel()
		cfg := &config.Config{DataPolicyS3: config.S3Override{AccessKey: "policy-access"}}
		if _, err := newBundleStore(cfg, nil, nil, nil); err == nil {
			t.Fatal("newBundleStore accepted an access key without its secret key")
		}
	})
}
