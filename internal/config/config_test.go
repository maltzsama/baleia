package config

import (
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"
)

func TestValidateRejectsInsecureJWTSecret(t *testing.T) {
	t.Parallel()
	for _, secret := range []string{"", DefaultJWTSecret, "short"} {
		c := &Config{JWTSecret: secret}
		if err := c.Validate(); err == nil {
			t.Fatalf("Validate accepted insecure JWT_SECRET %q", secret)
		}
	}
}

func TestValidateAcceptsCustomJWTSecret(t *testing.T) {
	t.Parallel()
	c := &Config{JWTSecret: "a-long-random-value-not-the-default"}
	if err := c.Validate(); err != nil {
		t.Fatalf("Validate rejected a custom secret: %v", err)
	}
}

func TestValidateEncryptionKeys(t *testing.T) {
	t.Parallel()
	const jwt = "a-long-random-value-not-the-default"
	key := "k-0123456789abcdef0123456789abcdef"
	cases := []struct {
		name string
		cfg  Config
		ok   bool
	}{
		{"unset is allowed (fresh install)", Config{JWTSecret: jwt}, true},
		{"valid", Config{JWTSecret: jwt, EncryptionKey: key}, true},
		{"valid with previous", Config{JWTSecret: jwt, EncryptionKey: key, EncryptionKeyPrevious: key + "-old"}, true},
		{"too short", Config{JWTSecret: jwt, EncryptionKey: "short"}, false},
		{"equals the JWT secret", Config{JWTSecret: key, EncryptionKey: key}, false},
		{"previous without current", Config{JWTSecret: jwt, EncryptionKeyPrevious: key}, false},
		{"previous too short", Config{JWTSecret: jwt, EncryptionKey: key, EncryptionKeyPrevious: "short"}, false},
	}
	for _, tc := range cases {
		err := tc.cfg.Validate()
		if (err == nil) != tc.ok {
			t.Errorf("%s: Validate() = %v, want ok=%v", tc.name, err, tc.ok)
		}
	}
}

func TestValidateRegistryKey(t *testing.T) {
	t.Parallel()
	const jwt = "a-long-random-value-not-the-default"
	key := "r-0123456789abcdef0123456789abcdef"
	cases := []struct {
		name string
		cfg  Config
		ok   bool
	}{
		{"unset is allowed (Phase A)", Config{JWTSecret: jwt}, true},
		{"valid", Config{JWTSecret: jwt, RegistryKey: key}, true},
		{"valid with previous", Config{JWTSecret: jwt, RegistryKey: key, RegistryKeyPrevious: key + "-old"}, true},
		{"too short", Config{JWTSecret: jwt, RegistryKey: "short"}, false},
		{"equals the JWT secret", Config{JWTSecret: key, RegistryKey: key}, false},
		{"equals the encryption key", Config{JWTSecret: jwt, EncryptionKey: key, RegistryKey: key}, false},
		{"previous without current", Config{JWTSecret: jwt, RegistryKeyPrevious: key}, false},
		{"previous too short", Config{JWTSecret: jwt, RegistryKey: key, RegistryKeyPrevious: "short"}, false},
	}
	for _, tc := range cases {
		err := tc.cfg.Validate()
		if (err == nil) != tc.ok {
			t.Errorf("%s: Validate() = %v, want ok=%v", tc.name, err, tc.ok)
		}
	}
}

