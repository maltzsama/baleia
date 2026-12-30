package config

import (
	"strings"
	"testing"

	"github.com/maltzsama/baleia/internal/storage"
)

// setStorageEnv clears every object storage setting and sets the given ones
// over a fixed S3_* store.
func setStorageEnv(t *testing.T, env map[string]string) {
	t.Helper()
	for _, prefix := range []string{coldS3Prefix, dataPolicyS3Prefix} {
		for _, suffix := range []string{"_ENDPOINT", "_REGION", "_USE_SSL", "_ACCESS_KEY", "_SECRET_KEY", "_BUCKET"} {
			t.Setenv(prefix+suffix, "")
		}
	}
	t.Setenv("S3_ENDPOINT", "results.example.test")
	t.Setenv("S3_ACCESS_KEY", "results-access")
	t.Setenv("S3_SECRET_KEY", "results-secret")
	t.Setenv("S3_BUCKET", "results")
	t.Setenv("S3_REGION", "r1")
	t.Setenv("S3_USE_SSL", "true")
	for k, v := range env {
		t.Setenv(k, v)
	}
}

//nolint:paralleltest // the settings are read from the environment
func TestColdStorage(t *testing.T) {
	inherited := storage.Options{
		Endpoint: "results.example.test", AccessKey: "results-access", SecretKey: "results-secret",
		Bucket: "cold", Region: "r1", UseSSL: true,
	}
	for name, tc := range map[string]struct {
		env     map[string]string
		want    storage.Options
		refused string
	}{
		"unset falls back to S3_*": {want: inherited},
		"own credential on the same store": {
			env: map[string]string{"BALEIA_COLD_S3_ACCESS_KEY": "cold-access", "BALEIA_COLD_S3_SECRET_KEY": "cold-secret"},
			want: storage.Options{
				Endpoint: "results.example.test", AccessKey: "cold-access", SecretKey: "cold-secret",
				Bucket: "cold", Region: "r1", UseSSL: true,
			},
		},
		"own store": {
			env: map[string]string{
				"BALEIA_COLD_S3_ENDPOINT": "cold.example.test", "BALEIA_COLD_S3_REGION": "r2",
				"BALEIA_COLD_S3_USE_SSL": "false", "BALEIA_COLD_S3_ACCESS_KEY": "cold-access",
				"BALEIA_COLD_S3_SECRET_KEY": "cold-secret",
			},
			want: storage.Options{
				Endpoint: "cold.example.test", AccessKey: "cold-access", SecretKey: "cold-secret",
				Bucket: "cold", Region: "r2",
			},
		},
		"access key alone": {
			env:     map[string]string{"BALEIA_COLD_S3_ACCESS_KEY": "cold-access"},
			refused: "must be set together",
		},
		"secret key alone": {
			env:     map[string]string{"BALEIA_COLD_S3_SECRET_KEY": "cold-secret"},
			refused: "must be set together",
		},
		"endpoint without its own credential": {
			env:     map[string]string{"BALEIA_COLD_S3_ENDPOINT": "cold.example.test"},
			refused: "needs its own",
		},
		"unreadable TLS setting": {
			env:     map[string]string{"BALEIA_COLD_S3_USE_SSL": "yes"},
			refused: "must be true or false",
		},
	} {
		t.Run(name, func(t *testing.T) {
			setStorageEnv(t, tc.env)
			c := Load()
			got, err := c.ColdStorage("cold")
			verr := c.validateStorage()
			if tc.refused != "" {
				for _, err := range []error{err, verr} {
					if err == nil || !strings.Contains(err.Error(), tc.refused) {
						t.Fatalf("err = %v, want one saying %q", err, tc.refused)
					}
					for _, secret := range []string{"cold-access", "cold-secret", "results-secret"} {
						if strings.Contains(err.Error(), secret) {
							t.Errorf("error holds a credential: %v", err)
						}
					}
				}
				return
			}
			if err != nil || verr != nil {
				t.Fatalf("ColdStorage: %v, validate: %v", err, verr)
			}
			if got != tc.want {
				t.Errorf("ColdStorage = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestValidateRefusesHalfConfiguredStore(t *testing.T) {
	setStorageEnv(t, map[string]string{"BALEIA_COLD_S3_ACCESS_KEY": "cold-access"})
	t.Setenv("JWT_SECRET", strings.Repeat("j", MinJWTSecretLen))
	if err := Load().Validate(); err == nil || !strings.Contains(err.Error(), "BALEIA_COLD_S3_SECRET_KEY") {
		t.Fatalf("Validate = %v, want the half-configured cold store refused", err)
	}
}

//nolint:paralleltest // the settings are read from the environment
func TestDataPolicyStorage(t *testing.T) {
	inherited := storage.Options{
		Endpoint: "results.example.test", AccessKey: "results-access", SecretKey: "results-secret",
		Bucket: "results", Region: "r1", UseSSL: true,
	}
	with := func(f func(*storage.Options)) storage.Options {
		o := inherited
		f(&o)
		return o
	}
	for name, tc := range map[string]struct {
		env      map[string]string
		want     storage.Options
		separate bool
		refused  string
	}{
		"unset": {want: inherited},
		"own bucket": {
			env:  map[string]string{"BALEIA_DATA_POLICY_S3_BUCKET": "bundles"},
			want: with(func(o *storage.Options) { o.Bucket = "bundles" }), separate: true,
		},
		"own credential": {
			env:      map[string]string{"BALEIA_DATA_POLICY_S3_ACCESS_KEY": "p-access", "BALEIA_DATA_POLICY_S3_SECRET_KEY": "p-secret"},
			want:     with(func(o *storage.Options) { o.AccessKey, o.SecretKey = "p-access", "p-secret" }),
			separate: true,
		},
		"the cold settings do not reach the bundles": {
			env:  map[string]string{"BALEIA_COLD_S3_ACCESS_KEY": "cold-access", "BALEIA_COLD_S3_SECRET_KEY": "cold-secret"},
			want: inherited,
		},
		"access key alone": {
			env:     map[string]string{"BALEIA_DATA_POLICY_S3_ACCESS_KEY": "p-access"},
			refused: "BALEIA_DATA_POLICY_S3_SECRET_KEY must be set together",
		},
		"endpoint without its own credential": {
			env:     map[string]string{"BALEIA_DATA_POLICY_S3_ENDPOINT": "p.example.test"},
			refused: "BALEIA_DATA_POLICY_S3_ENDPOINT needs its own",
		},
	} {
		t.Run(name, func(t *testing.T) {
			setStorageEnv(t, tc.env)
			c := Load()
			got, separate, err := c.DataPolicyStorage()
			if tc.refused != "" {
				if verr := c.validateStorage(); err == nil || verr == nil || !strings.Contains(verr.Error(), tc.refused) {
					t.Fatalf("err = %v, validate = %v; want %q", err, verr, tc.refused)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want || separate != tc.separate {
				t.Errorf("DataPolicyStorage = %+v, %v; want %+v, %v", got, separate, tc.want, tc.separate)
			}
		})
	}
}
