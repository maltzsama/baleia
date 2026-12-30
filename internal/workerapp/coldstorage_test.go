package workerapp

import (
	"context"
	"log/slog"
	"testing"

	"github.com/maltzsama/baleia/internal/config"
	"github.com/maltzsama/baleia/internal/storage/s3test"
)

// TestColdClientCredential: the cold copies use their own credential when one
// is set, and the results credential otherwise.
func TestColdClientCredential(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		override config.S3Override
		want     string
	}{
		"no cold credential": {want: "results-access"},
		"cold credential": {
			override: config.S3Override{AccessKey: "cold-access", SecretKey: "cold-secret"},
			want:     "cold-access",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fake := s3test.New(t)
			cfg := &config.Config{
				S3Endpoint: fake.URL, S3AccessKey: "results-access", S3SecretKey: "results-secret",
				S3Bucket: "results", S3Region: "r1", ColdS3: tc.override,
			}
			cold, err := coldClient(cfg, "cold", slog.New(slog.DiscardHandler))
			if err != nil {
				t.Fatal(err)
			}
			if err := cold.Put(context.Background(), "audit/day", []byte("rows"), "text/plain"); err != nil {
				t.Fatal(err)
			}
			for _, r := range fake.Requests() {
				if r.AccessKey != tc.want || r.Bucket != "cold" {
					t.Errorf("request %+v, want credential %q on bucket cold", r, tc.want)
				}
			}
			if got, ok := fake.Object("cold", "audit/day"); !ok || string(got) != "rows" {
				t.Errorf("cold object = %q, %v", got, ok)
			}
		})
	}
}