//nolint:paralleltest // t.Setenv: the environment is process-wide.
func TestConfig_TokenTTLDefaults(t *testing.T) {
	// A Config built without Load still gets safe defaults.
	c := &Config{}
	if got := c.AccessTTL(); got != DefaultAccessTokenTTL {
		t.Errorf("AccessTTL() = %s, want %s", got, DefaultAccessTokenTTL)
	}
	if got := c.RefreshTTL(); got != DefaultRefreshTokenTTL {
		t.Errorf("RefreshTTL() = %s, want %s", got, DefaultRefreshTokenTTL)
	}
	if got := c.ResetTTL(); got != DefaultResetTokenTTL {
		t.Errorf("ResetTTL() = %s, want %s", got, DefaultResetTokenTTL)
	}
	if got := c.PasswordCost(); got != DefaultBcryptCost {
		t.Errorf("PasswordCost() = %d, want %d", got, DefaultBcryptCost)
	}

	// Defaults are 15m / 30d / 30m / 12 when the environment leaves them unset.
	for _, key := range []string{
		"BALEIA_ACCESS_TOKEN_TTL", "BALEIA_REFRESH_TOKEN_TTL",
		"BALEIA_RESET_TOKEN_TTL", "BALEIA_BCRYPT_COST",
	} {
		t.Setenv(key, "")
	}
	loaded := Load()
	if loaded.AccessTTL() != 15*time.Minute {
		t.Errorf("default access TTL = %s, want 15m", loaded.AccessTTL())
	}
	if loaded.RefreshTTL() != 30*24*time.Hour {
		t.Errorf("default refresh TTL = %s, want 30d", loaded.RefreshTTL())
	}
	if loaded.ResetTTL() != 30*time.Minute {
		t.Errorf("default reset TTL = %s, want 30m", loaded.ResetTTL())
	}
	if loaded.PasswordCost() != 12 {
		t.Errorf("default bcrypt cost = %d, want 12", loaded.PasswordCost())
	}
}

func TestConfig_BcryptCostMin(t *testing.T) {
	t.Parallel()
	const jwt = "a-long-random-value-not-the-default"
	for _, cost := range []int{9, 32} {
		if err := (&Config{JWTSecret: jwt, BcryptCost: cost}).Validate(); err == nil {
			t.Errorf("Validate accepted bcrypt cost %d", cost)
		}
	}
	for _, cost := range []int{0, MinBcryptCost, DefaultBcryptCost, MaxBcryptCost} {
		if err := (&Config{JWTSecret: jwt, BcryptCost: cost}).Validate(); err != nil {
			t.Errorf("Validate rejected bcrypt cost %d: %v", cost, err)
		}
	}
}

func TestMetadataSyncEvery(t *testing.T) {
	t.Parallel()
	for in, want := range map[time.Duration]time.Duration{0: DefaultMetadataSyncInterval, 30 * time.Minute: 30 * time.Minute} {
		if got := (&Config{MetadataSyncInterval: in}).MetadataSyncEvery(); got != want {
			t.Errorf("%s -> %s, want %s", in, got, want)
		}
	}
	const jwt = "a-long-random-value-not-the-default"
	for _, bad := range []time.Duration{-time.Minute, time.Minute} {
		if err := (&Config{JWTSecret: jwt, MetadataSyncInterval: bad}).Validate(); err == nil {
			t.Errorf("Validate accepted interval %s", bad)
		}
	}
}

// TestPolarisDefaultCredentials: the polaris fallback needs both values.
func TestPolarisDefaultCredentials(t *testing.T) {
	t.Parallel()
	if got := (&Config{PolarisClientID: "id"}).PolarisDefaultCredentials(); got != nil {
		t.Fatalf("only the id: %v, want nil", got)
	}
	got := (&Config{PolarisClientID: "id", PolarisClientSecret: "s"}).PolarisDefaultCredentials()
	if got["client_id"] != "id" || got["client_secret"] != "s" {
		t.Fatalf("got %v", got)
	}
}

// TestConfig_SlogLevel: BALEIA_LOG_LEVEL takes the slog level names, in any
// case, and anything else fails Validate (#379).
func TestConfig_SlogLevel(t *testing.T) {
	t.Parallel()
	for raw, want := range map[string]slog.Level{"debug": slog.LevelDebug, "info": slog.LevelInfo, "WARN": slog.LevelWarn, "error": slog.LevelError} {
		if got, err := (&Config{LogLevel: raw}).SlogLevel(); err != nil || got != want {
			t.Errorf("SlogLevel(%q) = %v, %v; want %v", raw, got, err, want)
		}
	}
	if _, err := (&Config{LogLevel: "verbose"}).SlogLevel(); err == nil {
		t.Error("SlogLevel accepted verbose")
	}
	c := Load()
	c.JWTSecret = strings.Repeat("s", 40)
	c.LogLevel = "verbose"
	if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "BALEIA_LOG_LEVEL") {
		t.Errorf("Validate = %v, want a BALEIA_LOG_LEVEL error", err)
	}
}

