package config

import (
	"strings"
	"testing"

	"github.com/maltzsama/baleia/internal/storage"
)

// TestColdCopiesOutsideResults: result retention deletes by age everything
// under the result prefix, so no cold copy may be written there.
//
//nolint:paralleltest // t.Setenv
func TestColdCopiesOutsideResults(t *testing.T) {
	for name, env := range map[string]map[string]string{
		"audit copies": {"BALEIA_AUDIT_COLD_BUCKET": "baleia", "BALEIA_AUDIT_COLD_PREFIX": "query-results"},
		"the same endpoint written another way": {
			"BALEIA_AUDIT_COLD_BUCKET": "baleia", "BALEIA_AUDIT_COLD_PREFIX": "query-results",
			"S3_ENDPOINT": "s3.example.com", "BALEIA_COLD_S3_ENDPOINT": "http://S3.example.com:80/",
			"BALEIA_COLD_S3_ACCESS_KEY": "a", "BALEIA_COLD_S3_SECRET_KEY": "s",
		},
		"history copies": {"BALEIA_QUERY_HISTORY_COLD_BUCKET": "b", "S3_BUCKET": "b", "BALEIA_QUERY_HISTORY_COLD_PREFIX": "/query-results/history/"},
	} {
		t.Run(name, func(t *testing.T) {
			if err := validate(loadWith(t, env)); err == nil || !strings.Contains(err.Error(), "query-results") {
				t.Errorf("%v: %v", env, err)
			}
		})
	}
	for name, env := range map[string]map[string]string{
		"another bucket": {"BALEIA_AUDIT_COLD_BUCKET": "cold", "BALEIA_AUDIT_COLD_PREFIX": "query-results"},
		"the same bucket name on another endpoint": {
			"BALEIA_AUDIT_COLD_BUCKET": "baleia", "BALEIA_AUDIT_COLD_PREFIX": "query-results",
			"BALEIA_COLD_S3_ENDPOINT": "cold.example.com", "BALEIA_COLD_S3_ACCESS_KEY": "a", "BALEIA_COLD_S3_SECRET_KEY": "s",
		},
		"another prefix": {"BALEIA_AUDIT_COLD_BUCKET": "baleia", "BALEIA_AUDIT_COLD_PREFIX": "query-results-audit"},
	} {
		t.Run(name, func(t *testing.T) {
			if err := validate(loadWith(t, env)); err != nil {
				t.Error(err)
			}
		})
	}
}

func TestResultPrefixMatchesStorage(t *testing.T) {
	t.Parallel()
	if strings.TrimSuffix(storage.ResultPrefix, "/") != resultPrefix {
		t.Fatalf("config guards %q, storage deletes under %q", resultPrefix, storage.ResultPrefix)
	}
}
