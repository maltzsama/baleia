package config

import (
	"cmp"
	"fmt"

	"github.com/maltzsama/baleia/internal/storage"
)

// coldS3Prefix names the settings of the store of the cold copies.
const coldS3Prefix = "BALEIA_COLD_S3"

// S3Override gives one kind of object a store or a credential of its own, so
// that the credential of the query results does not reach it. Every field is
// optional and falls back to its S3_* setting.
type S3Override struct {
	Bucket    string
	Endpoint  string
	Region    string
	UseSSL    string
	AccessKey string
	SecretKey string
}

// loadS3Override reads <prefix>_ENDPOINT, _REGION, _USE_SSL, _ACCESS_KEY and
// _SECRET_KEY. The bucket has its own setting per kind.
func loadS3Override(prefix string) S3Override {
	return S3Override{
		Endpoint:  getEnv(prefix+"_ENDPOINT", ""),
		Region:    getEnv(prefix+"_REGION", ""),
		UseSSL:    getEnv(prefix+"_USE_SSL", ""),
		AccessKey: getEnv(prefix+"_ACCESS_KEY", ""),
		SecretKey: getEnv(prefix+"_SECRET_KEY", ""),
	}
}

// ColdStorage is the object store of one cold bucket (ADR 0024).
func (c *Config) ColdStorage(bucket string) (storage.Options, error) {
	return c.overrideS3(coldS3Prefix, c.ColdS3, bucket)
}

func (c *Config) overrideS3(prefix string, o S3Override, bucket string) (storage.Options, error) {
	switch {
	case (o.AccessKey == "") != (o.SecretKey == ""):
		return storage.Options{}, fmt.Errorf("%[1]s_ACCESS_KEY and %[1]s_SECRET_KEY must be set together", prefix)
	// The S3_* credential is never sent to an endpoint it was not configured for.
	case o.Endpoint != "" && o.AccessKey == "":
		return storage.Options{}, fmt.Errorf("%[1]s_ENDPOINT needs its own %[1]s_ACCESS_KEY and %[1]s_SECRET_KEY", prefix)
	// A typo must not turn TLS off.
	case o.UseSSL != "" && o.UseSSL != "true" && o.UseSSL != "false":
		return storage.Options{}, fmt.Errorf("%s_USE_SSL must be true or false (got %q)", prefix, o.UseSSL)
	}
	out := storage.Options{
		Endpoint:  cmp.Or(o.Endpoint, c.S3Endpoint),
		AccessKey: cmp.Or(o.AccessKey, c.S3AccessKey),
		SecretKey: cmp.Or(o.SecretKey, c.S3SecretKey),
		Bucket:    bucket,
		Region:    cmp.Or(o.Region, c.S3Region),
		UseSSL:    c.S3UseSSL,
	}
	if o.UseSSL != "" {
		out.UseSSL = o.UseSSL == "true"
	}
	return out, nil
}

// validateStorage refuses a half-configured store before anything uses it.
func (c *Config) validateStorage() error {
	_, err := c.ColdStorage("")
	return err
}