// TestConfig_TrinoEventsToken: the query events endpoint (#406) takes a
// token as long as the JWT secret, or none.
func TestConfig_TrinoEventsToken(t *testing.T) {
	t.Parallel()
	base := Config{JWTSecret: strings.Repeat("s", MinJWTSecretLen)}
	short, long := base, base
	short.TrinoEventsToken = "short"
	long.TrinoEventsToken = strings.Repeat("t", MinJWTSecretLen)
	if err := short.Validate(); err == nil || !strings.Contains(err.Error(), "BALEIA_TRINO_EVENTS_TOKEN") {
		t.Errorf("short token = %v, want a BALEIA_TRINO_EVENTS_TOKEN error", err)
	}
	if err := long.Validate(); err != nil {
		t.Errorf("long token = %v", err)
	}
	if err := base.Validate(); err != nil {
		t.Errorf("no token = %v", err)
	}
}

// TestConfig_TrinoPassword (#646): a password needs HTTPS and the keyring.
func TestConfig_TrinoPassword(t *testing.T) {
	t.Parallel()
	base := Config{JWTSecret: strings.Repeat("s", MinJWTSecretLen), TrinoURL: "https://trino:8443", TrinoPassword: "pw", EncryptionKey: strings.Repeat("k", MinEncryptionKeyLen)}
	plain, noKey := base, base
	plain.TrinoURL = "http://trino:8080"
	noKey.EncryptionKey = ""
	for name, c := range map[string]Config{"http": plain, "no keyring": noKey} {
		if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "BALEIA_TRINO_PASSWORD") {
			t.Errorf("%s = %v, want a BALEIA_TRINO_PASSWORD error", name, err)
		}
	}
	if err := base.Validate(); err != nil {
		t.Errorf("https with keyring = %v", err)
	}
}

func TestConfig_TrinoPasswordNeedsHost(t *testing.T) {
	t.Parallel()
	c := Config{JWTSecret: strings.Repeat("s", MinJWTSecretLen), TrinoURL: "https://", TrinoPassword: "pw", EncryptionKey: strings.Repeat("k", MinEncryptionKeyLen)}
	if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "BALEIA_TRINO_PASSWORD") {
		t.Errorf("no host = %v", err)
	}
}

func TestCatalogScopeEnforced(t *testing.T) {
	t.Parallel()
	cases := []struct {
		version string
		want    bool
	}{
		{"0.10.0", false},
		{"0.10.1", false},
		{"0.10.2", true},
		{"0.10.2+trino484", true},
		{"0.11.0", true},
		{"1.0.0", true},
	}
	for _, tc := range cases {
		c := &Config{PluginVersion: tc.version}
		if got := c.CatalogScopeEnforced(); got != tc.want {
			t.Errorf("CatalogScopeEnforced(%q) = %v, want %v", tc.version, got, tc.want)
		}
	}
}

func TestCatalogScopeWarning(t *testing.T) {
	t.Parallel()
	if got := (&Config{PluginVersion: "0.10.2"}).CatalogScopeWarning(); got != "" {
		t.Errorf("enforced version warns: %q", got)
	}
	warn := (&Config{PluginVersion: "0.10.0"}).CatalogScopeWarning()
	if warn == "" || !strings.Contains(warn, "0.10.2") {
		t.Errorf("old version should warn about 0.10.2: %q", warn)
	}
	refuse := (&Config{PluginVersion: "0.10.0", RequireCatalogScope: true}).CatalogScopeWarning()
	if refuse == "" || !strings.Contains(refuse, "refused") {
		t.Errorf("require flag should refuse: %q", refuse)
	}
}

