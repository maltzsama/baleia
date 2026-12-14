package config

import (
	"strings"
	"testing"
)

//nolint:paralleltest // t.Setenv
func TestHTTPMaxBodyBytes(t *testing.T) {
	for _, tc := range []struct {
		name    string
		env     string
		want    int64
		wantErr string
	}{
		{name: "unset is the default", env: "", want: DefaultHTTPMaxBodyBytes},
		{name: "explicit", env: "1048576", want: 1 << 20},
		{name: "zero is refused", env: "0", wantErr: "BALEIA_HTTP_MAX_BODY_BYTES must be at least 1"},
		{name: "negative is refused", env: "-1", wantErr: "BALEIA_HTTP_MAX_BODY_BYTES must be at least 1"},
		{name: "not a number", env: "8MiB", wantErr: "BALEIA_HTTP_MAX_BODY_BYTES must be at least 1"},
	} {
		t.Run(tc.name, func(t *testing.T) { //nolint:paralleltest // t.Setenv
			c := loadWith(t, map[string]string{"BALEIA_HTTP_MAX_BODY_BYTES": tc.env})
			err := validate(c)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("Validate() = %v, want an error containing %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := c.MaxBodyBytes(); got != tc.want {
				t.Errorf("MaxBodyBytes() = %d, want %d", got, tc.want)
			}
		})
	}
	if got := (&Config{}).MaxBodyBytes(); got != DefaultHTTPMaxBodyBytes {
		t.Errorf("zero Config cap = %d, want the default", got)
	}
}

//nolint:paralleltest // t.Setenv
func TestTrustedProxyCIDRs(t *testing.T) {
	c := loadWith(t, map[string]string{"BALEIA_TRUSTED_PROXY_CIDRS": ""})
	if err := validate(c); err != nil || len(c.TrustedProxyCIDRs) != 0 {
		t.Fatalf("unset: err %v, proxies %v; want none", err, c.TrustedProxyCIDRs)
	}
	c = loadWith(t, map[string]string{"BALEIA_TRUSTED_PROXY_CIDRS": "10.0.0.0/8, fd00::/8"})
	if err := validate(c); err != nil || len(c.TrustedProxyCIDRs) != 2 {
		t.Fatalf("set: err %v, proxies %v; want two", err, c.TrustedProxyCIDRs)
	}
	c = loadWith(t, map[string]string{"BALEIA_TRUSTED_PROXY_CIDRS": "10.0.0.0/8,ingress.internal"})
	err := validate(c)
	if err == nil || !strings.Contains(err.Error(), "BALEIA_TRUSTED_PROXY_CIDRS") {
		t.Fatalf("Validate() = %v, want an error naming BALEIA_TRUSTED_PROXY_CIDRS", err)
	}
}

//nolint:paralleltest // t.Setenv
func TestFrameAncestors(t *testing.T) {
	c := loadWith(t, map[string]string{"BALEIA_FRAME_ANCESTORS": ""})
	if err := validate(c); err != nil || len(c.FrameAncestors) != 0 {
		t.Fatalf("unset: err %v, ancestors %v; want none", err, c.FrameAncestors)
	}
	c = loadWith(t, map[string]string{"BALEIA_FRAME_ANCESTORS": "'self', https://portal.example.com  http://localhost:3000"})
	if err := validate(c); err != nil || len(c.FrameAncestors) != 3 {
		t.Fatalf("set: err %v, ancestors %v; want three", err, c.FrameAncestors)
	}
	for _, bad := range []string{
		"*", "portal.example.com", "ftp://portal.example.com", "https://portal.example.com/path",
		"https://user@portal.example.com", "https://portal.example.com;script-src", "https://*", "'none'", "data:",
	} {
		c = loadWith(t, map[string]string{"BALEIA_FRAME_ANCESTORS": bad})
		if err := validate(c); err == nil || !strings.Contains(err.Error(), "BALEIA_FRAME_ANCESTORS") {
			t.Errorf("%q: Validate() = %v, want an error naming BALEIA_FRAME_ANCESTORS", bad, err)
		}
	}
}

func TestNormalizeFrameAncestors(t *testing.T) {
	t.Parallel()
	got, err := NormalizeFrameAncestors([]string{"self", "'self'", "HTTPS://Portal.Example.com", "https://[::1]:8443"})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"'self'", "'self'", "https://Portal.Example.com", "https://[::1]:8443"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("NormalizeFrameAncestors() = %v, want %v", got, want)
	}
}
