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