// TestConfig_AnalyticsUmami: the tracker is off by default and is only checked
// when it is on, so a typo fails at startup instead of dropping the analytics.
func TestConfig_AnalyticsUmami(t *testing.T) {
	t.Parallel()
	const id = "4cff4cb4-3fb0-4c64-b9c8-275ddc250873"
	tests := []struct {
		name    string
		id, url string
		wantErr string
	}{
		{name: "off by default"},
		{name: "off ignores the url", url: "not a url"},
		{name: "cloud script", id: id, url: DefaultUmamiScriptURL},
		{name: "self-hosted http script", id: id, url: "http://umami.internal:3000/script.js"},
		{name: "id is not a uuid", id: "demo", url: DefaultUmamiScriptURL, wantErr: "BALEIA_ANALYTICS_UMAMI_WEBSITE_ID"},
		{name: "id in another uuid form", id: "urn:uuid:" + id, url: DefaultUmamiScriptURL, wantErr: "BALEIA_ANALYTICS_UMAMI_WEBSITE_ID"},
		{name: "id without hyphens", id: strings.ReplaceAll(id, "-", ""), url: DefaultUmamiScriptURL, wantErr: "BALEIA_ANALYTICS_UMAMI_WEBSITE_ID"},
		{name: "empty script url", id: id, wantErr: "BALEIA_ANALYTICS_UMAMI_SCRIPT_URL"},
		{name: "relative script url", id: id, url: "/script.js", wantErr: "BALEIA_ANALYTICS_UMAMI_SCRIPT_URL"},
		{name: "javascript scheme", id: id, url: "javascript:alert(1)", wantErr: "BALEIA_ANALYTICS_UMAMI_SCRIPT_URL"},
		{name: "protocol-relative url", id: id, url: "//evil.example/script.js", wantErr: "BALEIA_ANALYTICS_UMAMI_SCRIPT_URL"},
		{name: "credentials in the url", id: id, url: "https://user:secret@umami.example/script.js", wantErr: "BALEIA_ANALYTICS_UMAMI_SCRIPT_URL"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c := Config{
				JWTSecret:               strings.Repeat("s", MinJWTSecretLen),
				AnalyticsUmamiWebsiteID: tt.id,
				AnalyticsUmamiScriptURL: tt.url,
			}
			err := c.Validate()
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("Validate() = %v, want nil", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("Validate() = %v, want an error naming %s", err, tt.wantErr)
			}
			if strings.Contains(err.Error(), "secret") {
				t.Fatalf("Validate() error leaks the URL credentials: %v", err)
			}
		})
	}
}

// TestLoad_AnalyticsUmamiDefaults: unset means off, and the script defaults to
// Umami Cloud's so only the website id is needed to turn it on.
func TestLoad_AnalyticsUmamiDefaults(t *testing.T) {
	t.Setenv("BALEIA_ANALYTICS_UMAMI_WEBSITE_ID", "")
	t.Setenv("BALEIA_ANALYTICS_UMAMI_SCRIPT_URL", "")
	c := Load()
	if c.AnalyticsUmamiWebsiteID != "" {
		t.Errorf("website id = %q, want it off", c.AnalyticsUmamiWebsiteID)
	}
	if c.AnalyticsUmamiScriptURL != DefaultUmamiScriptURL {
		t.Errorf("script url = %q, want %q", c.AnalyticsUmamiScriptURL, DefaultUmamiScriptURL)
	}
}

func TestConfig_PartitionDaysAhead(t *testing.T) {
	t.Setenv("BALEIA_PARTITION_DAYS_AHEAD", "")
	if got := Load().PartitionDaysAhead; got != 14 {
		t.Fatalf("default PartitionDaysAhead = %d, want 14", got)
	}
	t.Setenv("BALEIA_PARTITION_DAYS_AHEAD", "30")
	if got := Load().PartitionDaysAhead; got != 30 {
		t.Fatalf("PartitionDaysAhead = %d, want 30", got)
	}
	cfg := &Config{JWTSecret: strings.Repeat("s", MinJWTSecretLen), PartitionDaysAhead: -1}
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "BALEIA_PARTITION_DAYS_AHEAD") {
		t.Fatalf("Validate() = %v, want an error naming BALEIA_PARTITION_DAYS_AHEAD", err)
	}
}

func TestConfig_DataPolicies(t *testing.T) {
	t.Setenv("BALEIA_DATA_POLICIES", "")
	if got := Load().DataPolicies; got != DataPoliciesOff {
		t.Fatalf("default = %q, want %q", got, DataPoliciesOff)
	}
	t.Setenv("BALEIA_DATA_POLICIES", "opa")
	if got := Load().DataPolicies; got != DataPoliciesOPA {
		t.Fatalf("opa = %q, want %q", got, DataPoliciesOPA)
	}
	t.Setenv("BALEIA_DATA_POLICIES", "external")
	if got := Load().DataPolicies; got != DataPoliciesExternal {
		t.Fatalf("external = %q, want %q", got, DataPoliciesExternal)
	}
	for _, value := range []string{"", DataPoliciesOff, DataPoliciesOPA} {
		c := &Config{
			JWTSecret: "a-long-random-value-not-the-default", DataPolicies: value,
			OPAToken: "opa-token-0123456789", DataPolicySigningKey: "@baleia-secret[file:key.pem]", DataPolicyLease: time.Hour,
		}
		if err := c.Validate(); err != nil {
			t.Errorf("Validate with %q: %v", value, err)
		}
	}
	// External needs none of the bundle settings: the customer's OPA governs.
	external := &Config{JWTSecret: "a-long-random-value-not-the-default", DataPolicies: DataPoliciesExternal}
	if err := external.Validate(); err != nil {
		t.Fatalf("Validate with external: %v", err)
	}
	if !external.DataPoliciesOn() || external.DataPoliciesEnabled() {
		t.Fatalf("external: on = %v, enabled = %v; want on, not enabled", external.DataPoliciesOn(), external.DataPoliciesEnabled())
	}
	if got := (&Config{DataPolicies: DataPoliciesOff}).DataPoliciesOn(); got {
		t.Fatal("off must not be on")
	}
	if got := (&Config{DataPolicies: DataPoliciesOPA}).DataPoliciesOn(); !got {
		t.Fatal("opa must be on")
	}
	c := &Config{JWTSecret: "a-long-random-value-not-the-default", DataPolicies: "on"}
	if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "BALEIA_DATA_POLICIES") {
		t.Fatalf("Validate with an unknown mode = %v, want a BALEIA_DATA_POLICIES error", err)
	}
}

func TestConfig_DataPoliciesOPA(t *testing.T) {
	t.Setenv("BALEIA_DATA_POLICY_LEASE", "")
	if got := Load().DataPolicyLease; got != DefaultDataPolicyLease {
		t.Fatalf("default lease = %s, want %s", got, DefaultDataPolicyLease)
	}
	t.Setenv("BALEIA_DATA_POLICY_LEASE", "2h")
	if got := Load().DataPolicyLease; got != 2*time.Hour {
		t.Fatalf("lease = %s, want 2h", got)
	}
	valid := func() *Config {
		return &Config{
			JWTSecret: "a-long-random-value-not-the-default", DataPolicies: DataPoliciesOPA,
			OPAToken: "opa-token-0123456789", DataPolicySigningKey: "@baleia-secret[file:key.pem]", DataPolicyLease: time.Hour,
		}
	}
	if err := valid().Validate(); err != nil || !valid().DataPoliciesEnabled() {
		t.Fatalf("Validate = %v", err)
	}
	for name, change := range map[string]func(*Config){
		"short token": func(c *Config) { c.OPAToken = "short" },
		"no key":      func(c *Config) { c.DataPolicySigningKey = "" },
		"short lease": func(c *Config) { c.DataPolicyLease = time.Minute },
	} {
		c := valid()
		change(c)
		if err := c.Validate(); err == nil {
			t.Errorf("%s: Validate accepted it", name)
		}
	}
	// Off needs none of it.
	if err := (&Config{JWTSecret: "a-long-random-value-not-the-default", DataPolicies: DataPoliciesOff}).Validate(); err != nil {
		t.Fatalf("off: %v", err)
	}
}

func TestConfig_DefaultEngineIDFromEnv(t *testing.T) {
	const id = "0b9c7a4e-5f1d-4c2a-9e8b-3d6f1a2b4c5d"
	t.Setenv("BALEIA_DEFAULT_ENGINE_ID", id)
	if got := Load().DefaultEngineID; got != id {
		t.Fatalf("DefaultEngineID = %q, want %q", got, id)
	}
}

func TestConfig_DefaultEngineID(t *testing.T) {
	t.Parallel()
	const id = "0b9c7a4e-5f1d-4c2a-9e8b-3d6f1a2b4c5d"
	tests := []struct {
		name    string
		id      string
		wantErr bool
	}{
		{name: "unset", id: ""},
		{name: "uuid", id: id},
		{name: "not a uuid", id: "default", wantErr: true},
		{name: "the nil uuid", id: "00000000-0000-0000-0000-000000000000", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c := &Config{JWTSecret: "a-long-random-value-not-the-default", DefaultEngineID: tt.id}
			err := c.Validate()
			if tt.wantErr != (err != nil) {
				t.Fatalf("Validate() = %v, want error %t", err, tt.wantErr)
			}
			if tt.wantErr && !strings.Contains(err.Error(), "BALEIA_DEFAULT_ENGINE_ID") {
				t.Fatalf("Validate() = %v, want an error naming BALEIA_DEFAULT_ENGINE_ID", err)
			}
		})
	}
}

// TestLoad_TrinoURL (#1425): set but empty is how a deployment says it has no
// Trino; unset keeps the local development default.
//
//nolint:paralleltest // t.Setenv: the environment is process-wide.
func TestLoad_TrinoURL(t *testing.T) {
	for _, tc := range []struct {
		name  string
		value *string
		want  string
	}{
		{name: "unset", want: "http://localhost:8088"},
		{name: "empty", value: new("")},
		{name: "whitespace", value: new(" \t\n")},
		{name: "set", value: new("http://trino:8080"), want: "http://trino:8080"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("TRINO_URL", "") // restores the variable after the case
			if tc.value == nil {
				if err := os.Unsetenv("TRINO_URL"); err != nil {
					t.Fatal(err)
				}
			} else {
				t.Setenv("TRINO_URL", *tc.value)
			}
			c := Load()
			if c.TrinoURL != tc.want || c.HasTrino() != (tc.want != "") {
				t.Fatalf("TrinoURL = %q (HasTrino %v), want %q", c.TrinoURL, c.HasTrino(), tc.want)
			}
		})
	}
}

// TestConfig_TrinoPasswordWithoutTrino (#1425): a password with no coordinator
// to send it to is a mistake, not a setting to ignore.
func TestConfig_TrinoPasswordWithoutTrino(t *testing.T) {
	t.Parallel()
	c := Config{JWTSecret: strings.Repeat("s", MinJWTSecretLen), TrinoPassword: "pw", EncryptionKey: strings.Repeat("k", MinEncryptionKeyLen)}
	if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "TRINO_URL") {
		t.Fatalf("Validate() = %v, want an error naming TRINO_URL", err)
	}
}

// TestSQEScopeKeyRequired (#1448): SQE is not offered without the key that
// signs its catalog scope.
func TestSQEScopeKeyRequired(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		enabled bool
		key     string
		refused bool
	}{
		{name: "on without a key", enabled: true, refused: true},
		{name: "on with a key", enabled: true, key: "@baleia-secret[file:sqe.pem]"},
		{name: "off without a key"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c := Config{JWTSecret: strings.Repeat("s", MinJWTSecretLen), SQEEnabled: tc.enabled, SQEScopeKey: tc.key}
			err := c.Validate()
			if !tc.refused {
				if err != nil {
					t.Fatalf("Validate() = %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), "BALEIA_SQE_SCOPE_KEY") || !strings.Contains(err.Error(), "BALEIA_SQE_ENABLED") {
				t.Fatalf("Validate() = %v, want an error naming both settings", err)
			}
		})
	}
}

//nolint:paralleltest // t.Setenv: the environment is process-wide.
func TestSQESetting(t *testing.T) {
	for _, tc := range []struct {
		name, value string
		enabled     bool
	}{
		{name: "default", value: "", enabled: false},
		{name: "on", value: "true", enabled: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("BALEIA_SQE_ENABLED", tc.value)
			t.Setenv("BALEIA_SQE_SCOPE_KEY", "primary")
			t.Setenv("BALEIA_SQE_SCOPE_KEY_SECONDARY", "secondary")
			c := Load()
			if c.SQEScopeKey != "primary" || c.SQEScopeKeySecondary != "secondary" {
				t.Errorf("scope keys = %q, %q", c.SQEScopeKey, c.SQEScopeKeySecondary)
			}
			if c.SQEEnabled != tc.enabled {
				t.Errorf("SQEEnabled = %v, want %v", c.SQEEnabled, tc.enabled)
			}
		})
	}
}
